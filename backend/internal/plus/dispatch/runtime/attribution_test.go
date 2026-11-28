//go:build unit

package runtime

import "testing"

func TestAttribution(t *testing.T) {
	cases := []struct {
		name string
		a    Attribution
		u    Upstream
		want bool
	}{
		{"默认：403 算", Attribution{}, Upstream{Status: 403}, true},
		{"默认：404 不算", Attribution{}, Upstream{Status: 404}, false},
		{"把 403 写进不算的名单", Attribution{IgnoreStatuses: []int{403}}, Upstream{Status: 403}, false},
		{"把 404 写进要算的名单", Attribution{CountStatuses: []int{404}}, Upstream{Status: 404}, true},
		{"两张名单都写了，以不算为准", Attribution{IgnoreStatuses: []int{404}, CountStatuses: []int{404}}, Upstream{Status: 404}, false},
		{"连不上不受名单影响", Attribution{IgnoreStatuses: []int{403}}, Upstream{Status: 0}, true},
		{"首字超时永远算", Attribution{IgnoreStatuses: []int{504}}, Upstream{Kind: "first_output_timeout", Status: 504}, true},
		{"上游标成和账号无关的永远不算", Attribution{CountStatuses: []int{400}}, Upstream{Status: 400, Scope: "request"}, false},
	}
	for _, c := range cases {
		if _, got := c.a.Classify(c.u); got != c.want {
			t.Errorf("%s：得到 %v，应该是 %v", c.name, got, c.want)
		}
	}
}

func TestConfigNormalizeAttributionAndWindow(t *testing.T) {
	c := Config{Attribution: Attribution{IgnoreStatuses: []int{403, 99, 403, 600, 401}}}
	c.Normalize()
	if got := c.Attribution.IgnoreStatuses; len(got) != 2 || got[0] != 401 || got[1] != 403 {
		t.Fatalf("名单应去掉不合法的、去重、排序，得到 %v", got)
	}
	if c.Attribution.CountStatuses == nil {
		t.Fatal("空名单应是空数组，不是 null")
	}
	if c.EscalateMinutes != 60 {
		t.Fatalf("没填的时间窗应是默认 60 分钟，得到 %d", c.EscalateMinutes)
	}
	c.EscalateMinutes = 99999
	c.Normalize()
	if c.EscalateMinutes != maxEscalateMinutes {
		t.Fatalf("时间窗应被限制在 %d 分钟以内，得到 %d", maxEscalateMinutes, c.EscalateMinutes)
	}
}
