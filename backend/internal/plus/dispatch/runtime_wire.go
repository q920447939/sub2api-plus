package dispatch

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ---------- 采集：service 的观察者接口 → runtime.Guard ----------

// attemptObserver 把 service 抢槽位 / 记录上游失败接到故障保护（两边互不依赖，在这里转一下）
type attemptObserver struct{ g *runtime.Guard }

var _ service.PlusAttemptObserver = attemptObserver{}

func (o attemptObserver) BeginAttempt(requestID string, accountID int64, model string) func(canceled bool) {
	a := o.g.Begin(requestID, accountID, model)
	if a == nil {
		return nil
	}
	return a.End
}

func (o attemptObserver) AttemptFailed(requestID string, accountID int64, status int, kind, scope, message string) {
	o.g.Fail(requestID, accountID, runtime.Upstream{Status: status, Kind: kind, Scope: scope, Message: message})
}

// ---------- 配置：随规则一起每 10 秒刷新（保存配置时立即刷新） ----------

// rulesLoader 执行层的规则来源：顺带把故障保护的配置和系统层状态（闸门 / 线路冷却）推到热路径
type rulesLoader struct {
	repo   *Repository
	guard  *runtime.Guard
	policy *PolicyRegistry
}

func (l rulesLoader) LoadRules(ctx context.Context) (bool, []alloc.BaseRule, error) {
	cfg, _, err := l.repo.LoadConfig(ctx)
	if err != nil {
		return false, nil, err
	}
	l.guard.SetConfig(cfg.Runtime) // 「最近验证过」的名单由 AutoService 每分钟刷新
	if l.policy != nil {
		l.policy.SetGateConfig(cfg.Gate) // 余额 / Key 闸门配置：漏了它管理端开关和 block 模式永远不生效
		l.policy.Refresh(ctx)            // 失败保留上一次状态，不影响规则加载
	}
	return l.repo.LoadRules(ctx)
}

// LoadLocks 账号级人工锁定（只含还没到期的），和规则一起刷新
func (l rulesLoader) LoadLocks(ctx context.Context) (map[int64]time.Time, error) {
	list, err := l.repo.ListLocks(ctx)
	if err != nil {
		return nil, err
	}
	return lockMap(list), nil
}

// ---------- 事件：异步写进账号履历 ----------

const timelineDedupWindow = 30 * time.Minute

// timelineWriter 在请求路径上收事件，后台写库；队列满了丢弃并记日志（不能拖慢请求）
type timelineWriter struct {
	store    TimelineStore
	ch       chan TimelineEntry
	locked   func(accountID int64) bool               // 账号是否被人工锁定；装配时设置，早于第一个事件
	canPause func(accountID int64, model string) bool // 账号所在线路是否真的会被故障保护暂停（单账号或不足 KeepHealthy 时保底不暂停）

	dedupMu sync.Mutex
	dedup   map[string]time.Time // key: "accountID|model|kind" -> 上次写入时间
}

func newTimelineWriter(store TimelineStore) *timelineWriter {
	return &timelineWriter{store: store, ch: make(chan TimelineEntry, 256)}
}

func (w *timelineWriter) start(ctx context.Context) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case e := <-w.ch:
				wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
				if err := w.store.AddTimeline(wctx, e); err != nil {
					log.Printf("[plus.dispatch] timeline: %v", err)
				}
				cancel()
			}
		}
	}()
}

// OnEvent 给 runtime.Guard 用
func (w *timelineWriter) OnEvent(e runtime.Event) {
	locked := w.locked != nil && w.locked(e.AccountID)
	canPause := !locked && (w.canPause == nil || w.canPause(e.AccountID, e.Model))
	if !locked && !canPause {
		at := e.At
		if at.IsZero() {
			at = time.Now()
		}
		key := fmt.Sprintf("%d|%s|%s", e.AccountID, strings.ToLower(strings.TrimSpace(e.Model)), e.Kind)
		w.dedupMu.Lock()
		if prev, ok := w.dedup[key]; ok && at.Sub(prev) < timelineDedupWindow {
			w.dedupMu.Unlock()
			return
		}
		if w.dedup == nil {
			w.dedup = map[string]time.Time{}
		}
		if len(w.dedup) >= 512 {
			for k, ts := range w.dedup {
				if at.Sub(ts) >= timelineDedupWindow {
					delete(w.dedup, k)
				}
			}
		}
		w.dedup[key] = at
		w.dedupMu.Unlock()
	}
	entry := buildTimelineWithState(e, locked, canPause)
	select {
	case w.ch <- entry:
	default:
		log.Printf("[plus.dispatch] timeline queue full, dropped: %s", entry.Summary)
	}
}

// buildTimeline locked 为 true 时写明账号已人工锁定、系统没有调整（否则履历写「暂停分配」，页面上看是误导）
func buildTimeline(e runtime.Event, locked bool) TimelineEntry {
	return buildTimelineWithState(e, locked, true)
}

func buildTimelineWithState(e runtime.Event, locked, canPause bool) TimelineEntry {
	d := time.Duration(0)
	if !e.Until.IsZero() {
		d = e.Until.Sub(e.At).Round(time.Second)
	}
	detailMap := map[string]any{
		"until":    e.Until,
		"seconds":  int(d.Seconds()),
		"attempts": e.Attempts,
		"failures": e.Failures,
		"cause":    e.Cause,
		"count":    e.Count,
		"locked":   locked,
	}
	if !locked && !canPause {
		detailMap["paused"] = false
	}
	detail, _ := json.Marshal(detailMap)
	summary := fmt.Sprintf("最近 %d 次请求中失败 %d 次（%s），暂停分配 %s；%d 分钟内第 %d 次", e.Attempts, e.Failures, e.Cause, fmtDuration(d), e.WindowMinutes, e.Count)
	if e.Kind == runtime.EventReduce {
		summary = fmt.Sprintf("最近 %d 次请求中失败 %d 次（%s），分配上限降至最低，进入恢复期", e.Attempts, e.Failures, e.Cause)
	}
	if e.Kind == runtime.EventEscalate {
		summary = fmt.Sprintf("%d 分钟内第 %d 次暂停分配，建议转入受限", e.WindowMinutes, e.Count)
	}
	switch {
	case locked:
		summary = lockedSummary(e, d)
	case !canPause:
		summary = noPauseSummary(e)
	}
	return TimelineEntry{AccountID: e.AccountID, Model: e.Model, Kind: string(e.Kind), Summary: summary, Detail: detail, At: e.At}
}

// noPauseSummary 线路可用账号不足、保底不暂停时的履历文案：如实写明保底继续承接未暂停
func noPauseSummary(e runtime.Event) string {
	if e.Kind == runtime.EventEscalate {
		return fmt.Sprintf("%d 分钟内第 %d 次达到暂停线，但线路可用账号不足，保底继续承接未暂停", e.WindowMinutes, e.Count)
	}
	return fmt.Sprintf("最近 %d 次请求中失败 %d 次（%s），但线路可用账号不足，保底继续承接未暂停", e.Attempts, e.Failures, e.Cause)
}

// canPauseInCatalog 判断该账号在 model 上是否存在至少一个启用分组可满足暂停条件（除自己外至少有 keepHealthy 个正常在岗且支持该模型的候选账号）。
// 目录尚未加载（cat == nil）或账号不在目录中时保守返回 true。
func canPauseInCatalog(cat *Catalog, keepHealthy int, accountID int64, model string) bool {
	if cat == nil {
		return true
	}
	a := cat.Accounts[accountID]
	if a == nil {
		return true
	}
	if keepHealthy <= 0 {
		keepHealthy = 1
	}
	if !a.Serving() || !a.Supports(model) {
		return false
	}
	hasOtherCandidates := func(g *CatGroup) bool {
		if !g.Active() {
			return false
		}
		others := 0
		for _, oid := range g.Accounts {
			if oid == accountID {
				continue
			}
			other := cat.Accounts[oid]
			if other != nil && other.Serving() && other.Supports(model) {
				others++
				if others >= keepHealthy {
					return true
				}
			}
		}
		return false
	}
	if len(a.Groups) > 0 {
		for _, gid := range a.Groups {
			if hasOtherCandidates(cat.Groups[gid]) {
				return true
			}
		}
		return false
	}
	for _, g := range cat.Groups {
		if !g.Active() {
			continue
		}
		contains := false
		for _, oid := range g.Accounts {
			if oid == accountID {
				contains = true
				break
			}
		}
		if contains && hasOtherCandidates(g) {
			return true
		}
	}
	return false
}

// lockedSummary 账号被人工锁定时的履历文案：写清楚本来会怎么处理、实际没有动
func lockedSummary(e runtime.Event, d time.Duration) string {
	switch e.Kind {
	case runtime.EventReduce:
		return fmt.Sprintf("最近 %d 次请求中失败 %d 次（%s），本该把分配上限降到最低；账号已人工锁定，系统没有调整", e.Attempts, e.Failures, e.Cause)
	case runtime.EventEscalate:
		return fmt.Sprintf("%d 分钟内第 %d 次到达暂停线，建议转入受限；账号已人工锁定，系统没有暂停", e.WindowMinutes, e.Count)
	}
	return fmt.Sprintf("最近 %d 次请求中失败 %d 次（%s），本该暂停分配 %s；账号已人工锁定，系统没有暂停", e.Attempts, e.Failures, e.Cause, fmtDuration(d))
}

// fmtDuration 时长的中文写法：30 秒、1 分钟、1 分 30 秒
func fmtDuration(d time.Duration) string {
	s := int(d.Seconds())
	switch {
	case s < 60:
		return fmt.Sprintf("%d 秒", s)
	case s%60 == 0:
		return fmt.Sprintf("%d 分钟", s/60)
	}
	return fmt.Sprintf("%d 分 %d 秒", s/60, s%60)
}
