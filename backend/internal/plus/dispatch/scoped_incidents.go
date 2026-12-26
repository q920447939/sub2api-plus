package dispatch

import (
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/gin-gonic/gin"
)

// adminAuth checks the exact method and Gin path. Never select the full response
// based on a query parameter or on any other permission held by this key.
func scopedDispatch(c *gin.Context) bool {
	return adminaccess.RestrictedFromContext(c.Request.Context()) != nil
}

func monitorPlatform(id string) string {
	if domain.IsGroupPlatform(id) {
		return id
	}
	return ""
}

// Only fixed codes, IDs, times and numeric evidence cross the boundary. In
// particular, the persisted scope key may be a site URL or include a raw model.
type monitorIncident struct {
	ID             int64           `json:"id"`
	Version        int64           `json:"version"`
	Type           string          `json:"type_code"`
	Scope          string          `json:"scope_type"`
	ScopeKey       string          `json:"scope_key"`
	Platform       string          `json:"platform"`
	Priority       string          `json:"priority"`
	Status         string          `json:"status"`
	Result         string          `json:"result"`
	FirstAt        time.Time       `json:"first_at"`
	LastBadAt      time.Time       `json:"last_abnormal_at"`
	ObservedAt     time.Time       `json:"observed_at"`
	RecordedAt     time.Time       `json:"recorded_at,omitzero"`
	VerifyAt       *time.Time      `json:"verify_at,omitempty"`
	SnoozeUntil    *time.Time      `json:"snooze_until,omitempty"`
	AcknowledgedAt *time.Time      `json:"acknowledged_at,omitempty"`
	ClosedAt       *time.Time      `json:"closed_at,omitempty"`
	CauseID        int64           `json:"cause_id,omitempty"`
	RecurrenceOf   int64           `json:"recurrence_of,omitempty"`
	Evidence       monitorEvidence `json:"evidence"`
	Members        []monitorMember `json:"members"`
}

type monitorMember struct {
	AccountID  int64           `json:"account_id"`
	Name       string          `json:"name,omitempty"`
	Platform   string          `json:"platform"`
	Priority   string          `json:"priority"`
	Result     string          `json:"result"`
	ReleasedAt *time.Time      `json:"released_at,omitempty"`
	Evidence   monitorEvidence `json:"evidence"`
}

type monitorEvidence struct {
	SourceAt      time.Time `json:"source_at,omitzero"`
	Model         string    `json:"model,omitempty"`
	GroupID       int64     `json:"group_id,omitempty"`
	GroupName     string    `json:"group_name,omitempty"`
	PlanID        int64     `json:"plan_id,omitempty"`
	Interval      int       `json:"interval_minutes,omitempty"`
	Count         int       `json:"count,omitempty"`
	Blocked       bool      `json:"blocked,omitempty"`
	Balance       *float64  `json:"balance,omitempty"`
	HoursLeft     *float64  `json:"hours_left,omitempty"`
	ReadingStatus string    `json:"reading_status,omitempty"`
	Basis         string    `json:"basis,omitempty"`
	LaneReason    string    `json:"lane_reason,omitempty"`
	Elsewhere     bool      `json:"supported_elsewhere,omitempty"`
	OK            int64     `json:"ok_15m,omitempty"`
	Fail          int64     `json:"fail_15m,omitempty"`
	DayOK         int64     `json:"ok_24h,omitempty"`
	DayFail       int64     `json:"fail_24h,omitempty"`
	Samples       int64     `json:"min_samples,omitempty"`
	Latest        time.Time `json:"latest_sample,omitzero"`
}

func projectEvidence(e IncidentEvidence, cat *Catalog) monitorEvidence {
	var groupName string
	if cat != nil && e.GroupID > 0 {
		groupName = cat.GroupName(e.GroupID)
	}
	return monitorEvidence{
		SourceAt: e.SourceAt, Model: safeModel(e.Model), GroupID: e.GroupID, GroupName: groupName,
		PlanID: e.PlanID, Interval: e.Interval, Count: e.Count, Blocked: e.Blocked,
		Balance: e.Balance, HoursLeft: e.HoursLeft, ReadingStatus: safeReadingStatus(e.ReadingStatus),
		Basis: safeBasis(e.Basis), LaneReason: safeLaneReason(e.LaneReason), Elsewhere: e.Elsewhere,
		OK: e.OK, Fail: e.Fail, DayOK: e.DayOK, DayFail: e.DayFail, Samples: e.Samples, Latest: e.Latest,
	}
}

func safeModel(model string) string {
	if !isCanonicalModelID(model) {
		return ""
	}
	return model
}

// isCanonicalModelID allows standard LLM model identifiers (e.g. gpt-5.4,
// claude-opus-4, gemini-2.5-pro, o3) while rejecting arbitrary free-text
// canary/prompt strings that lack digits and model separators.
func isCanonicalModelID(model string) bool {
	if len(model) == 0 || len(model) > 96 {
		return false
	}
	hasSepOrDigit := false
	for _, r := range model {
		if r >= '0' && r <= '9' || r == '-' || r == '.' || r == ':' {
			hasSepOrDigit = true
			continue
		}
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_') {
			return false
		}
	}
	return hasSepOrDigit
}

func safeReadingStatus(v string) string {
	switch v {
	case "ok", "failed", "skipped":
		return v
	}
	return ""
}
func safeBasis(v string) string {
	switch v {
	case "success", "reading", "unavailable", "dispatch", "channel", "default":
		return v
	}
	return ""
}
func safeLaneReason(v string) string {
	switch v {
	case "no_candidate", "all_blocked", "no_supported_model", "group_disabled", "no_accounts":
		return v
	}
	return ""
}

func projectIncidents(xs []Incident) []monitorIncident {
	return projectIncidentsWithCatalog(xs, nil)
}

func projectIncidentsWithCatalog(xs []Incident, cat *Catalog) []monitorIncident {
	out := make([]monitorIncident, 0, len(xs))
	for _, x := range xs {
		// Stable across reads and shared by FAIL/STALE for the same target;
		// incident ID and type_code distinguish their independent lifecycles.
		source := sha256.Sum256([]byte(x.Scope + ":" + x.Key))
		item := monitorIncident{
			ID: x.ID, Version: x.Version, Type: x.Type, Scope: x.Scope, ScopeKey: fmt.Sprintf("ref:%x", source[:16]),
			Platform: monitorPlatform(x.Platform), Priority: x.Priority, Status: x.Status, Result: x.Result,
			FirstAt: x.FirstAt, LastBadAt: x.LastBadAt, ObservedAt: x.ObservedAt, RecordedAt: x.RecordedAt,
			VerifyAt: x.VerifyAt, SnoozeUntil: x.SnoozeUntil, AcknowledgedAt: x.AcknowledgedAt, ClosedAt: x.ClosedAt,
			CauseID: x.CauseID, RecurrenceOf: x.RecurrenceOf, Evidence: projectEvidence(x.Evidence, cat),
			Members: make([]monitorMember, 0, len(x.Members)),
		}
		for _, m := range x.Members {
			var accName string
			if cat != nil {
				accName = cat.AccountName(m.AccountID)
			}
			item.Members = append(item.Members, monitorMember{
				AccountID: m.AccountID, Name: accName, Platform: monitorPlatform(m.Platform),
				Priority: m.Priority, Result: m.Result, ReleasedAt: m.ReleasedAt,
				Evidence: projectEvidence(m.Evidence, cat),
			})
		}
		out = append(out, item)
	}
	return out
}
