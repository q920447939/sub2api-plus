//go:build unit

package dispatch

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func plainDet() *Detection {
	return &Detection{Items: []Item{{ID: 1, Name: "糖果题", Type: "graded", Enabled: true}},
		runs: map[string][]Run{}, reg: NewRegistry(&GradedDetector{})}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func TestSiteEpisode(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var key IncidentKey
	var batch []IncidentMember
	for id := int64(1); id <= 5; id++ {
		a := &CatAccount{ID: id, BaseURL: []string{"https://EXAMPLE.org/", "https://example.org/v1/"}[id%2]}
		if id == 1 {
			key = incidentSite(a)
		}
		if incidentSite(a) != key {
			t.Fatal("split site")
		}
		m, _ := billingFacts(a, at, []BillingReading{{Status: BillingOK, Balance: fptr(0), At: at}}, GateState{}, DefaultConfig(), true)
		batch = append(batch, m)
	}
	for _, url := range []string{"", "foo", "://host", "https://bad host", "https://u:pw@site", "https://a.example?key=secret"} {
		if incidentSite(&CatAccount{ID: 1, BaseURL: url}) == incidentSite(&CatAccount{ID: 2, BaseURL: url}) {
			t.Fatal(url)
		}
	}
	if incidentSite(&CatAccount{BaseURL: "https://different.org/v1"}) == key {
		t.Fatal("merged domains")
	}
	o := observation{IncidentKey: key, At: at, Members: batch}
	x, event := evolve(Incident{}, o)
	if event != "opened" || len(x.Members) != 5 || x.Priority != "P0" {
		t.Fatal(x)
	}
	o.At = at.Add(time.Minute)
	for i := range batch[:4] {
		batch[i].Result = normal
		batch[i].Evidence.SourceAt = o.At
	}
	o.Members = batch[:4]
	x, _ = evolve(x, o)
	if x.ClosedAt != nil || x.Members[4].ReleasedAt != nil || x.Members[3].ReleasedAt == nil {
		t.Fatal("missing member resolved")
	}
	o.At = o.At.Add(time.Minute)
	batch[4].Result = normal
	o.Members = batch
	x, _ = evolve(x, o)
	if x.ClosedAt != nil {
		t.Fatal("same reading")
	}
	batch[4].Evidence.SourceAt = o.At
	o.At = o.At.Add(time.Minute)
	x, event = evolve(x, o)
	if event != "resolved" || x.ClearedAt == nil {
		t.Fatal(x)
	}
}

func TestBillingValidityAndGate(t *testing.T) {
	at := time.Now().UTC()
	a := &CatAccount{ID: 1, CredKey: "fixture"}
	c := DefaultConfig()
	for _, tc := range []struct {
		bal            float64
		status         string
		age            time.Duration
		want, priority string
	}{
		{0, BillingOK, 0, abnormal, "P0"}, {6, BillingOK, 0, abnormal, "P1"}, {12, BillingOK, 0, abnormal, "P2"}, {50, BillingOK, 0, normal, "P2"},
		{60, BillingFailed, 0, unknown, "P2"}, {8, BillingOK, 7 * time.Hour, unknown, "P2"},
	} {
		rs := []BillingReading{{At: at.Add(-tc.age), Status: tc.status, Balance: fptr(tc.bal)}, {At: at.Add(-tc.age - time.Hour), Status: BillingOK, Balance: fptr(tc.bal + 1)}}
		rs[0].AccountID = a.ID
		rs[0].incidentFP = a.CredKey
		rs[0].incidentStarted = rs[0].At
		m, _ := credentialBilling(a, at, rs, GateState{}, c, true, credentialFacts{fp: a.CredKey}, true)
		if m.Result != tc.want || m.Priority != tc.priority {
			t.Fatal(tc, m)
		}
	}
	g := GateState{State: GateStateEmpty, Kind: GateKindBalance, ObservedAt: at}
	m, _ := billingFacts(a, at, nil, g, c, true)
	if !m.Evidence.Blocked || m.Priority != "P0" {
		t.Fatal(m)
	}
	until := at.Add(6 * time.Hour)
	g.AckUntil = &until
	m, _ = billingFacts(a, at, []BillingReading{{Status: BillingOK, Balance: fptr(10), At: at.Add(-time.Minute)}}, g, c, true)
	if m.Result != unknown {
		t.Fatal("manual ack was treated as normal")
	}
}

func TestRateRequiresIndependentSamples(t *testing.T) {
	at := time.Now().UTC()
	a := &CatAccount{ID: 1}
	observe := func(tick, latest int, good, bad int64) observation {
		return rateObservation(a, at.Add(time.Duration(tick)*time.Minute), rateFact{ok: good, fail: bad, latest: at.Add(time.Duration(latest) * time.Minute)}, Agg{Requests: 999}, 50, "test", true)
	}
	for _, o := range []observation{observe(0, -1, 0, 49), observe(0, -1, 80, 29), observe(0, -1, 121, 30)} {
		if x, _ := evolve(Incident{}, o); x.Version != 0 {
			t.Fatal(x)
		}
	}
	x, _ := evolve(Incident{}, observe(0, -1, 120, 30))
	if x.Priority != "P2" || !x.Evidence.Reduced {
		t.Fatal(x)
	}
	x, event := evolve(x, observe(1, 0, 30, 30))
	if event != "escalated" {
		t.Fatal(x)
	}
	x, event = evolve(x, observe(2, 1, 70, 30))
	if event != "deescalated" {
		t.Fatal(x)
	}
	x, _ = evolve(x, observe(3, 2, 100, 0))
	if x.Status != verifyStatus {
		t.Fatal(x)
	}
	x, _ = evolve(x, observe(4, 3, 100, 0))
	if x.ClosedAt != nil {
		t.Fatal("short ticks")
	}
	x, _ = evolve(x, observe(5, 4, 2, 1))
	if x.Status != openStatus || x.VerifyAt != nil {
		t.Fatal(x)
	}
	x, _ = evolve(x, observe(6, 5, 100, 0))
	x, _ = evolve(x, observe(16, 5, 100, 0))
	if x.ClosedAt != nil {
		t.Fatal("cached samples")
	}
	x, _ = evolve(x, observe(17, 16, 100, 0))
	if x.Status != resolvedStatus {
		t.Fatal(x)
	}
}

func TestKnownAndDismissed(t *testing.T) {
	at := time.Now().UTC()
	o := accountObservation(&CatAccount{ID: 1}, at, keyInvalid, "P0")
	o.Result = abnormal
	o.Evidence.SourceAt = at
	x, _ := evolve(Incident{}, o)
	x, err := manual(x, incidentCommand{Action: "snooze", Version: 1}, 5, at)
	if err != nil || x.Status != knownStatus {
		t.Fatal(err, x)
	}
	o.At = at.Add(24 * time.Hour)
	x, ev := evolve(x, o)
	if ev != "expired" || x.Status != openStatus {
		t.Fatal(x)
	}
	cmd := incidentCommand{Action: "dismiss", Version: x.Version}
	if _, err = manual(x, cmd, 5, o.At); err == nil {
		t.Fatal("missing reason")
	}
	cmd.Reason = "no_action"
	x, err = manual(x, cmd, 5, o.At)
	if err != nil {
		t.Fatal(err)
	}
	o.At = o.At.Add(time.Minute)
	x, ev = evolve(x, o)
	if ev != "" || x.Status != dismissedStatus || x.ClearedAt != nil {
		t.Fatal(x)
	}
	o.At = o.At.Add(time.Minute)
	o.Result = normal
	o.Evidence.SourceAt = o.At
	x, ev = evolve(x, o)
	if ev != "cleared" || x.Status != dismissedStatus || x.Reason != "no_action" {
		t.Fatal(x)
	}
}

func TestDetectAndLaneEvidence(t *testing.T) {
	now := time.Now().UTC()
	d := plainDet()
	d.Plans = []Plan{{ID: 9, ItemID: 1, Platform: "anthropic", Models: []string{"a"}, IntervalMinutes: 10, Enabled: true}}
	rs := []Run{}
	for i := 0; i < 3; i++ {
		rs = append(rs, Run{QueuedAt: now.Add(-time.Duration(21+i) * time.Minute), Outcome: OutcomeError, Error: "secret-value"})
	}
	d.runs["1|k11|a"] = rs
	st := &state{now: now, cat: testCatalog(), tr: testTraffic(now), det: d, cfg: DefaultConfig()}
	arr := detectObservations(st, st.cat.Accounts[11])
	if len(arr) != 2 || arr[0].Result != abnormal || arr[1].Result != abnormal {
		t.Fatal(arr)
	}
	raw, _ := json.Marshal(arr)
	if strings.Contains(string(raw), "secret-value") {
		t.Fatal("raw error leak")
	}
	rs[0] = Run{QueuedAt: now, Outcome: OutcomePass}
	arr = detectObservations(st, st.cat.Accounts[11])
	if arr[0].Result != normal || arr[1].Result != normal {
		t.Fatal(arr)
	}
	al := &AllocationView{}
	for i := int64(1); i <= 12; i++ {
		al.Lanes = append(al.Lanes, AllocLane{GroupID: i, Model: "a", Mode: "dead"})
	}
	n := 0
	for _, o := range observations(st, al, incidentFacts{}) {
		if o.Type == laneDead && o.Result == abnormal {
			n++
		}
	}
	if n != 12 {
		t.Fatal(n)
	}
}

func TestIncidentP3AndCoexistence(t *testing.T) {
	now := time.Now().UTC()
	cat := testCatalog()
	a := cat.Accounts[10]
	a.CreatedAt = now.Add(-time.Hour)
	st := &state{cat: cat, now: now, cfg: DefaultConfig(), tr: testTraffic(now), rules: []Rule{{GroupID: 1, AccountID: 10, Weight: 0, Source: SourceManual}}}
	f := incidentFacts{gates: map[int64]GateState{10: {Kind: GateKindKey, State: GateStateEmpty, ObservedAt: now}},
		bills: map[int64][]BillingReading{10: {{At: now, Status: BillingOK, Balance: fptr(0)}}},
		rates: map[int64]rateFact{10: {fail: 50, latest: now.Add(-time.Second)}}, minimum: 50, pauses: map[int64]int{10: 1}}
	all := observations(st, &AllocationView{}, f)
	for typ, level := range map[string]string{balanceLow: "P0", keyInvalid: "P0", rateLow: "P1", repeatPause: "P3", zeroWeight: "P3"} {
		o := all[IncidentKey{typ, "account", "10"}]
		if o.Result != abnormal || o.Priority != level {
			t.Fatal(typ, o)
		}
		x, _ := evolve(Incident{}, o)
		if level == "P3" {
			if _, err := manual(x, incidentCommand{Action: "acknowledge", Version: 1}, 1, now); err == nil {
				t.Fatal("P3 accepts action")
			}
		}
	}
}
