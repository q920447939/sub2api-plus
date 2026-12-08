//go:build unit

package dispatch

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// 新接入放量里的「久未升档」只是流量少、成功次数攒得慢，不出标签、不算需要处理；故障后的恢复期久未升档仍然要人看一眼
func TestGuardTagsSkipNewcomerRampStall(t *testing.T) {
	got := guardTagsOf([]runtime.Status{
		{AccountID: 1, Model: "m", Ramping: true, Stalled: true, Fresh: true, Tier: 1, Tiers: 4, TierCap: 0.01},
		{AccountID: 2, Model: "m", Ramping: true, Stalled: true, Tier: 2, Tiers: 4, TierCap: 0.05},
	}, map[int64][]GuardTag{}, nil)
	if len(got[1]) != 0 {
		t.Fatalf("新接入放量不是故障，不该出久未升档的标签：%+v", got[1])
	}
	if len(got[2]) != 1 || got[2][0].Kind != "stalled" {
		t.Fatalf("故障后的恢复期久未升档仍要提示：%+v", got[2])
	}
	var r AccountRow
	attend(&r, got[1], time.Time{})
	if r.Needs {
		t.Fatalf("放量中的新账号不该计入需要处理：%+v", r)
	}
}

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
