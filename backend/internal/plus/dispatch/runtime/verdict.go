package runtime

import (
	"slices"
	"strconv"
	"strings"
)

// Verdict 一次上游失败的语义解读。
// 这是系统里唯一的"这次失败是什么"判官——网关换号、故障保护、自动权重、展示层全部读它，
// 不再各自用一套规则。
//
//   - Code   稳定机读码，前端查颜色 / 文案表用
//   - Cause  给人看的中文原因，直接上运营页面
//   - Account 计入账号健康：影响故障保护失败率、自动权重失败率、TopFailures
//   - Lane   只影响（账号×模型）这条线路，不牵连账号整体健康
//   - Failover 值得换到别的账号重试
type Verdict struct {
	Code string // auth | quota | overload | timeout | stuck | stream |
	//                 model_unavailable | model_denied | provider | request | scope | benign
	Cause    string // 人读文案；Account 和 Lane 都为 false 时为空
	Account  bool   // 计入账号健康
	Lane     bool   // 只影响线路，不影响账号整体
	Failover bool   // 值得换号重试
}

// Judge 用零值（默认）归因规则解读一次失败。
func Judge(u Upstream) Verdict { return Attribution{}.Judge(u) }

// Judge 用本账号配置的归因规则解读一次失败。
// 是 Classify 的超集：Classify(u) == (Judge(u).Cause, Judge(u).Account)。
func (a Attribution) Judge(u Upstream) Verdict {
	scope := strings.ToLower(strings.TrimSpace(u.Scope))
	if scope == "request" || scope == "provider" {
		return Verdict{Code: "scope"}
	}
	kind := strings.ToLower(strings.TrimSpace(u.Kind))
	switch {
	case kind == "first_output_timeout":
		return Verdict{Code: "stuck", Cause: CauseStuck, Account: true, Failover: true}
	case kind == "stream_error", kind == "stream_failed":
		return Verdict{Code: "stream", Cause: CauseStream, Account: true}
	case strings.HasPrefix(kind, "signature"), kind == "prompt_too_long", kind == "budget_constraint_error":
		return Verdict{Code: "request"}
	}

	s := u.Status

	// 线路级错误：（账号×模型）这个组合不成立，账号本身没问题。
	// 要换号（Failover），但不计入账号健康（Account=false）。
	if lv, ok := laneVerdict(u); ok {
		return lv
	}

	// 消息增强的账号级错误（402 / 403 / 5xx）。
	if c := messageCause(u.Message); c != "" && (s == 402 || s == 403 || s >= 500) && !slices.Contains(a.IgnoreStatuses, s) {
		return Verdict{Code: verdictCode(s), Cause: c, Account: true, Failover: true}
	}

	if s > 0 && slices.Contains(a.IgnoreStatuses, s) {
		return Verdict{Code: "ignored"}
	}

	switch {
	case s == 0:
		return Verdict{Code: "unreachable", Cause: "连不上", Account: true, Failover: true}
	case s == 408 || s == 504 || s == 524:
		return Verdict{Code: "timeout", Cause: CauseTimeout, Account: true, Failover: true}
	case s == 429:
		return Verdict{Code: "quota", Cause: "限流", Account: true, Failover: true}
	case s == 529:
		return Verdict{Code: "overload", Cause: CauseOverload, Account: true, Failover: true}
	case s == 401:
		return Verdict{Code: "auth", Cause: "鉴权失败", Account: true, Failover: true}
	case s == 403:
		// 403 分不出来是账号被封还是站点拦截；默认计入，确认是站点拦截的可把 403 写进 IgnoreStatuses。
		return Verdict{Code: "auth", Cause: "上游拒绝（403）", Account: true, Failover: true}
	case s == 402:
		return Verdict{Code: "quota", Cause: "余额不足", Account: true, Failover: true}
	case s >= 500:
		return Verdict{Code: "provider", Cause: "上游 " + strconv.Itoa(s), Account: true, Failover: true}
	}
	if slices.Contains(a.CountStatuses, s) {
		return Verdict{Code: "custom", Cause: "上游 " + strconv.Itoa(s), Account: true, Failover: true}
	}
	return Verdict{Code: "benign"}
}

// laneVerdict 判断是否为线路级错误（账号×模型 组合不成立）。
// 404 模型不可用和 403 模型无权限：换号有意义，但不怪账号。
//
// 先看结构化错误码（上游机器写的，措辞不会变），再看原话（各家措辞不同，关键词来自真实抓包）。
func laneVerdict(u Upstream) (Verdict, bool) {
	code := strings.ToLower(strings.TrimSpace(u.Code))
	typ := strings.ToLower(strings.TrimSpace(u.Type))
	m := strings.ToLower(strings.TrimSpace(u.Message))
	switch u.Status {
	case 404:
		if isModelUnavailableCode(code) || isModelUnavailableCode(typ) || isModelUnavailable(m) {
			return Verdict{Code: "model_unavailable", Cause: CauseModelUnavailable, Lane: true, Failover: true}, true
		}
	case 403:
		if isModelDeniedCode(code) || isModelDeniedCode(typ) || isModelDenied(m) {
			return Verdict{Code: "model_denied", Cause: CauseModelDenied, Lane: true, Failover: true}, true
		}
	case 503:
		// One API / New API 类中转在分组里没有可用渠道时回 503。这不是账号坏了，
		// 换号（或等渠道恢复）才有意义，按线路处理。
		if isNoChannel(m) {
			return Verdict{Code: "no_channel", Cause: CauseNoChannel, Lane: true, Failover: true}, true
		}
	}
	return Verdict{}, false
}

// isNoChannel 上游明说「没有可用渠道」。只认确定的措辞，普通 503 仍按账号级处理。
func isNoChannel(lower string) bool {
	if lower == "" {
		return false
	}
	// 关键词都来自线上原话。Sub2API 类上游（okai.la、xgapi.lol 等）无可用账号时回的是
	// "503 No available accounts..." 和 "Accounts supporting model ... are currently rate-limited"，
	// 以前只认 One API / New API 的 "no available channel"，这类 503 被当成账号故障，整号被扣分。
	for _, s := range []string{
		"no available channel", "no available channels", "no channel available",
		"no available account", "no available accounts", "no account available",
		"accounts supporting model",
		"无可用渠道", "没有可用渠道", "没有可用通道", "无可用账号", "没有可用账号",
	} {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}

// isModelUnavailableCode 上游用错误码明说「这个模型不存在 / 不可用」
func isModelUnavailableCode(c string) bool {
	switch c {
	case "model_not_found", "model_not_exist", "model_does_not_exist", "model_unavailable",
		"gemini_model_unavailable", "not_found_error":
		return true
	}
	return false
}

// isModelDeniedCode 上游用错误码明说「没有这个模型的权限」
func isModelDeniedCode(c string) bool {
	switch c {
	case "model_not_allowed", "model_not_permitted", "model_permission_denied", "model_access_denied":
		return true
	}
	return false
}

// isModelUnavailable 匹配"上游说这个模型在这个账号上不可用"的消息。
// 关键词来自真实抓包（2026-12-07 对三家中转与官方两家实测）；只匹配确定语义，宁可漏报不误报。
//
//	中转（One API / New API 类）404：Model "x" is not supported by any configured account in this group   error.type=model_not_found
//	OpenAI 官方 404：The model 'gpt-5' does not exist or you do not have access to it.                    error.code=model_not_found
//	Anthropic 官方 404：model: claude-x                                                                  error.type=not_found_error
func isModelUnavailable(lower string) bool {
	if lower == "" {
		return false
	}
	// Anthropic 官方：原话只有 "model: <名字>"，要靠前缀认
	if strings.HasPrefix(lower, "model:") {
		return true
	}
	for _, kw := range []string{
		"model_not_found",
		"model_unavailable",
		"gemini_model_unavailable",
		"model not found",
		"model not supported",
		"not support this model",
		"is not supported by any configured account", // 中转路由器
		"does not exist",                             // 官方 OpenAI（要求同时提到 model）
		"unknown model",
		"不支持该模型",
		"没有该模型",
		"未开通该模型",
		"该模型不存在",
	} {
		if !strings.Contains(lower, kw) {
			continue
		}
		// "does not exist" 太宽（对象、文件都能不存在）：必须同时提到模型
		if kw == "does not exist" && !strings.Contains(lower, "model") && !strings.Contains(lower, "模型") {
			continue
		}
		return true
	}
	return false
}

// isModelDenied 匹配"这个 key 没有这个模型的权限"的消息。
// 通用权限短语必须同时提到 model，否则 "You do not have permission for this organization" 这类整号 403 会被误判成线路断开。
func isModelDenied(lower string) bool {
	if lower == "" {
		return false
	}
	mentionsModel := strings.Contains(lower, "model") || strings.Contains(lower, "模型")
	for _, kw := range []string{
		"model not allowed",
		"model not permitted",
		"without permission for model",
		"no permission for model",
		"does not have permission to use the specified model", // Anthropic 官方
		"无权使用该模型",
		"没有该模型的权限",
		"模型权限不足",
		"未授权的模型",
	} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	// 通用措辞（not have permission / not allowed / no access）只在明确提到模型时才算
	if !mentionsModel {
		return false
	}
	for _, kw := range []string{"not have permission", "no permission", "not allowed", "not permitted", "no access to"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// verdictCode 把状态码映射到 Verdict.Code（消息增强路径用）
func verdictCode(s int) string {
	switch {
	case s == 401 || s == 403:
		return "auth"
	case s == 402:
		return "quota"
	case s == 529:
		return "overload"
	case s >= 500:
		return "provider"
	}
	return "unknown"
}
