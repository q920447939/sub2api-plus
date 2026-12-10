// Package hook — [plus] 上游调度台的执行层：在请求选号的热路径上按分配表给候选名单排序。
//
// 流量在「分组里的一个模型」（一条线路）上分。每条线路上每个账号的份额由 alloc.Policy 算（人工基准 + 系统层），
// 这里每个请求按份额做一次加权随机排列，执行层把顺序写成名单副本的 Priority，剩下的交给上游原有逻辑：
//
//   - 粘性会话只在名单里找绑定的账号、不看 Priority → 老会话照常命中，不会被打散
//   - 重试时上游已经把失败的账号放进排除名单 → 剩下的照样按份额排
//   - 负载满、抢不到槽位的账号上游会跳过、取下一个最小 Priority → 满了立即按份额换下一个
//   - 最后排队按 Priority 排序 → 全都满了才排队，排在份额最大的账号上
//
// 所以不再需要认「老会话」和「重试」。名单只去掉不该接的账号（全停的、故障保护暂停分配的）；
// 零权重的账号不分份额，但留在名单最后，前面的账号都失败或被排除时才轮到它。
//
// 设计约束：
//   - 热路径零 IO：分配策略是不可变快照，由后台定时整体替换（atomic.Pointer）
//   - 总开关关闭时原样放行，Priority 不改，和上游完全一致
//   - 不依赖上游 service 包，只处理账号 ID（由 service/plus_dispatch_hook.go 适配）
package hook

import (
	"context"
	"math/rand/v2"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// Request 一次选号请求
type Request struct {
	GroupID int64
	Model   string // 客户端请求的模型（流量按「分组 × 模型」分配）
}

// Decision 改写结果，和候选一一对应。Changed = false 表示原样放行。
type Decision struct {
	Keep    []bool
	Rank    []int // 从 1 开始，越小越先
	Changed bool
}

// snapshot 一份不可变的策略
type snapshot struct {
	base   *alloc.BaseTable
	policy *alloc.Policy
}

// Avoider 能回答「这个账号在这个模型上是不是正在暂停分配」的系统层（故障保护实现它）。
// 粘性会话绕过候选名单，名单层去掉暂停账号管不到它们，所以 Paused 要另外问一次。
type Avoider interface {
	Avoiding(accountID int64, model string) bool
}

// Engine 执行层
type Engine struct {
	enabled atomic.Bool
	snap    atomic.Pointer[snapshot]
	system  []alloc.Layer
	rnd     func() float64
}

// New 创建引擎（默认关闭、没有人工设置）。system 是按顺序叠加的系统层（生命周期、故障保护等），
// 它们自己负责刷新内部状态。
func New(system ...alloc.Layer) *Engine {
	e := &Engine{system: system, rnd: rand.Float64}
	e.Replace(nil)
	return e
}

// SetRandom 单测注入随机源
func (e *Engine) SetRandom(f func() float64) { e.rnd = f }

// SetEnabled 总开关
func (e *Engine) SetEnabled(on bool) { e.enabled.Store(on) }

// Enabled 总开关状态
func (e *Engine) Enabled() bool { return e.enabled.Load() }

// OwnsAuthError 调度台开着就接管认证类失败（401 / 402 / 403）的账号判定，
// 由闸门按证据和时效处理；总开关关着时上游照旧 SetError。
func (e *Engine) OwnsAuthError(accountID int64) bool { return e.enabled.Load() }

// Replace 整体替换人工基准（不带账号级锁定）
func (e *Engine) Replace(rules []alloc.BaseRule) { e.ReplaceAll(rules, nil) }

// ReplaceAll 整体替换人工基准和账号级人工锁定（账号 → 锁到什么时候）
func (e *Engine) ReplaceAll(rules []alloc.BaseRule, locks map[int64]time.Time) {
	base := alloc.NewBaseTable(rules, nil).WithLocks(locks)
	e.snap.Store(&snapshot{base: base, policy: &alloc.Policy{Base: base, System: e.system}})
}

// Policy 当前的分配策略（页面预计和执行层用同一份）
func (e *Engine) Policy() *alloc.Policy { return e.snap.Load().policy }

// Filter 决定这次请求的候选名单和顺序
func (e *Engine) Filter(req Request, cands []alloc.Candidate) Decision {
	if !e.enabled.Load() || req.GroupID <= 0 || len(cands) == 0 {
		return Decision{}
	}
	plan := e.snap.Load().policy.Plan(alloc.Lane{GroupID: req.GroupID, Model: req.Model}, cands, false)
	a := plan.Arrange(e.rnd)
	return Decision{Keep: a.Keep, Rank: a.Rank, Changed: true}
}

// Paused 「账号在不在这个分组」和读粘性绑定的校验用：这个账号在这条线路上是否被暂停：人工暂停，或者故障保护正在暂停分配（人工锁定的账号系统不动）。
// model 为空（上游这条路径拿不到模型）时，只认「整个分组暂停」。
// 注意：OpenAI 选号会对每个候选都做这个校验，不只是粘性会话。如果这里把「在别的模型上暂停」也算进来，
// 线路上只剩它时名单会被清空、请求直接失败（真实流量测试里出现过：gpt-6-sol 暂停后 gpt-6.1-sol 抽中它的 39 次全部 503）。
func (e *Engine) Paused(groupID int64, model string, accountID int64) bool {
	if !e.enabled.Load() || groupID <= 0 {
		return false
	}
	base := e.snap.Load().base
	r, ok := base.Rule(alloc.Lane{GroupID: groupID, Model: model}, accountID)
	if ok && r.Paused() {
		return true
	}
	if base.AccountLocked(accountID) || (ok && !r.LockedUntil.IsZero() && time.Now().Before(r.LockedUntil)) {
		return false // 人工锁定期间系统层不起作用
	}
	for _, l := range e.system {
		if a, isAvoider := l.(Avoider); isAvoider && a.Avoiding(accountID, model) {
			return true
		}
	}
	return false
}

// AccountLocked 账号现在是不是被人工锁定（故障保护写履历时用：锁定期间系统不动这个账号）
func (e *Engine) AccountLocked(accountID int64) bool {
	return e.snap.Load().base.AccountLocked(accountID)
}

// FilterAccounts 按账号 ID 改写名单（dispatch 模块把它接到 service.PlusDispatchFilter）
func (e *Engine) FilterAccounts(_ context.Context, req Request, ids []int64, supports []bool) ([]bool, []int, bool) {
	cs := make([]alloc.Candidate, len(ids))
	for i, id := range ids {
		cs[i] = alloc.Candidate{AccountID: id, Supports: i >= len(supports) || supports[i]}
	}
	d := e.Filter(req, cs)
	return d.Keep, d.Rank, d.Changed
}
