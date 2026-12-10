//go:build unit

package runtime

import "testing"

func TestClassifyByMessage(t *testing.T) {
	cases := []struct {
		name       string
		a          Attribution
		u          Upstream
		wantReason string
		wantCounts bool
	}{
		{"403 余额不足", Attribution{}, Upstream{Status: 403, Message: "Insufficient account balance"}, CauseNoBalance, true},
		{"403 没有原话", Attribution{}, Upstream{Status: 403}, "上游拒绝（403）", true},
		// 503 无可用渠道是线路级（换号/等渠道恢复），不怪账号：2026-12 起和 404/403 模型级错误同处理
		{"503 没有可用渠道", Attribution{}, Upstream{Status: 503, Message: "No available channel for model gpt-6.1-terra under group gptplus"}, CauseNoChannel, false},
		{"503 普通", Attribution{}, Upstream{Status: 503, Message: "Upstream service temporarily unavailable"}, CauseUnavailable, true},
		{"请求本身的问题不看原话", Attribution{}, Upstream{Status: 400, Message: "Insufficient account balance"}, "", false},
		{"不算的名单优先于原话", Attribution{IgnoreStatuses: []int{403}}, Upstream{Status: 403, Message: "Insufficient account balance"}, "", false},
		{"和账号无关的永远不算", Attribution{}, Upstream{Status: 403, Scope: "provider", Message: "Insufficient account balance"}, "", false},
	}
	for _, c := range cases {
		reason, counts := c.a.Classify(c.u)
		if reason != c.wantReason || counts != c.wantCounts {
			t.Errorf("%s：得到 (%q, %v)，应该是 (%q, %v)", c.name, reason, counts, c.wantReason, c.wantCounts)
		}
	}
}

// 线上近 24 小时出现过的原话（取前 80 个字，和失败汇总用的是同一段）：认得出的写成具体原因，
// 状态码相同、原话不同的不再混成「上游 502」「上游 503」。认原因只改叫法，算不算账号的问题不能变。
func TestClassifyRealWording(t *testing.T) {
	cases := []struct {
		name   string
		status int
		msg    string
		want   string
	}{
		{"订阅额度用尽", 502, "The ChatGPT user has reached their Subscription Sharing usage limit. Ask the use", CauseNoQuota},
		{"503 暂时不可用", 503, "Service temporarily unavailable", CauseUnavailable},
		{"502 暂时不可用", 502, "Upstream service temporarily unavailable", CauseUnavailable},
		{"过载", 503, "Our servers are currently overloaded. Please try again later.", CauseOverload},
		{"524 有原话", 524, "The origin web server did not return a complete response within the 120-second P", CauseTimeout},
		{"524 没有原话", 524, "", CauseTimeout},
		{"响应不完整", 502, "The origin web server returned an invalid or incomplete response to Cloudflare. ", CauseBadReply},
		{"HTTP/2 流失败", 502, "Upstream HTTP/2 stream failed", CauseStream},
		{"流被中断", 502, "Upstream response stream was interrupted", CauseStream},
		{"流失败", 502, "upstream stream failed", CauseStream},
		{"内容超长", 502, "Your input exceeds the context window of this model. Please adjust your input an", CauseTooLong},
		{"认不出的 502 还是按状态码", 502, "", "上游 502"},
	}
	for _, c := range cases {
		reason, counts := Classify(Upstream{Status: c.status, Message: c.msg})
		if reason != c.want || !counts {
			t.Errorf("%s：得到 (%q, %v)，应该是 (%q, true)", c.name, reason, counts, c.want)
		}
		if _, plain := Classify(Upstream{Status: c.status}); plain != counts {
			t.Errorf("%s：有原话和没原话算不算账号的问题不一样（%v / %v），认原因不能改变计数", c.name, counts, plain)
		}
	}
}

// 请求本身的问题和模型没配置（404）仍然不算账号的问题，原话再像也不改
func TestClassifyKeepsNonAccountProblems(t *testing.T) {
	cases := []struct {
		name   string
		status int
		msg    string
	}{
		{"不支持的参数", 400, "Unsupported parameter: enable_thinking"},
		{"schema 不合法", 400, "Invalid schema for function run"},
		{"模型没配置", 404, "Model gemini-4-neon is not configured for any group available to this request (r"},
	}
	for _, c := range cases {
		if reason, counts := Classify(Upstream{Status: c.status, Message: c.msg}); reason != "" || counts {
			t.Errorf("%s：得到 (%q, %v)，应该是 (\"\", false)", c.name, reason, counts)
		}
	}
}
