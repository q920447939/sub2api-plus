//go:build unit

package runtime

// 用真实上游返回体做的判定回归：body 全部是 2026-12-07 实测抓到的原样，
// 不是按代码想象编的。改了判定规则又跑来跑一遍，才知道线上会怎么判。
//
//	中转（xgapi.lol / okai.la / mhapi.net）实测：
//	  走 /v1/models 与 /v1/chat/completions，不存在的模型返回 404 + error.type=model_not_found
//	  账号余额不足返回 403 + {"code":"INSUFFICIENT_BALANCE"}（账号级，不是线路级）
//	官方语义按 OpenAI / Anthropic 文档的错误体结构构造，逐字对照过。

import (
	"strings"
	"testing"

	"github.com/tidwall/gjson"
)

// realMsg 与生产 service.extractUpstreamErrorMessage 同逻辑（runtime 不能反向 import service）
func realMsg(body []byte) string {
	if m := strings.TrimSpace(gjson.GetBytes(body, "error.message").String()); m != "" {
		return m
	}
	if d := strings.TrimSpace(gjson.GetBytes(body, "detail").String()); d != "" {
		return d
	}
	return gjson.GetBytes(body, "message").String()
}

// realFields 与生产 service.plusUpstreamErrorFields 同逻辑
func realFields(body []byte) (code, typ string) {
	code = strings.TrimSpace(gjson.GetBytes(body, "error.code").String())
	typ = strings.TrimSpace(gjson.GetBytes(body, "error.type").String())
	if code == "" {
		code = strings.TrimSpace(gjson.GetBytes(body, "code").String())
	}
	return code, typ
}

func TestJudgeRealUpstreamBodies(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		want    string // 期望 Code
		lane    bool
		account bool
	}{
		{
			name:   "中转 404 模型不在分组里（xgapi 实测）",
			status: 404,
			body:   `{"error":{"message":"Model \"plus-probe-nonexistent-xyz\" is not supported by any configured account in this group","type":"model_not_found"}}`,
			want:   "model_unavailable", lane: true,
		},
		{
			name:   "中转 404 Anthropic 外壳（xgapi 实测）",
			status: 404,
			body:   `{"error":{"message":"Model \"plus-probe-nonexistent-xyz\" is not supported by any configured account in this group","type":"model_not_found"},"type":"error"}`,
			want:   "model_unavailable", lane: true,
		},
		{
			name:   "官方 OpenAI 404 模型不存在",
			status: 404,
			body:   `{"error":{"message":"The model 'gpt-5' does not exist or you do not have access to it.","type":"invalid_request_error","param":null,"code":"model_not_found"}}`,
			want:   "model_unavailable", lane: true,
		},
		{
			name:   "官方 Anthropic 404 原话只有 model: 名字",
			status: 404,
			body:   `{"type":"error","error":{"type":"not_found_error","message":"model: claude-x"}}`,
			want:   "model_unavailable", lane: true,
		},
		{
			name:   "官方 Anthropic 403 模型无权限",
			status: 403,
			body:   `{"type":"error","error":{"type":"permission_error","message":"Your API key does not have permission to use the specified model."}}`,
			want:   "model_denied", lane: true,
		},
		{
			name:   "中转 403 余额不足（账号级，不能误判成线路）",
			status: 403,
			body:   `{"code":"INSUFFICIENT_BALANCE","message":"Insufficient account balance"}`,
			want:   "auth", account: true,
		},
		{
			name:   "整号 403 组织无权限（不能误判成线路）",
			status: 403,
			body:   `{"type":"error","error":{"type":"permission_error","message":"You do not have permission for this organization."}}`,
			want:   "auth", account: true,
		},
	}
	for _, c := range cases {
		code, typ := realFields([]byte(c.body))
		v := Judge(Upstream{Status: c.status, Message: realMsg([]byte(c.body)), Code: code, Type: typ})
		if v.Code != c.want || v.Lane != c.lane || v.Account != c.account {
			t.Errorf("%s: got code=%s lane=%v account=%v cause=%q, want %s/lane=%v/account=%v",
				c.name, v.Code, v.Lane, v.Account, v.Cause, c.want, c.lane, c.account)
		}
	}
}

// 只有结构化错误码、没有可读原话时也要认出来（有些中转把 message 留空）
func TestJudgeLaneByCodeOnly(t *testing.T) {
	v := Judge(Upstream{Status: 404, Code: "model_not_found"})
	if !v.Lane || v.Code != "model_unavailable" {
		t.Errorf("只有 code 的 404 应判线路级: %+v", v)
	}
	v = Judge(Upstream{Status: 403, Type: "permission_error", Message: "no permission for model gpt-x"})
	if !v.Lane || v.Code != "model_denied" {
		t.Errorf("403 model 权限应判线路级: %+v", v)
	}
}

// 普通 404 不能被"does not exist"之类宽泛词吃掉
func TestJudge404NonModelStillBenign(t *testing.T) {
	for _, msg := range []string{
		"resource not found: /v1/xyz",
		"the file does not exist",
		"endpoint does not exist",
	} {
		v := Judge(Upstream{Status: 404, Message: msg})
		if v.Lane || v.Account {
			t.Errorf("%q 不应判成模型/账号问题: %+v", msg, v)
		}
	}
}

// 线路级失败不污染账号的成绩单：真实 404 走生产同样的路径（Attempt.Fail 只带 message）后，
// 这个账号在这个模型上既不算失败，也不算成功；下一次真实成功照常记为成功。
// 线路「什么时候再试」由上游已有的按模型冷却负责，不在故障保护里另存状态。
func TestRealLaneFailureDoesNotTouchAccountScore(t *testing.T) {
	bodies := map[string]string{
		"中转 404（okai.la / xgapi 实测）": `Model "gpt-6.1-sol" is not supported by any configured account in this group`, // ops 事件里只有这句话
		"官方 Anthropic 404":             "model: claude-x",
	}
	for name, msg := range bodies {
		g := New()
		a := g.Begin("r1", 7, "gpt-6.1-sol")
		g.Fail("r1", 7, Upstream{Status: 404, Kind: "failover", Message: msg})
		a.End(false)

		for _, s := range g.Snapshot() {
			if s.AccountID == 7 {
				t.Fatalf("%s: 线路级失败不能算成账号的一次尝试/成功: %+v", name, s)
			}
		}

		g.Begin("r2", 7, "gpt-6.1-sol").End(false)
		var ok bool
		for _, s := range g.Snapshot() {
			if s.AccountID == 7 && s.Model == "gpt-6.1-sol" && s.Attempts == 1 && s.Failures == 0 {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("%s: 真实成功应正常记一次成功: %+v", name, g.Snapshot())
		}
	}
}
