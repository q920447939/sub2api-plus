//go:build unit

package hook

import (
	"testing"
	"time"
)

func TestEngineAccountLocked(t *testing.T) {
	e := New()
	e.ReplaceAll(nil, map[int64]time.Time{5: time.Now().Add(time.Hour)})
	if !e.AccountLocked(5) {
		t.Fatal("账号 5 锁到一小时后，应该是锁定")
	}
	if e.AccountLocked(7) {
		t.Fatal("账号 7 没锁")
	}
}
