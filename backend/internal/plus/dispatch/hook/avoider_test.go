//go:build unit

package hook

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// fakeAvoider 只回答「谁在暂停分配」的系统层
type fakeAvoider struct{ avoiding map[int64]bool }

func (fakeAvoider) Name() string { return "fake" }

func (fakeAvoider) Apply(alloc.Lane, []alloc.Entry, *alloc.Notes) {}

func (f fakeAvoider) Avoiding(id int64, _ string) bool { return f.avoiding[id] }

func TestPausedAlsoAsksAvoider(t *testing.T) {
	e := New(fakeAvoider{avoiding: map[int64]bool{7: true}})
	if e.Paused(1, "m", 7) {
		t.Fatal("总开关关着时不该暂停")
	}
	e.SetEnabled(true)
	if !e.Paused(1, "m", 7) {
		t.Fatal("故障保护正在暂停分配的账号，老会话要换号")
	}
	if e.Paused(1, "m", 8) {
		t.Fatal("没在暂停的账号不受影响")
	}
	// 人工暂停照旧
	e.Replace([]alloc.BaseRule{{GroupID: 1, AccountID: 8, Weight: 0}})
	if !e.Paused(1, "m", 8) {
		t.Fatal("人工暂停应该返回 true")
	}
	// 人工锁定期间系统层不起作用
	e.Replace([]alloc.BaseRule{{GroupID: 1, AccountID: 7, Weight: 1, LockedUntil: time.Now().Add(time.Hour)}})
	if e.Paused(1, "m", 7) {
		t.Fatal("锁定的账号系统不动，不该因为故障保护暂停而换号")
	}
}
