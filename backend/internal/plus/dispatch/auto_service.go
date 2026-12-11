package dispatch

// [plus] 自动分配和状态落库的后台任务（迁移 273）：
//
//	启动：把库里的故障保护 / 放量状态装回内存（必须在执行层第一次加载规则之前）
//	每 5 秒：故障保护状态有变化就写库（只写变了的，回到正常的删掉）
//	每分钟：对比账号凭证指纹（换了地址或 Key 就清掉它的状态）、刷新「最近验证过」的「账号 × 模型」名单
//	每 10 分钟（可配）：按真实流量重算自动权重，写库后立即刷新执行层；顺带把各线路每小时多少请求告诉故障保护（放量保底用）
//	每 30 分钟：存一份份额快照（留 7 天）
//
// 多实例时用事务级 advisory lock 选一台写库；热路径只读内存。

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/hook"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

const (
	guardFlushEvery = 5 * time.Second
	provenEvery     = time.Minute
	snapEvery       = 30 * time.Minute
	snapKeep        = 7 * 24 * time.Hour
	// catalogWatchEvery 账号绑定 / 分组变化后多久把执行层和弹层的数据刷新过来（只比一个指纹，几乎不花时间）
	catalogWatchEvery = 15 * time.Second
	// orphanSweepEvery 额外清理一次解绑 / 删组留下的人工设定（变化时也会立刻清，这里只是补漏）
	orphanSweepEvery = 10 * time.Minute
	lockGuard        = 7_016_273
	lockAuto         = 7_016_274
	lockSnap         = 7_016_275
	lockSweep        = 7_016_276
)

// AutoService 自动分配 + 状态落库
type AutoService struct {
	Repo    *Repository
	DB      *sql.DB
	Snap    *Snapshotter
	Guard   *runtime.Guard
	Engine  *hook.Engine
	Billing *BillingService
	Config  func(ctx context.Context) Config
	Wake    func() // 自动权重写好以后立即刷新执行层
	// OnCredChanged 账号的地址 / Key 变了：故障保护之外，闸门（余额 / Key）的旧证据也要清掉。
	// 旧 Key 的耗尽结论对新 Key 不成立；不清的话它会被排到最后（block 模式直接不接）直到证据过期。
	// 只清内存不够：多实例每 10 秒从库里装回，落库那一行必须一起删。
	OnCredChanged func(ctx context.Context, accountID int64)

	mu       sync.Mutex
	written  map[[2]any]string // 上次写进库的故障保护状态（账号, 模型 → JSON）
	lastAuto time.Time
	lastFp   string     // 上次看到的目录指纹（账号绑定 / 账号 / 分组）
	fpErr    bool       // 上次读指纹失败过（只记第一次，避免刷日志）
	lanes    []autoLane // 上次算过的线路（快照用）
}

// Restore 启动时装回故障保护状态。返回装回了几个。
func (a *AutoService) Restore(ctx context.Context) int {
	list, err := a.Repo.LoadGuardStates(ctx)
	if err != nil {
		log.Printf("[plus.dispatch] load guard states: %v（从空状态开始）", err)
		return 0
	}
	n := a.Guard.Import(list)
	a.mu.Lock()
	a.written = map[[2]any]string{}
	for _, x := range list {
		a.written[[2]any{x.AccountID, x.Model}] = string(mustJSON(x))
	}
	a.mu.Unlock()
	return n
}

// Start 启动后台任务
func (a *AutoService) Start(ctx context.Context) {
	a.syncProven(ctx)
	go a.loop(ctx, guardFlushEvery, a.FlushGuard)
	go a.loop(ctx, provenEvery, a.syncProven)
	go a.loop(ctx, time.Minute, a.maybeRecompute)
	go a.loop(ctx, catalogWatchEvery, a.watchCatalog)
	go a.loop(ctx, orphanSweepEvery, a.sweepOrphans)
	go func() {
		select { // 第一份快照等自动权重算过一轮
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Minute):
		}
		a.loop(ctx, snapEvery, a.snapshot)
	}()
}

func (a *AutoService) loop(ctx context.Context, every time.Duration, fn func(context.Context)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		fn(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---------- 目录同步（账号绑定 / 分组变化） ----------

// watchCatalog 目录指纹变了（解绑分组、换组、删账号/分组）：快照立刻失效，旧规则顺手清掉。
// 第一次跑到也当变化处理，等于启动时对齐一次。
func (a *AutoService) watchCatalog(ctx context.Context) {
	fp, err := a.Repo.CatalogFingerprint(ctx)
	if err != nil {
		// 只记第一次，避免库不可用时每 15 秒刷一条
		a.mu.Lock()
		first := !a.fpErr
		a.fpErr = true
		a.mu.Unlock()
		if first {
			log.Printf("[plus.dispatch] catalog fingerprint: %v", err)
		}
		return
	}
	a.mu.Lock()
	changed := a.lastFp != fp
	a.lastFp = fp
	a.fpErr = false
	a.mu.Unlock()
	if !changed {
		return
	}
	if a.Snap != nil {
		a.Snap.Invalidate()
	}
	a.sweepOrphans(ctx)
}

// sweepOrphans 删掉账号已解绑的分组、或分组/账号已删除后留下的人工设定。
// 多实例时只有一台动手；删到了才刷新执行层。
func (a *AutoService) sweepOrphans(ctx context.Context) {
	var n int64
	ok, err := tryLock(ctx, a.DB, lockSweep, func(ctx context.Context) error {
		var e error
		n, e = a.Repo.DeleteOrphanManualRules(ctx)
		return e
	})
	if err != nil {
		log.Printf("[plus.dispatch] 清理失效的人工设定: %v", err)
		return
	}
	if ok && n > 0 {
		log.Printf("[plus.dispatch] 清掉 %d 条已解绑 / 已删分组留下的人工设定", n)
		if a.Wake != nil {
			a.Wake()
		}
	}
}

// ---------- 故障保护状态 ----------

// FlushGuard 把变了的状态写库、回到正常的删掉
func (a *AutoService) FlushGuard(ctx context.Context) {
	cur := map[[2]any]string{}
	byKey := map[[2]any]runtime.Saved{}
	for _, x := range a.Guard.Export() {
		k := [2]any{x.AccountID, x.Model}
		cur[k] = string(mustJSON(x))
		byKey[k] = x
	}
	a.mu.Lock()
	var up []runtime.Saved
	var rm [][2]any
	for k, v := range cur {
		if a.written[k] != v {
			up = append(up, byKey[k])
		}
	}
	for k := range a.written {
		if _, ok := cur[k]; !ok {
			rm = append(rm, k)
		}
	}
	a.mu.Unlock()
	if len(up) == 0 && len(rm) == 0 {
		return
	}
	ok, err := tryLock(ctx, a.DB, lockGuard, func(ctx context.Context) error { return a.Repo.SaveGuardStates(ctx, up, rm) })
	if err != nil {
		log.Printf("[plus.dispatch] save guard states: %v", err)
		return
	}
	if ok {
		a.mu.Lock()
		a.written = cur
		a.mu.Unlock()
	}
}

// ---------- 凭证指纹和「最近验证过」 ----------

func (a *AutoService) syncProven(ctx context.Context) {
	snap, err := a.Snap.Get(ctx, false)
	if err != nil {
		log.Printf("[plus.dispatch] proven: %v", err)
		return
	}
	fps := map[int64]string{}
	for id, acc := range snap.Catalog.Accounts {
		fps[id] = acc.CredKey
	}
	changed, err := a.Repo.SyncFingerprints(ctx, fps)
	if err != nil {
		log.Printf("[plus.dispatch] sync fingerprints: %v", err)
	}
	for _, id := range changed {
		a.Guard.ResetAccount(id)
		if a.OnCredChanged != nil {
			a.OnCredChanged(ctx, id)
		}
		log.Printf("[plus.dispatch] 账号 %d 的地址或 Key 变了：清掉它的故障保护状态和闸门证据，重新验证", id)
	}
	// 目录驱动清理：模型从映射里删了、账号删了，对应的故障保护状态立即消失（页面不再有僵尸标签）。
	// 内存删掉以后，下一次 FlushGuard 会发现 written 里有、当前导出没有，数据库的行随之删除。
	a.purgeGuardStates(snap.Catalog)
	cfg := a.Config(ctx)
	pairs, err := a.Repo.ListProven(ctx, cfg.Runtime.ProvenHours)
	if err != nil {
		log.Printf("[plus.dispatch] list proven: %v（沿用上一份名单）", err)
		return
	}
	a.Guard.SetProven(pairs)
}

// purgeGuardStates 按目录清理故障保护状态：账号还在、模型还被这个账号支持就留，其余删。
// 判断委托 laneExistsInCatalog —— 和网关选号同一套规则（通配符映射、[1m] 归一化、透传账号），
// 不在这里另写一套字面比较：模型映射写成 claude-* 的账号会被每 60 秒清空一次状态。
// 注意不动 a.written：内存状态删掉后，下一次 FlushGuard 发现 written 里有、当前导出没有，
// 数据库的行才会被带走。这里若把 written 也删了，库里的僵尸行就永远留下来了。
func (a *AutoService) purgeGuardStates(cat *Catalog) {
	if cat == nil {
		return
	}
	keep := func(accountID int64, model string) bool { return laneExistsInCatalog(cat, accountID, model) }
	if n := a.Guard.ForgetKeep(keep); n > 0 {
		log.Printf("[plus.dispatch] 目录清理：删掉 %d 条已不存在的「账号×模型」故障保护状态", n)
	}
}

// ---------- 自动权重 ----------

func (a *AutoService) maybeRecompute(ctx context.Context) {
	if a.Snap.Traffic != nil && !a.Snap.Traffic.Ready() {
		return // 等流量小时桶回填完
	}
	cfg := a.Config(ctx)
	a.mu.Lock()
	due := time.Since(a.lastAuto) >= time.Duration(cfg.Auto.IntervalMinutes)*time.Minute
	a.mu.Unlock()
	if !due {
		return
	}
	if err := a.Recompute(ctx); err != nil {
		log.Printf("[plus.dispatch] auto weights: %v", err)
		return
	}
	a.mu.Lock()
	a.lastAuto = time.Now()
	a.mu.Unlock()
}

// Recompute 按真实流量重算全部线路的自动权重并写库
func (a *AutoService) Recompute(ctx context.Context) error {
	cfg := a.Config(ctx)
	snap, err := a.Snap.Get(ctx, true)
	if err != nil {
		return err
	}
	cat, tr := snap.Catalog, snap.Traffic
	now := tr.NowAt
	lanes, perHour := autoLanes(cat, tr, now)
	a.Guard.SetLaneRates(perHour)
	a.mu.Lock()
	a.lanes = lanes
	a.mu.Unlock()

	var list []AutoWeight
	if cfg.Auto.Enabled {
		changed, err := a.Repo.CredChangedAt(ctx)
		if err != nil {
			return err
		}
		prevList, err := a.Repo.ListAuto(ctx)
		if err != nil {
			return err
		}
		prev := map[laneKey]map[int64]float64{}
		for _, x := range prevList {
			k := laneKey{x.GroupID, x.Model}
			if prev[k] == nil {
				prev[k] = map[int64]float64{}
			}
			prev[k][x.AccountID] = x.Weight
		}
		ev := collectEvidence(tr, now, changed)
		rates := a.rates(ctx, cat)
		for _, l := range lanes {
			list = append(list, computeAuto(l, ev, rates, prev[laneKey{l.GroupID, l.Model}], cfg.Auto)...)
		}
	}
	ok, err := tryLock(ctx, a.DB, lockAuto, func(ctx context.Context) error {
		if n, err := a.Repo.PruneExpiredManual(ctx); err == nil && n > 0 {
			log.Printf("[plus.dispatch] %d 条人工设定到期，回到自动权重", n)
		}
		return a.Repo.ReplaceAuto(ctx, list)
	})
	if err != nil {
		return err
	}
	if ok && a.Wake != nil {
		a.Wake()
	}
	return nil
}

// autoLanes 要算的线路：每个分组里近 24 小时有流量的模型，候选 = 调度开着、支持这个模型的账号。
// 顺带算各线路每小时多少请求（近 24 小时平均）。
func autoLanes(cat *Catalog, tr *TrafficSet, now time.Time) ([]autoLane, map[alloc.Lane]float64) {
	from := now.Add(-autoWindow).Truncate(time.Hour).Unix()
	total := map[laneKey]int64{}
	tr.Each(TFilter{From: from}, func(r *TRow) {
		if r.Model != "" && r.Group > 0 {
			total[laneKey{r.Group, r.Model}] += r.Total()
		}
	})
	perHour := map[alloc.Lane]float64{}
	var out []autoLane
	for k, n := range total {
		g := cat.Groups[k.Group]
		if g == nil || n <= 0 {
			continue
		}
		perHour[alloc.Lane{GroupID: k.Group, Model: k.Model}] = float64(n) / autoWindow.Hours()
		l := autoLane{GroupID: k.Group, Model: k.Model}
		for _, id := range g.Accounts {
			if acc := cat.Accounts[id]; acc != nil && acc.Serving() && acc.Supports(k.Model) {
				l.Accounts = append(l.Accounts, id)
			}
		}
		if len(l.Accounts) > 0 {
			sort.Slice(l.Accounts, func(i, j int) bool { return l.Accounts[i] < l.Accounts[j] })
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].GroupID != out[j].GroupID {
			return out[i].GroupID < out[j].GroupID
		}
		return out[i].Model < out[j].Model
	})
	return out, perHour
}

// rates 各账号的上游倍率：实测 > 上游声明 > 账号倍率（不是 1 时）
func (a *AutoService) rates(ctx context.Context, cat *Catalog) map[int64]autoRate {
	out := map[int64]autoRate{}
	for id, acc := range cat.Accounts {
		switch {
		case declaredRate(acc) > 0:
			out[id] = autoRate{declaredRate(acc), RateDeclared}
		case acc.Rate > 0 && acc.Rate != 1:
			out[id] = autoRate{acc.Rate, RateAccount}
		}
	}
	if a.Billing != nil {
		if sums, err := a.Billing.Summaries(ctx); err == nil {
			for id, s := range sums {
				if s.Rate != nil && *s.Rate > 0 {
					out[id] = autoRate{*s.Rate, RateMeasured}
				}
			}
		}
	}
	return out
}

// declaredRate 上游计费探测声明的倍率（没有为 0）
func declaredRate(acc *CatAccount) float64 {
	p, _ := acc.extra["upstream_billing_probe"].(map[string]any)
	if p == nil || p["status"] != "ok" {
		return 0
	}
	d, _ := p["data"].(map[string]any)
	switch v := d["effective_rate_multiplier"].(type) {
	case float64:
		return v
	case string:
		f, _ := strconv.ParseFloat(v, 64)
		return f
	case json.Number:
		f, _ := v.Float64()
		return f
	}
	return 0
}

// ---------- 份额快照 ----------

func (a *AutoService) snapshot(ctx context.Context) {
	a.mu.Lock()
	lanes := a.lanes
	a.mu.Unlock()
	if len(lanes) == 0 {
		return
	}
	policy := a.Engine.Policy()
	var rows []SnapRow
	for _, l := range lanes {
		cands := make([]alloc.Candidate, len(l.Accounts))
		for i, id := range l.Accounts {
			cands[i] = alloc.Candidate{AccountID: id, Supports: true}
		}
		p := policy.Plan(alloc.Lane{GroupID: l.GroupID, Model: l.Model}, cands, false)
		for _, e := range p.Entries {
			rows = append(rows, SnapRow{GroupID: l.GroupID, Model: l.Model, AccountID: e.AccountID, Weight: round4(e.Weight), Share: round4(e.Share)})
		}
	}
	at := time.Now().Truncate(time.Minute)
	if _, err := tryLock(ctx, a.DB, lockSnap, func(ctx context.Context) error { return a.Repo.SaveSnapshot(ctx, at, rows, snapKeep) }); err != nil {
		log.Printf("[plus.dispatch] save snapshot: %v", err)
	}
}
