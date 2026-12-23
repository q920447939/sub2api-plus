package dispatch

import (
	"cmp"
	"slices"
	"time"
)

// An observation is immutable input. Observation time is the evaluation
// watermark; SourceAt is the actual reading/window, never a page timestamp.
const (
	balanceLow  = "BALANCE_LOW"
	keyInvalid  = "KEY_INVALID"
	rateLow     = "SUCCESS_RATE_LOW"
	detectFail  = "DETECT_FAIL"
	detectStale = "DETECT_STALE"
	laneDead    = "LANE_DEAD"
	zeroWeight  = "ZERO_WEIGHT"
	repeatPause = "REPEAT_PAUSE"

	// LANE_DEAD reason codes. No candidate means no serving account in the
	// group supports the model; the others reuse scheduling reason codes.
	laneNoCandidate = "no_candidate"

	abnormal = "abnormal"
	normal   = "normal"
	unknown  = "unknown"

	openStatus      = "open"
	knownStatus     = "snoozed"
	ackStatus       = "acknowledged"
	verifyStatus    = "verifying"
	resolvedStatus  = "resolved"
	dismissedStatus = "dismissed"
)

type IncidentKey struct {
	Type  string `json:"type_code"`
	Scope string `json:"scope_type"`
	Key   string `json:"scope_key"`
}

// Only allowlisted facts cross the persistence boundary. No raw errors,
// credentials, response bodies, billing messages or arbitrary operator text.
type IncidentEvidence struct {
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

type IncidentMember struct {
	started   time.Time        // transient poll start, not part of snapshots
	gateKnown bool             // current collection, never inferred from the old snapshot
	AccountID int64            `json:"account_id"`
	Platform  string           `json:"platform"`
	Priority  string           `json:"priority"`
	Result    string           `json:"result"`
	Evidence  IncidentEvidence `json:"evidence"`
	JoinedAt  time.Time        `json:"joined_at,omitzero"`
	// JoinedAt is rewritten to the audit clock on save. Keep the observation
	// watermark separately so a delayed write cannot swallow a fresh sample.
	AffectedAt    time.Time  `json:"affected_at,omitzero"`
	ReleaseReason string     `json:"release_reason,omitempty"`
	ReleasedAt    *time.Time `json:"released_at,omitempty"`
}

type observation struct {
	started time.Time
	IncidentKey
	At                         time.Time
	Result, Priority, Platform string
	Evidence                   IncidentEvidence
	Members                    []IncidentMember
	Cause                      IncidentKey
	Exits                      map[int64]string
	Retire                     string
}

// Members retains the most recent release as evidence. The entity table
// preserves all earlier join/release intervals too.
type Incident struct {
	IncidentKey
	ID             int64            `json:"id"`
	Version        int64            `json:"version"`
	Platform       string           `json:"platform"`
	Status         string           `json:"status"`
	Priority       string           `json:"priority"`
	Result         string           `json:"result"`
	FirstAt        time.Time        `json:"first_at"`
	LastBadAt      time.Time        `json:"last_abnormal_at"`
	RecordedAt     time.Time        `json:"recorded_at,omitzero"`
	ObservedAt     time.Time        `json:"observed_at"`
	VerifyAt       *time.Time       `json:"verify_at,omitempty"`
	LastFailure    time.Time        `json:"last_failure,omitzero"`
	LastSetback    time.Time        `json:"last_setback,omitzero"`
	QuietSince     *time.Time       `json:"quiet_since,omitempty"`
	VerifySample   time.Time        `json:"verify_sample,omitzero"`
	SnoozeUntil    *time.Time       `json:"snooze_until,omitempty"`
	AcknowledgedAt *time.Time       `json:"acknowledged_at,omitempty"`
	ClosedAt       *time.Time       `json:"closed_at,omitempty"`
	ClearedAt      *time.Time       `json:"cleared_at,omitempty"`
	Reason         string           `json:"close_reason,omitempty"`
	ActorID        int64            `json:"actor_id,omitempty"`
	RecurrenceOf   int64            `json:"recurrence_of,omitempty"`
	CauseID        int64            `json:"cause_id,omitempty"`
	Evidence       IncidentEvidence `json:"evidence"`
	Members        []IncidentMember `json:"members"`

	// Read-only projection from the acknowledge event. ActorID is the latest operator.
	AcknowledgedBy   int64  `json:"acknowledged_by,omitempty"`
	AcknowledgedName string `json:"acknowledged_name,omitempty"`
}

func (x Incident) needs() bool {
	return x.Priority != "P3" && (x.Status == openStatus || x.Status == ackStatus)
}

func (x Incident) activeStatus() string {
	if x.SnoozeUntil != nil {
		return knownStatus
	}
	if x.AcknowledgedAt != nil {
		return ackStatus
	}
	return openStatus
}

// Reconcile by account, not by the number of bad readings. Absence, a
// failed poll, a stale source or an unchanged cached reading cannot release
// anyone. Each member carries its own high water mark across partial recovery.
func mergeSite(prev []IncidentMember, o observation) observation {
	current := map[int64]IncidentMember{}
	for _, m := range o.Members {
		current[m.AccountID] = m
	}
	o.Members = []IncidentMember{}
	o.Priority = ""
	o.Result = normal
	add := func(m IncidentMember) {
		o.Members = append(o.Members, m)
		if m.ReleasedAt != nil {
			return
		}
		if m.Result == abnormal {
			o.Result = abnormal
		} else if o.Result == normal {
			o.Result = unknown
		}
		if o.Priority == "" || m.Priority < o.Priority {
			o.Priority = m.Priority
		}
	}
	for _, old := range prev {
		m, found := current[old.AccountID]
		delete(current, old.AccountID)
		if why := o.Exits[old.AccountID]; why != "" && old.ReleasedAt == nil {
			old.ReleasedAt = &o.At
			old.ReleaseReason = why
			add(old)
			continue
		}
		boundary := old.AffectedAt
		if boundary.IsZero() {
			boundary = old.JoinedAt
		} // old snapshot
		boundary = laterTime(boundary, old.Evidence.SourceAt)
		if !found || m.Result == unknown || m.Evidence.SourceAt.Before(old.Evidence.SourceAt) ||
			(m.Result == normal && (!m.Evidence.SourceAt.After(boundary) || !m.started.IsZero() && !m.started.After(boundary))) ||
			(m.Evidence.SourceAt.Equal(old.Evidence.SourceAt) && (m.Result == normal || old.ReleasedAt != nil)) {
			if old.ReleasedAt == nil {
				old.Result = unknown
			}
			add(old)
			continue
		}
		if old.ReleasedAt != nil && m.Result != abnormal {
			add(old)
			continue
		}
		m.JoinedAt = old.JoinedAt
		m.AffectedAt = old.AffectedAt
		if old.ReleasedAt != nil {
			m.AffectedAt = o.At
			m.JoinedAt = o.At
		}
		if m.Result == normal {
			m.ReleasedAt = &o.At
			m.ReleaseReason = "verified"
		}
		add(m)
	}
	for _, m := range current {
		if m.Result != abnormal {
			continue
		}
		m.JoinedAt = o.At
		m.AffectedAt = o.At
		add(m)
	}
	slices.SortFunc(o.Members, func(a, b IncidentMember) int { return cmp.Compare(a.AccountID, b.AccountID) })
	return o
}

// evolve returns a new value and an optional event. Unknown never constitutes
// recovery; dismissed episodes are evaluated until they genuinely clear.
func evolve(x Incident, o observation) (Incident, string) {
	if x.ClearedAt != nil || !o.At.After(x.ObservedAt) || (x.ClosedAt != nil && !o.At.After(*x.ClosedAt)) {
		return x, ""
	}
	if o.Type == balanceLow {
		o = mergeSite(x.Members, o)
		if o.Result == normal && slices.ContainsFunc(o.Members, func(m IncidentMember) bool {
			return m.ReleasedAt != nil && m.ReleasedAt.Equal(o.At) && m.ReleaseReason != "verified"
		}) {
			o.Retire = "out_of_scope"
		}
	}
	// Departure releases the reservation but says nothing about health.
	// Preserve the last evidence and any manual dismissal on the old episode.
	if o.Retire != "" && x.Version != 0 {
		x.ObservedAt = o.At
		x.ClearedAt = &o.At
		x.SnoozeUntil = nil
		x.VerifyAt = nil
		x.VerifySample = time.Time{}
		x.Result = unknown
		if x.Status != dismissedStatus {
			x.Status = resolvedStatus
			x.Reason = o.Retire
			x.ClosedAt = &o.At
		}
		if x.Type == balanceLow {
			x.Members = o.Members
		} else {
			x.Members = slices.Clone(x.Members)
			for i, m := range x.Members {
				if m.ReleasedAt == nil {
					x.Members[i].ReleasedAt = &o.At
					x.Members[i].ReleaseReason = o.Retire
				}
			}
		}
		x.Version++
		return x, "out_of_scope"
	}
	fresh := x.Version == 0
	if fresh && o.Result != abnormal {
		return x, ""
	}
	if fresh {
		x = Incident{IncidentKey: o.IncidentKey, Platform: o.Platform, FirstAt: o.At, Status: openStatus, Priority: o.Priority, Members: []IncidentMember{}}
	}
	if o.Type != balanceLow && !o.Evidence.SourceAt.IsZero() && o.Evidence.SourceAt.Before(x.Evidence.SourceAt) {
		return x, ""
	}
	if o.Type == keyInvalid && o.Result == normal {
		// Re-reading an unchanged block during fingerprint sync updates
		// LastBadAt for display, but does not represent another rejection.
		boundary := laterTime(x.FirstAt, x.Evidence.SourceAt)
		if x.Evidence.SourceAt.IsZero() {
			boundary = laterTime(boundary, x.LastBadAt)
		}
		if !o.Evidence.SourceAt.After(boundary) || !o.started.IsZero() && !o.started.After(boundary) {
			o.Result = unknown
		}
	}
	before := x
	if x.Type == rateLow {
		if x.LastFailure.IsZero() && !x.LastBadAt.IsZero() {
			x.LastFailure = x.LastBadAt
		}
		if o.Evidence.LastFailure.After(x.LastFailure) {
			x.LastFailure = o.Evidence.LastFailure
		}
		if o.Result == abnormal && o.Evidence.LastFailure.IsZero() {
			x.LastFailure = o.At
		}
		// A full, successfully queried window with no failures establishes
		// a boundary for a *new* outbreak, even if traffic stopped entirely.
		if o.Evidence.Window == "quiet" || o.Evidence.Window == "sparse_clean" || o.Result == normal && o.Evidence.Fail == 0 {
			if x.QuietSince == nil {
				x.QuietSince = &o.At
			}
		} else if o.Evidence.Fail > 0 && x.Status != dismissedStatus {
			x.QuietSince = nil
		}
		if o.Evidence.Window == "sparse_clean" && !fresh && !x.LastFailure.IsZero() && o.Evidence.Latest.After(laterTime(x.LastFailure, x.LastBadAt)) &&
			(o.At.Sub(x.LastFailure) >= 15*time.Minute || x.VerifyAt != nil) {
			o.Result = normal
		}
		// Only an actual setback fences the next high-volume observation.
		// A healthy (<15%) window may end with an isolated failed request.
		if o.Evidence.Window == "deteriorated" || o.Evidence.Window == "hysteresis" {
			x.LastSetback = laterTime(x.LastSetback, o.Evidence.LastFailure)
		}
		// A falling ratio alone can be caused by old failures aging out.
		// Require a successful request from the new observation period.
		if o.Result == normal && (o.Evidence.LatestOK.IsZero() || o.Evidence.LatestOK.Before(x.LastBadAt) ||
			!o.Evidence.LatestOK.After(x.LastSetback) ||
			!o.Evidence.LatestOK.Before(o.At) || o.Evidence.LatestOK.Before(o.At.Add(-15*time.Minute))) {
			o.Result = unknown
		}
	}
	if x.Type == laneDead && o.Result == normal {
		// A selectable candidate only means the lane can be retried. Recovery
		// needs a successful request after the most recent failure.
		boundary := x.LastBadAt
		if x.ClosedAt != nil && x.ClosedAt.After(boundary) {
			boundary = *x.ClosedAt
		}
		if o.Evidence.LatestOK.IsZero() || !o.Evidence.LatestOK.After(boundary) || !o.Evidence.LatestOK.Before(o.At) ||
			o.Evidence.Latest.After(o.Evidence.LatestOK) {
			o.Result = unknown
		}
	}
	x.ObservedAt = o.At
	x.Result = o.Result
	if x.Type == rateLow && o.Result == normal && !o.Evidence.SourceAt.After(x.Evidence.SourceAt) {
		return before, ""
	}
	if o.Type == balanceLow {
		x.Members = o.Members
	} else {
		if o.Result != unknown || o.Type == rateLow {
			// Keep the historical reason so a recovered lane still explains
			// itself in the history list.
			if x.Type == laneDead && o.Evidence.LaneReason == "" {
				o.Evidence.LaneReason = x.Evidence.LaneReason
				o.Evidence.Elsewhere = x.Evidence.Elsewhere
			}
			x.Evidence = o.Evidence
		}
		if o.Result != unknown {
			previous := map[int64]IncidentMember{}
			for _, m := range x.Members {
				previous[m.AccountID] = m
			}
			x.Members = []IncidentMember{}
			if o.Result == abnormal {
				for _, m := range o.Members {
					old, ok := previous[m.AccountID]
					delete(previous, m.AccountID)
					m.JoinedAt = o.At
					if ok && old.ReleasedAt == nil {
						m.JoinedAt = old.JoinedAt
					}
					x.Members = append(x.Members, m)
				}
			}
			for _, m := range previous {
				if m.ReleasedAt == nil && o.Result == abnormal {
					m.ReleasedAt = &o.At
					m.ReleaseReason = "verified"
				}
				x.Members = append(x.Members, m)
			}
			slices.SortFunc(x.Members, func(a, b IncidentMember) int { return cmp.Compare(a.AccountID, b.AccountID) })
		}
	}
	if x.SnoozeUntil != nil && !o.At.Before(*x.SnoozeUntil) {
		x.SnoozeUntil = nil
	}
	if o.Priority != "" && (o.Result == abnormal || o.Type == balanceLow) {
		x.Priority = o.Priority
	}
	// A reminder downgraded to a tip must not stay in the paused tab.
	if x.Priority == "P3" && x.SnoozeUntil != nil {
		x.SnoozeUntil = nil
	}
	if o.Result == abnormal {
		x.LastBadAt = o.At
	}
	// The hysteresis band is neither recovery nor a new outbreak: keep
	// verification progress without emitting events, but the same pause
	// upkeep (expired snooze, stale verification) still applies.
	pause := x.Type == rateLow && o.Result == unknown && (o.Evidence.Window == "quiet" || o.Evidence.Window == "sparse_clean" || o.Evidence.Window == "sparse" || o.Evidence.Basis == "unavailable" || o.Evidence.Window == "" || o.Evidence.Window == "hysteresis")
	if pause {
		if x.Status != dismissedStatus && x.Status != verifyStatus {
			x.Status = x.activeStatus()
		}
		// Do not count missed ticks. A long interruption invalidates the
		// first sample; it never becomes a second confirmation.
		if x.VerifyAt != nil && o.At.Sub(*x.VerifyAt) > 20*time.Minute {
			x.VerifyAt = nil
			x.VerifySample = time.Time{}
			if x.Status != dismissedStatus {
				x.Status = x.activeStatus()
			}
		}
	} else if o.Result != normal {
		x.VerifyAt = nil
		x.VerifySample = time.Time{}
		if x.Status != dismissedStatus {
			x.Status = x.activeStatus()
		}
	} else {
		clear := true
		if x.Type == rateLow {
			if x.VerifyAt == nil || o.At.Sub(*x.VerifyAt) > 20*time.Minute {
				t := o.Evidence.SourceAt
				x.VerifyAt = &t
				x.VerifySample = o.Evidence.LatestOK
			}
			clear = o.Evidence.SourceAt.Sub(*x.VerifyAt) >= 10*time.Minute && o.Evidence.LatestOK.After(laterTime(x.VerifySample, *x.VerifyAt))
			if !clear && x.Status != dismissedStatus {
				x.Status = verifyStatus
			}
		}
		if clear {
			if x.VerifyAt == nil {
				x.VerifyAt = &o.At
			}
			x.ClearedAt = &o.At
			x.SnoozeUntil = nil
			if x.Status != dismissedStatus {
				x.Status = resolvedStatus
				x.ClosedAt = &o.At
				x.Reason = "verified"
			}
			x.Members = slices.Clone(x.Members)
			for i := range x.Members {
				if x.Members[i].ReleasedAt == nil {
					x.Members[i].ReleasedAt = &o.At
					x.Members[i].ReleaseReason = "verified"
				}
			}
		}
	}
	action := ""
	switch {
	case fresh:
		action = "opened"
	case x.ClearedAt != nil && x.Status == dismissedStatus:
		action = "cleared"
	case x.Status == resolvedStatus:
		action = "resolved"
	case before.Status == verifyStatus && x.Status != verifyStatus:
		action = "verification_reset"
	case x.Status == verifyStatus && before.Status != verifyStatus:
		action = "verifying"
	case x.Priority < before.Priority:
		action = "escalated"
	case x.Priority > before.Priority:
		action = "deescalated"
	case before.SnoozeUntil != nil && x.SnoozeUntil == nil:
		action = "expired"
	case x.Type == laneDead && x.Result == abnormal && before.Result == abnormal &&
		x.Evidence.LaneReason != before.Evidence.LaneReason:
		action = "observation_changed"
	case x.Result != before.Result && x.Type != laneDead &&
		!(x.Type == rateLow && x.Status == verifyStatus) &&
		!(x.Type == rateLow && x.Result != normal &&
			(x.Evidence.Window == "hysteresis" || before.Evidence.Window == "hysteresis")):
		action = "observation_changed"
	case !slices.EqualFunc(x.Members, before.Members, func(a, b IncidentMember) bool {
		return a.AccountID == b.AccountID && a.Result == b.Result && a.Priority == b.Priority && (a.ReleasedAt == nil) == (b.ReleasedAt == nil)
	}):
		action = "members_changed"
	}
	if action != "" {
		x.Version++
	}
	return x, action
}

type incidentCommand struct {
	Action  string `json:"action"`
	Reason  string `json:"reason"`
	Version int64  `json:"version"`
}

func manual(x Incident, c incidentCommand, actor int64, now time.Time) (Incident, error) {
	if actor <= 0 || c.Version < 1 || x.Priority == "P3" {
		return x, ErrInvalid
	}
	if c.Version != x.Version || x.ClosedAt != nil {
		return x, ErrVersionMismatch
	}
	switch c.Action {
	case "acknowledge":
		if x.Status != openStatus {
			return x, ErrConflict
		}
		x.AcknowledgedAt = &now
		x.Status = ackStatus
	case "snooze":
		if x.Status != openStatus && x.Status != ackStatus {
			return x, ErrConflict
		}
		until := now.Add(24 * time.Hour)
		x.SnoozeUntil = &until
		x.Status = knownStatus
	case "unsnooze":
		if x.SnoozeUntil == nil {
			return x, ErrConflict
		}
		x.SnoozeUntil = nil
		if x.Status != verifyStatus {
			x.Status = x.activeStatus()
		}
	case "dismiss":
		if c.Reason != "false_positive" && c.Reason != "no_action" && c.Reason != "duplicate" {
			return x, ErrInvalid
		}
		x.ClosedAt = &now
		x.Status = dismissedStatus
		x.Reason = c.Reason
		x.SnoozeUntil = nil
	default:
		return x, ErrInvalid
	}
	x.Version++
	x.ActorID = actor
	return x, nil
}
