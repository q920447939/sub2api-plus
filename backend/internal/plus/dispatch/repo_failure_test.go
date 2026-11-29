//go:build unit

package dispatch

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// 请求本身的问题不是账号的原因：线上近 24 小时有 581 次「Unsupported parameter: enable_thinking」的 400，
// 不能让它盖住「上游余额不足」这样真正的原因；只有请求问题的账号，不应该有失败原因
func TestSummarizeFailuresSkipsRequestProblems(t *testing.T) {
	got := summarizeFailures([]failureRow{
		{Account: 7, Status: 400, Message: "Unsupported parameter: enable_thinking", N: 581},
		{Account: 7, Status: 400, Message: "Invalid schema for function 'run'", N: 40},
		{Account: 7, Status: 403, Message: "Insufficient account balance", N: 5},
		{Account: 8, Status: 400, Message: "Unsupported parameter: enable_thinking", N: 30},
	})
	top, ok := got[7]
	if !ok || top.Reason != runtime.CauseNoBalance || top.Count != 5 || top.Total != 5 {
		t.Errorf("账号 7 应该是 5 次「%s」、一共 5 条，得到 %+v", runtime.CauseNoBalance, top)
	}
	if v, ok := got[8]; ok {
		t.Errorf("账号 8 只有请求本身的 400，不应该有失败原因，得到 %+v", v)
	}
}
