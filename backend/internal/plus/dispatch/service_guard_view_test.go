//go:build unit

package dispatch

import (
	"testing"
	"time"
)

func TestGuardOfHidesTagsForLockedAccount(t *testing.T) {
	tags := []GuardTag{{Model: "m", Kind: "avoid"}, {Model: "m", Kind: "stalled"}}
	st := &state{
		guard: map[int64][]GuardTag{7: tags, 8: tags},
		locks: map[int64]time.Time{7: time.Now().Add(time.Hour)},
	}
	if got := st.guardOf(7); len(got) != 0 {
		t.Fatalf("锁定的账号不显示故障保护标签：%+v", got)
	}
	if got := st.guardOf(8); len(got) != 2 {
		t.Fatalf("没锁定的账号照常显示：%+v", got)
	}
	if got := (&state{}).guardOf(9); len(got) != 0 {
		t.Fatalf("什么都没有时不能 panic，也没有标签：%+v", got)
	}

	// 锁定的账号不会因为故障保护状态而亮「需要处理」
	var r AccountRow
	attend(&r, st.guardOf(7), time.Time{})
	if r.Needs || r.Guard == nil || len(r.Guard) != 0 {
		t.Fatalf("锁定账号的行不该因故障保护亮起，Guard 应是空数组：%+v", r)
	}
}
