//go:build unit

package dispatch

import (
	"testing"
	"time"
)

func TestAttendCountsOnlyStatesThatNeedAPerson(t *testing.T) {
	var r AccountRow
	attend(&r, []GuardTag{{Model: "m", Kind: "avoid"}}, time.Time{})
	if r.Needs || len(r.Guard) != 1 {
		t.Fatalf("暂停分配几分钟就过去，不该算需要处理：%+v", r)
	}
	for _, k := range []string{"stalled", "escalate"} {
		r = AccountRow{}
		attend(&r, []GuardTag{{Model: "m", Kind: k}}, time.Time{})
		if !r.Needs {
			t.Fatalf("%s 要人处理：%+v", k, r)
		}
	}
}

func TestAttendWithoutTagsKeepsGuardEmptyNotNil(t *testing.T) {
	r := AccountRow{Needs: true}
	attend(&r, nil, time.Time{})
	if r.Guard == nil || len(r.Guard) != 0 || !r.Needs || r.SnoozeUntil != nil {
		t.Fatalf("没有故障保护状态时 guard 应是空数组，已有的需要处理不能被清掉：%+v", r)
	}
}

func TestAttendSnoozeSilencesUntilExpiry(t *testing.T) {
	until := time.Now().Add(time.Hour)
	r := AccountRow{Needs: true}
	attend(&r, []GuardTag{{Model: "m", Kind: "escalate"}}, until)
	if r.Needs || r.SnoozeUntil == nil || !r.SnoozeUntil.Equal(until) || len(r.Guard) != 1 {
		t.Fatalf("「已知」期间不再亮需要处理，但状态标签还在：%+v", r)
	}
}
