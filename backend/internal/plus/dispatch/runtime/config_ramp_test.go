//go:build unit

package runtime

import (
	"slices"
	"testing"
)

func TestConfigNormalizeRampAndShare(t *testing.T) {
	var c Config
	c.Normalize()
	d := DefaultConfig()
	if !slices.Equal(c.RampSteps, d.RampSteps) || c.MinShare != 0.01 || c.DeadZone != 0.1 {
		t.Fatalf("零值配置应换成默认值：%+v", c)
	}
	c = Config{RampSteps: []float64{0.5, 0.05, 0.05, 2, -1}, MinShare: 0.02, DeadZone: 0.2}
	c.Normalize()
	if !slices.Equal(c.RampSteps, []float64{0.05, 0.5}) || c.MinShare != 0.02 || c.DeadZone != 0.2 {
		t.Fatalf("档位应去掉不合法的、升序去重：%+v", c)
	}
}

func TestConfigEqualCoversRampSteps(t *testing.T) {
	a := DefaultConfig()
	b := a
	b.RampSteps = []float64{0.02, 0.3}
	if a.Equal(b) {
		t.Fatal("档位不同应该不相等")
	}
	b.RampSteps = append([]float64(nil), a.RampSteps...)
	if !a.Equal(b) {
		t.Fatal("档位相同应该相等")
	}
}

func TestMedianWithout(t *testing.T) {
	s := []float64{0.1, 0.2, 0.9}
	for _, c := range []struct {
		pos  int
		want float64
	}{{0, 0.55}, {1, 0.5}, {2, 0.15}} {
		if got := medianWithout(s, c.pos); !near(got, c.want) {
			t.Errorf("去掉第 %d 个：得到 %v，应该是 %v", c.pos, got, c.want)
		}
	}
	if got := medianWithout([]float64{0.4}, 0); got != 0 {
		t.Errorf("没有其他账号时应为 0，得到 %v", got)
	}
	if got := medianWithout([]float64{0.3, 0.7}, 0); !near(got, 0.7) {
		t.Errorf("只剩一个时就是它自己：得到 %v", got)
	}
}
