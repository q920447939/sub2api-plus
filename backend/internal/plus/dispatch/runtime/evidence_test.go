//go:build unit

package runtime

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// 判断用的证据：统计窗口里请求不够，就往前多看一会儿凑够，最长看 EvidenceMaxSeconds。

func TestEvidenceWidensForSlowAccounts(t *testing.T) {
	g, now, evs := newGuard(t)
	// 每 40 秒一个请求、全部失败：任何一个 2 分钟的窗口里都只有 3 个，攒不够 5 次
	for i := 0; i < 5; i++ {
		record(g, 1, 0, 1)
		*now = now.Add(40 * time.Second)
	}
	if len(*evs) != 1 || (*evs)[0].Kind != EventReduce || (*evs)[0].Attempts != 5 || (*evs)[0].Failures != 5 {
		t.Fatalf("小流量账号应该往前多看一会儿凑够证据，压到最低：%+v", *evs)
	}
	if e := entry(planOf(g, 1, 2, 3), 1); e.Gate != alloc.Open || !near(e.Cap, 0.01) {
		t.Fatalf("份额上限应压到最低：%+v", e)
	}
}

func TestEvidenceIgnoresOldAttempts(t *testing.T) {
	g, now, evs := newGuard(t)
	record(g, 1, 0, 4)               // 4 次失败，不到 5 次，没动静
	*now = now.Add(11 * time.Minute) // 超过最长回看（10 分钟）
	record(g, 1, 0, 1)
	if len(*evs) != 0 {
		t.Fatalf("太久以前的请求不算证据：%+v", *evs)
	}
	if e := entry(planOf(g, 1, 2, 3), 1); !near(e.Cap, 1) {
		t.Fatalf("不该压：%+v", e)
	}
}

func TestConfigNormalizeEvidence(t *testing.T) {
	var c Config
	c.Normalize()
	if c.EvidenceSamples != 20 || c.EvidenceMaxSeconds != 600 || c.RampStallMinutes != 120 {
		t.Fatalf("零值配置应换成默认值：%+v", c)
	}
	c = Config{MinSamples: 8, EvidenceSamples: 3, WindowSeconds: 300, EvidenceMaxSeconds: 100}
	c.Normalize()
	if c.EvidenceSamples != 8 || c.EvidenceMaxSeconds < c.WindowSeconds {
		t.Fatalf("证据条数不能少于最少请求数，最长回看不能短于统计窗口：%+v", c)
	}
}
