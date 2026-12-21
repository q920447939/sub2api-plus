//go:build unit

package dispatch

import (
	"testing"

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
	attend(&r, got[1])
	if r.Needs {
		t.Fatalf("放量中的新账号不该计入需要处理：%+v", r)
	}
}

func TestNeedsOnlyActiveIncidents(t *testing.T) {
	rows := []AccountRow{{ID: 1}, {ID: 2}}
	attend(&rows[0], []GuardTag{{Kind: "escalate"}})
	ms := []IncidentMember{{AccountID: 1}}
	items := []Incident{{ID: 1, Status: knownStatus, Priority: "P0", Members: ms}, {ID: 2, Status: openStatus, Priority: "P3", Members: ms}, {ID: 3, Status: verifyStatus, Priority: "P1", Members: ms}}
	attachIncidents(rows, items)
	if rows[0].Needs || len(rows[0].Incidents) != 3 {
		t.Fatal(rows)
	}
	attachIncidents(rows, append(items, Incident{ID: 4, Status: openStatus, Priority: "P1", Members: ms}))
	if !rows[0].Needs || rows[1].Needs {
		t.Fatal(rows)
	}
}
