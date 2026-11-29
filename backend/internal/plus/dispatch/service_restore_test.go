//go:build unit

package dispatch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// 撤销设定（Restore）：人工设定可以撤销；切换时按近 7 天占比生成的初始基线不能撤销。
// 用预置好的快照和内存里的假存储，不碰数据库。

type restoreConfig struct{}

func (restoreConfig) LoadConfig(context.Context) (Config, int64, error) { return Config{}, 0, nil }

func (restoreConfig) SaveConfig(context.Context, Config, int64) (int64, error) { return 0, nil }

// restoreRules 内存里的规则存储；没覆盖的方法嵌入接口，被调到会直接 panic，说明测试漏了依赖
type restoreRules struct {
	RuleStore
	rules   []Rule
	applied []Record
}

func (f *restoreRules) ListRules(context.Context) ([]Rule, error) {
	return append([]Rule(nil), f.rules...), nil
}

func (f *restoreRules) ApplyRecord(_ context.Context, rec Record, _ []ruleKey, next []Rule, _ int64) (int64, error) {
	f.applied = append(f.applied, rec)
	f.rules = next
	return int64(len(f.applied)), nil
}

type restoreAudit struct {
	AuditStore
	entries []AuditEntry
}

func (f *restoreAudit) AddAudit(_ context.Context, e AuditEntry) error {
	f.entries = append(f.entries, e)
	return nil
}

func (f *restoreAudit) OperatorEmail(context.Context, int64) string { return "" }

func restoreService(rules ...Rule) (*Service, *restoreRules, *restoreAudit) {
	now := time.Now()
	rs, au := &restoreRules{rules: rules}, &restoreAudit{}
	return &Service{
		Config:  restoreConfig{},
		Snap:    &Snapshotter{last: &Snapshot{At: now, Catalog: testCatalog(), Traffic: testTraffic(now)}},
		Detect:  &DetectionLoader{last: &Detection{}, at: now},
		Rules:   rs,
		AuditDB: au,
	}, rs, au
}

var restoreActor = Actor{Email: "ops@test"}

func TestRestoreRefusesMigrateBaseline(t *testing.T) {
	s, rs, au := restoreService(Rule{AccountID: 10, GroupID: 1, Model: "a", Weight: 3, Source: SourceMigrate})
	err := s.Restore(context.Background(), 10, 1, "a", restoreActor)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("初始基线应该被拒绝（ErrConflict），实际：%v", err)
	}
	if !strings.Contains(err.Error(), "初始基线") {
		t.Fatalf("提示里应该写明这是初始基线：%v", err)
	}
	if len(rs.applied) != 0 || len(rs.rules) != 1 || len(au.entries) != 0 {
		t.Fatalf("被拒绝时不能写记录、不能动规则、不能记操作日志：applied=%d rules=%d audit=%d", len(rs.applied), len(rs.rules), len(au.entries))
	}
}

func TestRestoreManualRule(t *testing.T) {
	s, rs, au := restoreService(Rule{AccountID: 10, GroupID: 1, Model: "a", Weight: 0, Source: SourceManual})
	if err := s.Restore(context.Background(), 10, 1, "a", restoreActor); err != nil {
		t.Fatalf("人工设定应该能撤销：%v", err)
	}
	if len(rs.rules) != 0 {
		t.Fatalf("撤销后规则应该去掉：%+v", rs.rules)
	}
	if len(rs.applied) != 1 || rs.applied[0].Kind != "restore" || rs.applied[0].Note != "撤销设定" {
		t.Fatalf("应该写一条「撤销设定」记录：%+v", rs.applied)
	}
	if len(au.entries) != 1 {
		t.Fatalf("应该记一条操作日志：%d", len(au.entries))
	}
}

func TestRestoreKeepsOtherRules(t *testing.T) {
	// 撤销只动自己这一条：同分组别的账号的初始基线原样保留
	s, rs, _ := restoreService(
		Rule{AccountID: 10, GroupID: 1, Model: "a", Weight: 0, Source: SourceManual},
		Rule{AccountID: 11, GroupID: 1, Model: "a", Weight: 2, Source: SourceMigrate},
	)
	if err := s.Restore(context.Background(), 10, 1, "a", restoreActor); err != nil {
		t.Fatal(err)
	}
	if len(rs.rules) != 1 || rs.rules[0].AccountID != 11 || rs.rules[0].Source != SourceMigrate {
		t.Fatalf("账号 11 的初始基线应该还在：%+v", rs.rules)
	}
}

func TestRestoreMissingRule(t *testing.T) {
	s, rs, _ := restoreService()
	if err := s.Restore(context.Background(), 10, 1, "a", restoreActor); !errors.Is(err, ErrNotFound) {
		t.Fatalf("没有这条设置应该返回 ErrNotFound：%v", err)
	}
	if len(rs.applied) != 0 {
		t.Fatalf("不能写记录：%+v", rs.applied)
	}
}
