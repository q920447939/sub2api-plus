package dispatch

import (
	"slices"
	"time"
)

// Only a successful full catalog load authorizes departures. Absence from a
// reading batch, a filtered list or a failed query has no such meaning.
func reconcileScope(x Incident, o observation, cat *Catalog) observation {
	if cat == nil || !cat.complete || (cat.Accounts == nil && x.Type != laneDead) {
		return o
	}
	// An upstream auth failure can itself cause status=error. It is
	// not an operator disabling the account or turning off scheduling.
	disabled := func(a *CatAccount) bool { return a.Status == "disabled" || !a.Schedulable }
	switch x.Type {
	case balanceLow:
		o.Exits = map[int64]string{}
		for _, m := range x.Members {
			a := cat.Accounts[m.AccountID]
			switch {
			case a == nil:
				o.Exits[m.AccountID] = "deleted"
			case disabled(a):
				o.Exits[m.AccountID] = "disabled"
			case incidentSite(a) != x.IncidentKey:
				o.Exits[m.AccountID] = "moved"
			case a.proxied && !m.Evidence.Proxied && siteUnblocked(o, m.AccountID):
				o.Exits[m.AccountID] = "proxy"
			}
		}
	case keyInvalid, rateLow, zeroWeight, repeatPause:
		if len(x.Members) == 1 && cat.Accounts != nil {
			id := x.Members[0].AccountID
			if a := cat.Accounts[id]; a == nil || disabled(a) {
				o.Retire = "out_of_scope"
			}
		}
	case laneDead:
		// Candidate count and traffic are not evidence of a removed route.
		if id := x.Evidence.GroupID; id > 0 && cat.Groups != nil && !cat.Groups[id].Active() {
			o.Retire = "out_of_scope"
		}
	case detectFail, detectStale:
		if len(x.Members) == 1 {
			if a := cat.Accounts[x.Members[0].AccountID]; a != nil && !disabled(a) && !a.Serving() {
				return o
			}
		}
		if o.Evidence.PlanID == 0 && cat.detComplete {
			o.Retire = "out_of_scope"
		}
	}
	return o
}

func siteUnblocked(o observation, id int64) bool {
	for _, m := range o.Members {
		if m.AccountID == id {
			return m.gateKnown && !m.Evidence.Blocked
		}
	}
	return false
}

// Dismissal acknowledges the affected set at that instant, not all future
// incidents at this URL. Close the old reservation before inserting the
// successor in the same transaction. Keep its operator and close reason.
func nextEpisode(old Incident, o observation) (Incident, bool) {
	if old.Status != dismissedStatus || old.ClearedAt != nil || old.ClosedAt == nil || !o.At.After(*old.ClosedAt) || !o.At.After(old.ObservedAt) {
		return old, false
	}
	switch old.Type {
	case balanceLow:
		merged := mergeSite(old.Members, o)
		distinct := false
		for _, m := range merged.Members {
			if m.ReleasedAt == nil && m.Result == abnormal && m.JoinedAt.Equal(o.At) {
				distinct = true
			}
		}
		if !distinct {
			return old, false
		}
	case rateLow:
		boundary := old.QuietSince
		if boundary == nil {
			boundary = old.VerifyAt
		}
		if o.Result != abnormal || boundary == nil || !o.Evidence.LastFailure.After(laterTime(*old.ClosedAt, *boundary)) {
			return old, false
		}
	case laneDead:
		// A dismissed no_candidate reminder (P2) only said "no serving account
		// maps this model here". Once one is added and the lane becomes a P0
		// blocked route, that is a new failure, not the same reminder.
		if old.Evidence.LaneReason != laneNoCandidate || o.Result != abnormal || o.Priority != "P0" {
			return old, false
		}
	default:
		return old, false
	}
	old.Members = slices.Clone(old.Members)
	for i, m := range old.Members {
		if m.ReleasedAt == nil {
			old.Members[i].ReleasedAt = &o.At
			old.Members[i].ReleaseReason = "superseded"
			if why := o.Exits[m.AccountID]; why != "" {
				old.Members[i].ReleaseReason = why
			}
		}
	}
	old.ObservedAt = o.At
	old.ClearedAt = &o.At
	old.Version++
	return old, true
}

// A cause is established only with a currently abnormal member and an
// attributed failure. Unknown evidence can preserve, never create, a link.
func linkedCause(x Incident, o observation, live map[IncidentKey]Incident, changes map[IncidentKey]IncidentEvent, byID map[int64]IncidentKey) int64 {
	if x.ClearedAt != nil {
		return 0
	}
	lookup := func(k IncidentKey) Incident {
		if v, ok := changes[k]; ok {
			return v.After
		}
		return live[k]
	}
	if len(x.Members) == 0 {
		return 0
	}
	id := x.Members[0].AccountID
	if o.Result == abnormal && o.Cause.Type != "" {
		c := lookup(o.Cause)
		if c.ClearedAt == nil && c.Result == abnormal {
			for _, m := range c.Members {
				if m.AccountID == id && m.ReleasedAt == nil && (c.Type != balanceLow || m.Result == abnormal) {
					return c.ID
				}
			}
		}
	}
	if x.CauseID == 0 || o.Result == normal || (o.Result == abnormal && o.Evidence.Reason != "" && o.Cause.Type == "") {
		return 0
	}
	k, ok := byID[x.CauseID]
	if !ok {
		return 0
	}
	c := lookup(k)
	if c.ID != x.CauseID || c.ClearedAt != nil || c.Result == normal {
		return 0
	}
	for _, m := range c.Members {
		if m.AccountID == id && m.ReleasedAt == nil && (o.Result == unknown || o.Evidence.Reason == "" || o.Cause == k) {
			return c.ID
		}
	}
	return 0
}

func laterTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
