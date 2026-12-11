// plus_lane_verdict.go — [plus] 线路级错误判定：404 模型不可用 / 403 模型无权限时触发换号。
//
// 「线路」= 账号 × 模型 这个组合。上游说它接不了这个模型，不代表账号坏了（它接别的模型照样行）。
// 处理办法只有一条：给这个组合写一条带到期时间的按模型冷却（复用上游已有的 SetModelRateLimit），
// 冷却期间选号时跳过它，到期后下一次真实流量自动再试。不惩罚整号、不另存状态、不需要人处理。
//
// 接入点（各一行，标 [plus]）：
//   - gateway_upstream_response.go handleErrorResponse（Claude 透传 / Bedrock / Grok）
//   - openai_gateway_upstream_errors.go handleErrorResponse（OpenAI 主路径）
//   - ratelimit_service.go HandleUpstreamError 开头（failover 路径不经过 handleErrorResponse 时）
package service

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// plusLaneCooldown 线路级故障的冷却时长（能力缺失：404 模型不存在 / 403 模型无权限）。
// 短是有意的：中转的模型目录随时会变，到期后让真实流量去试一次，通了就自动回来，不需要人工恢复。
const plusLaneCooldown = 10 * time.Minute

// plusNoChannelCooldown 容量缺失（503 上游分组没有可用渠道）只在调度台里记一分钟，用于排序和页面说明。
// 这类错误上游可能几秒就恢复：写成上游的按模型限流会让选号直接跳过它，所有账号都中招时
// 整条线路十分钟全 503，恢复也要等满十分钟。
const plusNoChannelCooldown = time.Minute

const plusLaneModelDeniedReason = "upstream_403_model_denied"

// plusUpstreamErrorFields 取出上游结构化错误码。比原话可靠：同一句话各家中转措辞不同，code/type 是机器写的。
//   - OpenAI 系在 error.code（模型不存在时 model_not_found）
//   - Anthropic 系在 error.type（not_found_error / permission_error）
//   - 部分中转把 reason 放在顶层 code（例如 {"code":"INSUFFICIENT_BALANCE",...}）
func plusUpstreamErrorFields(body []byte) (code, typ string) {
	if len(body) == 0 {
		return "", ""
	}
	code = strings.TrimSpace(gjson.GetBytes(body, "error.code").String())
	typ = strings.TrimSpace(gjson.GetBytes(body, "error.type").String())
	if code == "" {
		code = strings.TrimSpace(gjson.GetBytes(body, "code").String())
	}
	return code, typ
}

// plusLaneLevelFailover 判断上游错误是否为「线路级」（账号×模型 组合不成立）。
// 是则返回 true：调用方应立即返回 UpstreamFailoverError，触发换号重试。
func plusLaneLevelFailover(statusCode int, upstreamMsg string, body []byte) bool {
	code, typ := plusUpstreamErrorFields(body)
	v := runtime.Judge(runtime.Upstream{Status: statusCode, Message: upstreamMsg, Code: code, Type: typ})
	return v.Lane && v.Failover
}

// plusIsModelDeniedError 403 且是「这个 key 没有这个模型的权限」。
// 402/403 的余额不足、组织无权限是账号级，不算线路级（由 runtime.Judge 区分）。
func plusIsModelDeniedError(statusCode int, body []byte) bool {
	if statusCode != http.StatusForbidden {
		return false
	}
	code, typ := plusUpstreamErrorFields(body)
	v := runtime.Judge(runtime.Upstream{Status: statusCode, Message: extractUpstreamErrorMessage(body), Code: code, Type: typ})
	return v.Lane && v.Code == "model_denied"
}

// plusCooldownLaneModel 给这条线路写按模型冷却（带到期时间）。冷却键走账号自己的模型映射，
// 和选号跳过的键是同一个 —— 到期前不再把这个模型送给这个账号，到期后自动放行。
func (s *RateLimitService) plusCooldownLaneModel(ctx context.Context, account *Account, requestedModel string, statusCode int) {
	if s == nil || s.accountRepo == nil || account == nil || strings.TrimSpace(requestedModel) == "" {
		return
	}
	key := modelRateLimitKeyForUpstreamModelNotFound(ctx, account, requestedModel)
	if key == "" {
		return
	}
	if statusCode == http.StatusServiceUnavailable {
		// 容量缺失：只记调度台的排序冷却（选号排最后，单账号仍放行去试），不写上游的按模型限流
		until := time.Now().Add(plusNoChannelCooldown)
		plusNotifyLaneCooldown(account.ID, requestedModel, key, laneCooldownCode(statusCode), statusCode, until)
		slog.Info("plus_lane_no_channel_cooldown", "account_id", account.ID, "model", key, "until", until)
		return
	}
	reason := plusLaneModelDeniedReason
	if statusCode != http.StatusForbidden {
		reason = upstreamModelNotFoundReason
	}
	resetAt := time.Now().Add(plusLaneCooldown)
	if err := s.accountRepo.SetModelRateLimit(ctx, account.ID, key, resetAt, reason); err != nil {
		slog.Warn("plus_lane_cooldown_failed", "account_id", account.ID, "model", key, "reason", reason, "error", err)
		return
	}
	slog.Info("plus_lane_model_rate_limited", "account_id", account.ID, "model", key, "status_code", statusCode, "reason", reason, "reset_at", resetAt)
	// plus 侧的可读副本（Explain / 热路径兜底）；执行仍然看上面的按模型冷却
	plusNotifyLaneCooldown(account.ID, requestedModel, key, laneCooldownCode(statusCode), statusCode, resetAt)
}

// laneCooldownCode 线路级错误的机读码，和 plus/dispatch 的 ReasonCode 对齐
func laneCooldownCode(statusCode int) string {
	switch statusCode {
	case http.StatusForbidden:
		return "model_denied"
	case http.StatusServiceUnavailable:
		return "no_channel"
	}
	return "model_unavailable"
}

// plusLaneLevel403SkipsPenalty 403 模型无权限：写这条线路的冷却，然后告诉调用方不要按整号 403 处理。
// 只在 HandleUpstreamError 里用：走到那里的路径（failover 分支）没有经过 handleErrorResponse 的拦截，
// 所以冷却也在这里补写；已经写过也只是把同一把键的到期时间往后挪，没有副作用。
func (s *RateLimitService) plusLaneLevel403SkipsPenalty(ctx context.Context, account *Account, statusCode int, body []byte, requestedModel string) bool {
	if !plusIsModelDeniedError(statusCode, body) {
		return false
	}
	s.plusCooldownLaneModel(ctx, account, requestedModel, statusCode)
	if account != nil {
		slog.Info("plus_lane_level_error_skips_account_penalty", "account_id", account.ID, "status_code", statusCode)
	}
	return true
}

// plusNoChannelSkipsPenalty 503「分组没有可用渠道」：写这条线路的冷却，不按账号故障处理。
// 只在 HandleUpstreamError 里用（Key 账号的 503 走换号分支，不经过 handleErrorResponse）。
// 普通 503 仍按原有账号级规则处理，这里只认上游明说没有可用渠道的报文。
func (s *RateLimitService) plusNoChannelSkipsPenalty(ctx context.Context, account *Account, statusCode int, body []byte, requestedModel string) bool {
	if statusCode != http.StatusServiceUnavailable || account == nil {
		return false
	}
	if !plusLaneLevelFailover(statusCode, strings.TrimSpace(extractUpstreamErrorMessage(body)), body) {
		return false
	}
	s.plusCooldownLaneModel(ctx, account, requestedModel, statusCode)
	slog.Info("plus_lane_level_error_skips_account_penalty", "account_id", account.ID, "status_code", statusCode)
	return true
}

// plusLaneLevelRetryExhaustedSkipsPenalty 「重试耗尽」路径的线路级判定：404 模型不可用 / 403 模型无权限 /
// 503 分组没有可用渠道。这条路径不经过 handleErrorResponse，也不一定进入 HandleUpstreamError
// （Key 账号的 503 只打日志不标记账号），所以线路冷却要在这里补写；已经写过只会把同一把键的到期时间往后挪。
func (s *RateLimitService) plusLaneLevelRetryExhaustedSkipsPenalty(ctx context.Context, account *Account, statusCode int, body []byte, requestedModel string) bool {
	if account == nil || !plusLaneLevelFailover(statusCode, strings.TrimSpace(extractUpstreamErrorMessage(body)), body) {
		return false
	}
	s.plusCooldownLaneModel(ctx, account, requestedModel, statusCode)
	slog.Info("plus_lane_level_error_skips_account_penalty", "account_id", account.ID, "status_code", statusCode)
	return true
}

// plusLaneLevelFailoverErr 判断上游错误是否为线路级，是则先写这条线路的冷却，再返回 UpstreamFailoverError（非 nil）。
// body 是已读出的上游响应体，用于在返回 failover 错误前先写 ops 日志。
// c 和 account 用于 appendOpsUpstreamError；若为 nil 则跳过日志。
// 供 handleErrorResponse 在 upstreamMsg 提取后单行调用：
//
//	if err := plusLaneLevelFailoverErr(ctx, s.rateLimitService, c, account, resp.StatusCode, upstreamMsg, body, model); err != nil { return nil, err }
func plusLaneLevelFailoverErr(ctx context.Context, rls *RateLimitService, c *gin.Context, account *Account, statusCode int, upstreamMsg string, body []byte, requestedModel string) error {
	if !plusLaneLevelFailover(statusCode, upstreamMsg, body) {
		return nil
	}
	// 先写冷却再换号：下一个请求选号时就会跳过这个账号的这个模型，而不是每个请求都来撞一次
	if rls != nil {
		rls.plusCooldownLaneModel(ctx, account, requestedModel, statusCode)
	}
	if c != nil && account != nil {
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           account.Platform,
			AccountID:          account.ID,
			UpstreamStatusCode: statusCode,
			Kind:               "lane_failover",
			Message:            upstreamMsg,
		})
	}
	return &UpstreamFailoverError{StatusCode: statusCode, ResponseBody: body}
}
