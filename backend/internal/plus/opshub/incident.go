package opshub

import (
	"slices"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch"
)

// Payload bounds for the read-only snapshot. Active incidents are ordered by
// priority so the cap keeps the most urgent ones; active members precede
// released history inside each incident.
const (
	maxSnapshotIncidents = 200
	maxIncidentMembers   = 100
)

// incidentTypeLabels mirrors dispatch's legacy todo labels. Unknown codes fall
// back to the raw type_code so new incident types never disappear from the hub.
var incidentTypeLabels = map[string]string{
	"BALANCE_LOW":      "上游余额不足",
	"KEY_INVALID":      "Key 失效",
	"SUCCESS_RATE_LOW": "成功率偏低",
	"LANE_DEAD":        "线路没有账号可接",
	"DETECT_FAIL":      "检测测不了",
	"DETECT_STALE":     "没有在检测",
	"ZERO_WEIGHT":      "零权重",
	"REPEAT_PAUSE":     "反复暂停",
}

// IncidentSnapshot is the read-only projection of an active dispatch incident.
// Closed history is intentionally not included.
type IncidentSnapshot struct {
	ID         int64     `json:"id"`
	Version    int64     `json:"version"`
	Platform   string    `json:"platform"`
	Type       string    `json:"type_code"`
	Label      string    `json:"label"`
	Scope      string    `json:"scope_type"`
	ScopeKey   string    `json:"scope_key"`
	Status     string    `json:"status"`
	Priority   string    `json:"priority"`
	Result     string    `json:"result"`
	FirstAt    time.Time `json:"first_at"`
	LastBadAt  time.Time `json:"last_abnormal_at,omitzero"`
	ObservedAt time.Time `json:"observed_at,omitzero"`
	// DurationSec is measured from first_at to the evaluation reference
	// (closed_at when closed, otherwise the snapshot generation time).
	DurationSec int64 `json:"duration_sec"`
	NeedsAction bool  `json:"needs_action"`

	Verify     *IncidentVerifySnapshot `json:"verify,omitempty"`
	QuietSince *time.Time              `json:"quiet_since,omitempty"`

	SnoozeUntil        *time.Time `json:"snooze_until,omitempty"`
	AcknowledgedAt     *time.Time `json:"acknowledged_at,omitempty"`
	AcknowledgedBy     int64      `json:"acknowledged_by,omitempty"`
	AcknowledgedByName string     `json:"acknowledged_by_name,omitempty"`
	ClosedAt           *time.Time `json:"closed_at,omitempty"`
	CloseReason        string     `json:"close_reason,omitempty"`
	RecurrenceOf       int64      `json:"recurrence_of,omitempty"`
	CauseID            int64      `json:"cause_id,omitempty"`

	// Convenience copies of the evidence scope for lane-level incidents.
	GroupID   int64  `json:"group_id,omitempty"`
	GroupName string `json:"group_name,omitempty"`
	Model     string `json:"model,omitempty"`

	Evidence IncidentEvidenceSnapshot `json:"evidence"`

	Members           []IncidentMemberSnapshot `json:"members"`
	MemberCount       int                      `json:"member_count"`
	ActiveMemberCount int                      `json:"active_member_count"`
	MembersTruncated  bool                     `json:"members_truncated,omitempty"`
}

// IncidentVerifySnapshot groups the verification window fields.
type IncidentVerifySnapshot struct {
	Verifying    bool       `json:"verifying"`
	VerifyAt     *time.Time `json:"verify_at,omitempty"`
	VerifySample *time.Time `json:"verify_sample,omitempty"`
}

// IncidentEvidenceSnapshot carries only the allowlisted evidence facts defined
// by dispatch.IncidentEvidence. No raw errors, credentials, response bodies or
// operator text are copied here.
type IncidentEvidenceSnapshot struct {
	SourceAt      time.Time  `json:"source_at,omitzero"`
	ReadingAt     *time.Time `json:"reading_at,omitempty"`
	GateAt        *time.Time `json:"gate_at,omitempty"`
	Proxied       bool       `json:"proxied,omitempty"`
	Blocked       bool       `json:"blocked,omitempty"`
	Balance       *float64   `json:"balance,omitempty"`
	HoursLeft     *float64   `json:"hours_left,omitempty"`
	Unlimited     bool       `json:"unlimited,omitempty"`
	ReadingStatus string     `json:"reading_status,omitempty"`
	OK            int64      `json:"ok_15m,omitempty"`
	Fail          int64      `json:"fail_15m,omitempty"`
	DayOK         int64      `json:"ok_24h,omitempty"`
	DayFail       int64      `json:"fail_24h,omitempty"`
	Samples       int64      `json:"min_samples,omitempty"`
	Basis         string     `json:"basis,omitempty"`
	LastFailure   time.Time  `json:"last_failure,omitzero"`
	Window        string     `json:"window,omitempty"`
	LatestOK      time.Time  `json:"latest_success,omitzero"`
	Latest        time.Time  `json:"latest_sample,omitzero"`
	Reason        string     `json:"reason,omitempty"`
	Reduced       bool       `json:"reduced,omitempty"`
	GroupID       int64      `json:"group_id,omitempty"`
	Model         string     `json:"model,omitempty"`
	LaneReason    string     `json:"lane_reason,omitempty"`
	Elsewhere     bool       `json:"supported_elsewhere,omitempty"`
	PlanID        int64      `json:"plan_id,omitempty"`
	Interval      int        `json:"interval_minutes,omitempty"`
	Count         int        `json:"count,omitempty"`
}

// IncidentMemberSnapshot is one account in an incident. Name is resolved from
// the dispatch overview's name map when available.
type IncidentMemberSnapshot struct {
	AccountID     int64                    `json:"account_id"`
	Name          string                   `json:"name,omitempty"`
	Platform      string                   `json:"platform,omitempty"`
	Priority      string                   `json:"priority,omitempty"`
	Result        string                   `json:"result,omitempty"`
	JoinedAt      time.Time                `json:"joined_at,omitzero"`
	AffectedAt    time.Time                `json:"affected_at,omitzero"`
	ReleasedAt    *time.Time               `json:"released_at,omitempty"`
	ReleaseReason string                   `json:"release_reason,omitempty"`
	Evidence      IncidentEvidenceSnapshot `json:"evidence"`
}

// IncidentSummarySnapshot describes the complete active set before payload
// caps, so the adapter can tell when incidents or members were truncated.
type IncidentSummarySnapshot struct {
	Total       int  `json:"total"`
	NeedsAction int  `json:"needs_action"`
	Snoozed     int  `json:"snoozed"`
	Verifying   int  `json:"verifying"`
	Truncated   bool `json:"truncated"`
}

func projectEvidence(e dispatch.IncidentEvidence) IncidentEvidenceSnapshot {
	return IncidentEvidenceSnapshot{
		SourceAt:      e.SourceAt,
		ReadingAt:     e.ReadingAt,
		GateAt:        e.GateAt,
		Proxied:       e.Proxied,
		Blocked:       e.Blocked,
		Balance:       e.Balance,
		HoursLeft:     e.HoursLeft,
		Unlimited:     e.Unlimited,
		ReadingStatus: e.ReadingStatus,
		OK:            e.OK,
		Fail:          e.Fail,
		DayOK:         e.DayOK,
		DayFail:       e.DayFail,
		Samples:       e.Samples,
		Basis:         e.Basis,
		LastFailure:   e.LastFailure,
		Window:        e.Window,
		LatestOK:      e.LatestOK,
		Latest:        e.Latest,
		Reason:        e.Reason,
		Reduced:       e.Reduced,
		GroupID:       e.GroupID,
		Model:         e.Model,
		LaneReason:    e.LaneReason,
		Elsewhere:     e.Elsewhere,
		PlanID:        e.PlanID,
		Interval:      e.Interval,
		Count:         e.Count,
	}
}

func incidentLabel(code string) string {
	if l, ok := incidentTypeLabels[code]; ok {
		return l
	}
	return code
}

// buildIncidentSnapshots projects active incidents for the read-only snapshot.
// It returns the capped list and a summary computed over the full active set.
func buildIncidentSnapshots(items []dispatch.Incident, names dispatch.NameMap, now time.Time) ([]IncidentSnapshot, IncidentSummarySnapshot) {
	summary := IncidentSummarySnapshot{Total: len(items)}
	if len(items) == 0 {
		return []IncidentSnapshot{}, summary
	}

	sorted := slices.Clone(items)
	slices.SortStableFunc(sorted, func(a, b dispatch.Incident) int {
		if c := strings.Compare(a.Priority, b.Priority); c != 0 {
			return c
		}
		switch {
		case a.ID > b.ID:
			return -1
		case a.ID < b.ID:
			return 1
		default:
			return 0
		}
	})

	limit := len(sorted)
	if limit > maxSnapshotIncidents {
		limit = maxSnapshotIncidents
		summary.Truncated = true
	}
	out := make([]IncidentSnapshot, 0, limit)
	for _, x := range sorted {
		if x.Priority != "P3" && (x.Status == "open" || x.Status == "acknowledged") {
			summary.NeedsAction++
		}
		if x.Status == "snoozed" {
			summary.Snoozed++
		}
		if x.Status == "verifying" {
			summary.Verifying++
		}
	}
	for _, x := range sorted[:limit] {
		out = append(out, projectIncident(x, names, now))
	}
	return out, summary
}

func projectIncident(x dispatch.Incident, names dispatch.NameMap, now time.Time) IncidentSnapshot {
	ref := now
	if x.ClosedAt != nil && x.ClosedAt.Before(ref) {
		ref = *x.ClosedAt
	}
	var dur int64
	if !x.FirstAt.IsZero() && ref.After(x.FirstAt) {
		dur = int64(ref.Sub(x.FirstAt) / time.Second)
	}

	s := IncidentSnapshot{
		ID:                 x.ID,
		Version:            x.Version,
		Platform:           x.Platform,
		Type:               x.Type,
		Label:              incidentLabel(x.Type),
		Scope:              x.Scope,
		ScopeKey:           x.Key,
		Status:             x.Status,
		Priority:           x.Priority,
		Result:             x.Result,
		FirstAt:            x.FirstAt,
		LastBadAt:          x.LastBadAt,
		ObservedAt:         x.ObservedAt,
		DurationSec:        dur,
		NeedsAction:        x.Priority != "P3" && (x.Status == "open" || x.Status == "acknowledged"),
		QuietSince:         x.QuietSince,
		SnoozeUntil:        x.SnoozeUntil,
		AcknowledgedAt:     x.AcknowledgedAt,
		AcknowledgedBy:     x.AcknowledgedBy,
		AcknowledgedByName: x.AcknowledgedName,
		ClosedAt:           x.ClosedAt,
		CloseReason:        x.Reason,
		RecurrenceOf:       x.RecurrenceOf,
		CauseID:            x.CauseID,
		Evidence:           projectEvidence(x.Evidence),
		Members:            []IncidentMemberSnapshot{},
		MemberCount:        len(x.Members),
	}
	if x.Status == "verifying" || x.VerifyAt != nil || !x.VerifySample.IsZero() {
		v := &IncidentVerifySnapshot{Verifying: x.Status == "verifying", VerifyAt: x.VerifyAt}
		if !x.VerifySample.IsZero() {
			t := x.VerifySample
			v.VerifySample = &t
		}
		s.Verify = v
	}
	if x.Evidence.GroupID > 0 {
		s.GroupID = x.Evidence.GroupID
		s.GroupName = names.Groups[x.Evidence.GroupID]
	}
	s.Model = x.Evidence.Model

	ordered := make([]dispatch.IncidentMember, 0, len(x.Members))
	for _, m := range x.Members {
		if m.ReleasedAt == nil {
			ordered = append(ordered, m)
			s.ActiveMemberCount++
		}
	}
	for _, m := range x.Members {
		if m.ReleasedAt != nil {
			ordered = append(ordered, m)
		}
	}
	if len(ordered) > maxIncidentMembers {
		ordered = ordered[:maxIncidentMembers]
		s.MembersTruncated = true
	}
	for _, m := range ordered {
		s.Members = append(s.Members, IncidentMemberSnapshot{
			AccountID:     m.AccountID,
			Name:          names.Accounts[m.AccountID],
			Platform:      m.Platform,
			Priority:      m.Priority,
			Result:        m.Result,
			JoinedAt:      m.JoinedAt,
			AffectedAt:    m.AffectedAt,
			ReleasedAt:    m.ReleasedAt,
			ReleaseReason: m.ReleaseReason,
			Evidence:      projectEvidence(m.Evidence),
		})
	}
	return s
}
