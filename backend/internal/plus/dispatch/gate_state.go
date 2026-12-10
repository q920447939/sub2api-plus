package dispatch

import (
	"fmt"
	"time"
)

// 余额 / Key 闸门：上游余额明确用完、或这个 Key 一直认证失败时，先别给它分配。
//
// 证据分三类：余额轮询读到 0（source=poll）、调用被上游以余额不足 / 鉴权失败拒绝（source=hot_path）、
// 人工点「立即读取」（source=probe）。证据有时效（StaleSeconds），更新的正常证据会直接覆盖；
// 人工「确认已充值」只压住比确认时间更早的耗尽证据，之后再有新的耗尽证据会推翻确认。

const (
	GateKindBalance = "balance"
	GateKindKey     = "key"

	GateStateEmpty = "empty"
	GateStateOK    = "ok"

	GateSourcePoll   = "poll"
	GateSourceHot    = "hot_path"
	GateSourceProbe  = "probe"
	GateSourceManual = "manual"

	GateModeFallback = "fallback" // 排到最后（默认）：别的账号还能接，不因为闸门让线路没人接
	GateModeBlock    = "block"    // 完全不接：可用性缺失（余额 / Key）就不该接，不再「全线路仍留一个」
)

// GateConfig 闸门的配置（存在 plus_dispatch_config 的 JSON 里，不需要迁移）
type GateConfig struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"` // fallback | block
	// StaleSeconds 证据多久后失效（读完余额已经过了这么久，就不再按它拦）
	StaleSeconds int `json:"stale_seconds"`
	// AckHours 人工「确认已充值」默认压住多久
	AckHours int `json:"ack_hours"`
	// HotPathFailures 调用被上游以余额不足拒绝几次（窗口内）算「观测到用完」
	HotPathFailures int `json:"hot_path_failures"`
	// HotPathWindowSeconds 上面那个次数的窗口
	HotPathWindowSeconds int `json:"hot_path_window_seconds"`
	// KeyAuthFailures 调用鉴权失败几次（窗口内）算「Key 失效」
	KeyAuthFailures int `json:"key_auth_failures"`
}

func DefaultGateConfig() GateConfig {
	return GateConfig{Enabled: true, Mode: GateModeFallback, StaleSeconds: 21600, AckHours: 6,
		HotPathFailures: 2, HotPathWindowSeconds: 300, KeyAuthFailures: 2}
}

// Normalize 钳制到合理范围（旧配置没有这段时按默认值补上）
func (c *GateConfig) Normalize() {
	d := DefaultGateConfig()
	if c.Mode != GateModeBlock {
		c.Mode = GateModeFallback
	}
	if !c.Enabled && c.StaleSeconds == 0 && c.AckHours == 0 && c.HotPathFailures == 0 && c.HotPathWindowSeconds == 0 && c.KeyAuthFailures == 0 {
		// 旧配置：整个 gate 字段都没有（零值） → 用默认（打开）
		*c = d
		return
	}
	if c.StaleSeconds < 60 {
		c.StaleSeconds = d.StaleSeconds
	}
	if c.StaleSeconds > 7*24*3600 {
		c.StaleSeconds = 7 * 24 * 3600
	}
	if c.AckHours < 1 {
		c.AckHours = d.AckHours
	}
	if c.AckHours > 168 {
		c.AckHours = 168
	}
	if c.HotPathFailures < 1 {
		c.HotPathFailures = d.HotPathFailures
	}
	if c.HotPathFailures > 20 {
		c.HotPathFailures = 20
	}
	if c.HotPathWindowSeconds < 30 {
		c.HotPathWindowSeconds = d.HotPathWindowSeconds
	}
	if c.HotPathWindowSeconds > 3600 {
		c.HotPathWindowSeconds = 3600
	}
	if c.KeyAuthFailures < 1 {
		c.KeyAuthFailures = d.KeyAuthFailures
	}
	if c.KeyAuthFailures > 20 {
		c.KeyAuthFailures = 20
	}
}

// Equal 保存配置时判断有没有真的改过（归一化之后比）
func (c GateConfig) Equal(o GateConfig) bool { return c == o }

// GateState 一个账号最近一次闸门证据 + 人工确认
type GateState struct {
	AccountID  int64      `json:"account_id"`
	Kind       string     `json:"kind"`  // balance | key
	State      string     `json:"state"` // empty | ok
	ObservedAt time.Time  `json:"observed_at"`
	LastOKAt   *time.Time `json:"last_ok_at,omitempty"` // 最近一次正常证据（全都被拦时挑它放回来用）
	Balance    *float64   `json:"balance,omitempty"`
	Source     string     `json:"source"`
	Status     int        `json:"status,omitempty"`
	Detail     string     `json:"detail,omitempty"`
	AckUntil   *time.Time `json:"ack_until,omitempty"`
	AckedAt    *time.Time `json:"acked_at,omitempty"`
	AckedBy    string     `json:"acked_by,omitempty"`
}

// Blocked 现在要不要拦它。证据过期、有更新的正常证据（State=ok）、或人工确认还在有效期内都返回 false。
func (g *GateState) Blocked(now time.Time, cfg GateConfig) bool {
	if g == nil || !cfg.Enabled || g.State != GateStateEmpty || g.ObservedAt.IsZero() {
		return false
	}
	if now.Sub(g.ObservedAt) > time.Duration(cfg.StaleSeconds)*time.Second {
		return false
	}
	if g.AckUntil != nil && g.AckUntil.After(now) {
		return false
	}
	return true
}

// Code 这条证据对应的原因码
func (g *GateState) Code() ReasonCode {
	if g != nil && g.Kind == GateKindKey {
		return ReasonKeyInvalid
	}
	return ReasonBalanceEmpty
}

// reasonText 给运营看的一句话
func (g *GateState) reasonText(cfg GateConfig) string {
	if g == nil {
		return ""
	}
	switch g.Kind {
	case GateKindKey:
		return "上游 Key 认证失败，换 Key 之前它的请求都会失败"
	default:
		switch {
		case g.Balance != nil && *g.Balance <= 0:
			return "上游余额已用完，充值后点「确认已充值」恢复"
		case g.Source == GateSourceHot:
			return "最近调用被上游以余额不足拒绝，充值后点「确认已充值」恢复"
		default:
			return "上游余额用完"
		}
	}
}

// evidence 给 Explain 的证据
func (g *GateState) evidence() *Evidence {
	if g == nil {
		return nil
	}
	ev := &Evidence{Source: g.Source, At: g.ObservedAt, Status: g.Status, Balance: g.Balance}
	if g.AckedBy != "" {
		ev.Operator = g.AckedBy
	}
	return ev
}

// Evidence 一条闸门证据（内存更新后异步落库）
type GateEvidence struct {
	AccountID int64
	Kind      string
	Empty     bool
	At        time.Time
	Balance   *float64
	Source    string
	Status    int
	Detail    string
}

func (e GateEvidence) state() string {
	if e.Empty {
		return GateStateEmpty
	}
	return GateStateOK
}

// gateNote 人工确认到期的文案
func gateAckText(until *time.Time) string {
	if until == nil {
		return ""
	}
	return fmt.Sprintf("（人工确认到 %s）", until.Local().Format("01-02 15:04"))
}
