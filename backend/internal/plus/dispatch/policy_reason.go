package dispatch

import (
	"sort"
	"time"
)

// ---------- 解释（Explain）：一条线路上每个账号「为什么是这个结果」 ----------

// ReasonCode 机读原因码。页面按它查文案和颜色；顺序见 reasonRank。
type ReasonCode string

const (
	ReasonManualHardPause  ReasonCode = "manual_hard_pause" // 人工全停
	ReasonManualZero       ReasonCode = "manual_zero"       // 人工零权重
	ReasonManualLock       ReasonCode = "manual_lock"       // 人工锁定：系统不调整
	ReasonBalanceEmpty     ReasonCode = "balance_empty"     // 上游余额用完（读到的或热路径观测到的）
	ReasonKeyInvalid       ReasonCode = "key_invalid"       // 上游 Key 失效（401）
	ReasonModelUnavailable ReasonCode = "model_unavailable" // 404：上游没有这个模型
	ReasonModelDenied      ReasonCode = "model_denied"      // 403：这个 Key 没有这个模型的权限
	ReasonNoChannel        ReasonCode = "no_channel"        // 503：上游分组没有可用渠道
	ReasonGuardAvoid       ReasonCode = "guard_avoid"       // 故障保护正在避开
	ReasonGuardCap         ReasonCode = "guard_cap"         // 故障保护压了份额
	ReasonGuardRamp        ReasonCode = "guard_ramp"        // 放量中：份额还在往上走
	ReasonGuardEscalate    ReasonCode = "guard_escalate"    // 反复失败，升级处理
	ReasonNotServing       ReasonCode = "not_serving"       // 账号停用 / 调度已关
	ReasonNotSupporting    ReasonCode = "not_supporting_model"
	ReasonAutoWeight       ReasonCode = "auto_weight"
	ReasonDefaultWeight    ReasonCode = "default_weight"
)

// reasonRank 解释优先级：数字越小越优先展示（人做的事永远排第一）
var reasonRank = map[ReasonCode]int{
	ReasonManualHardPause:  1,
	ReasonManualZero:       1,
	ReasonManualLock:       2,
	ReasonBalanceEmpty:     3,
	ReasonKeyInvalid:       3,
	ReasonModelUnavailable: 4,
	ReasonModelDenied:      4,
	ReasonNoChannel:        4,
	ReasonGuardAvoid:       5,
	ReasonGuardEscalate:    5,
	ReasonGuardCap:         5,
	ReasonGuardRamp:        5,
	ReasonNotServing:       6,
	ReasonNotSupporting:    6,
	ReasonAutoWeight:       7,
	ReasonDefaultWeight:    8,
}

// ReasonRank 展示优先级（未知码排最后）
func ReasonRank(c ReasonCode) int {
	if r, ok := reasonRank[c]; ok {
		return r
	}
	return 99
}

// Evidence 这条结论的证据：谁在什么时候看到的
type Evidence struct {
	Source   string    `json:"source"` // poll | hot_path | probe | manual | upstream_404 | upstream_403 | upstream_503
	At       time.Time `json:"at,omitempty"`
	Status   int       `json:"status,omitempty"`
	Balance  *float64  `json:"balance,omitempty"`
	Operator string    `json:"operator,omitempty"`
}

// Reason 一条原因
type Reason struct {
	Code     ReasonCode `json:"code"`
	Detail   string     `json:"detail"`
	Until    *time.Time `json:"until,omitempty"`
	Evidence *Evidence  `json:"evidence,omitempty"`
}

// Dominant 一组原因里最该展示的那条（优先级最高；同优先级取靠前的）
func Dominant(rs []Reason) *Reason {
	if len(rs) == 0 {
		return nil
	}
	sort.SliceStable(rs, func(i, j int) bool { return ReasonRank(rs[i].Code) < ReasonRank(rs[j].Code) })
	r := rs[0]
	return &r
}
