//go:build unit

package dispatch

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// fakeGetter 按地址给返回；记下每次请求带没带 Key
type fakeGetter struct {
	resp  map[string]fakeResp
	calls []string // "地址 key=是否带"
}

type fakeResp struct {
	code int
	body string
	err  error
}

func (f *fakeGetter) Get(_ context.Context, u, apiKey string) (int, []byte, error) {
	f.calls = append(f.calls, u+" key="+map[bool]string{true: "yes", false: "no"}[apiKey != ""])
	r, has := f.resp[u]
	if !has {
		return 404, []byte(`{"error":{"message":"Invalid URL"}}`), nil
	}
	return r.code, []byte(r.body), r.err
}

const newAPIStatusBody = `{"data":{"quota_per_unit":500000,"quota_display_type":"USD","display_in_currency":true},"success":true}`

func acct(base string) billingAccount {
	return billingAccount{ID: 7, Name: "x", Platform: "openai", BaseURL: base, APIKey: "sk-test"}
}

func TestBillingURLs(t *testing.T) {
	cases := map[string][2]string{
		"https://relay.example.com":        {"https://relay.example.com/v1", "https://relay.example.com"},
		"https://relay.example.com/v1/":    {"https://relay.example.com/v1", "https://relay.example.com"},
		"https://relay.example.com/openai": {"https://relay.example.com/openai/v1", "https://relay.example.com"},
		"http://10.0.0.2:8080/v1":          {"http://10.0.0.2:8080/v1", "http://10.0.0.2:8080"},
	}
	for in, want := range cases {
		v1, origin, err := billingURLs(in)
		if err != nil || v1 != want[0] || origin != want[1] {
			t.Errorf("%s → %s %s %v", in, v1, origin, err)
		}
	}
	if _, _, err := billingURLs("ftp://x"); err == nil {
		t.Error("不是 http(s) 的地址要报错")
	}
}

func TestReadUpstreamBillingSub2API(t *testing.T) {
	f := &fakeGetter{resp: map[string]fakeResp{
		"https://s2.example.com/v1/usage": {200, `{"isValid":true,"planName":"钱包余额","remaining":42,"unit":"USD","usage":{"today":{"actual_cost":1},"total":{"actual_cost":9}}}`, nil},
	}}
	r := readUpstreamBilling(context.Background(), f, acct("https://s2.example.com"), service.PlusIsOfficialAPIBaseURL)
	if r.Kind != BillingSub2API || r.Status != BillingOK || r.AccountID != 7 || *r.Balance != 42 {
		t.Fatalf("%+v", r)
	}
	if len(f.calls) != 1 || f.calls[0] != "https://s2.example.com/v1/usage key=yes" {
		t.Fatalf("是 Sub2API 就只请求一次：%v", f.calls)
	}
}

func TestReadUpstreamBillingNewAPI(t *testing.T) {
	f := &fakeGetter{resp: map[string]fakeResp{
		"https://na.example.com/api/status":       {200, newAPIStatusBody, nil},
		"https://na.example.com/api/usage/token/": {200, newAPITokenUsageReal, nil},
	}}
	r := readUpstreamBilling(context.Background(), f, acct("https://na.example.com/v1"), service.PlusIsOfficialAPIBaseURL)
	if r.Kind != BillingNewAPI || r.Status != BillingOK || !near4(*r.Balance, 331.289012) || !near4(*r.Used, 9437.778228) {
		t.Fatalf("%+v", r)
	}
	want := []string{"https://na.example.com/v1/usage key=yes", "https://na.example.com/api/status key=no", "https://na.example.com/api/usage/token/ key=yes"}
	if strings.Join(f.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("先试 Sub2API，再读 New API 状态（不带 Key），再读用量：%v", f.calls)
	}
}

func TestReadUpstreamBillingOldNewAPIFallsBack(t *testing.T) {
	f := &fakeGetter{resp: map[string]fakeResp{
		"https://old.example.com/api/status":                 {200, newAPIStatusBody, nil},
		"https://old.example.com/v1/dashboard/billing/usage": {200, `{"object":"list","total_usage":1234}`, nil},
	}}
	r := readUpstreamBilling(context.Background(), f, acct("https://old.example.com"), service.PlusIsOfficialAPIBaseURL)
	if r.Kind != BillingNewAPI || r.Status != BillingOK || r.Balance != nil || !near4(*r.Used, 12.34) {
		t.Fatalf("老版本 New API：只有累计用量：%+v", r)
	}
}

func TestReadUpstreamBillingSkipsAndFailures(t *testing.T) {
	ctx := context.Background()
	f := &fakeGetter{}
	if r := readUpstreamBilling(ctx, f, acct("https://api.openai.com/v1"), service.PlusIsOfficialAPIBaseURL); r.Status != BillingSkipped || !strings.Contains(r.Message, "官方") {
		t.Fatalf("官方地址不读：%+v", r)
	}
	p := int64(3)
	a := acct("https://relay.example.com")
	a.ProxyID = &p
	if r := readUpstreamBilling(ctx, f, a, service.PlusIsOfficialAPIBaseURL); r.Status != BillingSkipped || !strings.Contains(r.Message, "代理") {
		t.Fatalf("走代理的暂不读：%+v", r)
	}
	if len(f.calls) != 0 {
		t.Fatalf("跳过的账号一个请求都不能发：%v", f.calls)
	}
	if r := readUpstreamBilling(ctx, f, acct("https://plain.example.com"), service.PlusIsOfficialAPIBaseURL); r.Kind != BillingUnsupported || r.Status != BillingSkipped {
		t.Fatalf("既不是 Sub2API 也不是 New API：%+v", r)
	}
	deny := &fakeGetter{resp: map[string]fakeResp{"https://deny.example.com/v1/usage": {401, `{"error":"invalid key"}`, nil}}}
	if r := readUpstreamBilling(ctx, deny, acct("https://deny.example.com"), service.PlusIsOfficialAPIBaseURL); r.Status != BillingFailed || !strings.Contains(r.Message, "401") {
		t.Fatalf("Key 被拒绝要写出来：%+v", r)
	}
	down := &fakeGetter{resp: map[string]fakeResp{"https://down.example.com/v1/usage": {0, "", context.DeadlineExceeded}}}
	if r := readUpstreamBilling(ctx, down, acct("https://down.example.com"), service.PlusIsOfficialAPIBaseURL); r.Status != BillingFailed || !strings.Contains(r.Message, "超时") {
		t.Fatalf("超时：%+v", r)
	}
	if netErrText(errors.New("dial tcp: connection refused")) != "连不上上游" {
		t.Fatal("连不上")
	}
}
