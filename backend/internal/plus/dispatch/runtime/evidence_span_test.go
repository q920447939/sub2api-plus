//go:build unit

package runtime

import "testing"

// 页面上要写清楚「次数是往前看了多久得到的」：请求多的账号就是统计窗口，请求少的账号会一直往前看到最长回看
func TestSnapshotReportsHowFarBackTheEvidenceLooked(t *testing.T) {
	g := New()
	cfg := g.Config()
	for i := 0; i < cfg.EvidenceSamples+5; i++ {
		g.Record(1, "dense", false, "")
	}
	g.Record(2, "sparse", false, "")
	g.Record(2, "sparse", true, "上游 503")

	span := map[string]int{}
	for _, s := range g.Snapshot() {
		span[s.Model] = s.SpanSeconds
	}
	if span["dense"] != cfg.WindowSeconds {
		t.Fatalf("请求够多时只看统计窗口 %d 秒：%v", cfg.WindowSeconds, span)
	}
	if span["sparse"] != cfg.EvidenceMaxSeconds {
		t.Fatalf("请求太少一直凑不够，要写成最长回看 %d 秒：%v", cfg.EvidenceMaxSeconds, span)
	}
}
