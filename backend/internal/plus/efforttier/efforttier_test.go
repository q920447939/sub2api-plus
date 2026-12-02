//go:build unit

package efforttier

import "testing"

var vm2apiKnown = []string{
	"ag-claude-opus-5-5-high", "ag-claude-opus-5-5-low", "ag-claude-opus-5-5-medium",
	"ag-claude-sonnet-5-5-high", "ag-claude-sonnet-5-5-low", "ag-claude-sonnet-5-5-medium",
	"gemini-4-neon-high", "gemini-4-neon-low", "gemini-4-neon-medium", "gemini-4-neon-xhigh",
	"claude-opus-5-5", "claude-sonnet-5-5", // 管理员配的映射来源
}

func TestResolve(t *testing.T) {
	cases := []struct {
		name, requested, mapped, body, want string
	}{
		{"opus 没写等级 → 官方默认 medium", "claude-opus-5-5", "ag-claude-opus-5-5", `{"model":"x"}`, "ag-claude-opus-5-5-medium"},
		{"sonnet 没写等级 → 官方默认 high", "claude-sonnet-5-5", "ag-claude-sonnet-5-5", `{}`, "ag-claude-sonnet-5-5-high"},
		{"adaptive 无 effort 也按默认", "claude-opus-5-5", "ag-claude-opus-5-5", `{"thinking":{"type":"adaptive"}}`, "ag-claude-opus-5-5-medium"},
		{"Anthropic effort low", "claude-opus-5-5", "ag-claude-opus-5-5", `{"output_config":{"effort":"low"}}`, "ag-claude-opus-5-5-low"},
		{"Anthropic effort high", "claude-opus-5-5", "ag-claude-opus-5-5", `{"thinking":{"type":"adaptive"},"output_config":{"effort":"high"}}`, "ag-claude-opus-5-5-high"},
		{"xhigh 没有 → 最近的 high", "claude-opus-5-5", "ag-claude-opus-5-5", `{"output_config":{"effort":"xhigh"}}`, "ag-claude-opus-5-5-high"},
		{"max 没有 → high", "claude-opus-5-5", "ag-claude-opus-5-5", `{"output_config":{"effort":"max"}}`, "ag-claude-opus-5-5-high"},
		{"minimal 没有 → low", "claude-opus-5-5", "ag-claude-opus-5-5", `{"reasoning_effort":"minimal"}`, "ag-claude-opus-5-5-low"},
		{"between_tools = 关闭 → 最低", "claude-sonnet-5-5", "ag-claude-sonnet-5-5", `{"thinking":{"type":"between_tools"}}`, "ag-claude-sonnet-5-5-low"},
		{"disabled = 关闭 → 最低", "claude-sonnet-5-5", "ag-claude-sonnet-5-5", `{"thinking":{"type":"disabled"}}`, "ag-claude-sonnet-5-5-low"},
		{"budget 20000 → high", "claude-sonnet-5-5", "ag-claude-sonnet-5-5", `{"thinking":{"type":"enabled","budget_tokens":20000}}`, "ag-claude-sonnet-5-5-high"},
		{"budget 3000 → low", "claude-sonnet-5-5", "ag-claude-sonnet-5-5", `{"thinking":{"type":"enabled","budget_tokens":3000}}`, "ag-claude-sonnet-5-5-low"},
		{"OpenAI chat reasoning_effort", "claude-opus-5-5", "ag-claude-opus-5-5", `{"reasoning_effort":"high"}`, "ag-claude-opus-5-5-high"},
		{"OpenAI chat none = 关闭", "claude-opus-5-5", "ag-claude-opus-5-5", `{"reasoning_effort":"none"}`, "ag-claude-opus-5-5-low"},
		{"OpenAI responses reasoning.effort", "claude-opus-5-5", "ag-claude-opus-5-5", `{"reasoning":{"effort":"medium"}}`, "ag-claude-opus-5-5-medium"},
		{"Gemini thinkingLevel", "gemini-4-neon", "gemini-4-neon", `{"generationConfig":{"thinkingConfig":{"thinkingLevel":"HIGH"}}}`, "gemini-4-neon-high"},
		{"Gemini xhigh 有就用", "gemini-4-neon", "gemini-4-neon", `{"reasoning_effort":"xhigh"}`, "gemini-4-neon-xhigh"},
		{"已带档位的名字不动", "ag-claude-opus-5-5-low", "ag-claude-opus-5-5-low", `{"output_config":{"effort":"high"}}`, "ag-claude-opus-5-5-low"},
		{"上游本身有这个名字不动", "claude-opus-5-5", "claude-opus-5-5", `{"output_config":{"effort":"high"}}`, "claude-opus-5-5"},
		{"没有变体不动", "gpt-5.5", "gpt-5.5", `{"reasoning_effort":"high"}`, "gpt-5.5"},
		{"无效 JSON 按默认", "claude-opus-5-5", "ag-claude-opus-5-5", `not json`, "ag-claude-opus-5-5-medium"},
		{"大小写不敏感，返回已知名字原样", "claude-opus-5-5", "AG-Claude-Opus-5-5", `{"output_config":{"effort":"LOW"}}`, "ag-claude-opus-5-5-low"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Resolve(tc.requested, tc.mapped, vm2apiKnown, []byte(tc.body))
			if got.Model != tc.want {
				t.Fatalf("got %q (requested=%q applied=%q), want %q", got.Model, got.Requested, got.Applied, tc.want)
			}
			if got.Changed != (tc.want != tc.mapped) {
				t.Fatalf("Changed=%v, want %v", got.Changed, tc.want != tc.mapped)
			}
		})
	}
}

func TestNearestTieTakesHigher(t *testing.T) {
	v := map[string]string{"low": "m-low", "high": "m-high"}
	if got := nearest("medium", v); got != "m-high" {
		t.Fatalf("got %q, want m-high", got)
	}
}

func TestDefaultLevel(t *testing.T) {
	for model, want := range map[string]string{
		"claude-opus-5-5":   "medium",
		"claude-haiku-5-5":  "medium",
		"claude-sonnet-5-5": "high",
		"claude-fable-5-2":  "high",
		"gemini-4-neon":     "high",
	} {
		if got := DefaultLevel(model); got != want {
			t.Errorf("%s: got %s want %s", model, got, want)
		}
	}
}
