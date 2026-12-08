//go:build unit

package dispatch

import (
	"testing"
)

func TestLaneExistsInCatalog(t *testing.T) {
	// 线上目录里 Models 和 creds 是一致的（Models 是 model_mapping 的键），测试夹具也照这样造
	cat := &Catalog{
		Accounts: map[int64]*CatAccount{
			1: {ID: 1, Models: []string{"Claude-Opus-5-5", "claude-sonnet-5"}, // 原始大小写
				creds: map[string]any{"model_mapping": map[string]any{"Claude-Opus-5-5": "x", "claude-sonnet-5": "x"}}},
			2: {ID: 2, Models: []string{}}, // 没配映射，任意模型
			3: {ID: 3, Models: []string{"gpt-5"},
				creds: map[string]any{"model_mapping": map[string]any{"gpt-5": "x"}}},
		},
	}

	// 账号不存在
	if laneExistsInCatalog(cat, 99, "m") {
		t.Error("账号不存在应返回 false")
	}

	// 账号整体（model=""）
	if !laneExistsInCatalog(cat, 1, "") {
		t.Error("model 为空时只检查账号存在")
	}

	// 大小写不敏感：guard 内部 normModel 是 lowercase
	if !laneExistsInCatalog(cat, 1, "claude-opus-5-5") {
		t.Error("model lowercase 应命中 Claude-Opus-5-5")
	}
	if !laneExistsInCatalog(cat, 1, "CLAUDE-SONNET-5") {
		t.Error("model uppercase 应命中 claude-sonnet-5")
	}

	// 模型不在映射里
	if laneExistsInCatalog(cat, 1, "gpt-5") {
		t.Error("gpt-5 不在账号 1 的映射里，应返回 false")
	}
	if laneExistsInCatalog(cat, 3, "claude-opus-5-5") {
		t.Error("claude-opus-5-5 不在账号 3 的映射里，应返回 false")
	}

	// 没配映射的账号：任意模型都有效
	if !laneExistsInCatalog(cat, 2, "any-model-at-all") {
		t.Error("没配映射的账号应接受任意模型")
	}
}
