//go:build unit

package dispatch

import (
	"testing"
	"time"
)

func TestLockMap(t *testing.T) {
	u := time.Now().Add(time.Hour)
	m := lockMap([]AccountLock{{AccountID: 3, Until: u}, {AccountID: 5, Until: u.Add(time.Hour)}})
	if len(m) != 2 || !m[3].Equal(u) || !m[5].Equal(u.Add(time.Hour)) {
		t.Fatalf("账号 → 锁到什么时候：%+v", m)
	}
	if e := lockMap(nil); e == nil || len(e) != 0 {
		t.Fatalf("没有锁时应该是空表，不是 nil：%+v", e)
	}
}
