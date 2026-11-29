//go:build unit

package dispatch

import (
	"context"
	"errors"
	"testing"
)

// 分组页里的人工设定：只列这个分组、人设的权重（初始基线不列）；谁和为什么取自调整记录。

type recordRules struct {
	restoreRules
	recs []Record
	err  error
}

func (f *recordRules) ListRecords(context.Context, int64, int) ([]Record, error) {
	return f.recs, f.err
}

func manualState() *state {
	r1, r2 := int64(1), int64(2)
	return &state{cat: testCatalog(), rules: []Rule{
		{AccountID: 11, GroupID: 1, Model: "a", Weight: 2, Source: SourceManual, RecordID: &r2},
		{AccountID: 10, GroupID: 1, Model: "a", Weight: 0, Source: SourceManual, RecordID: &r1},
		{AccountID: 10, GroupID: 1, Model: "b", Weight: 0, Source: SourceMigrate},
		{AccountID: 10, GroupID: 2, Model: "a", Weight: 0, Source: SourceManual},
	}}
}

func TestManualRulesOfGroupAndSource(t *testing.T) {
	store := &recordRules{recs: []Record{
		{ID: 1, AccountID: 10, Operator: "ops@test", Note: "先停一下"},
		{ID: 2, AccountID: 10, Operator: "ops@test", Note: "原备注"},
	}}
	s := &Service{Rules: store}
	got := s.manualRulesOf(context.Background(), manualState(), 1)
	if len(got) != 2 {
		t.Fatalf("这个分组只有 2 条人工设定（初始基线和别的分组的不列）：%+v", got)
	}
	if got[0].AccountID != 10 || got[1].AccountID != 11 {
		t.Fatalf("按账号排序：%+v", got)
	}
	if got[0].Operator != "ops@test" || got[0].Note != "先停一下" {
		t.Errorf("谁和为什么取自调整记录：%+v", got[0])
	}
	if got[1].Note != "随 acc10 一起调整" {
		t.Errorf("连带调整的写明随谁一起调整：%q", got[1].Note)
	}
}

func TestManualRulesOfRecordsUnavailable(t *testing.T) {
	// 调整记录取不到时，设置本身照常列出，只是没有谁和为什么
	s := &Service{Rules: &recordRules{err: errors.New("db down")}}
	got := s.manualRulesOf(context.Background(), manualState(), 1)
	if len(got) != 2 {
		t.Fatalf("记录取不到时设置照常列出：%+v", got)
	}
	if got[0].Operator != "" || got[0].Note != "" {
		t.Errorf("没有记录就没有操作人和备注：%+v", got[0])
	}
}

func TestManualRulesOfEmpty(t *testing.T) {
	// 没接规则存储、没有任何设定时返回空数组（不是 nil），页面按「没有人工设定」显示
	got := (&Service{}).manualRulesOf(context.Background(), &state{cat: testCatalog()}, 1)
	if got == nil || len(got) != 0 {
		t.Fatalf("应该是空数组：%#v", got)
	}
}
