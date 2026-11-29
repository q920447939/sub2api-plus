//go:build unit

package dispatch

import (
	"context"
	"strings"
	"testing"
)

// 账号管理列表上的小标签：人工设成权重 0 的线路叫「零权重」，不再叫「暂停」（「暂停分配」只指故障保护）；
// 切换时按近 7 天占比写的初始基线不算调过；「权重设置生效」关着时不显示。

type badgeConfig struct{ apply bool }

func (c badgeConfig) LoadConfig(context.Context) (Config, int64, error) {
	return Config{Apply: c.apply}, 0, nil
}

func (badgeConfig) SaveConfig(context.Context, Config, int64) (int64, error) { return 0, nil }

func badgeService(apply bool, rules ...Rule) *Service {
	return &Service{Config: badgeConfig{apply: apply}, Rules: &restoreRules{rules: rules}}
}

func TestBadgesWording(t *testing.T) {
	s := badgeService(true,
		Rule{AccountID: 10, GroupID: 1, Model: "a", Weight: 0, Source: SourceManual},
		Rule{AccountID: 11, GroupID: 1, Model: "a", Weight: 2, Source: SourceManual},
		Rule{AccountID: 12, GroupID: 1, Model: "a", Weight: 0, Source: SourceMigrate},
		Rule{AccountID: 13, GroupID: 1, Model: "a", Weight: 0, Source: SourceManual},
		Rule{AccountID: 13, GroupID: 1, Model: "b", Weight: 2, Source: SourceManual},
	)
	got, err := s.Badges(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got[10] != "部分线路零权重" {
		t.Errorf("人工设成权重 0 应该写「部分线路零权重」：%q", got[10])
	}
	if got[11] != "已调权重" {
		t.Errorf("调过权重应该写「已调权重」：%q", got[11])
	}
	if v, has := got[12]; has {
		t.Errorf("初始基线不算调过，不该有标签：%q", v)
	}
	if got[13] != "部分线路零权重" {
		t.Errorf("零权重和调过权重都有时，写零权重：%q", got[13])
	}
	for id, v := range got {
		if strings.Contains(v, "暂停") {
			t.Errorf("账号 %d 的标签不能再写「暂停」：%q", id, v)
		}
	}
}

func TestBadgesApplyOff(t *testing.T) {
	s := badgeService(false, Rule{AccountID: 10, GroupID: 1, Model: "a", Weight: 0, Source: SourceManual})
	got, err := s.Badges(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("权重设置没生效时不显示标签：%+v", got)
	}
}
