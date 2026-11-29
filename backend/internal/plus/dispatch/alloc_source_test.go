//go:build unit

package dispatch

import "testing"

func TestBaseSource(t *testing.T) {
	rules := []Rule{
		{AccountID: 1, GroupID: 10, Model: "", Weight: 2, Source: SourceMigrate},
		{AccountID: 1, GroupID: 10, Model: "m", Weight: 0, Source: SourceManual},
	}
	cases := []struct {
		name      string
		accountID int64
		groupID   int64
		model     string
		want      string
	}{
		{"模型上的设置优先", 1, 10, "m", SourceManual},
		{"没有模型设置，用全部模型的", 1, 10, "other", SourceMigrate},
		{"这个账号没设", 2, 10, "m", ""},
		{"别的分组不算", 1, 11, "m", ""},
	}
	for _, c := range cases {
		if got := baseSource(rules, c.groupID, c.model, c.accountID); got != c.want {
			t.Errorf("%s：得到 %q，应该是 %q", c.name, got, c.want)
		}
	}
}
