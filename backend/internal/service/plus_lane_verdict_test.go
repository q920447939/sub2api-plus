//go:build unit

package service

// 线路级换号的桥接层：真实上游返回体（2026-12-07 抓包）走一遍生产提取逻辑 + 判定。

import (
	"context"
	"net/http"
	"testing"
)

func TestPlusUpstreamErrorFields(t *testing.T) {
	cases := []struct {
		name string
		body string
		code string
		typ  string
	}{
		{"中转 404", `{"error":{"message":"Model \"x\" is not supported by any configured account in this group","type":"model_not_found"}}`, "", "model_not_found"},
		{"官方 OpenAI 404", `{"error":{"message":"The model 'gpt-5' does not exist","type":"invalid_request_error","code":"model_not_found"}}`, "model_not_found", "invalid_request_error"},
		{"官方 Anthropic 404", `{"type":"error","error":{"type":"not_found_error","message":"model: claude-x"}}`, "", "not_found_error"},
		{"中转 403 余额不足", `{"code":"INSUFFICIENT_BALANCE","message":"Insufficient account balance"}`, "INSUFFICIENT_BALANCE", ""},
		{"空 body", ``, "", ""},
	}
	for _, c := range cases {
		code, typ := plusUpstreamErrorFields([]byte(c.body))
		if code != c.code || typ != c.typ {
			t.Errorf("%s: got code=%q type=%q, want %q/%q", c.name, code, typ, c.code, c.typ)
		}
	}
}

func TestPlusLaneLevelFailoverRealBodies(t *testing.T) {
	cases := []struct {
		name   string
		status int
		msg    string
		body   string
		want   bool
	}{
		{"中转 404 模型不在分组里", 404, `Model "x" is not supported by any configured account in this group`,
			`{"error":{"message":"Model \"x\" is not supported by any configured account in this group","type":"model_not_found"}}`, true},
		{"中转 403 余额不足不换号", 403, "Insufficient account balance",
			`{"code":"INSUFFICIENT_BALANCE","message":"Insufficient account balance"}`, false},
		{"官方 Anthropic 403 模型无权限", 403, "Your API key does not have permission to use the specified model.",
			`{"type":"error","error":{"type":"permission_error","message":"Your API key does not have permission to use the specified model."}}`, true},
		{"普通 404 不换号", 404, "resource not found: /v1/xyz", `{"error":{"message":"resource not found: /v1/xyz"}}`, false},
		{"中转 503 分组无渠道", 503, "no available channel for this group",
			`{"error":{"message":"no available channel for this group","type":"api_error"}}`, true},
		{"普通 503 不算线路级", 503, "service temporarily unavailable",
			`{"error":{"message":"service temporarily unavailable","type":"api_error"}}`, false},
	}
	for _, c := range cases {
		if got := plusLaneLevelFailover(c.status, c.msg, []byte(c.body)); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPlusNoChannelSkipsPenalty(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := &RateLimitService{accountRepo: repo}
	account := &Account{ID: 501, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true}

	got := svc.plusNoChannelSkipsPenalty(context.Background(), account, http.StatusServiceUnavailable,
		[]byte(`{"error":{"message":"no available channel for this group","type":"api_error"}}`), "e2e-503")
	if !got {
		t.Fatal("503 分组无渠道应按线路级处理")
	}
	if len(repo.modelRateLimitCalls) != 1 || repo.modelRateLimitCalls[0].scope != "e2e-503" {
		t.Fatalf("应写一条线路冷却，实际 %+v", repo.modelRateLimitCalls)
	}

	// 普通 503 不算线路级，仍走账号级规则
	repo2 := &modelNotFoundAccountRepoStub{}
	svc2 := &RateLimitService{accountRepo: repo2}
	if svc2.plusNoChannelSkipsPenalty(context.Background(), account, http.StatusServiceUnavailable,
		[]byte(`{"error":{"message":"service temporarily unavailable","type":"api_error"}}`), "e2e-503") {
		t.Fatal("普通 503 不应被当作分组无渠道")
	}
	if len(repo2.modelRateLimitCalls) != 0 {
		t.Fatalf("普通 503 不应写线路冷却，实际 %+v", repo2.modelRateLimitCalls)
	}
}
