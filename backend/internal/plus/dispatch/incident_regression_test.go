//go:build unit

package dispatch

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestIncidentSparse(t *testing.T) {
	now := time.Now().UTC()
	tick := func(min int, ok, fail int64, latest int) observation {
		return rateObservation(&CatAccount{ID: 1}, now.Add(time.Duration(min)*time.Minute), rateFact{ok: ok, fail: fail, latest: now.Add(time.Duration(latest) * time.Minute)}, Agg{Requests: 1000}, 50, "test", false)
	}
	old, _ := evolve(Incident{}, tick(0, 20, 30, -1))
	x, _ := evolve(old, tick(2, 50, 0, 1))
	y, action := evolve(x, tick(3, 49, 0, 2))
	if action != "" || x.Version != y.Version || y.VerifyAt == nil {
		t.Errorf("49 samples reset verification: %s", action)
	}
	y, _ = evolve(y, tick(12, 50, 0, 11))
	if y.Status != resolvedStatus {
		t.Error("lost progress at sample boundary")
	}
	x, _ = evolve(old, tick(16, 0, 0, 15))
	if x.ClearedAt != nil || x.VerifyAt != nil {
		t.Fatal("silence is not successful")
	}
	x, _ = evolve(x, tick(17, 1, 0, 16))
	x, _ = evolve(x, tick(27, 1, 0, 16))
	if x.ClearedAt != nil {
		t.Fatal("duplicate confirmation")
	}
	x, _ = evolve(x, tick(28, 2, 0, 27))
	if x.ClearedAt == nil {
		t.Fatal("two fresh successes after failures aged out should clear")
	}
}

func TestIncidentProbeGrace(t *testing.T) {
	now := time.Now().UTC()
	r := BillingReading{Status: BillingOK, At: now.Add(-time.Hour), NextAt: now.Add(-time.Minute), Balance: fptr(0)}
	m, _ := billingFacts(&CatAccount{ID: 1}, now, []BillingReading{r}, GateState{}, DefaultConfig(), true)
	if m.Result != abnormal {
		t.Error("due but within polling tick")
	}
	m, _ = billingFacts(&CatAccount{ID: 1}, now.Add(billingTick+time.Minute), []BillingReading{r}, GateState{}, DefaultConfig(), true)
	if m.Result != unknown {
		t.Error("stale evidence")
	}
}

func TestIncidentDetectionCompletion(t *testing.T) {
	d := plainDet()
	d.Plans = []Plan{{ID: 9, ItemID: 1, Platform: "anthropic", Models: []string{"a"}, IntervalMinutes: 10, Enabled: true}}
	st := &state{now: time.Now().UTC(), cat: testCatalog(), det: d, cfg: DefaultConfig()}
	a := st.cat.Accounts[11]
	a.Direct = true
	for _, out := range []string{OutcomeFail, OutcomeLow} {
		d.runs["1|k11|a"] = []Run{{Outcome: out, QueuedAt: st.now}}
		obs := detectObservations(st, a)
		if len(obs) != 2 || obs[0].Result != normal {
			t.Errorf("%s is completed", out)
		}
	}
	a.Direct = false
	if len(detectObservations(st, a)) != 0 {
		t.Error("non-direct account in detector scope")
	}
}

func TestIncidentConfirmedDeparture(t *testing.T) {
	now := time.Now().UTC()
	for _, why := range []string{"disabled", "deleted", "moved", "proxy", "missing"} {
		cat := &Catalog{complete: true, Accounts: map[int64]*CatAccount{}}
		o := observation{At: now}
		for id := int64(1); id <= 5; id++ {
			a := &CatAccount{ID: id, BaseURL: "https://example.test/v1", Status: "active", Schedulable: true}
			cat.Accounts[id] = a
			o.IncidentKey = incidentSite(a)
			o.Members = append(o.Members, IncidentMember{AccountID: id, Priority: "P0", Result: abnormal, Evidence: IncidentEvidence{SourceAt: now}})
		}
		x, _ := evolve(Incident{}, o)
		o.At = now.Add(time.Minute)
		o.Members = o.Members[:4]
		for i := range o.Members {
			o.Members[i].Result = normal
			o.Members[i].Evidence.SourceAt = o.At
		}
		switch why {
		case "disabled":
			cat.Accounts[5].Schedulable = false
		case "deleted":
			delete(cat.Accounts, 5)
		case "moved":
			cat.Accounts[5].BaseURL = "https://new.test"
		case "proxy":
			cat.Accounts[5].proxied = true
			o.Members = append(o.Members, IncidentMember{AccountID: 5, gateKnown: true, Result: unknown})
		}
		y, _ := evolve(x, reconcileScope(x, o, nil))
		if y.ClearedAt != nil {
			t.Fatal("incomplete directory")
		}
		y, _ = evolve(x, reconcileScope(x, o, cat))
		if why == "missing" {
			if y.ClearedAt != nil || y.Members[4].Result != unknown {
				t.Fatal(y)
			}
			continue
		}
		if y.ClearedAt == nil || y.Members[4].ReleaseReason != why {
			t.Fatal(why, y)
		}
	}
}
func TestIncidentCredentialBoundary(t *testing.T) {
	now := time.Now().UTC()
	q := newIncidentSuccesses()
	a := &CatAccount{ID: 1, Type: "apikey", BaseURL: "https://example.test"}
	a.CredKey = credKey(1, a.Type, a.BaseURL, "fixture-only")
	q.record(&service.Account{ID: 1, Type: a.Type, Credentials: map[string]any{"api_key": "fixture-only", "base_url": a.BaseURL}}, now.Add(-time.Minute))
	proof := <-q
	a.incidentToken = proof.FP
	if proof.FP == "" || proof.ID != a.ID {
		t.Fatal("proof identity")
	}
	cf := credentialFacts{fp: a.CredKey, successFP: proof.FP, changed: now.Add(-2 * time.Minute), success: proof.At}
	run := func(c credentialFacts, rs ...BillingReading) (IncidentMember, observation) {
		return credentialBilling(a, now, rs, GateState{}, DefaultConfig(), true, c, true)
	}
	skip := BillingReading{AccountID: 1, At: proof.At, incidentStarted: proof.At, Status: BillingSkipped, Kind: BillingUnsupported, incidentFP: a.CredKey}
	m, k := run(cf, skip)
	if k.Result != normal || m.Result != normal {
		t.Fatal("fresh success after reset")
	}
	bad := cf
	bad.fp = "other"
	if m, k = run(bad, skip); k.Result != unknown || m.Result != unknown {
		t.Fatal("wrong credential")
	}
	bad = cf
	bad.changed = now
	if m, k = run(bad, skip); k.Result != unknown || m.Result != unknown {
		t.Fatal("old success")
	}
	if m, _ = run(cf, BillingReading{Status: BillingFailed, At: now}); m.Result != unknown {
		t.Fatal("failed query")
	}
	if m, _ = run(cf, BillingReading{Status: BillingOK, At: now, Balance: fptr(0), incidentFP: a.CredKey}); m.Result != abnormal {
		t.Fatal("still low")
	}
	cf.success = time.Time{}
	if m, k = run(cf, BillingReading{AccountID: 1, At: now, incidentStarted: now, Unlimited: true, Status: BillingOK, incidentFP: a.CredKey}); m.Result != normal || k.Result != normal {
		t.Fatal("unlimited")
	}
	if _, k = run(cf, BillingReading{AccountID: 1, At: now, incidentStarted: now, Unlimited: true, Status: BillingOK, incidentFP: "old"}); k.Result != unknown {
		t.Fatal("old billing")
	}
}
func TestIncidentLegacyProjection(t *testing.T) {
	x := Incident{IncidentKey: IncidentKey{rateLow, "account", "11"}, Members: []IncidentMember{{AccountID: 11}}, Status: openStatus, Priority: "P2"}
	v := Overview{Incidents: []Incident{x, {Status: verifyStatus, Priority: "P1"}, {Status: openStatus, Priority: "P3"}}}
	v.projectLegacy(testCatalog())
	if len(v.Todo) != 1 || v.Todo[0].Name != "acc11" || len(v.Todo[0].Groups) != 1 || v.Todo[0].Groups[0] != "g" {
		t.Fatal(v.Todo)
	}
}

func TestIncidentCauseAndDismissedWindow(t *testing.T) {
	now := time.Now().UTC()
	a := &CatAccount{ID: 1, BaseURL: "https://example.test"}
	site := incidentSite(a)
	initial := rateObservation(a, now, rateFact{ok: 70, fail: 30, reason: "余额不足", latest: now.Add(-time.Second), lastFail: now.Add(-time.Second)}, Agg{}, 50, "test", false)
	x, _ := evolve(Incident{}, initial)
	c := Incident{ID: 5, IncidentKey: site, Result: abnormal, Members: []IncidentMember{{AccountID: 1, Result: abnormal}}}
	changes := map[IncidentKey]IncidentEvent{}
	live := map[IncidentKey]Incident{site: c}
	ids := map[int64]IncidentKey{5: site}
	if linkedCause(x, initial, live, changes, ids) != 5 {
		t.Fatal("unchanged active cause")
	}
	c.Result = unknown
	changes[site] = IncidentEvent{After: c}
	if linkedCause(x, initial, live, changes, ids) != 0 {
		t.Fatal("unknown cause created")
	}
	x.CauseID = 5
	if linkedCause(x, initial, live, changes, ids) != 5 {
		t.Fatal("temporary missing fact dropped cause")
	}
	c.ClearedAt = &now
	changes[site] = IncidentEvent{After: c}
	if linkedCause(x, initial, live, changes, ids) != 0 {
		t.Fatal("cleared cause retained")
	}
	x, err := manual(x, incidentCommand{Action: "dismiss", Version: 1, Reason: "duplicate"}, 7, now)
	if err != nil {
		t.Fatal(err)
	}
	initial.At = now.Add(time.Minute)
	if _, roll := nextEpisode(x, initial); roll {
		t.Fatal("persistent failure")
	}
	quiet := rateObservation(a, now.Add(17*time.Minute), rateFact{}, Agg{Requests: 9999}, 50, "test", false)
	x, _ = evolve(x, quiet)
	if x.ClearedAt != nil || x.QuietSince == nil {
		t.Fatal("zero traffic counted as recovery")
	}
	rising := rateObservation(a, now.Add(18*time.Minute), rateFact{fail: 1, latest: now.Add(17 * time.Minute), lastFail: now.Add(17 * time.Minute)}, Agg{}, 50, "test", false)
	x, _ = evolve(x, rising)
	initial.At = now.Add(20 * time.Minute)
	initial.Evidence.LastFailure = initial.At.Add(-time.Minute)
	if _, roll := nextEpisode(x, initial); !roll {
		t.Fatal("new outbreak after silence")
	}
}
func TestIncidentPlannerBoundaries(t *testing.T) {
	d := plainDet()
	now := time.Now().UTC()
	p := Plan{ID: 9, ItemID: 1, Platform: "anthropic", Models: []string{"a"}, AccountIDs: []int64{11}, IntervalMinutes: 10, Enabled: true, CreatedAt: now.Add(-time.Hour)}
	d.Plans = []Plan{p}
	st := &state{now: now, cat: testCatalog(), cfg: DefaultConfig(), det: d}
	d.runs["1|k11|a"] = []Run{{QueuedAt: now, Status: RunQueued}, {QueuedAt: now, Outcome: OutcomeSkipped}, {QueuedAt: now.Add(-time.Hour), Outcome: OutcomeError}, {QueuedAt: now.Add(-time.Hour), Outcome: OutcomeError}, {QueuedAt: now.Add(-time.Hour), Outcome: OutcomeError}}
	got := planObservations(st)
	if len(got) != 1 || got[11][0].Result != abnormal || got[11][1].Result != abnormal {
		t.Fatal("queue must not clear", got)
	}
	st.cfg.Detect = false
	if len(planObservations(st)) != 0 {
		t.Fatal("disabled")
	}
	st.cfg.Detect = true
	d.Plans[0].Models = []string{"not-supported"}
	if len(planObservations(st)) != 0 {
		t.Fatal("model not covered")
	}
	st.cat.complete = true
	st.cat.detComplete = true
	x, _ := evolve(Incident{}, got[11][0])
	y, action := evolve(x, reconcileScope(x, observation{IncidentKey: x.IncidentKey, At: now.Add(time.Minute), Result: unknown}, st.cat))
	if y.Reason != "out_of_scope" || action != "out_of_scope" {
		t.Fatal(y, action)
	}
}
func TestIncidentReceiptAndSkew(t *testing.T) {
	at := time.Now().UTC()
	for _, tc := range []struct {
		status, want string
		age          time.Duration
	}{
		{BillingOK, "success", 0}, {BillingFailed, "failed", 0}, {BillingSkipped, "skipped", 0}, {BillingOK, "accepted", time.Minute},
	} {
		t1 := at.Add(-tc.age)
		if got := readResult(BillingSummary{At: &t1, Status: tc.status}, nil, at); got != tc.want {
			t.Fatal(got, tc)
		}
	}
	g := GateState{Kind: GateKindBalance, State: GateStateEmpty, ObservedAt: at.Add(time.Second)}
	m, _ := billingFacts(&CatAccount{ID: 1}, at, nil, g, DefaultConfig(), true)
	if m.Result != abnormal {
		t.Fatal("same tick gate")
	}
	g.ObservedAt = at.Add(time.Minute)
	m, _ = billingFacts(&CatAccount{ID: 1}, at, nil, g, DefaultConfig(), true)
	if m.Result != unknown {
		t.Fatal("far future gate")
	}
}
