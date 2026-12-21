package dispatch

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/hook"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// observeBillingReading 余额轮询的一次读数 → 闸门证据。
// Key 被上游停用（isValid=false）时账上可能还有余额，必须记 Key 失效；
// 只有真正读到「Key 有效且余额 > 0」才算正常、解除拦截。
func observeBillingReading(gate *AccountGate, accountID int64, r BillingReading) {
	if r.KeyInvalid {
		gate.ObserveKey(accountID, r.At, GateSourcePoll)
		return
	}
	empty := r.Balance != nil && *r.Balance <= 0
	gate.ObserveBilling(accountID, r.Balance, empty, r.At, GateSourcePoll)
}

// Register 装配（Composition Root）：注册检测器、启动后台任务、挂管理端路由、把钩子接到上游选号。
func Register(db *sql.DB, v1, admin *gin.RouterGroup, ops *service.OpsService) *Service {
	ctx := context.Background()
	repo := NewRepository(db)
	llm := newIQCompleter()
	library := &FingerprintLibrary{}

	// 检测器注册表：新增一种检测办法只需要在这里加一行
	registry := NewRegistry(
		&FingerprintDetector{LLM: llm, Library: library},
		GradedDetector{LLM: llm},
		ArchiveDetector{LLM: llm},
	)

	catalog := SQLCatalog{DB: db}
	traffic := &TrafficLoader{Store: SQLTraffic{DB: db}}
	snap := &Snapshotter{Catalog: catalog, Traffic: traffic, TTL: time.Minute}
	planner := Planner{Registry: registry}

	// 故障保护：抢槽位 / 上游失败的结果在内存里统计，作为分配表的系统层；避开事件异步写进账号履历
	timeline := newTimelineWriter(repo)
	timeline.start(ctx)
	guard := runtime.New()
	guard.OnEvent = timeline.OnEvent
	// 重启不清零：把库里的故障保护 / 放量状态装回来（必须在执行层第一次加载规则之前）
	auto := &AutoService{Repo: repo, DB: db, Snap: snap, Guard: guard}
	if n := auto.Restore(ctx); n > 0 {
		log.Printf("[plus.dispatch] 装回 %d 个故障保护 / 放量状态", n)
	}
	guard.Start(ctx)

	// 执行层：分配引擎（人工基准 + 系统层）+ 规则刷新（顺带刷新故障保护 / 闸门 / 线路冷却的配置）
	// 系统层收敛到一个注册表：闸门 → 线路冷却 → 故障保护，页面预计和执行层用同一个对象。
	cooldown := NewLaneCooldown()
	gate := NewAccountGate()
	// 凭证（地址 / Key）换了：旧 Key / 旧上游账号留下的余额与 Key 结论不再适用。
	// 只清内存会被 Refresh 从库里装回来，落库那一行一起删。
	auto.OnCredChanged = func(ctx context.Context, accountID int64) {
		gate.Reset(accountID)
		if err := repo.DeleteGateEvidence(ctx, accountID); err != nil {
			log.Printf("[plus.dispatch] 清掉账号 %d 的闸门证据: %v", accountID, err)
		}
	}
	policy := NewPolicy(guard, cooldown, gate)
	policy.Repo = repo // Refresh 读库：线路冷却、闸门状态；不赋值时 Refresh 第一行就返回，重启 / 多实例同步全部失效
	cooldownLog := newCooldownWriter(cooldown, repo)
	cooldownLog.Start(ctx)
	service.SetPlusLaneCooldownObserver(cooldownLog.Notify)
	gateLog := newGateWriter(gate, repo)
	gateLog.Start(ctx)
	gate.Sink = gateLog.observe
	guard.OnRecord = func(accountID int64, model string, failed bool, cause string) { gate.Observe(accountID, failed, cause) }
	engine := hook.New(policy)
	timeline.locked = engine.AccountLocked // 账号被人工锁定时，履历写「没有调整」
	timeline.canPause = func(accountID int64, model string) bool {
		return canPauseInCatalog(snap.CachedCatalog(), guard.Config().KeepHealthy, accountID, model)
	}
	service.SetPlusAttemptObserver(attemptObserver{guard}) // 放在引擎之后：事件回调要用上面的 locked / canPause
	runner := &hook.Runner{Engine: engine, Loader: rulesLoader{repo: repo, guard: guard, policy: policy}}
	runner.Start(ctx)
	service.SetPlusDispatchFilter(&dispatchFilter{Engine: engine, cold: cooldown})

	detect := &DetectionLoader{Config: repo, Setup: repo, Runs: repo, Ignores: repo, Reg: registry}
	exec := &Executor{Runs: repo, Setup: repo, Registry: registry, Channel: DirectChannel{Catalog: catalog},
		OnFinish: detect.Invalidate}
	sched := &Scheduler{Config: repo, Setup: repo, Runs: repo, Planner: planner, Snap: snap, Exec: exec, Audit: repo, Timeline: repo}

	preview := &Previewer{Store: repo}
	svc := &Service{DB: db, Ops: ops, Config: repo, Setup: repo, Runs: repo, Ignores: repo, Rules: repo, AuditDB: repo,
		Channel: channelstatus.NewRepository(db), Registry: registry, Planner: planner, Snap: snap, Detect: detect, Sched: sched,
		Library: library, Preview: preview, Guard: guard, Policy: policy, GateLayer: gate, Gates: repo, Timeline: repo, Locks: repo, Failures: repo, History: repo, OnRules: runner.Wake, LastSeen: lastSeenQuery(db),
		diagTTLs: map[string]any{}}
	// 上游余额和实际倍率：用账号自己的 Key 只读读取它的上游（官方地址不读），到点才读
	svc.Billing = &BillingService{Store: repo, HTTP: newBillingHTTP(), IsOfficial: service.PlusIsOfficialAPIBaseURL, DB: db,
		Config: func(ctx context.Context) BillingConfig {
			cfg, _, err := repo.LoadConfig(ctx)
			if err != nil {
				return DefaultBillingConfig()
			}
			return cfg.Billing
		}}
	// 余额读数是闸门最直接的证据：读到 0 立刻排到最后，读到正常就解除
	svc.Billing.OnReading = func(accountID int64, r BillingReading) {
		observeBillingReading(gate, accountID, r)
	}
	(&Handler{S: svc}).Register(admin)
	preview.Register(v1)

	traffic.Ignored = func(ctx context.Context) []string {
		cfg, _, err := repo.LoadConfig(ctx)
		if err != nil {
			cfg = DefaultConfig()
		}
		return svc.healthRules(ctx, cfg).IgnoredCategories
	}

	sched.Start(ctx)
	library.Start(ctx)
	svc.Billing.Start(ctx)
	// 自动分配：按真实流量算权重、状态落库
	auto.Engine, auto.Billing, auto.Wake = engine, svc.Billing, runner.Wake
	auto.Config = func(ctx context.Context) Config {
		cfg, _, err := repo.LoadConfig(ctx)
		if err != nil {
			return DefaultConfig()
		}
		return cfg
	}
	auto.Start(ctx)
	svc.Auto = auto
	go refreshTraffic(ctx, traffic, snap)
	successes := newIncidentSuccesses()
	service.SetPlusUsageObserver(successes.record)
	go successes.flushLoop(ctx, db)
	go svc.runIncidents(ctx)
	log.Printf("[plus.dispatch] 上游调度台已启动（%d 种检测方式）", len(registry.Specs()))
	return svc
}

// dispatchFilter 把钩子引擎接到上游选号（service 和 hook 互不依赖，在这里转一下请求结构）
type dispatchFilter struct {
	*hook.Engine
	cold      *LaneCooldown
	shadowMu  sync.Mutex
	shadowLog map[string]time.Time // 影子日志节流：同一「账号 × 模型」5 分钟一条
}

func (f *dispatchFilter) FilterAccounts(ctx context.Context, q service.PlusDispatchQuery, ids []int64, supports []bool) ([]bool, []int, bool) {
	return f.Engine.FilterAccounts(ctx, hook.Request{GroupID: q.GroupID, Model: q.Model}, ids, supports)
}

// ShadowModelRateLimit 上游按模型冷却把账号剔除时调用；只记日志、不改执行。
// 调度台自己有一份同样的「账号 × 请求模型」冷却副本，两边结论不一致时记一条，
// 确认没有回归后，再把 IsSchedulableForModelWithContext 的硬剔除切成调度台的 Block / Fallback。
func (f *dispatchFilter) ShadowModelRateLimit(accountID int64, model string, remaining time.Duration) {
	if f == nil || f.cold == nil || !f.Enabled() || model == "" {
		return
	}
	if _, ok := f.cold.Entry(accountID, model); ok {
		return // 两边一致：都在冷却
	}
	key := fmt.Sprintf("%d|%s", accountID, model)
	now := time.Now()
	f.shadowMu.Lock()
	if last, ok := f.shadowLog[key]; ok && now.Sub(last) < 5*time.Minute {
		f.shadowMu.Unlock()
		return
	}
	if f.shadowLog == nil {
		f.shadowLog = map[string]time.Time{}
	}
	f.shadowLog[key] = now
	f.shadowMu.Unlock()
	log.Printf("[plus.dispatch] 影子：上游按模型冷却剔除了 %d/%s（还剩 %s），调度台没有这条冷却",
		accountID, model, remaining.Round(time.Second))
}

var _ service.PlusDispatchFilter = (*dispatchFilter)(nil)
var _ service.PlusDispatchShadowCmp = (*dispatchFilter)(nil)

// refreshTraffic 每 2 分钟重算最近两个小时的流量小时桶（第一次回填 8 天）
func refreshTraffic(ctx context.Context, tl *TrafficLoader, snap *Snapshotter) {
	t := time.NewTicker(2 * time.Minute)
	defer t.Stop()
	for {
		if err := tl.Refresh(ctx, time.Now()); err != nil {
			log.Printf("[plus.dispatch] refresh traffic: %v", err)
		} else {
			snap.Invalidate()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// lastSeenQuery 各账号近 2 小时内最近一次请求的时间
func lastSeenQuery(db *sql.DB) func(ctx context.Context) map[int64]time.Time {
	return func(ctx context.Context) map[int64]time.Time {
		out := map[int64]time.Time{}
		rows, err := db.QueryContext(ctx, `SELECT account_id, MAX(created_at) FROM usage_logs
			WHERE created_at >= NOW() - INTERVAL '2 hours' AND account_id > 0 GROUP BY 1`)
		if err != nil {
			log.Printf("[plus.dispatch] last seen: %v", err)
			return out
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				id int64
				at time.Time
			)
			if rows.Scan(&id, &at) == nil {
				out[id] = at
			}
		}
		return out
	}
}
