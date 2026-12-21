// plus_runtime_hook.go — [plus] 故障保护的结果采集（实现在 plus/dispatch/runtime）。
//
// 上游只改了两个函数声明（改名为 xxxUpstream，标 [plus]），原名在这里重新实现：先调上游原函数，再把结果告诉观察者。
// 没有注册观察者时原样返回，行为和上游完全一致。
//
//   - ConcurrencyService.AcquireAccountSlot：所有平台、所有入口抢账号槽位的唯一出口（含 handler 排队路径）。
//     抢到 = 一次尝试开始；包住它的释放函数，释放时结算
//   - appendOpsUpstreamError：记录上游失败的唯一出口（按账号）。记下「这个请求在这个账号上失败了」
//
// 两边靠请求 ID（ctxkey.RequestID）+ 账号对上；模型取 ctx 里客户端请求的模型（和分配表的线路一致）。
package service

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
)

// PlusAttemptObserver 由 plus/dispatch 实现。两个方法都在请求路径上，必须快、不能阻塞。
type PlusAttemptObserver interface {
	// BeginAttempt 抢到槽位；返回的函数在释放槽位时调用（canceled = 客户端已经走了）。可以返回 nil。
	BeginAttempt(requestID string, accountID int64, model string) func(canceled bool)
	// AttemptFailed 上游记了一条失败（是否归到账号身上由观察者判断）
	AttemptFailed(requestID string, accountID int64, status int, kind, scope, message string)
}

type plusAttemptHolder struct{ o PlusAttemptObserver }

var plusAttempts atomic.Pointer[plusAttemptHolder]

// SetPlusAttemptObserver 注册观察者（plus 模块启动时调用一次）
func SetPlusAttemptObserver(o PlusAttemptObserver) {
	plusAttempts.Store(&plusAttemptHolder{o: o})
}

func plusAttemptObserver() PlusAttemptObserver {
	if h := plusAttempts.Load(); h != nil {
		return h.o
	}
	return nil
}

func plusRequestID(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(ctxkey.RequestID).(string)
	return id
}

// AcquireAccountSlot attempts to acquire a concurrency slot for an account.
// If the account is at max concurrency, it waits until a slot is available or timeout.
// Returns a release function that MUST be called when the request completes.
func (s *ConcurrencyService) AcquireAccountSlot(ctx context.Context, accountID int64, maxConcurrency int) (*AcquireResult, error) {
	res, err := s.acquireAccountSlotUpstream(ctx, accountID, maxConcurrency)
	o := plusAttemptObserver()
	if err != nil || res == nil || !res.Acquired || o == nil {
		return res, err
	}
	end := o.BeginAttempt(plusRequestID(ctx), accountID, plusRequestModel(ctx))
	if end == nil {
		return res, err
	}
	release := res.ReleaseFunc
	res.ReleaseFunc = func() {
		end(ctx != nil && errors.Is(ctx.Err(), context.Canceled))
		if release != nil {
			release()
		}
	}
	return res, err
}

func appendOpsUpstreamError(c *gin.Context, ev OpsUpstreamErrorEvent) {
	appendOpsUpstreamErrorUpstream(c, ev)
	o := plusAttemptObserver()
	if o == nil || c == nil || c.Request == nil || ev.AccountID <= 0 {
		return
	}
	o.AttemptFailed(plusRequestID(c.Request.Context()), ev.AccountID, ev.UpstreamStatusCode, ev.Kind, ev.Scope, ev.Message)
}

// Optional successful-usage observation. Slot release alone is not proof
// of a successful upstream request and carries no credential identity.
type plusUsageObserver struct{ observe func(*Account, time.Time) }

var plusUsage atomic.Pointer[plusUsageObserver]

func SetPlusUsageObserver(observe func(*Account, time.Time)) {
	plusUsage.Store(&plusUsageObserver{observe})
}

// plusExchange is set only on completed HTTP paths. Never retain request
// headers, the request, or an account pointer in a settlement result.
type plusExchange [sha256.Size]byte

func plusIdentity(a *Account) plusExchange {
	if a == nil || a.ID <= 0 || a.IsShadow() {
		return plusExchange{}
	}
	field := "api_key"
	switch a.Type {
	case AccountTypeOAuth, AccountTypeSetupToken:
		field = "access_token"
	case AccountTypeAPIKey, "upstream":
	default:
		return plusExchange{}
	}
	key := a.GetCredential(field)
	if key == "" {
		return plusExchange{}
	}
	return sha256.Sum256([]byte(strings.Join([]string{strconv.FormatInt(a.ID, 10), a.Platform, a.Type, a.GetCredential("base_url"), key}, "\x00")))
}

// Compare the final HTTP request, not a token selected before retries.
// Missing or ambiguous identity (including non-HTTP results) fails closed.
func plusCompletedHTTP(a *Account, resp *http.Response) plusExchange {
	if h := plusUsage.Load(); h == nil || h.observe == nil || a == nil || resp == nil || resp.Request == nil ||
		resp.StatusCode < 200 || resp.StatusCode >= 300 || resp.Request.Response != nil {
		return plusExchange{}
	}
	var actual string
	bearer := false
	for k, v := range resp.Request.Header {
		switch strings.ToLower(k) {
		case "authorization", "x-api-key", "x-goog-api-key", "api-key":
			if len(v) != 1 || actual != "" || v[0] == "" {
				return plusExchange{}
			}
			actual = v[0]
			if strings.EqualFold(k, "Authorization") {
				var ok bool
				actual, ok = strings.CutPrefix(actual, "Bearer ")
				if !ok || actual == "" {
					return plusExchange{}
				}
				bearer = true
			}
		}
	}
	if a.Type == AccountTypeOAuth || a.Type == AccountTypeSetupToken {
		if !bearer || actual != a.GetCredential("access_token") {
			return plusExchange{}
		}
	} else if actual != a.GetCredential("api_key") {
		return plusExchange{}
	}
	return plusIdentity(a)
}

func (proof plusExchange) observe(a *Account, started time.Time) {
	if proof == (plusExchange{}) || started.IsZero() || !started.Before(time.Now()) || proof != plusIdentity(a) {
		return
	}
	if h := plusUsage.Load(); h != nil && h.observe != nil {
		h.observe(a, started)
	}
}
