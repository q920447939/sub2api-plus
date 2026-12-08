//go:build unit

package runtime

import "testing"

func TestJudgeAccountLevel(t *testing.T) {
	cases := []struct {
		name string
		u    Upstream
		code string
	}{
		{"连不上", Upstream{Status: 0}, "unreachable"},
		{"401", Upstream{Status: 401}, "auth"},
		{"429", Upstream{Status: 429}, "quota"},
		{"529", Upstream{Status: 529}, "overload"},
		{"502", Upstream{Status: 502}, "provider"},
		{"408", Upstream{Status: 408}, "timeout"},
	}
	for _, c := range cases {
		v := Judge(c.u)
		if v.Code != c.code || !v.Account || !v.Failover {
			t.Errorf("%s: got code=%s account=%v failover=%v, want %s/true/true", c.name, v.Code, v.Account, v.Failover, c.code)
		}
	}
}

func TestJudgeLaneLevel(t *testing.T) {
	cases := []struct {
		name   string
		status int
		msg    string
		code   string
	}{
		{"404 model_not_found", 404, `{"error":{"code":"model_not_found","message":"The model does not exist"}}`, "model_unavailable"},
		{"404 gemini_model_unavailable", 404, `gemini_model_unavailable`, "model_unavailable"},
		{"404 不支持该模型", 404, "上游不支持该模型", "model_unavailable"},
		{"403 model not allowed", 403, "model not allowed for this api key", "model_denied"},
		{"403 无权使用该模型", 403, "无权使用该模型", "model_denied"},
	}
	for _, c := range cases {
		v := Judge(Upstream{Status: c.status, Message: c.msg})
		if v.Code != c.code || !v.Lane || v.Account || !v.Failover {
			t.Errorf("%s: got code=%s lane=%v account=%v failover=%v, want %s/true/false/true", c.name, v.Code, v.Lane, v.Account, v.Failover, c.code)
		}
	}
}

func TestJudge404NotModel(t *testing.T) {
	// 真正的"请求格式错误"类 404：不算账号问题、不算线路问题、不值得换号
	v := Judge(Upstream{Status: 404, Message: "resource not found: /v1/xyz"})
	if v.Code != "benign" || v.Account || v.Lane || v.Failover {
		t.Errorf("普通 404 应为良性: got %+v", v)
	}
}

func TestJudge403Unknown(t *testing.T) {
	// 语义不明的 403：保守处理，算账号问题（现有行为）
	v := Judge(Upstream{Status: 403, Message: "some random text"})
	if !v.Account || v.Lane {
		t.Errorf("未知 403 应算账号问题: got %+v", v)
	}
	// 命中消息原因（例如余额不足）时给出具体文案
	v2 := Judge(Upstream{Status: 403, Message: "insufficient balance"})
	if v2.Cause != CauseNoBalance || !v2.Account {
		t.Errorf("403 余额不足: got %+v", v2)
	}
}

func TestJudgeScope(t *testing.T) {
	v := Judge(Upstream{Status: 503, Scope: "request"})
	if v.Code != "scope" || v.Account || v.Lane {
		t.Errorf("request scope 应不算账号问题: got %+v", v)
	}
}

func TestJudgeKind(t *testing.T) {
	v := Judge(Upstream{Kind: "first_output_timeout"})
	if v.Code != "stuck" || v.Cause != CauseStuck || !v.Account {
		t.Errorf("首字超时: got %+v", v)
	}
	v2 := Judge(Upstream{Kind: "prompt_too_long"})
	if v2.Code != "request" || v2.Account {
		t.Errorf("超长应不算: got %+v", v2)
	}
}

// Classify 和 Judge 的等价性：Classify(u) == (Judge(u).Cause, Judge(u).Account)
func TestClassifyMatchesJudge(t *testing.T) {
	inputs := []Upstream{
		{Status: 404, Message: "model_not_found"},
		{Status: 403, Message: "model not allowed"},
		{Status: 403, Message: "insufficient balance"},
		{Status: 403, Message: "random"},
		{Status: 404, Message: "resource not found"},
		{Status: 429},
		{Status: 502},
		{Status: 529},
		{Status: 401},
		{Status: 0},
		{Kind: "first_output_timeout"},
		{Kind: "stream_error"},
		{Status: 400, Scope: "request"},
		{Status: 503, Scope: "provider"},
	}
	for _, u := range inputs {
		var a Attribution
		r, c := a.Classify(u)
		v := a.Judge(u)
		if r != v.Cause || c != v.Account {
			t.Errorf("Classify(%+v) = (%q,%v) 但 Judge = %+v", u, r, c, v)
		}
	}
}

func TestLaneVerdictIgnoreStatuses(t *testing.T) {
	// 管理员把 404 写进「不算」名单时，普通 404 早已不算；线路级 404（模型不可用）也不计账号
	a := Attribution{IgnoreStatuses: []int{404}}
	v := a.Judge(Upstream{Status: 404, Message: "model_not_found"})
	if v.Account {
		t.Errorf("线路级 404 不应计入账号: %+v", v)
	}
}

func TestCountStatuses(t *testing.T) {
	// 管理员把 418 写进「要算」名单
	a := Attribution{CountStatuses: []int{418}}
	v := a.Judge(Upstream{Status: 418})
	if !v.Account || v.Cause == "" {
		t.Errorf("CountStatuses 命中应算账号问题: %+v", v)
	}
}
