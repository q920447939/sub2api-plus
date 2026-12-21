//go:build unit

package opshub

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch"
	"github.com/gin-gonic/gin"
)

func TestBuildIncidentSnapshots_FieldsAndMemberNames(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	first := now.Add(-90 * time.Minute)
	lastBad := now.Add(-2 * time.Minute)
	joined := first
	released := now.Add(-30 * time.Minute)
	ack := now.Add(-20 * time.Minute)
	snooze := now.Add(4 * time.Hour)
	quiet := now.Add(-10 * time.Minute)
	balance := 3.5
	hours := 1.25
	readingAt := now.Add(-3 * time.Minute)

	x := dispatch.Incident{
		IncidentKey: dispatch.IncidentKey{Type: "BALANCE_LOW", Scope: "site", Key: "https://upstream.example"},
		ID:          42, Version: 7, Platform: "anthropic", Status: "snoozed", Priority: "P1", Result: "abnormal",
		FirstAt: first, LastBadAt: lastBad, ObservedAt: now, QuietSince: &quiet,
		SnoozeUntil: &snooze, AcknowledgedAt: &ack, AcknowledgedBy: 9, AcknowledgedName: "ops-alice",
		RecurrenceOf: 17, CauseID: 18, Reason: "should-not-leak-for-active",
		Evidence: dispatch.IncidentEvidence{
			SourceAt: readingAt, ReadingAt: &readingAt, Proxied: true, Blocked: true,
			Balance: &balance, HoursLeft: &hours, ReadingStatus: "ok", DayOK: 120, DayFail: 4,
			Basis: "billing", LastFailure: lastBad, Window: "15m", LatestOK: lastBad, Latest: readingAt,
			Reason: "low_balance", Reduced: true, GroupID: 12, Model: "claude-opus-5-5", PlanID: 3, Interval: 15, Count: 2,
		},
		Members: []dispatch.IncidentMember{
			{AccountID: 2, Platform: "anthropic", Priority: "P2", Result: "normal", JoinedAt: first, AffectedAt: first, ReleasedAt: &released, ReleaseReason: "verified"},
			{AccountID: 1, Platform: "anthropic", Priority: "P1", Result: "abnormal", JoinedAt: joined, AffectedAt: joined,
				Evidence: dispatch.IncidentEvidence{Balance: &balance, Blocked: true, ReadingStatus: "ok"}},
		},
	}
	names := dispatch.NameMap{
		Accounts: map[int64]string{1: "anth-01", 2: "anth-02"},
		Groups:   map[int64]string{12: "vip"},
	}

	got, summary := buildIncidentSnapshots([]dispatch.Incident{x}, names, now)
	if summary.Total != 1 || summary.Snoozed != 1 || summary.NeedsAction != 0 || summary.Truncated {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 incident, got %d", len(got))
	}
	s := got[0]
	if s.ID != 42 || s.Version != 7 || s.Platform != "anthropic" || s.Type != "BALANCE_LOW" || s.Label != "上游余额不足" {
		t.Fatalf("unexpected identity fields: %+v", s)
	}
	if s.Scope != "site" || s.ScopeKey != "https://upstream.example" || s.Status != "snoozed" || s.Priority != "P1" || s.Result != "abnormal" {
		t.Fatalf("unexpected state fields: %+v", s)
	}
	if !s.FirstAt.Equal(first) || !s.LastBadAt.Equal(lastBad) || s.DurationSec != 5400 {
		t.Fatalf("unexpected time fields: first=%v last=%v dur=%d", s.FirstAt, s.LastBadAt, s.DurationSec)
	}
	if s.NeedsAction {
		t.Fatalf("snoozed incident must not need action")
	}
	if s.SnoozeUntil == nil || !s.SnoozeUntil.Equal(snooze) || s.AcknowledgedAt == nil || !s.AcknowledgedAt.Equal(ack) {
		t.Fatalf("unexpected ack/snooze: %+v", s)
	}
	if s.AcknowledgedBy != 9 || s.AcknowledgedByName != "ops-alice" {
		t.Fatalf("unexpected acknowledgement actor: %+v", s)
	}
	if s.RecurrenceOf != 17 || s.CauseID != 18 {
		t.Fatalf("unexpected links: recurrence=%d cause=%d", s.RecurrenceOf, s.CauseID)
	}
	if s.GroupID != 12 || s.GroupName != "vip" || s.Model != "claude-opus-5-5" {
		t.Fatalf("unexpected lane scope: %+v", s)
	}
	if s.QuietSince == nil || !s.QuietSince.Equal(quiet) {
		t.Fatalf("unexpected quiet_since: %v", s.QuietSince)
	}
	if s.Verify != nil {
		t.Fatalf("expected no verify block for snoozed incident: %+v", s.Verify)
	}
	if s.Evidence.Balance == nil || *s.Evidence.Balance != balance || s.Evidence.Blocked != true || s.Evidence.Model != "claude-opus-5-5" || !s.Evidence.SourceAt.Equal(readingAt) {
		t.Fatalf("unexpected evidence: %+v", s.Evidence)
	}
	if s.MemberCount != 2 || s.ActiveMemberCount != 1 || s.MembersTruncated {
		t.Fatalf("unexpected member counts: %+v", s)
	}
	if len(s.Members) != 2 {
		t.Fatalf("expected 2 members, got %d", len(s.Members))
	}
	if s.Members[0].AccountID != 1 || s.Members[0].Name != "anth-01" || s.Members[0].ReleasedAt != nil {
		t.Fatalf("active member must come first with resolved name: %+v", s.Members[0])
	}
	if s.Members[0].Evidence.Balance == nil || *s.Members[0].Evidence.Balance != balance {
		t.Fatalf("member evidence missing: %+v", s.Members[0].Evidence)
	}
	if s.Members[1].AccountID != 2 || s.Members[1].Name != "anth-02" || s.Members[1].ReleasedAt == nil || s.Members[1].ReleaseReason != "verified" {
		t.Fatalf("released member not preserved: %+v", s.Members[1])
	}
}

func TestBuildIncidentSnapshots_VerifyAndNeedsAction(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	verifyAt := now.Add(-12 * time.Minute)
	verifySample := now.Add(-8 * time.Minute)
	first := now.Add(-3 * time.Hour)

	items := []dispatch.Incident{
		{
			IncidentKey: dispatch.IncidentKey{Type: "SUCCESS_RATE_LOW", Scope: "account", Key: "5"},
			ID:          3, Version: 4, Platform: "openai", Status: "verifying", Priority: "P2", Result: "normal",
			FirstAt: first, VerifyAt: &verifyAt, VerifySample: verifySample,
		},
		{
			IncidentKey: dispatch.IncidentKey{Type: "KEY_INVALID", Scope: "account", Key: "6"},
			ID:          2, Version: 1, Platform: "openai", Status: "open", Priority: "P0", Result: "abnormal",
			FirstAt: first,
		},
		{
			IncidentKey: dispatch.IncidentKey{Type: "ZERO_WEIGHT", Scope: "group_model", Key: "8:gpt"},
			ID:          1, Version: 1, Platform: "openai", Status: "acknowledged", Priority: "P3", Result: "abnormal",
			FirstAt: first,
		},
		{
			IncidentKey: dispatch.IncidentKey{Type: "NEW_TYPE", Scope: "account", Key: "7"},
			ID:          4, Version: 1, Platform: "openai", Status: "open", Priority: "P1", Result: "abnormal",
			FirstAt: first,
		},
	}
	got, summary := buildIncidentSnapshots(items, dispatch.NameMap{}, now)
	if summary.Total != 4 || summary.Verifying != 1 || summary.NeedsAction != 2 || summary.Truncated {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	// Ordering: P0 first, then P1, P2, P3.
	if got[0].Type != "KEY_INVALID" || !got[0].NeedsAction || got[0].Label != "Key 失效" {
		t.Fatalf("unexpected first incident: %+v", got[0])
	}
	if got[1].Type != "NEW_TYPE" || got[1].Label != "NEW_TYPE" || !got[1].NeedsAction {
		t.Fatalf("unknown type must fall back to code and still need action: %+v", got[1])
	}
	if got[2].Type != "SUCCESS_RATE_LOW" || got[2].Verify == nil || !got[2].Verify.Verifying ||
		got[2].Verify.VerifyAt == nil || !got[2].Verify.VerifyAt.Equal(verifyAt) ||
		got[2].Verify.VerifySample == nil || !got[2].Verify.VerifySample.Equal(verifySample) {
		t.Fatalf("unexpected verify block: %+v %+v", got[2], got[2].Verify)
	}
	if got[2].NeedsAction {
		t.Fatalf("verifying incident must not need action")
	}
	if got[3].Type != "ZERO_WEIGHT" || got[3].NeedsAction {
		t.Fatalf("P3 acknowledged incident must not need action: %+v", got[3])
	}
}

func TestBuildIncidentSnapshots_CapsPayload(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	// 205 incidents: 5 P0 and 200 P3 -> cap keeps the 5 P0 plus 195 P3, highest id first.
	items := make([]dispatch.Incident, 0, 205)
	for i := int64(1); i <= 200; i++ {
		items = append(items, dispatch.Incident{
			IncidentKey: dispatch.IncidentKey{Type: "ZERO_WEIGHT", Scope: "account", Key: fmt.Sprint(i)},
			ID:          i, Platform: "anthropic", Status: "open", Priority: "P3", FirstAt: now.Add(-time.Hour),
		})
	}
	for i := int64(201); i <= 205; i++ {
		items = append(items, dispatch.Incident{
			IncidentKey: dispatch.IncidentKey{Type: "BALANCE_LOW", Scope: "account", Key: fmt.Sprint(i)},
			ID:          i, Platform: "anthropic", Status: "open", Priority: "P0", FirstAt: now.Add(-time.Hour),
		})
	}
	got, summary := buildIncidentSnapshots(items, dispatch.NameMap{}, now)
	if len(got) != maxSnapshotIncidents || !summary.Truncated || summary.Total != 205 {
		t.Fatalf("expected capped list of %d with truncated summary, got len=%d summary=%+v", maxSnapshotIncidents, len(got), summary)
	}
	for i := 0; i < 5; i++ {
		if got[i].Priority != "P0" || got[i].ID != int64(205-i) {
			t.Fatalf("priority ordering wrong at %d: %+v", i, got[i])
		}
	}
	if got[5].Priority != "P3" || got[5].ID != 200 {
		t.Fatalf("unexpected first P3 after cap: %+v", got[5])
	}

	// 130 members: 120 active, 10 released -> keep 100 active first, report truncation.
	members := make([]dispatch.IncidentMember, 0, 130)
	for i := int64(1); i <= 120; i++ {
		members = append(members, dispatch.IncidentMember{AccountID: i, Result: "abnormal"})
	}
	for i := int64(121); i <= 130; i++ {
		rel := now.Add(-time.Minute)
		members = append(members, dispatch.IncidentMember{AccountID: i, Result: "normal", ReleasedAt: &rel, ReleaseReason: "verified"})
	}
	one := []dispatch.Incident{{
		IncidentKey: dispatch.IncidentKey{Type: "BALANCE_LOW", Scope: "site", Key: "x"},
		ID:          1, Platform: "anthropic", Status: "open", Priority: "P0", FirstAt: now.Add(-time.Hour), Members: members,
	}}
	gotOne, sumOne := buildIncidentSnapshots(one, dispatch.NameMap{}, now)
	if sumOne.Truncated || len(gotOne) != 1 {
		t.Fatalf("unexpected incident truncation: %+v", sumOne)
	}
	s := gotOne[0]
	if s.MemberCount != 130 || s.ActiveMemberCount != 120 || !s.MembersTruncated || len(s.Members) != maxIncidentMembers {
		t.Fatalf("unexpected member cap: count=%d active=%d len=%d truncated=%v", s.MemberCount, s.ActiveMemberCount, len(s.Members), s.MembersTruncated)
	}
	for _, m := range s.Members {
		if m.ReleasedAt != nil {
			t.Fatalf("released member leaked into capped active-first list: %+v", m)
		}
	}
}

func TestSnapshot_IncidentsJSONContractAndNoLegacyTodos(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	first := now.Add(-15 * time.Minute)
	disp := &fakeDispatchReader{
		ov: &dispatch.Overview{
			Incidents: []dispatch.Incident{{
				IncidentKey: dispatch.IncidentKey{Type: "SUCCESS_RATE_LOW", Scope: "account", Key: "45"},
				ID:          77, Version: 3, Platform: "anthropic", Status: "open", Priority: "P2", Result: "abnormal",
				FirstAt: first, LastBadAt: now,
				Evidence: dispatch.IncidentEvidence{OK: 90, Fail: 12, Basis: "traffic", Window: "15m", GroupID: 12, Model: "claude-opus-5-5"},
				Members: []dispatch.IncidentMember{{
					AccountID: 45, Platform: "anthropic", Priority: "P2", Result: "abnormal", JoinedAt: first,
					Evidence: dispatch.IncidentEvidence{OK: 90, Fail: 12},
				}},
			}},
			Names: dispatch.NameMap{Accounts: map[int64]string{45: "anth-01"}, Groups: map[int64]string{12: "vip"}},
		},
		board: &dispatch.Board{Accounts: []dispatch.AccountRow{}},
	}
	h := NewHandler(Deps{Dispatch: disp, Now: func() time.Time { return now }})
	eng := gin.New()
	eng.GET("/snapshot", h.Snapshot)

	w := httptest.NewRecorder()
	eng.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/snapshot", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", w.Code, w.Body.String())
	}
	raw := w.Body.String()
	for _, forbidden := range []string{`"todos"`, `"actor_id"`, `"credentials"`, `"api_key"`, `"password"`} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("forbidden key %s present in snapshot: %s", forbidden, raw)
		}
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			Incidents []map[string]any        `json:"incidents"`
			Summary   IncidentSummarySnapshot `json:"incident_summary"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Code != 0 || len(env.Data.Incidents) != 1 {
		t.Fatalf("unexpected envelope: %+v", env)
	}
	inc := env.Data.Incidents[0]
	for _, key := range []string{"id", "version", "platform", "type_code", "label", "scope_type", "scope_key", "status", "priority", "result", "first_at", "last_abnormal_at", "duration_sec", "needs_action", "group_id", "group_name", "model", "evidence", "members", "member_count", "active_member_count"} {
		if _, ok := inc[key]; !ok {
			t.Fatalf("missing contract key %q in %v", key, inc)
		}
	}
	// Optional fields must be omitted when absent.
	for _, key := range []string{"verify", "acknowledged_at", "snooze_until", "closed_at", "recurrence_of", "cause_id", "members_truncated"} {
		if _, ok := inc[key]; ok {
			t.Fatalf("optional key %q should be omitted: %v", key, inc)
		}
	}
	if inc["duration_sec"].(float64) != 900 || inc["needs_action"].(bool) != true {
		t.Fatalf("unexpected duration/needs_action: %v", inc)
	}
	ev := inc["evidence"].(map[string]any)
	if ev["ok_15m"].(float64) != 90 || ev["fail_15m"].(float64) != 12 || ev["model"] != "claude-opus-5-5" {
		t.Fatalf("unexpected evidence contract: %v", ev)
	}
	members := inc["members"].([]any)
	if len(members) != 1 {
		t.Fatalf("expected 1 member, got %d", len(members))
	}
	m := members[0].(map[string]any)
	if m["account_id"].(float64) != 45 || m["name"] != "anth-01" || m["result"] != "abnormal" {
		t.Fatalf("unexpected member contract: %v", m)
	}
	if env.Data.Summary.Total != 1 || env.Data.Summary.NeedsAction != 1 {
		t.Fatalf("unexpected summary: %+v", env.Data.Summary)
	}
}
