// plus_bridge.go — [plus] exposes internal service helpers for the backend/internal/plus package.
// This file lives in package service so it can access unexported fields.
// Keep it minimal: only add what plus modules actually need.
package service

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"sync/atomic"
	"time"

	entsql "entgo.io/ent/dialect/sql"
)

// GetGroupByID exposes groupRepo.GetByID for the plus package.
func GetGroupByID(ctx context.Context, svc *APIKeyService, groupID int64) (*Group, error) {
	return svc.groupRepo.GetByID(ctx, groupID)
}

// GetUserByID exposes userRepo.GetByID for the plus package.
func GetUserByID(ctx context.Context, svc *APIKeyService, userID int64) (*User, error) {
	return svc.userRepo.GetByID(ctx, userID)
}

// CanUserBindGroup exposes the unexported canUserBindGroup for the plus package.
func CanUserBindGroup(ctx context.Context, svc *APIKeyService, user *User, group *Group) bool {
	return svc.canUserBindGroup(ctx, user, group)
}

// CheckBalanceEligibility mirrors the gateway's balance-mode rule (balance > 0, plus the
// configured minimum reserve) but reads the user record directly, so the plus package does
// not need BillingCacheService wired in.
func CheckBalanceEligibility(user *User, minimumReserve float64) error {
	if user == nil {
		return ErrInsufficientBalance
	}
	if user.Balance <= 0 {
		return ErrInsufficientBalance
	}
	if minimumReserve > 0 && user.Balance < minimumReserve {
		return ErrInsufficientBalance
	}
	return nil
}

// CheckSubscriptionEligibility mirrors the gateway's subscription-mode rule: an active,
// unexpired subscription that is within the group's daily/weekly/monthly limits.
func CheckSubscriptionEligibility(ctx context.Context, sub *SubscriptionService, userID int64, group *Group) error {
	if sub == nil || group == nil {
		return ErrSubscriptionInvalid
	}
	subscription, err := sub.GetActiveSubscription(ctx, userID, group.ID)
	if err != nil || subscription == nil {
		return ErrSubscriptionInvalid
	}
	_, err = sub.ValidateAndCheckLimits(subscription, group)
	return err
}

// GetRawSetting exposes settingRepo.GetValue so plus modules can read their own storage.
func GetRawSetting(ctx context.Context, svc *SettingService, key string) (string, error) {
	return svc.settingRepo.GetValue(ctx, key)
}

// SetRawSetting exposes settingRepo.Set so plus modules can persist their own storage.
func SetRawSetting(ctx context.Context, svc *SettingService, key, value string) error {
	return svc.settingRepo.Set(ctx, key, value)
}

// FindKeyByName finds a user's API key in a given group by exact name match.
// Returns nil, nil when no matching key exists.
func FindKeyByName(ctx context.Context, svc *APIKeyService, userID, groupID int64, name string) (*APIKey, error) {
	keys, err := svc.apiKeyRepo.SearchAPIKeys(ctx, userID, name, 20)
	if err != nil {
		return nil, err
	}
	for i := range keys {
		k := &keys[i]
		if k.Name == name && k.GroupID != nil && *k.GroupID == groupID {
			return k, nil
		}
	}
	return nil, nil
}

// CreateDedicatedKey creates an auto-managed key: no quota, no expiry, no IP restrictions.
func CreateDedicatedKey(ctx context.Context, svc *APIKeyService, userID int64, name string, groupID *int64) (*APIKey, error) {
	return svc.Create(ctx, userID, CreateAPIKeyRequest{
		Name:    name,
		GroupID: groupID,
	})
}

// PlusSQLDB exposes the underlying *sql.DB of the ent client so plus modules can own their tables.
func PlusSQLDB(sub *SubscriptionService) (*sql.DB, error) {
	if sub == nil || sub.entClient == nil {
		return nil, errors.New("plus: subscription service has no ent client")
	}
	drv, ok := sub.entClient.Driver().(*entsql.Driver)
	if !ok {
		return nil, errors.New("plus: ent driver does not expose *sql.DB")
	}
	return drv.DB(), nil
}

// PlusBalanceInvalidator invalidates balance-related caches after a plus module changes users.balance
// directly — the same two caches RedeemService clears after a balance redeem.
type PlusBalanceInvalidator struct {
	Sub    *SubscriptionService
	APIKey *APIKeyService
}

func (p PlusBalanceInvalidator) InvalidateUserBalance(ctx context.Context, userID int64) {
	if p.Sub != nil && p.Sub.billingCacheService != nil {
		_ = p.Sub.billingCacheService.InvalidateUserBalance(ctx, userID)
	}
	if p.APIKey != nil {
		p.APIKey.InvalidateAuthCacheByUserID(ctx, userID)
	}
}

// PlusMonitorProbeRequest is one V1-style challenge probe request, built without doing any I/O.
// The plus channel-status prober sends it with its own HTTP client: its target is the admin-
// configured site gateway (often an intranet address), so the V1 SSRF-blocking client does not fit.
type PlusMonitorProbeRequest struct {
	URL      string
	Body     []byte
	Headers  map[string]string
	Expected string // challenge answer
	MaxBytes int64  // response read limit (same as V1)
}

// PlusMonitorBuildProbe builds the V1 challenge request (same prompt / small max_tokens / adapters).
func PlusMonitorBuildProbe(provider, apiMode, endpoint, apiKey, model string) (*PlusMonitorProbeRequest, error) {
	if err := validateAPIMode(provider, apiMode); err != nil {
		return nil, err
	}
	adapter, mode, ok := providerAdapterFor(provider, apiMode)
	if !ok {
		return nil, errors.New("unsupported provider " + provider)
	}
	ch := generateChallenge()
	body, err := buildRequestBody(adapter, provider, mode, model, ch.Prompt, nil)
	if err != nil {
		return nil, err
	}
	return &PlusMonitorProbeRequest{
		URL:      joinURL(endpoint, monitorRequestPath(provider, endpoint, adapter, model)),
		Body:     body,
		Headers:  mergeHeaders(adapter.buildHeaders(apiKey), nil),
		Expected: ch.Expected,
		MaxBytes: monitorResponseMaxBytes,
	}, nil
}

// PlusMonitorJudgeProbe applies V1's verdict to a finished HTTP exchange. ok is true for a 2xx
// response whose text answers the challenge; message is sanitized and truncated like V1.
func PlusMonitorJudgeProbe(provider, apiMode string, req *PlusMonitorProbeRequest, status int, respBody []byte, reqErr error) (ok bool, message string) {
	if reqErr != nil {
		return false, truncateMessage(sanitizeErrorMessage(reqErr.Error()))
	}
	if status < 200 || status >= 300 {
		return false, truncateMessage(sanitizeErrorMessage("upstream HTTP " + strconv.Itoa(status) + ": " + truncateForErrorBody(string(respBody))))
	}
	adapter, mode, _ := providerAdapterFor(provider, apiMode)
	var text string
	if provider == MonitorProviderOpenAI && mode == MonitorAPIModeResponses {
		text = extractOpenAIResponsesText(respBody)
	} else {
		text = extractMonitorResponseText(adapter, respBody)
	}
	if !validateChallenge(text, req.Expected) {
		return false, truncateMessage(sanitizeErrorMessage("challenge mismatch (expected " + req.Expected + ", got " + strconv.Quote(text) + ")"))
	}
	return true, ""
}

// PlusIsOfficialAPIBaseURL 上游地址是不是官方 API 的根域（地址为空也算），和上游计费探测同一个判断：
// plus 的上游余额读取用它来保证不把账号 Key 发给官方域。
func PlusIsOfficialAPIBaseURL(baseURL string) bool {
	return upstreamBillingProbeTargetIsOfficialAPI(baseURL)
}

// PlusLaneCooldownObserver 由 plus/dispatch 实现：上游判定为线路级错误（404 模型不可用 /
// 403 模型无权限 / 503 分组无渠道）后，记下「账号 × 请求模型」的冷却副本，
// 给热路径兜底和 Explain 用。在请求路径上调用，必须快、不能阻塞。
type PlusLaneCooldownObserver func(accountID int64, model, upstreamModel, code string, status int, until time.Time)

type plusLaneCooldownHolder struct{ fn PlusLaneCooldownObserver }

var plusLaneCooldowns atomic.Pointer[plusLaneCooldownHolder]

// SetPlusLaneCooldownObserver 注册观察者（plus 模块启动时调用一次）
func SetPlusLaneCooldownObserver(fn PlusLaneCooldownObserver) {
	plusLaneCooldowns.Store(&plusLaneCooldownHolder{fn: fn})
}

func plusNotifyLaneCooldown(accountID int64, model, upstreamModel, code string, status int, until time.Time) {
	if h := plusLaneCooldowns.Load(); h != nil && h.fn != nil {
		h.fn(accountID, model, upstreamModel, code, status, until)
	}
}

// PlusActiveUserIDs 从 Redis 活跃用户索引读取当前在线活跃用户 ID（score >= now）。
// 只读；Redis 不可用或不支持活跃索引时返回 nil，由调用方跳过后续批查，避免全表扫休眠 Key。
func PlusActiveUserIDs(ctx context.Context, ops *OpsService) []int64 {
	if ops == nil || ops.concurrencyService == nil {
		return nil
	}
	ids, err := ops.concurrencyService.GetActiveUserIDs(ctx)
	if err != nil || len(ids) == 0 {
		return nil
	}
	return ids
}

// PlusAccountsLoadBatch 批量读取上游账号当前并发槽位与排队数。
// 只读；Redis 不可用时返回空表，页面显示 0 而不是整页报错。
func PlusAccountsLoadBatch(ctx context.Context, ops *OpsService, accounts []AccountWithConcurrency) map[int64]*AccountLoadInfo {
	if ops == nil || ops.concurrencyService == nil || len(accounts) == 0 {
		return map[int64]*AccountLoadInfo{}
	}
	m, err := ops.concurrencyService.GetAccountsLoadBatch(ctx, accounts)
	if err != nil || m == nil {
		return map[int64]*AccountLoadInfo{}
	}
	return m
}

// PlusAPIKeyConcurrencyBatch 读取一组 API Key 当前占用的并发槽位（Redis ZSET 计数）。
// 只读；Redis 不可用时返回空表，页面显示 0 而不是整页报错。
func PlusAPIKeyConcurrencyBatch(ctx context.Context, ops *OpsService, keyIDs []int64) map[int64]int {
	out := map[int64]int{}
	if ops == nil || ops.concurrencyService == nil || len(keyIDs) == 0 {
		return out
	}
	m, err := ops.concurrencyService.GetAPIKeyConcurrencyBatch(ctx, keyIDs)
	if err != nil || m == nil {
		return out
	}
	return m
}

// PlusUsersLoadBatch 用户当前并发、排队数与负载（0-1）。
func PlusUsersLoadBatch(ctx context.Context, ops *OpsService, users []UserWithConcurrency) map[int64]*UserLoadInfo {
	if ops == nil || ops.concurrencyService == nil || len(users) == 0 {
		return map[int64]*UserLoadInfo{}
	}
	m, err := ops.concurrencyService.GetUsersLoadBatch(ctx, users)
	if err != nil || m == nil {
		return map[int64]*UserLoadInfo{}
	}
	return m
}
