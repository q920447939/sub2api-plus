//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// 账号形态与生产接 vm2api 的一致：白名单是「同步上游模型」拉进来的 ag-* 档位名，
// 外加管理员配的官方名 → 不带档位的 ag 名。
func vm2apiLikeAccount(accountType string) *Account {
	return &Account{
		ID:       1,
		Name:     "vm2api",
		Platform: PlatformAnthropic,
		Type:     accountType,
		Credentials: map[string]any{
			"model_mapping": map[string]any{
				"ag-claude-opus-5-5-high":   "ag-claude-opus-5-5-high",
				"ag-claude-opus-5-5-medium": "ag-claude-opus-5-5-medium",
				"ag-claude-opus-5-5-low":    "ag-claude-opus-5-5-low",
				"gemini-4-neon-high":        "gemini-4-neon-high",
				"claude-opus-5-5":           "ag-claude-opus-5-5",
			},
		},
	}
}

func TestPlusEffortTierModel(t *testing.T) {
	acc := vm2apiLikeAccount(AccountTypeAPIKey)
	mapped := acc.GetMappedModel("claude-opus-5-5")
	require.Equal(t, "ag-claude-opus-5-5", mapped)

	require.Equal(t, "ag-claude-opus-5-5-low",
		plusEffortTierModel(acc, "claude-opus-5-5", []byte(`{"output_config":{"effort":"low"}}`), mapped))
	require.Equal(t, "ag-claude-opus-5-5-high",
		plusEffortTierModel(acc, "claude-opus-5-5", []byte(`{"output_config":{"effort":"max"}}`), mapped))
	require.Equal(t, "ag-claude-opus-5-5-medium",
		plusEffortTierModel(acc, "claude-opus-5-5", []byte(`{"messages":[]}`), mapped), "无等级按官方默认 medium")
	require.Equal(t, "ag-claude-opus-5-5-high",
		plusEffortTierModel(acc, "claude-opus-5-5", []byte(`{"reasoning_effort":"high"}`), mapped), "OpenAI 入口")

	// 直接请求已知的档位名：原样
	require.Equal(t, "ag-claude-opus-5-5-low",
		plusEffortTierModel(acc, "ag-claude-opus-5-5-low", []byte(`{"output_config":{"effort":"high"}}`), "ag-claude-opus-5-5-low"))
}

func TestPlusEffortTierModelOnlyAPIKey(t *testing.T) {
	acc := vm2apiLikeAccount(AccountTypeOAuth)
	require.Equal(t, "ag-claude-opus-5-5",
		plusEffortTierModel(acc, "claude-opus-5-5", []byte(`{"output_config":{"effort":"low"}}`), "ag-claude-opus-5-5"))
}

func TestPlusEffortTierModelNoMappingUnchanged(t *testing.T) {
	acc := &Account{Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
	require.Equal(t, "claude-opus-5-5",
		plusEffortTierModel(acc, "claude-opus-5-5", []byte(`{"output_config":{"effort":"low"}}`), "claude-opus-5-5"))
}
