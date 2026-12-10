//go:build unit

package runtime

import "testing"

func TestJudgeNoChannel(t *testing.T) {
	// One API / New API 中转：分组里没有可用渠道
	v := Judge(Upstream{Status: 503, Message: `{"error":{"message":"no available channel for model claude-x in group 3"}}`})
	if v.Code != "no_channel" || !v.Lane || v.Account || !v.Failover || v.Cause != CauseNoChannel {
		t.Fatalf("503 无可用渠道应按线路处理：%+v", v)
	}
	if v := Judge(Upstream{Status: 503, Message: "无可用渠道"}); v.Code != "no_channel" || !v.Lane {
		t.Fatalf("中文措辞也要认：%+v", v)
	}
}

func TestJudge503WithoutNoChannelStaysAccountLevel(t *testing.T) {
	// 普通 503 仍是上游抖动，按账号失败处理（现有行为）
	v := Judge(Upstream{Status: 503, Message: "service temporarily unavailable"})
	if v.Code != "provider" || !v.Account || v.Lane {
		t.Fatalf("普通 503 不能算线路级：%+v", v)
	}
}
