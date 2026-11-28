//go:build unit

package hook

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

func TestPausedIgnoresAvoiderWhenAccountLocked(t *testing.T) {
	e := New(fakeAvoider{avoiding: map[int64]bool{7: true}})
	e.SetEnabled(true)
	if !e.Paused(1, "m", 7) {
		t.Fatal("没锁时故障保护暂停的账号，老会话要换号")
	}
	e.ReplaceAll(nil, map[int64]time.Time{7: time.Now().Add(time.Hour)})
	if e.Paused(1, "m", 7) {
		t.Fatal("账号被人工锁定，系统不动它，老会话不该因为故障保护而换号")
	}
	e.ReplaceAll(nil, map[int64]time.Time{7: time.Now().Add(-time.Minute)})
	if !e.Paused(1, "m", 7) {
		t.Fatal("锁定到期后恢复")
	}
}

func TestHumanPauseBeatsAccountLock(t *testing.T) {
	e := New()
	e.SetEnabled(true)
	e.ReplaceAll([]alloc.BaseRule{{GroupID: 1, AccountID: 8, Weight: 0}}, map[int64]time.Time{8: time.Now().Add(time.Hour)})
	if !e.Paused(1, "m", 8) {
		t.Fatal("人工暂停不受锁定影响，锁定只管系统层")
	}
}
