package dispatch

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// AccountGate 余额 / Key 闸门层。
//
// 热路径只读：状态整张表原子替换（每 10 秒随规则从库里装载一次），调用结果（余额不足 / 鉴权失败 / 成功）
// 在内存里计数、立即影响下一次分配，异步落库供 Explain 和多实例收敛。
//
// 注意：不实现 hook.Avoider。闸门如果把整条线路都判成「暂停」，上游会直接 503；
// 闸门最多把账号排到名单最后（Fallback），block 模式下也永远给线路留一个能接的账号。
type AccountGate struct {
	cfg    atomic.Pointer[GateConfig]
	states atomic.Pointer[map[int64]GateState]
	now    func() time.Time
	// Sink 证据落库（异步）；nil = 不落库（单测）
	Sink func(GateEvidence)

	// writeMu 保护「读整张表 → 复制 → 替换」。热路径、轮询落库、规则刷新会并发写，
	// 不加锁时后写的会整体覆盖先写的，丢掉别的账号刚观测到的证据。
	writeMu sync.Mutex

	hitsMu sync.Mutex
	hits   map[gateHitKey][]time.Time
}

type gateHitKey struct {
	Account int64
	Kind    string
}

func NewAccountGate() *AccountGate {
	g := &AccountGate{now: time.Now, hits: map[gateHitKey][]time.Time{}}
	c := DefaultGateConfig()
	g.cfg.Store(&c)
	g.states.Store(&map[int64]GateState{})
	return g
}

func (g *AccountGate) Name() string { return "余额与 Key 失效保护" }

func (g *AccountGate) nowAt() time.Time {
	if g.now != nil {
		return g.now()
	}
	return time.Now()
}

// Config 当前配置
func (g *AccountGate) Config() GateConfig {
	if p := g.cfg.Load(); p != nil {
		return *p
	}
	return DefaultGateConfig()
}

// SetConfig 换配置（立即生效）
func (g *AccountGate) SetConfig(c GateConfig) {
	c.Normalize()
	g.cfg.Store(&c)
}

// States 当前所有账号的证据
func (g *AccountGate) States() map[int64]GateState { return *g.states.Load() }

// State 一个账号的证据
func (g *AccountGate) State(accountID int64) (GateState, bool) {
	st, ok := g.States()[accountID]
	return st, ok
}

// Set 用库里的全量替换（保留人工确认；过期证据也保留，由 Blocked 按时效判断）
func (g *AccountGate) Set(list []GateState) {
	g.writeMu.Lock()
	defer g.writeMu.Unlock()
	m := make(map[int64]GateState, len(list))
	for _, st := range list {
		if st.AccountID > 0 {
			m[st.AccountID] = st
		}
	}
	g.states.Store(&m)
}

func (g *AccountGate) put(st GateState) {
	g.writeMu.Lock()
	defer g.writeMu.Unlock()
	old := g.States()
	m := make(map[int64]GateState, len(old)+1)
	for k, v := range old {
		m[k] = v
	}
	m[st.AccountID] = st
	g.states.Store(&m)
}

func (g *AccountGate) emit(ev GateEvidence) {
	if g.Sink != nil {
		g.Sink(ev)
	}
}

// Observe 热路径的一次调用结果（由故障保护在同一时刻回调；不能阻塞）
func (g *AccountGate) Observe(accountID int64, failed bool, cause string) {
	if accountID <= 0 {
		return
	}
	cfg := g.Config()
	if !cfg.Enabled {
		return
	}
	if !failed {
		g.success(accountID)
		return
	}
	switch cause {
	case runtime.CauseNoBalance, "余额不足":
		g.hit(accountID, GateKindBalance, cfg.HotPathFailures, time.Duration(cfg.HotPathWindowSeconds)*time.Second, nil, 0)
	case "鉴权失败":
		g.hit(accountID, GateKindKey, cfg.KeyAuthFailures, time.Duration(cfg.HotPathWindowSeconds)*time.Second, nil, 0)
	}
}

// ObserveBilling 余额轮询 / 手动读取的结果
func (g *AccountGate) ObserveBilling(accountID int64, balance *float64, empty bool, at time.Time, source string) {
	if accountID <= 0 || balance == nil {
		return
	}
	if at.IsZero() {
		at = g.nowAt()
	}
	if !empty {
		g.setOK(accountID, balance, at, source, 0)
		return
	}
	g.setEmpty(accountID, GateKindBalance, balance, at, source, 0)
}

// ObserveKey 余额轮询读到「这个 Key 已不可用」（Sub2API 的 isValid=false）。
// 和热路径的鉴权失败是同一种证据：账上可能还有余额，但请求一定失败，不能当正常处理。
func (g *AccountGate) ObserveKey(accountID int64, at time.Time, source string) {
	if g == nil || accountID <= 0 || !g.Config().Enabled {
		return
	}
	if at.IsZero() {
		at = g.nowAt()
	}
	g.setEmpty(accountID, GateKindKey, nil, at, source, 0)
}

// hit 窗口内累计达到阈值 → 记一条耗尽证据（余额不足 / 鉴权失败）
func (g *AccountGate) hit(accountID int64, kind string, limit int, window time.Duration, balance *float64, status int) {
	if limit <= 0 {
		limit = 2
	}
	now := g.nowAt()
	g.hitsMu.Lock()
	key := gateHitKey{accountID, kind}
	ts := append(g.hits[key], now)
	keep := ts[:0]
	for _, t := range ts {
		if now.Sub(t) <= window {
			keep = append(keep, t)
		}
	}
	g.hits[key] = keep
	n := len(keep)
	if n < limit {
		g.hitsMu.Unlock()
		return
	}
	delete(g.hits, key)
	g.hitsMu.Unlock()
	g.setEmpty(accountID, kind, balance, now, GateSourceHot, status)
}

// success 真实成功：把同账号的耗尽证据改回正常（余额耗尽通常是账号级的，任何一个模型成功都说明还能用）
func (g *AccountGate) success(accountID int64) {
	st, ok := g.State(accountID)
	if !ok || st.State != GateStateEmpty {
		return
	}
	g.setOK(accountID, st.Balance, g.nowAt(), GateSourceHot, 0)
}

// setEmpty 记一条耗尽证据（同一账号已有同样证据时只把时间往新推，让它不会在持续失败时过期）
func (g *AccountGate) setEmpty(accountID int64, kind string, balance *float64, at time.Time, source string, status int) {
	st, has := g.State(accountID)
	if !has {
		st = GateState{AccountID: accountID}
	}
	if st.State == GateStateOK && !st.ObservedAt.IsZero() {
		t := st.ObservedAt
		st.LastOKAt = &t
	}
	st.Kind, st.State, st.ObservedAt, st.Source, st.Status = kind, GateStateEmpty, at, source, status
	if balance != nil {
		st.Balance = balance
	}
	// 比人工确认更新的耗尽证据会推翻确认（确认不能永久掩盖新问题）
	if st.AckedAt != nil && at.After(*st.AckedAt) {
		st.AckUntil, st.AckedAt, st.AckedBy = nil, nil, ""
	}
	g.put(st)
	g.emit(GateEvidence{AccountID: accountID, Kind: kind, Empty: true, At: at, Balance: balance, Source: source, Status: status})
}

// setOK 记一条正常证据
func (g *AccountGate) setOK(accountID int64, balance *float64, at time.Time, source string, status int) {
	st, has := g.State(accountID)
	if !has {
		st = GateState{AccountID: accountID}
	}
	changed := st.State != GateStateOK
	st.State, st.ObservedAt, st.Source, st.Status = GateStateOK, at, source, status
	if balance != nil {
		st.Balance = balance
	}
	t := at
	st.LastOKAt = &t
	g.put(st)
	if changed { // 只在状态真的变了时落库（成功调用很频繁）
		g.emit(GateEvidence{AccountID: accountID, Kind: st.Kind, Empty: false, At: at, Balance: balance, Source: source, Status: status})
	}
}

// Ack 人工确认（立刻在内存生效，同时落库）
func (g *AccountGate) Ack(accountID int64, until time.Time, by string) {
	st, has := g.State(accountID)
	if !has {
		st = GateState{AccountID: accountID, Kind: GateKindBalance, State: GateStateOK}
	}
	now := g.nowAt()
	u := until
	st.AckedAt, st.AckUntil, st.AckedBy = &now, &u, by
	g.put(st)
}

// ClearAck 取消人工确认
func (g *AccountGate) ClearAck(accountID int64) {
	st, has := g.State(accountID)
	if !has {
		return
	}
	st.AckedAt, st.AckUntil, st.AckedBy = nil, nil, ""
	g.put(st)
}

// Reset 凭证（地址 / Key）变了：旧 Key / 旧上游账号留下的耗尽证据不再适用，清掉这个账号的证据和窗口计数。
// 不 emit：库里的那行由调用方删除，其他实例下一次 Refresh 会跟着清掉。
func (g *AccountGate) Reset(accountID int64) {
	if g == nil || accountID <= 0 {
		return
	}
	g.writeMu.Lock()
	old := g.States()
	if _, ok := old[accountID]; ok {
		m := make(map[int64]GateState, len(old))
		for k, v := range old {
			if k != accountID {
				m[k] = v
			}
		}
		g.states.Store(&m)
	}
	g.writeMu.Unlock()
	g.hitsMu.Lock()
	for k := range g.hits {
		if k.Account == accountID {
			delete(g.hits, k)
		}
	}
	g.hitsMu.Unlock()
}

// Apply 被闸门拦下的账号不参与份额（默认排到最后，block 模式不接）。
//
// 锁定不豁免可用性：余额用完 / Key 失效是硬门槛，锁定了也照样停分配（docs-fork/dispatch-spec.md 第 8 节）。
// block 模式下全线路都没有可用账号时不再「留一个去试」：明确返回没有可用账号，
// 比反复打一个必败的上游更诚实，也让人能看到待处理事项。
func (g *AccountGate) Apply(l alloc.Lane, es []alloc.Entry, n *alloc.Notes) {
	if g == nil || len(es) == 0 {
		return
	}
	cfg := g.Config()
	if !cfg.Enabled {
		return
	}
	sts := g.States()
	now := g.nowAt()
	for i := range es {
		e := &es[i]
		st, ok := sts[e.AccountID]
		if !ok || !st.Blocked(now, cfg) {
			continue
		}
		want := alloc.Fallback
		if cfg.Mode == GateModeBlock {
			want = alloc.Block
		}
		if e.Gate < want {
			e.Gate = want
		}
		n.Add(i, st.reasonText(cfg))
	}
}

// Reason 给 Explain 的原因
func (g *AccountGate) Reason(l alloc.Lane, accountID int64) *Reason {
	if g == nil {
		return nil
	}
	cfg := g.Config()
	st, ok := g.State(accountID)
	if !ok || !st.Blocked(g.nowAt(), cfg) {
		return nil
	}
	r := &Reason{Code: st.Code(), Detail: st.reasonText(cfg), Evidence: st.evidence()}
	if until := st.ObservedAt.Add(time.Duration(cfg.StaleSeconds) * time.Second); until.After(g.nowAt()) {
		r.Until = &until
	}
	if st.AckUntil != nil && st.AckUntil.After(g.nowAt()) {
		return nil
	}
	return r
}
