package dispatch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// billingAccount 读余额要用到的账号信息
type billingAccount struct {
	ID       int64
	Name     string
	Platform string
	BaseURL  string
	APIKey   string
	ProxyID  *int64
}

// httpGetter 只读 GET（端口：测试里换成假的）。apiKey 为空时不带鉴权头。
type httpGetter interface {
	Get(ctx context.Context, url, apiKey string) (status int, body []byte, err error)
}

const (
	billingTimeout = 20 * time.Second
	billingMaxBody = 64 << 10
)

// billingHTTP 直连上游：超时 20 秒；不跟随跳转（Key 不会被带到别的域名）；响应最多读 64KB
type billingHTTP struct{ Client *http.Client }

func newBillingHTTP() billingHTTP {
	return billingHTTP{Client: &http.Client{
		Timeout:       billingTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

func (b billingHTTP) Get(ctx context.Context, u, apiKey string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := b.Client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, billingMaxBody+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if len(body) > billingMaxBody {
		return resp.StatusCode, nil, errors.New("上游返回的内容太大")
	}
	return resp.StatusCode, body, nil
}

// billingURLs 账号地址 → v1 前缀（Sub2API 的 /v1/usage、兼容 OpenAI 的 /v1/dashboard/...）和站点根（New API 的 /api/...）
func billingURLs(base string) (v1, origin string, err error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", "", errors.New("账号的上游地址不合法")
	}
	origin = u.Scheme + "://" + u.Host
	p := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(p, "/v1") {
		p += "/v1"
	}
	return origin + p, origin, nil
}

// readUpstreamBilling 读一个账号：先试 Sub2API（/v1/usage），不是再试 New API（/api/status 有 quota_per_unit）；都不是就是不支持
func readUpstreamBilling(ctx context.Context, h httpGetter, a billingAccount, isOfficial func(string) bool) BillingReading {
	r := BillingReading{AccountID: a.ID, Kind: BillingUnsupported, Status: BillingSkipped}
	switch {
	case strings.TrimSpace(a.BaseURL) == "" || (isOfficial != nil && isOfficial(a.BaseURL)):
		r.Message = "官方地址，不读余额"
		return r
	case a.ProxyID != nil:
		r.Message = "账号走代理，暂不读取"
		return r
	case a.APIKey == "":
		r.Message = "账号没有 API Key"
		return r
	}
	v1, origin, err := billingURLs(a.BaseURL)
	if err != nil {
		r.Status, r.Message = BillingFailed, err.Error()
		return r
	}

	code, body, err := h.Get(ctx, v1+"/usage", a.APIKey)
	if err != nil {
		r.Status, r.Message = BillingFailed, "请求上游失败："+netErrText(err)
		return r
	}
	if code == http.StatusOK {
		if x, ok := parseSub2APIUsage(body); ok {
			x.AccountID = a.ID
			return x
		}
	}

	sc, sb, serr := h.Get(ctx, origin+"/api/status", "")
	if serr == nil && sc == http.StatusOK {
		if st, ok := parseNewAPIStatus(sb); ok {
			x := readNewAPI(ctx, h, a, v1, origin, st)
			x.AccountID = a.ID
			return x
		}
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		r.Status, r.Message = BillingFailed, fmt.Sprintf("上游拒绝了这个 Key（HTTP %d）", code)
		return r
	}
	// Keep existing billing status, cadence and gate behavior. Only a
	// definite absence of both endpoints proves lack of polling support.
	r.incidentUncertain = serr != nil || !billingEndpointAbsent(code) || !billingEndpointAbsent(sc)
	r.Message = "该上游不支持主动查询账单余额（仅支持 Sub2API / New API）"
	return r
}

func billingEndpointAbsent(status int) bool {
	return status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusGone
}

// readNewAPI New API：先读按 Key 统计的 /api/usage/token/（有余额）；老版本没有这个接口时用兼容 OpenAI 的用量接口兜底（只有累计用量）
func readNewAPI(ctx context.Context, h httpGetter, a billingAccount, v1, origin string, st newAPIStatus) BillingReading {
	fail := func(msg string) BillingReading {
		return BillingReading{Kind: BillingNewAPI, Status: BillingFailed, Message: msg}
	}
	code, body, err := h.Get(ctx, origin+"/api/usage/token/", a.APIKey)
	if err != nil {
		return fail("请求上游失败：" + netErrText(err))
	}
	if code == http.StatusOK {
		x, perr := parseNewAPITokenUsage(body, st)
		if perr != nil {
			return fail(perr.Error())
		}
		return x
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return fail(fmt.Sprintf("上游拒绝了这个 Key（HTTP %d）", code))
	}
	// A usage-only fallback can succeed even when the balance endpoint
	// is temporarily down. It must not turn an outage into recovery.
	missingBalanceEndpoint := billingEndpointAbsent(code)
	code, body, err = h.Get(ctx, v1+"/dashboard/billing/usage", a.APIKey)
	if err != nil {
		return fail("请求上游失败：" + netErrText(err))
	}
	if code != http.StatusOK {
		return fail(fmt.Sprintf("上游的用量接口返回 HTTP %d", code))
	}
	x, perr := parseNewAPIBillingUsage(body, st, st.InCurrency)
	if perr != nil {
		return fail(perr.Error())
	}
	x.incidentUncertain = !missingBalanceEndpoint
	return x
}

// netErrText 网络错误写成人话（错误里不会有 Key，但地址里可能有路径，统一不原样展示）
func netErrText(err error) string {
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return "超时"
	case errors.Is(err, context.Canceled):
		return "已取消"
	}
	return "连不上上游"
}
