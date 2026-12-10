package dispatch

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// LaneCooldown 线路冷却层：上游说「这个账号接不了这个模型」以后，这个账号 × 请求模型暂时不参与分配。
//
// 按错误的确定性分三类（2026-12-10 定，见 docs-fork/dispatch-spec.md 第 3.2 节）：
//
//	能力缺失（404 模型不存在 / 映射错、403 无权限）→ 不接，直到复检或改映射
//	容量缺失（503 上游没有可用账号）              → 排到最后 + 退避重试，单账号时仍放行去试
//	概率性（429 / 5xx / 超时）                    → 不在这里处理，交给故障保护降份额
//
// 执行按上面的三类：能力缺失 → Block（不接），容量缺失 → Fallback（排最后）。
// 冷却键走账号自己的模型映射，改了映射就是另一把键，旧冷却自动失效。
// 这里保存一份按「请求模型」的副本，给热路径和 Explain 提供原因和证据。

type cooldownKey struct {
	Account int64
	Model   string
}

// CooldownEntry 一条冷却
type CooldownEntry struct {
	AccountID     int64
	Model         string // 客户端请求的模型
	UpstreamModel string // 映射后的上游模型（展示用）
	Code          ReasonCode
	Status        int
	Until         time.Time
	ObservedAt    time.Time
}

// LaneCooldown 只读快照 + 整体替换（热路径不加锁）
//
// 写入方（热路径 404/403/503、人工恢复、规则刷新）会并发调 Put / Delete / Set，
// 每一次都是「复制整张表再替换」，不加锁会互相覆盖、丢掉别的写入。mu 只保护写入。
type LaneCooldown struct {
	snap atomic.Pointer[map[cooldownKey]CooldownEntry]
	mu   sync.Mutex
	Now  func() time.Time
}

func NewLaneCooldown() *LaneCooldown {
	c := &LaneCooldown{Now: time.Now}
	c.set(nil)
	return c
}

func (c *LaneCooldown) Name() string { return "线路短时停用" }

func (c *LaneCooldown) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *LaneCooldown) current() map[cooldownKey]CooldownEntry {
	if m := c.snap.Load(); m != nil {
		return *m
	}
	return map[cooldownKey]CooldownEntry{}
}

func (c *LaneCooldown) set(m map[cooldownKey]CooldownEntry) {
	if m == nil {
		m = map[cooldownKey]CooldownEntry{}
	}
	c.snap.Store(&m)
}

// Set 用库里的全量替换（没到期的；过期的不再保留）
func (c *LaneCooldown) Set(list []CooldownEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := make(map[cooldownKey]CooldownEntry, len(list))
	now := c.now()
	for _, e := range list {
		if e.AccountID <= 0 || e.Model == "" || !now.Before(e.Until) {
			continue
		}
		m[cooldownKey{e.AccountID, e.Model}] = e
	}
	c.set(m)
}

// Put 写入 / 更新一条（复制整张表后原子替换，热路径只会看到完整状态）
func (c *LaneCooldown) Put(e CooldownEntry) {
	if e.AccountID <= 0 || e.Model == "" {
		return
	}
	if e.Until.IsZero() {
		e.Until = c.now().Add(10 * time.Minute)
	}
	if e.ObservedAt.IsZero() {
		e.ObservedAt = c.now()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.current()
	m := make(map[cooldownKey]CooldownEntry, len(old)+1)
	for k, v := range old {
		m[k] = v
	}
	m[cooldownKey{e.AccountID, e.Model}] = e
	c.set(m)
}

// Delete 冷却提前结束（例如人工恢复了这条线路）
func (c *LaneCooldown) Delete(accountID int64, model string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.current()
	if _, ok := old[cooldownKey{accountID, model}]; !ok {
		return
	}
	m := make(map[cooldownKey]CooldownEntry, len(old))
	for k, v := range old {
		if k != (cooldownKey{accountID, model}) {
			m[k] = v
		}
	}
	c.set(m)
}

// Entry 查一条还没到期的冷却
func (c *LaneCooldown) Entry(accountID int64, model string) (CooldownEntry, bool) {
	e, ok := c.current()[cooldownKey{accountID, model}]
	if !ok || !c.now().Before(e.Until) {
		return CooldownEntry{}, false
	}
	return e, true
}

// Apply 按错误的确定性分两类处理（第三类「概率性」不写冷却，由故障保护降份额）：
//
//	能力缺失（404 模型不存在 / 403 无权限）→ 不接（Block），直到冷却到期或模型映射改了
//	容量缺失（503 上游没有可用渠道）        → 排最后（Fallback），单账号时仍放行去试
func (c *LaneCooldown) Apply(l alloc.Lane, es []alloc.Entry, n *alloc.Notes) {
	if c == nil || l.Model == "" || len(es) == 0 {
		return
	}
	m := c.current()
	for i := range es {
		e, ok := m[cooldownKey{es[i].AccountID, l.Model}]
		if !ok {
			continue
		}
		if !c.now().Before(e.Until) {
			continue
		}
		gate := alloc.Block
		if e.Code == ReasonNoChannel {
			gate = alloc.Fallback
		}
		if es[i].Gate < gate {
			es[i].Gate = gate
		}
		n.Add(i, cooldownText(e))
	}
}

// Reason 给 Explain 用
func (c *LaneCooldown) Reason(l alloc.Lane, accountID int64) *Reason {
	e, ok := c.Entry(accountID, l.Model)
	if !ok {
		return nil
	}
	until := e.Until
	return &Reason{
		Code:   e.Code,
		Detail: cooldownText(e),
		Until:  &until,
		Evidence: &Evidence{
			Source: evidenceSource(e.Code),
			At:     e.ObservedAt,
			Status: e.Status,
		},
	}
}

func cooldownText(e CooldownEntry) string {
	code := e.Code
	if code == "" {
		code = ReasonModelUnavailable
	}
	var what string
	switch code {
	case ReasonModelDenied:
		what = "上游说这个 Key 没有该模型的权限（403）"
	case ReasonNoChannel:
		what = "上游说这个分组没有可用渠道（503）"
	default:
		what = "上游说这个模型不可用（404）"
	}
	up := ""
	if e.UpstreamModel != "" && e.UpstreamModel != e.Model {
		up = fmt.Sprintf("（%s → %s）", e.Model, e.UpstreamModel)
	}
	return fmt.Sprintf("%s%s，冷却到 %s", what, up, e.Until.Local().Format("15:04"))
}

func evidenceSource(c ReasonCode) string {
	switch c {
	case ReasonModelDenied:
		return "upstream_403"
	case ReasonNoChannel:
		return "upstream_503"
	}
	return "upstream_404"
}
