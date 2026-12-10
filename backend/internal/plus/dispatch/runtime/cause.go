package runtime

import "strings"

// 状态码相同、原因不同的失败，处理方式完全不同：403 可能是余额用光，也可能是被站点拦截；503 可能是上游抖动，
// 也可能是上游根本没给这个分组开这个模型。网关记录失败时带着上游原话（已脱敏），这里按关键词认出常见原因，
// 页面上才能写成「上游余额不足」，而不是统一的「上游拒绝（403）」。
//
// 这里只决定叫什么，不决定算不算账号的问题：算不算只看状态码和名单（见 classify.go），认出原因以后计数不变，
// 故障保护和份额分配不受影响。关键词都来自线上出现过的原话。
const (
	CauseNoBalance   = "上游余额不足"
	CauseNoModel     = "上游未开通该模型"
	CauseNoQuota     = "上游订阅额度用尽"
	CauseUnavailable = "上游暂时不可用"
	CauseBadReply    = "上游响应不完整"
	CauseTooLong     = "请求内容超长"
	CauseTimeout     = "超时"
	CauseOverload    = "过载"
	CauseStream      = "流中断"
	// 线路级错误（账号×模型 组合不成立）
	CauseModelUnavailable = "上游模型不可用"
	CauseModelDenied      = "上游模型无权限"
	CauseNoChannel        = "上游分组没有可用渠道"
)

// messageCause 按上游原话认原因；认不出返回空串，调用方继续按状态码判断
func messageCause(msg string) string {
	m := strings.ToLower(msg)
	if m == "" {
		return ""
	}
	switch {
	case strings.Contains(m, "insufficient") && (strings.Contains(m, "balance") || strings.Contains(m, "quota") || strings.Contains(m, "credit")),
		strings.Contains(m, "余额不足"), strings.Contains(m, "额度不足"):
		return CauseNoBalance
	case strings.Contains(m, "no available channel"), strings.Contains(m, "no available account"),
		strings.Contains(m, "accounts supporting model"),
		strings.Contains(m, "无可用渠道"), strings.Contains(m, "没有可用渠道"),
		strings.Contains(m, "无可用账号"), strings.Contains(m, "没有可用账号"):
		return CauseNoChannel
	case strings.Contains(m, "subscription") && strings.Contains(m, "usage limit"):
		return CauseNoQuota
	case strings.Contains(m, "exceeds the context window"):
		return CauseTooLong
	case strings.Contains(m, "did not return a complete response"):
		return CauseTimeout
	case strings.Contains(m, "invalid or incomplete response"):
		return CauseBadReply
	case strings.Contains(m, "overloaded"):
		return CauseOverload
	case strings.Contains(m, "temporarily unavailable"):
		return CauseUnavailable
	case strings.Contains(m, "stream failed"), strings.Contains(m, "stream was interrupted"):
		return CauseStream
	}
	return ""
}
