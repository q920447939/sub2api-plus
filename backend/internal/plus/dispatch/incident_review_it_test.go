//go:build integration

package dispatch

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestIncidentReviewReentry(t *testing.T) {
	db := incidentDB(t)
	r := NewRepository(db)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour)
	a := &CatAccount{ID: 11, Status: "active", Schedulable: true}
	cat := &Catalog{complete: true, Accounts: map[int64]*CatAccount{11: a}, Groups: map[int64]*CatGroup{1: {ID: 1}}}
	seed := func(at time.Time) map[IncidentKey]observation {
		obs := map[IncidentKey]observation{}
		for _, typ := range []string{keyInvalid, rateLow, zeroWeight, repeatPause, laneDead} {
			o := accountObservation(a, at, typ, "P0")
			if typ == zeroWeight || typ == repeatPause {
				o.Priority = "P3"
			}
			if typ == laneDead {
				o.Scope = "group_model"
				o.Key = "1:model"
				o.Evidence = IncidentEvidence{GroupID: 1, Model: "model"}
				o.Members = nil
			}
			o.Result = abnormal
			obs[o.IncidentKey] = o
		}
		return obs
	}
	apply := func(min int, active bool) {
		a.Schedulable = active
		cat.Groups[1].Status = "disabled"
		var obs map[IncidentKey]observation
		t1 := at.Add(time.Duration(min) * time.Minute)
		if active {
			cat.Groups[1].Status = "active"
			obs = seed(t1)
		}
		if err := r.applyCatalog(ctx, t1, obs, cat); err != nil {
			t.Fatal(err)
		}
	}
	apply(0, true)
	apply(1, false)
	list, err := r.listIncidents(ctx, 0, 0, false)
	if err != nil || len(list) != 0 {
		t.Fatalf("active after departure=%d err=%v", len(list), err)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM plus_dispatch_incident_event WHERE action='out_of_scope'").Scan(&n); err != nil || n != 5 {
		t.Fatal("exit events", n, err)
	}
	if err = db.QueryRow("SELECT count(*) FROM plus_dispatch_incident_entity WHERE released_at IS NULL OR release_reason='verified'").Scan(&n); err != nil || n != 0 {
		t.Fatal("member reservations", n, err)
	}
	apply(2, true)
	list, err = r.listIncidents(ctx, 0, 0, false)
	if err != nil || len(list) != 5 {
		t.Fatal("reopen", len(list), err)
	}
	for _, x := range list {
		if x.RecurrenceOf <= 0 || x.ID == x.RecurrenceOf {
			t.Fatal("recurrence link")
		}
	}
}

func TestIncidentReviewRotation(t *testing.T) {
	db := incidentDB(t)
	ctx := context.Background()
	r := NewRepository(db)
	mustExecDispatchIT(t, db, `INSERT INTO accounts(id,type,credentials) VALUES (1,'apikey','{"api_key":"fixture-A"}'),(2,'oauth','{"access_token":"fixture-A"}'),(3,'setup-token','{"access_token":"fixture-A"}');`)
	for _, name := range []string{"283_plus_dispatch_incident_epoch.sql", "284_plus_dispatch_incident_epoch_writer.sql"} {
		sql, err := os.ReadFile("../../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		mustExecDispatchIT(t, db, string(sql))
		mustExecDispatchIT(t, db, string(sql))
	}
	load := func() *Catalog {
		cat, err := (SQLCatalog{DB: db}).LoadCatalog(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return cat
	}
	sync := func(cat *Catalog) {
		fps := map[int64]string{}
		for id, a := range cat.Accounts {
			fps[id] = a.CredKey
		}
		if _, err := r.SyncFingerprints(ctx, fps); err != nil {
			t.Fatal(err)
		}
	}
	now := func() time.Time {
		var at time.Time
		if err := db.QueryRow("SELECT clock_timestamp()").Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	record := func(cat *Catalog, value string, at time.Time) {
		qs := newIncidentSuccesses()
		for id, a := range cat.Accounts {
			qs.record(&service.Account{ID: id, Type: a.Type, Platform: a.Platform, Credentials: map[string]any{"access_token": value, "api_key": value}}, at)
		}
		proofs := map[string]usageProof{}
		for len(qs) > 0 {
			p := <-qs
			proofs[p.FP] = p
		}
		if err := flushProofs(ctx, db, proofs); err != nil {
			t.Fatal(err)
		}
	}
	check := func(phase string, cat *Catalog, expect bool) {
		at := now()
		facts, err := r.credentialFacts(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		for id, a := range cat.Accounts {
			m, k := credentialBilling(a, at, nil, GateState{}, DefaultConfig(), true, facts[id], true)
			if (m.Result == normal) != expect || (k.Result == normal) != expect {
				t.Errorf("%s %s: balance=%s key=%s want recovered=%t", phase, a.Type, m.Result, k.Result, expect)
			}
		}
	}
	old := load()
	sync(old)
	last := now()
	record(old, "fixture-A", last)
	check("initial", old, true)
	rotate := func(value string) {
		mustExecDispatchIT(t, db, `UPDATE accounts SET credentials=jsonb_build_object(CASE WHEN type='apikey' THEN 'api_key' ELSE 'access_token' END,$1::text),updated_at=clock_timestamp()`, value)
	}
	rotate("fixture-B")
	current := load()
	check("old success", current, false)
	record(current, "fixture-B", last.Add(time.Microsecond))
	check("pre-change start", current, false)
	record(current, "fixture-B", now())
	check("direct FP still pending", &Catalog{Accounts: map[int64]*CatAccount{1: current.Accounts[1]}}, false)
	sync(current)
	check("post-sync fresh", load(), true)
	record(old, "fixture-A", now())
	check("later stale credential cannot erase current proof", load(), true)
	mustExecDispatchIT(t, db, "UPDATE accounts SET updated_at=clock_timestamp()")
	check("unrelated account touch", load(), true)
	rotate("fixture-A")
	rotate("fixture-B")
	check("same value reused", load(), false)
	record(old, "fixture-A", now())
	check("late old request", load(), false)
	// Both credentials can settle in one flush interval. Do not let
	// a later completion on the old credential win by account ID.
	batch := map[string]usageProof{}
	for id, a := range current.Accounts {
		for _, value := range []string{"fixture-B", "fixture-A"} {
			p := usageProof{ID: id, At: now(), FP: incidentIdentity(&service.Account{ID: id, Platform: a.Platform, Type: a.Type, Credentials: map[string]any{"access_token": value, "api_key": value}})}
			batch[p.FP] = p
		}
	}
	if len(batch) != 6 {
		t.Fatal("merged identities")
	}
	if err := flushProofs(ctx, db, batch); err != nil {
		t.Fatal(err)
	}
	check("current and stale success in one flush", load(), true)
}

func TestIncidentReviewActiveLane(t *testing.T) {
	db := incidentDB(t)
	now := time.Now().UTC()
	ctx := context.Background()
	cat := &Catalog{complete: true, GroupIDs: []int64{1}, Groups: map[int64]*CatGroup{1: {ID: 1, Status: "active"}}, Accounts: map[int64]*CatAccount{}}
	s := Service{DB: db}
	st := &state{cat: cat, now: now, tr: NewTrafficSet(now, []TRow{{Bucket: now.Unix(), TKey: TKey{Group: 1, Account: 7, Model: "fixture"}, Agg: Agg{Requests: 1}}})}
	al, err := s.incidentLanes(ctx, st, incidentFacts{})
	if err != nil || len(al.Lanes) != 1 || al.Lanes[0].Mode != "dead" {
		t.Fatal("active lane lost with last candidate", err)
	}
	r := NewRepository(db)
	if err = r.applyCatalog(ctx, now, observations(st, al, incidentFacts{}), cat); err != nil {
		t.Fatal(err)
	}
	st.tr = NewTrafficSet(now, nil)
	al, err = s.incidentLanes(ctx, st, incidentFacts{})
	if err != nil || len(al.Lanes) != 1 || al.Lanes[0].Mode != "dead" {
		t.Fatal("active lane lost without traffic", err)
	}
	cat.Groups[1].Status = "disabled"
	al, err = s.incidentLanes(ctx, st, incidentFacts{})
	if err != nil || len(al.Lanes) != 0 {
		t.Fatal("disabled group still active", err)
	}
}
func TestIncidentReviewActor(t *testing.T) {
	db := incidentDB(t)
	mustExecDispatchIT(t, db, "CREATE TABLE users(id bigint,username text,deleted_at timestamptz); INSERT INTO users VALUES (1,' ',NULL),(2,'contact@example.test',NULL),(3,'Lina',NULL)")
	names := NewRepository(db).actorNames(context.Background(), []int64{1, 2, 3})
	if names[1] != "" || names[2] != "" || names[3] != "Lina" {
		t.Fatal("actor projection emitted contact or lost name")
	}
}

func TestIncidentReviewDismissedExit(t *testing.T) {
	db := incidentDB(t)
	r := NewRepository(db)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Minute)
	a := &CatAccount{ID: 7, Status: "active", Schedulable: true}
	cat := &Catalog{complete: true, Accounts: map[int64]*CatAccount{a.ID: a}}
	k := IncidentKey{keyInvalid, "account", "7"}
	open := func(at time.Time) Incident {
		o := accountObservation(a, at, keyInvalid, "P0")
		o.Result = abnormal
		if err := r.applyCatalog(ctx, at, map[IncidentKey]observation{k: o}, cat); err != nil {
			t.Fatal(err)
		}
		list, err := r.listIncidents(ctx, 7, 0, false)
		if err != nil || len(list) != 1 {
			t.Fatal("open", err)
		}
		return list[0]
	}
	old := open(at)
	if _, err := r.actIncident(ctx, old.ID, incidentCommand{Action: "dismiss", Reason: "duplicate", Version: old.Version}, 17); err != nil {
		t.Fatal(err)
	}
	delete(cat.Accounts, 7)
	at = time.Now().UTC().Add(time.Second)
	if err := r.applyCatalog(ctx, at, nil, cat); err != nil {
		t.Fatal(err)
	}
	d, err := r.incidentDetail(ctx, old.ID, 0)
	if err != nil || len(d.Events) != 3 || d.Events[0].Action != "out_of_scope" || d.Item.Reason != "duplicate" || d.Item.Status != dismissedStatus || d.Item.ClearedAt == nil || d.Item.VerifyAt != nil || d.Item.ActorID != 17 {
		t.Fatal("manual reservation not retired with audit", err)
	}
	cat.Accounts[7] = a
	if fresh := open(at.Add(time.Minute)); fresh.RecurrenceOf != old.ID || fresh.ID == old.ID {
		t.Fatal("no recurrence after reentry")
	}
}

func TestIncidentReviewStoredPoll(t *testing.T) {
	db := incidentDB(t)
	r := NewRepository(db)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	a := &CatAccount{ID: 1, Type: "apikey", CredKey: "fp", incidentToken: "proof", BaseURL: "https://fixture.test"}
	cf := credentialFacts{fp: "fp", successFP: "proof", changed: now.Add(-5 * time.Minute), success: now.Add(-time.Second)}
	for _, tt := range []struct {
		name                                            string
		uncertain, legacy, preRotation, supported, want bool
	}{
		{"ambiguous", true, false, false, false, false},
		{"unsupported", false, false, false, false, true},
		{"old build", false, true, false, true, false},
		{"crossed rotation", false, false, true, true, false},
		{"crossed rotation unsupported", false, false, true, false, false},
		{"usage only", false, false, false, false, true},
		{"usage only after timeout", true, false, false, false, false},
		{"current poll", false, false, false, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			row := BillingReading{AccountID: 1, At: now, incidentStarted: now.Add(-time.Minute), incidentFP: a.CredKey, Status: BillingSkipped, Kind: BillingUnsupported, incidentUncertain: tt.uncertain}
			if tt.legacy {
				row.incidentStarted = time.Time{}
			}
			if tt.preRotation {
				row.incidentStarted = cf.changed.Add(-time.Second)
			}
			if tt.name == "usage only" || tt.name == "usage only after timeout" {
				row.Status = BillingOK
				row.Kind = BillingNewAPI
				row.Used = fptr(8)
			}
			if tt.supported {
				row.Status = BillingOK
				row.Kind = BillingSub2API
				row.Balance = fptr(20)
			}
			if err := r.AddBillingReading(ctx, row); err != nil {
				t.Fatal(err)
			}
			rows, err := r.BillingReadings(ctx, now.Add(-time.Hour), a.ID)
			if err != nil {
				t.Fatal(err)
			}
			m, _ := credentialBilling(a, now, rows[a.ID], GateState{}, DefaultConfig(), true, cf, true)
			if (m.Result == normal) != tt.want {
				t.Errorf("balance=%s, want recovery=%t", m.Result, tt.want)
			}
		})
	}
}
