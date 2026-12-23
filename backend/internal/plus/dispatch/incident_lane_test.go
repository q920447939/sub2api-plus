//go:build unit

package dispatch

import (
	"sync"
	"testing"
	"time"
)

func laneTestCat(groups map[int64]*CatGroup, accounts map[int64]*CatAccount) *Catalog {
	return &Catalog{complete: true, Accounts: accounts, Groups: groups, GroupIDs: sortedGroupIDs(groups)}
}

func sortedGroupIDs(groups map[int64]*CatGroup) []int64 {
	out := make([]int64, 0, len(groups))
	for id := range groups {
		out = append(out, id)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j] < out[i] {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func laneTestAccount(id, group int64, models ...string) *CatAccount {
	mm := map[string]any{}
	for _, m := range models {
		mm[m] = m
	}
	return &CatAccount{ID: id, Name: "acc" + itoa(id), Platform: "openai", Type: "apikey", Status: "active", Schedulable: true,
		Groups: []int64{group}, creds: map[string]any{"model_mapping": mm}, memo: &sync.Map{}, Models: models}
}

func laneKeyOf(group int64, model string) IncidentKey {
	return IncidentKey{laneDead, "group_model", itoa(group) + ":" + model}
}

func TestLaneNoCandidatePriorityAndEvidence(t *testing.T) {
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	groups := map[int64]*CatGroup{
		1: {ID: 1, Status: "active", Accounts: []int64{11}},
		2: {ID: 2, Status: "active", Accounts: []int64{20}},
	}
	accounts := map[int64]*CatAccount{
		11: laneTestAccount(11, 1, "other-model"),
		20: laneTestAccount(20, 2, "wanted-model"),
	}
	cat := laneTestCat(groups, accounts)
	st := &state{now: now, cat: cat, tr: testTraffic(now), cfg: DefaultConfig()}
	al := &AllocationView{Lanes: []AllocLane{{GroupID: 1, Model: "wanted-model", Mode: "dead", Reason: laneNoCandidate}}}
	facts := incidentFacts{lanes: map[laneKey]laneFact{
		{Group: 1, Model: "wanted-model"}: {Rejects: 120, LastReject: now.Add(-time.Minute), LastReq: now.Add(-time.Minute)},
	}}
	o := observations(st, al, facts)[laneKeyOf(1, "wanted-model")]
	if o.Result != abnormal || o.Priority != "P2" || o.Evidence.LaneReason != laneNoCandidate ||
		!o.Evidence.Elsewhere || o.Evidence.GroupID != 1 || o.Evidence.Model != "wanted-model" {
		t.Fatalf("supported elsewhere should be P2 no_candidate: %+v", o)
	}
	if o.Evidence.DayFail != 120 || o.Evidence.Latest.IsZero() {
		t.Fatalf("missing 24h evidence: %+v", o.Evidence)
	}

	// A 503 rejection that also lands in traffic hourly aggregation must not
	// be counted twice.
	st.tr = testTraffic(now,
		TRow{TKey: TKey{Group: 1, Account: 0, Model: "wanted-model"}, Agg: Agg{ClientErrors: 54, NoAccountFail: 54}},
		TRow{TKey: TKey{Group: 1, Account: 11, Model: "wanted-model"}, Agg: Agg{ClientErrors: 1}},
	)
	facts.lanes[laneKey{1, "wanted-model"}] = laneFact{Rejects: 120, Rejects503: 54, LastReject: now.Add(-time.Minute), LastReq: now.Add(-time.Minute)}
	o = observations(st, al, facts)[laneKeyOf(1, "wanted-model")]
	if o.Evidence.DayFail != 121 {
		t.Fatalf("503 overlap counted twice: %d", o.Evidence.DayFail)
	}
	st.tr = testTraffic(now)
	facts.lanes[laneKey{1, "wanted-model"}] = laneFact{Rejects: 120, LastReject: now.Add(-time.Minute), LastReq: now.Add(-time.Minute)}

	// Nobody on the platform supports the model: visible reminder, but not an action item.
	accounts[20] = laneTestAccount(20, 2, "some-other-model")
	o = observations(st, al, facts)[laneKeyOf(1, "wanted-model")]
	if o.Result != abnormal || o.Priority != "P3" || o.Evidence.Elsewhere {
		t.Fatalf("unsupported model should be P3: %+v", o)
	}

	// A disabled group must not count as support elsewhere.
	accounts[20] = laneTestAccount(20, 2, "wanted-model")
	groups[2].Status = "disabled"
	o = observations(st, al, facts)[laneKeyOf(1, "wanted-model")]
	if o.Priority != "P3" || o.Evidence.Elsewhere {
		t.Fatalf("disabled group counted as support: %+v", o)
	}
	groups[2].Status = "active"

	// An account with an empty mapping only means "allow all" by default; it
	// is not evidence the platform provides the model.
	accounts[20] = bareLaneAccount(20, 2)
	o = observations(st, al, facts)[laneKeyOf(1, "wanted-model")]
	if o.Priority != "P3" || o.Evidence.Elsewhere {
		t.Fatalf("empty mapping counted as explicit support: %+v", o)
	}

	// Passthrough ignores leftover model_mapping: not explicit evidence either.
	accounts[20] = laneTestAccount(20, 2, "wanted-model")
	accounts[20].extra = map[string]any{"openai_passthrough": true}
	o = observations(st, al, facts)[laneKeyOf(1, "wanted-model")]
	if o.Priority != "P3" || o.Evidence.Elsewhere {
		t.Fatalf("passthrough leftover mapping counted as support: %+v", o)
	}

	// An explicit allowed_models entry is support evidence.
	accounts[20] = bareLaneAccount(20, 2)
	accounts[20].extra = map[string]any{"allowed_models": []any{"wanted-model"}}
	o = observations(st, al, facts)[laneKeyOf(1, "wanted-model")]
	if o.Priority != "P2" || !o.Evidence.Elsewhere {
		t.Fatalf("allowed_models not counted as support: %+v", o)
	}

	// Another group that actually served the model in the last 24h is evidence
	// even without an explicit mapping.
	accounts[20] = bareLaneAccount(20, 2)
	facts.lanes[laneKey{Group: 2, Model: "wanted-model"}] = laneFact{OK: 3}
	o = observations(st, al, facts)[laneKeyOf(1, "wanted-model")]
	if o.Priority != "P2" || !o.Evidence.Elsewhere {
		t.Fatalf("24h success elsewhere not counted as support: %+v", o)
	}
	delete(facts.lanes, laneKey{Group: 2, Model: "wanted-model"})

	// Same model on a different platform does not prove this platform has it.
	groups[1].Platform, groups[2].Platform = "openai", "anthropic"
	accounts[20] = laneTestAccount(20, 2, "wanted-model")
	accounts[20].Platform = "anthropic"
	o = observations(st, al, facts)[laneKeyOf(1, "wanted-model")]
	if o.Priority != "P3" || o.Evidence.Elsewhere {
		t.Fatalf("other platform counted as support: %+v", o)
	}
	groups[1].Platform, groups[2].Platform = "", ""
}

func bareLaneAccount(id, group int64) *CatAccount {
	return &CatAccount{ID: id, Name: "acc" + itoa(id), Platform: "openai", Type: "apikey", Status: "active", Schedulable: true,
		Groups: []int64{group}, creds: map[string]any{}, extra: map[string]any{}, memo: &sync.Map{}}
}

func TestLaneDeadHealsOnlyOnRealSuccess(t *testing.T) {
	at := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	cat := laneTestCat(map[int64]*CatGroup{1: {ID: 1, Status: "active", Accounts: []int64{10}}},
		map[int64]*CatAccount{10: laneTestAccount(10, 1, "m")})
	al := &AllocationView{Lanes: []AllocLane{{GroupID: 1, Model: "m", Mode: "dead", Reason: "model_unavailable"}}}
	facts := func(ok bool, lastOK time.Time) incidentFacts {
		last := at.Add(2 * time.Minute) // the rejection at at+2min
		if lastOK.After(last) {
			last = lastOK
		}
		return incidentFacts{lanes: map[laneKey]laneFact{
			{Group: 1, Model: "m"}: {Rejects: 20, LastReject: at.Add(2 * time.Minute), LastReq: last, OK: map[bool]int64{true: 1}[ok], LastOK: lastOK},
		}}
	}
	st := func(now time.Time) *state {
		return &state{now: now, cat: cat, tr: testTraffic(now), cfg: DefaultConfig()}
	}
	x, action := evolve(Incident{}, laneObservation(st(at), al.Lanes[0], facts(false, time.Time{})))
	if action != "opened" || x.ID != 0 || x.Priority != "P0" || x.Version != 1 {
		t.Fatalf("open: %+v %q", x, action)
	}

	// Cooldown expired: a candidate is selectable again, but no request has succeeded yet.
	serving := AllocLane{GroupID: 1, Model: "m", Mode: "serving"}
	o := laneObservation(st(at.Add(time.Minute)), serving, facts(false, time.Time{}))
	if o.Result != unknown {
		t.Fatalf("selectable without success must stay unknown: %+v", o)
	}
	x2, action := evolve(x, o)
	if action != "" || x2.Version != x.Version || x2.Status != openStatus || x2.ClearedAt != nil {
		t.Fatalf("resolved without success: %+v %q", x2, action)
	}

	// Next request gets 404 again. Same incident, no new event/version churn.
	o = laneObservation(st(at.Add(2*time.Minute)), al.Lanes[0], facts(false, time.Time{}))
	o.At = at.Add(2 * time.Minute)
	x3, action := evolve(x2, o)
	if action != "" || x3.Version != x2.Version || x3.Status != openStatus {
		t.Fatalf("repeated 404 should not emit: %+v %q", x3, action)
	}
	if !x3.LastBadAt.Equal(at.Add(2 * time.Minute)) {
		t.Fatalf("last bad not refreshed: %v", x3.LastBadAt)
	}

	// A success that happened before the latest failure cannot prove recovery.
	o = laneObservation(st(at.Add(3*time.Minute)), serving, facts(true, at.Add(90*time.Second)))
	x4, action := evolve(x3, o)
	if action != "" || x4.ClearedAt != nil || x4.Status != openStatus {
		t.Fatalf("stale success resolved: %+v %q", x4, action)
	}

	// A rejection or error after the last success also means the lane is not
	// healthy yet, even when the latest request timestamp moved past it.
	late := incidentFacts{lanes: map[laneKey]laneFact{
		{Group: 1, Model: "m"}: {OK: 1, LastOK: at.Add(150 * time.Second), Rejects: 1,
			LastReject: at.Add(200 * time.Second), LastReq: at.Add(200 * time.Second)},
	}}
	o = laneObservation(st(at.Add(3*time.Minute)), serving, late)
	if o.Result != unknown {
		t.Fatalf("failure after success treated as recovery: %+v", o)
	}
	// Even if an observation claims normal, evolve refuses success older than the latest sample.
	bad := laneObservation(st(at.Add(3*time.Minute)), serving, facts(true, at.Add(150*time.Second)))
	bad.Result = normal
	bad.Evidence.Latest = at.Add(200 * time.Second)
	if x, _ := evolve(x3, bad); x.ClearedAt != nil {
		t.Fatalf("evolve accepted success before latest sample: %+v", x)
	}

	// A real success after the last failure closes the incident.
	o = laneObservation(st(at.Add(4*time.Minute)), serving, facts(true, at.Add(230*time.Second)))
	x5, action := evolve(x4, o)
	if action != "resolved" || x5.ClearedAt == nil || x5.Status != resolvedStatus || x5.Reason != "verified" {
		t.Fatalf("fresh success did not resolve: %+v %q", x5, action)
	}
}

func TestLaneDeadReasonChangeDoesNotReopen(t *testing.T) {
	at := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	key := laneKeyOf(1, "m")
	obs := func(at time.Time, reason string) observation {
		return observation{IncidentKey: key, At: at, Result: abnormal, Priority: "P0",
			Evidence: IncidentEvidence{GroupID: 1, Model: "m", LaneReason: reason}}
	}
	x, _ := evolve(Incident{}, obs(at, "model_unavailable"))
	x2, action := evolve(x, obs(at.Add(time.Minute), "model_unavailable"))
	if action != "" || x2.Version != x.Version {
		t.Fatalf("same reason should not emit: %+v %q", x2, action)
	}
	x3, action := evolve(x2, obs(at.Add(2*time.Minute), "model_denied"))
	if action != "observation_changed" || x3.Version != x.Version+1 || x3.Status != openStatus || x3.Priority != "P0" {
		t.Fatalf("reason change should be recorded once: %+v %q", x3, action)
	}
}

func TestLaneDeadNoDemandCloses(t *testing.T) {
	at := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	key := laneKeyOf(1, "m")
	x, _ := evolve(Incident{}, observation{IncidentKey: key, At: at, Result: abnormal, Priority: "P0",
		Evidence: IncidentEvidence{GroupID: 1, Model: "m", LaneReason: "model_unavailable"}})
	cat := laneTestCat(map[int64]*CatGroup{1: {ID: 1, Status: "active", Accounts: []int64{10}}},
		map[int64]*CatAccount{10: laneTestAccount(10, 1, "m")})
	st := &state{now: at.Add(time.Hour), cat: cat, tr: testTraffic(at.Add(time.Hour)), cfg: DefaultConfig()}
	o := laneObservation(st, AllocLane{GroupID: 1, Model: "m", Mode: "serving"}, incidentFacts{lanes: map[laneKey]laneFact{}})
	if o.Retire != "no_demand" {
		t.Fatalf("expected no_demand retire: %+v", o)
	}
	y, action := evolve(x, o)
	if y.ClearedAt == nil || y.Status != resolvedStatus || y.Reason != "no_demand" {
		t.Fatalf("no demand did not close: %+v %q", y, action)
	}
}

func TestRateLowHysteresisKeepsVerification(t *testing.T) {
	at := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	key := IncidentKey{rateLow, "account", "1"}
	obs := func(t time.Time, result, window string, ok, fail int64, latestOK time.Time) observation {
		return observation{IncidentKey: key, At: t, Result: result, Priority: "P1",
			Evidence: IncidentEvidence{SourceAt: t, OK: ok, Fail: fail, Window: window, LatestOK: latestOK}}
	}
	x, _ := evolve(Incident{}, obs(at, abnormal, "", 0, 50, time.Time{}))
	if x.Status != openStatus {
		t.Fatal(x)
	}
	// Band move while open must not emit an event.
	y, action := evolve(x, obs(at.Add(time.Minute), unknown, "hysteresis", 90, 18, time.Time{}))
	if action != "" || y.Version != x.Version {
		t.Fatalf("hysteresis emitted event: %+v %q", y, action)
	}
	y, action = evolve(y, obs(at.Add(2*time.Minute), abnormal, "", 0, 55, time.Time{}))
	if action != "" || y.Version != x.Version {
		t.Fatalf("rebound from band emitted event: %+v %q", y, action)
	}
	x = y
	// Healthy window starts verification.
	x, action = evolve(x, obs(at.Add(3*time.Minute), normal, "", 100, 0, at.Add(2*time.Minute+30*time.Second)))
	if action != "verifying" || x.Status != verifyStatus || x.VerifyAt == nil {
		t.Fatalf("verify not started: %+v %q", x, action)
	}
	verifyAt := *x.VerifyAt
	// Falling into the 15–20% band pauses verification without resetting it.
	y, action = evolve(x, obs(at.Add(8*time.Minute), unknown, "hysteresis", 90, 17, time.Time{}))
	if action != "" || y.Status != verifyStatus || y.VerifyAt == nil || !y.VerifyAt.Equal(verifyAt) || y.Version != x.Version {
		t.Fatalf("hysteresis reset verification: %+v %q", y, action)
	}
	x = y
	// Real deterioration still resets.
	y, action = evolve(x, obs(at.Add(9*time.Minute), abnormal, "", 0, 60, time.Time{}))
	if action != "verification_reset" || y.VerifyAt != nil || y.Status != openStatus {
		t.Fatalf("deterioration did not reset: %+v %q", y, action)
	}
	// Re-enter verification, then complete after the full interval with a new success.
	x, action = evolve(y, obs(at.Add(10*time.Minute), normal, "", 100, 0, at.Add(9*time.Minute+30*time.Second)))
	if action != "verifying" {
		t.Fatalf("restart verify: %+v %q", x, action)
	}
	x, action = evolve(x, obs(at.Add(21*time.Minute), normal, "", 100, 0, at.Add(20*time.Minute)))
	if action != "resolved" || x.ClearedAt == nil {
		t.Fatalf("verify did not complete: %+v %q", x, action)
	}
}

func TestLaneDeadSnoozedDownrankClearsSnooze(t *testing.T) {
	at := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	key := laneKeyOf(1, "wanted-model")
	cat := laneTestCat(map[int64]*CatGroup{
		1: {ID: 1, Status: "active", Accounts: []int64{11}},
		2: {ID: 2, Status: "active", Accounts: []int64{20}},
	}, map[int64]*CatAccount{
		11: laneTestAccount(11, 1, "other"),
		20: laneTestAccount(20, 2, "wanted-model"),
	})
	st := func(now time.Time) *state {
		return &state{now: now, cat: cat, tr: testTraffic(now), cfg: DefaultConfig()}
	}
	al := &AllocationView{Lanes: []AllocLane{{GroupID: 1, Model: "wanted-model", Mode: "dead", Reason: laneNoCandidate}}}
	f := incidentFacts{lanes: map[laneKey]laneFact{
		{Group: 1, Model: "wanted-model"}: {Rejects: 20, LastReject: at.Add(-time.Minute), LastReq: at.Add(-time.Minute)},
	}}
	x, _ := evolve(Incident{}, observations(st(at), al, f)[key])
	if x.Priority != "P2" || x.Status != openStatus {
		t.Fatalf("open: %+v", x)
	}
	x, err := manual(x, incidentCommand{Action: "snooze", Version: x.Version}, 5, at)
	if err != nil || x.Status != knownStatus || x.SnoozeUntil == nil {
		t.Fatalf("snooze: %v %+v", err, x)
	}
	// The only supporting account leaves: no one supports the model now, so
	// the reminder becomes a P3 tip and must leave the paused tab.
	cat.Accounts[20] = laneTestAccount(20, 2, "other")
	o := observations(st(at.Add(time.Minute)), al, f)[key]
	if o.Priority != "P3" {
		t.Fatalf("expected P3: %+v", o)
	}
	y, action := evolve(x, o)
	if y.Priority != "P3" || y.SnoozeUntil != nil || y.Status != openStatus || action != "deescalated" {
		t.Fatalf("downgraded P3 kept snooze: %+v %q", y, action)
	}
}

func TestRateLowHysteresisPauseUpkeep(t *testing.T) {
	at := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	key := IncidentKey{rateLow, "account", "1"}
	obs := func(t time.Time, result, window string, ok, fail int64, latestOK time.Time) observation {
		return observation{IncidentKey: key, At: t, Result: result, Priority: "P1",
			Evidence: IncidentEvidence{SourceAt: t, OK: ok, Fail: fail, Window: window, LatestOK: latestOK}}
	}
	x, _ := evolve(Incident{}, obs(at, abnormal, "", 0, 50, time.Time{}))
	x, err := manual(x, incidentCommand{Action: "snooze", Version: x.Version}, 5, at)
	if err != nil || x.Status != knownStatus {
		t.Fatal(err, x)
	}
	// Snooze expires while the window stays in the hysteresis band: the status
	// must return to open instead of staying snoozed with no snooze_until.
	exp := at.Add(24*time.Hour + time.Minute)
	y, action := evolve(x, obs(exp, unknown, "hysteresis", 55, 10, time.Time{}))
	if y.SnoozeUntil != nil || y.Status != openStatus || action != "expired" {
		t.Fatalf("hysteresis snooze expiry not applied: %+v %q", y, action)
	}
	// Verification older than 20 minutes must be discarded in the band too.
	x, _ = evolve(y, obs(exp.Add(time.Minute), normal, "", 100, 0, exp.Add(30*time.Second)))
	if x.Status != verifyStatus || x.VerifyAt == nil {
		t.Fatalf("verify not started: %+v", x)
	}
	z, _ := evolve(x, obs(exp.Add(22*time.Minute), unknown, "hysteresis", 90, 17, time.Time{}))
	if z.VerifyAt != nil || !z.VerifySample.IsZero() || z.Status != openStatus {
		t.Fatalf("stale verification survived hysteresis band: %+v", z)
	}
}

func TestLaneDeadReasonFromCooldown(t *testing.T) {
	now := time.Now()
	cold := NewLaneCooldown()
	cold.Now = func() time.Time { return now }
	s := &Service{Policy: NewPolicy(nil, cold)}
	lane := AllocLane{GroupID: 1, Model: "m", Mode: "dead", Rows: []AllocRow{{AccountID: 10, Gate: "block"}}}
	if got := s.laneDeadReason(lane); got != "blocked" {
		t.Fatalf("no reason: %q", got)
	}
	cold.Put(CooldownEntry{AccountID: 10, Model: "m", Code: ReasonModelUnavailable, Status: 404, Until: now.Add(10 * time.Minute), ObservedAt: now})
	if got := s.laneDeadReason(lane); got != "model_unavailable" {
		t.Fatalf("404: %q", got)
	}
	cold.Put(CooldownEntry{AccountID: 10, Model: "m", Code: ReasonModelDenied, Status: 403, Until: now.Add(10 * time.Minute), ObservedAt: now})
	if got := s.laneDeadReason(lane); got != "model_denied" {
		t.Fatalf("403: %q", got)
	}
}

func TestLaneDeadNoCandidateDismissedRollsToP0(t *testing.T) {
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	groups := map[int64]*CatGroup{
		1: {ID: 1, Status: "active", Accounts: []int64{11}},
		2: {ID: 2, Status: "active", Accounts: []int64{20}},
	}
	accounts := map[int64]*CatAccount{
		11: laneTestAccount(11, 1, "other-model"),
		20: laneTestAccount(20, 2, "wanted-model"),
	}
	cat := laneTestCat(groups, accounts)
	st := func(at time.Time) *state { return &state{now: at, cat: cat, tr: testTraffic(at), cfg: DefaultConfig()} }
	facts := func(at time.Time, rejects int64) incidentFacts {
		return incidentFacts{lanes: map[laneKey]laneFact{
			{Group: 1, Model: "wanted-model"}: {Rejects: rejects, LastReject: at.Add(-time.Second), LastReq: at.Add(-time.Second)},
		}}
	}
	noCandidate := AllocLane{GroupID: 1, Model: "wanted-model", Mode: "dead", Reason: laneNoCandidate}
	o := laneObservation(st(now), noCandidate, facts(now, 120))
	x, _ := evolve(Incident{}, o)
	if x.Priority != "P2" || x.Evidence.LaneReason != laneNoCandidate {
		t.Fatalf("open P2 no_candidate: %+v", x)
	}
	x, err := manual(x, incidentCommand{Action: "dismiss", Version: x.Version, Reason: "no_action"}, 9, now)
	if err != nil {
		t.Fatal(err)
	}

	// The same P2 reminder persisting stays dismissed.
	o2 := laneObservation(st(now.Add(time.Minute)), noCandidate, facts(now.Add(time.Minute), 120))
	if _, roll := nextEpisode(x, o2); roll {
		t.Fatal("persistent no_candidate reminder rolled")
	}

	// An account is added and the lane becomes a P0 blocked route: new episode.
	accounts[12] = laneTestAccount(12, 1, "wanted-model")
	groups[1].Accounts = []int64{11, 12}
	at := now.Add(2 * time.Minute)
	blocked := AllocLane{GroupID: 1, Model: "wanted-model", Mode: "dead", Reason: "model_unavailable", Rows: []AllocRow{{AccountID: 12, Gate: "block"}}}
	o3 := laneObservation(st(at), blocked, facts(at, 3))
	if o3.Result != abnormal || o3.Priority != "P0" {
		t.Fatalf("blocked lane observation: %+v", o3)
	}
	end, roll := nextEpisode(x, reconcileScope(x, o3, cat))
	if !roll || end.Status != dismissedStatus || end.ClearedAt == nil {
		t.Fatalf("P0 after dismissed no_candidate not superseded: %+v %v", end, roll)
	}
	next, action := evolve(Incident{}, o3)
	if action != "opened" || next.Priority != "P0" || next.Status != openStatus {
		t.Fatalf("new P0 not opened: %+v %q", next, action)
	}

	// A dismissed P0 stays dismissed while the same blockage persists.
	oldP0, err := manual(next, incidentCommand{Action: "dismiss", Version: next.Version, Reason: "no_action"}, 9, at)
	if err != nil {
		t.Fatal(err)
	}
	o4 := laneObservation(st(at.Add(time.Minute)), blocked, facts(at.Add(time.Minute), 3))
	if _, roll := nextEpisode(oldP0, o4); roll {
		t.Fatal("persistent P0 blockage rolled")
	}
}
