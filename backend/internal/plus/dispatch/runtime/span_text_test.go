//go:build unit

package runtime

import "testing"

func TestLookText(t *testing.T) {
	cases := []struct {
		buckets, fallback int
		want              string
	}{
		{12, 120, "2 分钟"},
		{60, 120, "10 分钟"},
		{3, 120, "30 秒"},
		{0, 90, "90 秒"},
	}
	for _, c := range cases {
		if got := lookText(c.buckets, c.fallback); got != c.want {
			t.Fatalf("lookText(%d, %d) = %q, want %q", c.buckets, c.fallback, got, c.want)
		}
	}
}
