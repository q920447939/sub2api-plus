//go:build unit

package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestIncidentReviewDeparture(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, typ := range []string{keyInvalid, rateLow, zeroWeight, repeatPause, detectFail, detectStale, laneDead, balanceLow} {
		t.Run(typ, func(t *testing.T) {
			a := &CatAccount{ID: 1, Status: "active", Schedulable: true, BaseURL: "https://fixture.test"}
			cat := &Catalog{complete: true, Accounts: map[int64]*CatAccount{1: a}, Groups: map[int64]*CatGroup{2: {ID: 2, Status: "active"}}}
			o := accountObservation(a, at, typ, "P0")
			o.Result = abnormal
			switch typ {
			case zeroWeight, repeatPause:
				o.Priority = "P3"
			case laneDead:
				o.IncidentKey = IncidentKey{typ, "group_model", "2:model"}
				o.Evidence = IncidentEvidence{GroupID: 2, Model: "model"}
				o.Members = nil
			case balanceLow:
				o.IncidentKey = incidentSite(a)
				o.Members[0].Result = abnormal
				o.Members[0].Priority = "P0"
			case detectFail, detectStale:
				o.Evidence.PlanID = 3
			}
			x, _ := evolve(Incident{}, o)
			gap := observation{IncidentKey: x.IncidentKey, At: at.Add(time.Minute), Result: unknown}
			check := func(want bool) {
				t.Helper()
				y, action := evolve(x, reconcileScope(x, gap, cat))
				if (y.ClearedAt != nil) != want {
					t.Fatalf("exit=%v wanted %v", y.ClearedAt != nil, want)
				}
				if want && (action != "out_of_scope" || y.Reason != "out_of_scope" || y.VerifyAt != nil || y.Result == normal) {
					t.Fatalf("wrong exit audit %q %q result=%q", action, y.Reason, y.Result)
				}
				for _, m := range y.Members {
					if want && (m.ReleasedAt == nil || m.ReleaseReason == "verified") {
						t.Error("member not retired")
					}
				}
			}
			check(false)
			cat.complete = false
			cat.detComplete = true
			a.Schedulable = false
			cat.Groups[2].Status = "disabled"
			check(false)
			cat.complete = true
			check(true)
			delete(cat.Groups, 2)
			delete(cat.Accounts, 1)
			check(true)
		})
	}
}

func TestIncidentReviewProof(t *testing.T) {
	at := time.Now().UTC().Add(-time.Minute)
	for _, typ := range []string{"oauth", "setup-token", "apikey"} {
		t.Run(typ, func(t *testing.T) {
			q := newIncidentSuccesses()
			a := &service.Account{ID: 1, Platform: "anthropic", Type: typ, Credentials: map[string]any{"access_token": "fixture", "api_key": "fixture"}}
			q.record(a, at)
			if len(q) != 1 {
				t.Fatal("current credential success was lost")
			}
			proof := <-q
			if proof.FP == "" || proof.FP == "acct:1" || proof.FP == "fixture" {
				t.Fatal("unbound proof")
			}
			a.Credentials = map[string]any{"access_token": "rotated", "api_key": "rotated"}
			q.record(a, at)
			if len(q) != 1 || (<-q).FP == proof.FP {
				t.Fatal("rotation did not invalidate identity")
			}
		})
	}
}

func TestIncidentReviewGapAndFailure(t *testing.T) {
	now := time.Now().UTC()
	a := &CatAccount{ID: 1, Type: "apikey", CredKey: "new", incidentToken: "new", implicitBase: true}
	c := DefaultConfig()
	g := GateState{AccountID: 1, Kind: GateKindKey, State: GateStateEmpty, ObservedAt: now.Add(-time.Minute)}
	cf := credentialFacts{fp: "old", successFP: "new", success: now.Add(-time.Second)}
	_, k := credentialBilling(a, now, nil, g, c, true, cf, true)
	if k.Result != abnormal {
		t.Error("still blocked but missed alert during sync gap")
	}
	cf.fp = "new"
	cf.changed = now.Add(-20 * time.Second)
	_, k = credentialBilling(a, now, nil, g, c, true, cf, true)
	if k.Result == normal {
		t.Error("active block overruled by sync time")
	}
	cf.changed = time.Time{}
	for _, rs := range [][]BillingReading{
		{{AccountID: 1, Status: BillingFailed, At: now, incidentFP: "new"}},
		{{AccountID: 1, Status: BillingSkipped, Kind: "temporary", At: now, incidentFP: "new"}},
	} {
		m, k := credentialBilling(a, now, rs, GateState{}, c, true, cf, true)
		if m.Result == normal || k.Result == normal {
			t.Errorf("inconclusive %s marked recovered", rs[0].Status)
		}
	}
}

func TestIncidentReviewSparseBoundary(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tick := func(minute, success int, fail int64) observation {
		at := now.Add(time.Duration(minute) * time.Minute)
		f := rateFact{fail: fail}
		if success > 0 {
			f.ok = 1
			f.latestOK = now.Add(time.Duration(success) * time.Minute)
			f.latest = f.latestOK
		}
		if fail > 0 {
			f.latest = at.Add(-time.Second)
			f.lastFail = f.latest
		}
		return rateObservation(&CatAccount{ID: 1}, at, f, Agg{}, 50, "test", false)
	}
	x, _ := evolve(Incident{}, tick(0, 0, 50))
	x, _ = evolve(x, tick(17, 16, 0))
	if x.VerifyAt == nil {
		t.Fatal("no first observation")
	}
	for _, v := range []observation{tick(18, 16, 0), tick(30, 16, 0), tick(32, 0, 0), tick(33, 0, 0)} {
		y, act := evolve(x, v)
		if y.Version != x.Version || act != "" || y.ClearedAt != nil {
			t.Fatal("duplicate or gap counted")
		}
		x = y
	}
	y, _ := evolve(x, tick(37, 36, 0))
	if y.ClearedAt == nil {
		t.Error("20m inclusive")
	}
	y, _ = evolve(x, tick(38, 37, 0))
	if y.ClearedAt != nil || y.VerifyAt == nil || !y.VerifyAt.Equal(now.Add(38*time.Minute)) {
		t.Error("21m must restart")
	}
	z, _ := evolve(y, tick(39, 0, 1))
	if z.VerifyAt != nil {
		t.Error("real rebound retained progress")
	}
	// An otherwise healthy high-volume window cannot use successes predating the fault.
	z, _ = evolve(Incident{}, tick(0, 0, 50))
	old := tick(1, 0, 0)
	old.Result = normal
	old.Evidence.Window = ""
	old.Evidence.OK = 100
	old.Evidence.LatestOK = now.Add(-2 * time.Minute)
	z, _ = evolve(z, old)
	if z.VerifyAt != nil {
		t.Error("pre-fault success started observation")
	}
}

func TestIncidentReviewInconclusivePoll(t *testing.T) {
	at := time.Now().UTC()
	a := &CatAccount{ID: 7, Type: "apikey", CredKey: "fp", incidentToken: "fp", BaseURL: "https://relay.test"}
	cf := credentialFacts{fp: "fp", successFP: "fp", success: at.Add(-time.Second)}
	for _, status := range []int{404, 429, 500, 503, 200} {
		h := &fakeGetter{resp: map[string]fakeResp{"https://relay.test/v1/usage": {code: status}, "https://relay.test/api/status": {code: status}}}
		r := readUpstreamBilling(context.Background(), h, acct(a.BaseURL), nil)
		r.At = at.Add(-time.Minute)
		r.AccountID = a.ID
		r.incidentStarted = r.At
		r.incidentFP = a.CredKey
		m, _ := credentialBilling(a, at, []BillingReading{r}, GateState{}, DefaultConfig(), true, cf, true)
		if (m.Result == normal) != (status == 404) {
			t.Errorf("status %d: %s", status, m.Result)
		}
	}
}
func TestIncidentReviewTemporaryError(t *testing.T) {
	a := &CatAccount{ID: 1, Status: "error", Schedulable: true}
	cat := &Catalog{Accounts: map[int64]*CatAccount{1: a}, complete: true, detComplete: true}
	for _, typ := range []string{keyInvalid, rateLow, zeroWeight, repeatPause, balanceLow, detectFail, detectStale} {
		o := accountObservation(a, time.Now(), typ, "P1")
		if typ == balanceLow {
			o.IncidentKey = incidentSite(a)
		}
		x := Incident{IncidentKey: o.IncidentKey, Members: o.Members}
		result := reconcileScope(x, o, cat)
		if result.Retire != "" || len(result.Exits) > 0 {
			t.Errorf("%s: temporary error retired", typ)
		}
	}
}
func TestIncidentReviewRepeatedSparse(t *testing.T) {
	now := time.Now().UTC()
	tick := func(m int, ok int, fail int64) observation {
		at := now.Add(time.Duration(m) * time.Minute)
		f := rateFact{fail: fail}
		if ok > 0 {
			f.ok = 1
			f.latestOK = now.Add(time.Duration(ok) * time.Minute)
			f.latest = f.latestOK
		}
		if fail > 0 {
			f.lastFail = at.Add(-time.Second)
			f.latest = f.lastFail
		}
		return rateObservation(&CatAccount{ID: 7}, at, f, Agg{}, 50, "test", false)
	}
	x, _ := evolve(Incident{}, tick(0, 0, 50))
	for _, m := range []int{17, 38, 59, 80} {
		x, _ = evolve(x, tick(m, m-1, 0))
		if x.ClearedAt != nil || x.VerifyAt == nil || !x.VerifyAt.Equal(now.Add(time.Duration(m)*time.Minute)) {
			t.Fatal("changed sparse timeout")
		}
		for _, n := range []int{m + 1, m + 5, m + 12, m + 18} {
			missing := tick(n, 0, 0)
			missing.Evidence.Basis = "unavailable"
			y, action := evolve(x, missing)
			if action != "" || y.Version != x.Version || y.ClearedAt != nil || y.VerifyAt == nil {
				t.Fatal("missing tick")
			}
			x = y
		}
	}
	y, _ := evolve(x, tick(99, 98, 1))
	if y.VerifyAt != nil {
		t.Fatal("rebound retained progress")
	}
	reuse := tick(100, 98, 0)
	reuse.Result = normal
	reuse.Evidence.OK = 100
	reuse.Evidence.Window = ""
	y, _ = evolve(y, reuse)
	if y.VerifyAt != nil {
		t.Error("reused pre-rebound successes")
	}
}
func TestIncidentReviewManualAndReading(t *testing.T) {
	now := time.Now().UTC()
	a := &CatAccount{ID: 7, Type: "apikey", CredKey: "fp", implicitBase: true}
	for _, kind := range []string{GateKindBalance, GateKindKey} {
		g := GateState{AccountID: 7, State: GateStateEmpty, Kind: kind, ObservedAt: now.Add(-time.Minute)}
		cf := credentialFacts{fp: "fp"}
		obs := func(at time.Time, r []BillingReading) observation {
			m, k := credentialBilling(a, at, r, g, DefaultConfig(), true, cf, true)
			if kind == GateKindKey {
				return k
			}
			return observation{IncidentKey: incidentSite(a), At: at, Members: []IncidentMember{m}}
		}
		x, _ := evolve(Incident{}, obs(now, nil))
		if x.Version == 0 {
			t.Fatal("missing block")
		}
		until := now.Add(time.Hour)
		g.AckUntil = &until
		if y, _ := evolve(x, obs(now.Add(time.Minute), nil)); y.ClearedAt != nil {
			t.Fatal("manual ack")
		}
		g = GateState{AccountID: 7, State: GateStateOK, ObservedAt: now.Add(time.Second)}
		if y, _ := evolve(x, obs(now.Add(time.Minute), nil)); y.ClearedAt != nil {
			t.Fatal("reset")
		}
		stale := BillingReading{Status: BillingOK, incidentStarted: now.Add(-2 * time.Second), At: now.Add(-time.Second), AccountID: 7, incidentFP: "fp", Balance: fptr(9)}
		if y, _ := evolve(x, obs(now.Add(time.Minute), []BillingReading{stale})); y.ClearedAt != nil {
			t.Error("reading predating incident", kind)
		}
		stale.At = now.Add(time.Second)
		stale.incidentStarted = stale.At
		if y, _ := evolve(x, obs(now.Add(time.Minute), []BillingReading{stale})); y.ClearedAt == nil {
			t.Error("fresh reading ignored", kind)
		}
	}
}

func TestIncidentReviewEvidenceFences(t *testing.T) {
	now := time.Now().UTC()
	a := &CatAccount{ID: 1, Type: "apikey", CredKey: "current", incidentToken: "proof", BaseURL: "https://fixture.test"}
	cf := credentialFacts{fp: a.CredKey, changed: now.Add(-time.Minute)}
	row := BillingReading{AccountID: 1, At: now.Add(-time.Second), incidentFP: a.CredKey, Status: BillingOK, Balance: fptr(20)}
	for _, tt := range []struct {
		name  string
		start time.Time
		skip  bool
	}{
		{"no poll start", time.Time{}, false},
		{"earlier credential", cf.changed.Add(-time.Second), false},
		{"poll in future", now.Add(time.Second), false},
		{"stale unsupported", cf.changed.Add(-time.Second), true},
		{"unbound unsupported", time.Time{}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := row
			r.incidentStarted = tt.start
			facts := cf
			if tt.skip {
				r.Status = BillingSkipped
				r.Kind = BillingUnsupported
				r.Balance = nil
				facts.success = now.Add(-time.Second)
				facts.successFP = a.incidentToken
			}
			m, k := credentialBilling(a, now, []BillingReading{r}, GateState{}, DefaultConfig(), true, facts, true)
			if m.Result == normal || (!tt.skip && k.Result == normal) {
				t.Errorf("untrusted poll used: balance=%s key=%s", m.Result, k.Result)
			}
		})
	}
	for _, kind := range []string{GateKindKey, GateKindBalance} {
		g := GateState{AccountID: a.ID, Kind: kind, State: GateStateEmpty, ObservedAt: now.Add(-time.Second)}
		m, k := credentialBilling(a, now, nil, g, DefaultConfig(), true, credentialFacts{}, false)
		if kind == GateKindKey && k.Result != abnormal || kind == GateKindBalance && m.Result != abnormal {
			t.Error("unavailable batch hid block")
		}
	}
}

func TestIncidentReviewHealthyWindow(t *testing.T) {
	now := time.Now().UTC()
	obs := func(at time.Time, fail int64) observation {
		return rateObservation(&CatAccount{ID: 7}, at, rateFact{ok: 99, fail: fail, latestOK: at.Add(-2 * time.Second), lastFail: at.Add(-time.Second), latest: at.Add(-time.Second)}, Agg{}, 50, "test", false)
	}
	x, _ := evolve(Incident{}, obs(now, 50))
	x, _ = evolve(x, obs(now.Add(2*time.Minute), 1))
	if x.VerifyAt == nil {
		t.Error("1% failure is not a rebound")
	}
	x, _ = evolve(x, obs(now.Add(12*time.Minute), 1))
	if x.ClearedAt == nil {
		t.Error("two healthy windows with independent successes did not clear")
	}
}

func TestIncidentReviewMixedDeparture(t *testing.T) {
	at := time.Now().UTC()
	a := &CatAccount{ID: 1, Status: "active", Schedulable: true, BaseURL: "https://fixture.test"}
	cat := &Catalog{complete: true, Accounts: map[int64]*CatAccount{1: a}}
	site := observation{IncidentKey: incidentSite(a), At: at, Members: []IncidentMember{{AccountID: 1, Priority: "P0", Result: abnormal}, {AccountID: 2, Priority: "P0", Result: abnormal}}}
	x, _ := evolve(Incident{}, site)
	site.At = at.Add(time.Minute)
	site.Members = site.Members[:1]
	x, event := evolve(x, reconcileScope(x, site, cat))
	if event != "members_changed" || x.ClearedAt != nil || x.Members[0].ReleasedAt != nil || x.Members[1].ReleaseReason != "deleted" {
		t.Fatal("partial exit closed site or lost reason")
	}
	a.proxied = true
	gap := observation{IncidentKey: x.IncidentKey, At: at.Add(2 * time.Minute), Result: unknown}
	y, _ := evolve(x, reconcileScope(x, gap, cat))
	if y.ClearedAt != nil {
		t.Error("missing collection cannot rule out active proxy block")
	}
}

func TestIncidentReviewUsageOnlyProvider(t *testing.T) {
	at := time.Now().UTC()
	a := &CatAccount{ID: 7, Type: "apikey", CredKey: "current", incidentToken: "proof", BaseURL: "https://relay.test"}
	cf := credentialFacts{fp: "current", successFP: "proof", success: at.Add(-time.Second)}
	for _, status := range []int{404, 401, 429, 503, 200} {
		h := &fakeGetter{resp: map[string]fakeResp{
			"https://relay.test/api/status":                 {code: 200, body: newAPIStatusBody},
			"https://relay.test/api/usage/token/":           {code: status, body: "{}"},
			"https://relay.test/v1/dashboard/billing/usage": {code: 200, body: `{"total_usage":100}`},
		}}
		r := readUpstreamBilling(context.Background(), h, acct(a.BaseURL), nil)
		r.At = at.Add(-time.Minute)
		r.incidentFP = a.CredKey
		r.incidentStarted = r.At
		m, k := credentialBilling(a, at, []BillingReading{r}, GateState{}, DefaultConfig(), true, cf, true)
		if (m.Result == normal) != (status == 404) || (k.Result == normal) != (status == 404) {
			t.Errorf("token endpoint %d: balance=%s key=%s", status, m.Result, k.Result)
		}
		cf2 := cf
		cf2.success = time.Time{}
		m, _ = credentialBilling(a, at, []BillingReading{r}, GateState{}, DefaultConfig(), true, cf2, true)
		if m.Result == normal {
			t.Error("usage-only response is not itself proof")
		}
	}
}

func TestIncidentReviewLatePoll(t *testing.T) {
	at := time.Now().UTC()
	a := &CatAccount{ID: 7, Type: "apikey", CredKey: "current", incidentToken: "proof", BaseURL: "https://relay.test"}
	cf := credentialFacts{fp: "current", successFP: "proof", success: at.Add(-time.Second), changed: at.Add(-time.Minute)}
	late := BillingReading{AccountID: 7, At: at, Status: BillingOK, incidentFP: "old", incidentStarted: at.Add(-2 * time.Minute), Balance: fptr(100)}
	current := BillingReading{AccountID: 7, At: at.Add(-2 * time.Second), incidentStarted: at.Add(-3 * time.Second), Status: BillingFailed, incidentFP: "current"}
	_, k := credentialBilling(a, at, []BillingReading{late, current}, GateState{}, DefaultConfig(), true, cf, true)
	if k.Result == normal {
		t.Error("late stale poll hid a current failed reading")
	}
	current.Status = BillingOK
	current.Balance = fptr(0)
	m, _ := credentialBilling(a, at, []BillingReading{late, current}, GateState{}, DefaultConfig(), true, cf, true)
	if m.Result != abnormal {
		t.Error("late stale poll hid a low balance")
	}
}

// A pending synchronization may re-read the same block after a new
// credential has already succeeded. Re-reading it is not a new failure.
func TestIncidentReviewProofDuringPendingBlock(t *testing.T) {
	base := time.Now().UTC().Add(-5 * time.Minute)
	a := &CatAccount{ID: 7, Type: "apikey", CredKey: "new", incidentToken: "proof", implicitBase: true}
	cf := credentialFacts{fp: "old", changed: base.Add(10 * time.Second), successFP: "proof", success: base.Add(30 * time.Second)}
	for _, kind := range []string{GateKindKey, GateKindBalance} {
		t.Run(kind, func(t *testing.T) {
			block := GateState{AccountID: a.ID, State: GateStateEmpty, Kind: kind, ObservedAt: base.Add(-time.Second)}
			obs := func(min int, g GateState, synced bool) observation {
				at := base.Add(time.Duration(min) * time.Minute)
				f := cf
				if synced {
					f.fp = a.CredKey
				}
				m, k := credentialBilling(a, at, nil, g, DefaultConfig(), true, f, true)
				if kind == GateKindKey {
					return k
				}
				return observation{At: at, IncidentKey: incidentSite(a), Members: []IncidentMember{m}}
			}
			x, _ := evolve(Incident{}, obs(0, block, false))
			x, event := evolve(x, obs(1, block, false))
			if event != "" || x.ClearedAt != nil || x.Version != 1 || x.Result != abnormal {
				t.Fatal("an unresolved block must stay visible without new events")
			}
			if y, _ := evolve(x, obs(2, GateState{}, false)); y.ClearedAt != nil {
				t.Error("sync gap")
			}
			if y, _ := evolve(x, obs(2, GateState{}, true)); y.ClearedAt == nil {
				t.Error("a repeated copy of the old block swallowed the new success")
			}
			block.ObservedAt = base.Add(90 * time.Second)
			y, _ := evolve(x, obs(2, block, true))
			if y, _ = evolve(y, obs(3, GateState{}, true)); y.ClearedAt != nil {
				t.Error("success reused after a later real failure")
			}
		})
	}
}
func TestIncidentReviewCrossingPollAndSuccess(t *testing.T) {
	base := time.Now().UTC().Add(-time.Minute)
	a := &CatAccount{ID: 7, Type: "apikey", CredKey: "fp", incidentToken: "proof"}
	cf := credentialFacts{fp: "fp", successFP: "proof", success: base.Add(10 * time.Second)}
	block := GateState{AccountID: a.ID, Kind: GateKindKey, State: GateStateEmpty, ObservedAt: base.Add(-time.Second)}
	_, o := credentialBilling(a, base, nil, block, DefaultConfig(), true, credentialFacts{}, true)
	x, _ := evolve(Incident{}, o)
	poll := BillingReading{AccountID: a.ID, Status: BillingOK, At: base.Add(20 * time.Second), incidentStarted: base.Add(-time.Minute), Balance: fptr(100), incidentFP: a.CredKey}
	_, o = credentialBilling(a, base.Add(30*time.Second), []BillingReading{poll}, GateState{}, DefaultConfig(), true, cf, true)
	if y, _ := evolve(x, o); y.ClearedAt == nil || y.Evidence.Basis != "success" {
		t.Error("pre-fault poll took precedence over a new successful exchange")
	}
}
