//go:build integration

package dispatch

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	_ "github.com/lib/pq"
)

// Explicit opt-in: never fall back to application data or DATABASE_URL.
func incidentDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("DISPATCH_IT_DSN")
	if !strings.HasPrefix(dsn, "host=127.0.0.1 ") {
		t.Skip("local DISPATCH_IT_DSN required")
	}
	root, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("incident_test_%d", time.Now().UnixNano())
	if _, err = root.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("postgres", dsn+" search_path="+schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close(); root.Exec("DROP SCHEMA " + schema + " CASCADE"); root.Close() })
	mustExecDispatchIT(t, db, `CREATE TABLE accounts(id bigint primary key, name text default '', type text,platform text default 'anthropic', status text default 'active',schedulable boolean default true,concurrency int, credentials jsonb,rate_multiplier numeric,created_at timestamptz default now(), updated_at timestamptz default now(), priority int default 1, extra jsonb,proxy_id bigint,deleted_at timestamptz);
 CREATE TABLE account_groups(account_id bigint,group_id bigint);
 CREATE TABLE groups(id bigint,name text,platform text,status text,deleted_at timestamptz);`)
	for _, file := range []string{"268_plus_dispatch_timeline.sql", "276_plus_dispatch_gate.sql", "269_plus_dispatch_snooze.sql", "272_plus_dispatch_billing.sql", "281_plus_dispatch_incidents.sql", "281_plus_dispatch_incidents.sql", "282_plus_dispatch_incident_evidence.sql", "282_plus_dispatch_incident_evidence.sql", "283_plus_dispatch_incident_epoch.sql", "284_plus_dispatch_incident_epoch_writer.sql"} {
		b, err := os.ReadFile("../../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		mustExecDispatchIT(t, db, string(b))
	}
	mustExecDispatchIT(t, db, "CREATE TABLE plus_dispatch_account_fp(account_id bigint primary key,fp text,changed_at timestamptz)")
	return db
}

func TestIncidentPersistenceAndAPI(t *testing.T) {
	db := incidentDB(t)
	repo := NewRepository(db)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Minute)
	a := &CatAccount{ID: 1, BaseURL: "https://site.test/v1"}
	key := incidentSite(a)
	observe := func(at time.Time, bad bool) map[IncidentKey]observation {
		site := observation{IncidentKey: key, At: at}
		for i := int64(1); i <= 5; i++ {
			m := IncidentMember{AccountID: i, Result: normal, Priority: "P2", Evidence: IncidentEvidence{SourceAt: at}}
			if bad {
				m.Result = abnormal
			}
			site.Members = append(site.Members, m)
		}
		rate := rateObservation(a, at, rateFact{ok: 70, fail: 30, reason: "余额不足", latest: at.Add(-time.Second)}, Agg{}, 50, "test", false)
		return map[IncidentKey]observation{key: site, rate.IncidentKey: rate}
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := repo.applyIncidents(ctx, at, observe(at, true)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	list, err := repo.listIncidents(ctx, 0, 0, false)
	if err != nil || len(list) != 2 {
		t.Fatal("concurrent", list, err)
	}
	var site, rate Incident
	for _, x := range list {
		if x.Type == balanceLow {
			site = x
		} else {
			rate = x
		}
	}
	if rate.CauseID != site.ID || site.ID == 0 || len(site.Members) != 5 {
		t.Fatal(list)
	}
	if err = repo.noteAccount(ctx, 1, 7, "billing_read"); err != nil {
		t.Fatal(err)
	}
	route := gin.New()
	group := route.Group("/admin", func(c *gin.Context) {
		if c.GetHeader("X-Test-Admin") == "yes" {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
		}
	})
	(&Handler{S: &Service{DB: db}}).Register(group)
	path := fmt.Sprintf("/admin/dispatch/incidents/%d", site.ID)
	request := func(method, url, body string, auth bool, want int) {
		t.Helper()
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if auth {
			req.Header.Set("X-Test-Admin", "yes")
		}
		w := httptest.NewRecorder()
		route.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: got %d want %d body %s", url, w.Code, want, w.Body.String())
		}
	}
	request("GET", path, "", false, 401)
	request("GET", path, "", true, 200)
	request("GET", "/admin/dispatch/incidents?account_id=1", "", true, 200)
	request("POST", path+"/actions", `{"action":"dismiss","version":1}`, true, 400)
	request("POST", path+"/actions", `{"action":"snooze","version":1}`, false, 401)
	request("POST", path+"/actions", `{"action":"snooze","version":1}`, true, 200)
	request("POST", path+"/actions", `{"action":"snooze","version":1}`, true, 409)
	d, err := repo.incidentDetail(ctx, site.ID, 0)
	if err != nil || len(d.Events) != 3 || d.Events[0].ActorID != 7 || d.Events[0].Before == nil || d.Events[1].AccountID != 1 {
		t.Fatal(err, d)
	}
	request("POST", path+"/actions", `{"action":"dismiss","version":2,"reason":"false_positive"}`, true, 200)
	at = time.Now().UTC().Add(time.Minute).Truncate(time.Second)
	for _, bad := range []bool{true, false, true} {
		if err = repo.applyIncidents(ctx, at, observe(at, bad)); err != nil {
			t.Fatal(err)
		}
		at = at.Add(time.Minute)
	}
	if err = repo.applyIncidents(ctx, at.Add(-4*time.Minute), observe(at.Add(-4*time.Minute), true)); err != nil {
		t.Fatal(err)
	}
	list, err = repo.listIncidents(ctx, 5, 0, false)
	if err != nil || len(list) != 1 || list[0].RecurrenceOf != site.ID {
		t.Fatal(list, err)
	}
	history, err := repo.listIncidents(ctx, 5, 0, true)
	if err != nil || len(history) != 1 || history[0].Status != "dismissed" {
		t.Fatal(history, err)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM plus_dispatch_incident_entity WHERE released_at IS NOT NULL").Scan(&n); err != nil || n != 5 {
		t.Fatal(n, err)
	}
	// Force the event insert to fail and prove that state and membership rollback.
	mustExecDispatchIT(t, db, "ALTER TABLE plus_dispatch_incident_event ADD CONSTRAINT test_fail CHECK (action <> 'resolved') NOT VALID")
	if err = repo.applyIncidents(ctx, at, observe(at, false)); err == nil {
		t.Fatal("expected failure")
	}
	d, err = repo.incidentDetail(ctx, list[0].ID, 0)
	if err != nil || d.Item.Status != "open" || len(d.Events) != 1 {
		t.Fatal(err, d)
	}
}

func TestIncidentWindow(t *testing.T) {
	if !strings.HasPrefix(os.Getenv("DISPATCH_IT_DSN"), "host=127.0.0.1 ") {
		t.Skip("explicit local DB only")
	}
	db := openDispatchTempDB(t)
	at := time.Now().UTC().Truncate(time.Minute)
	mustExecDispatchIT(t, db, `INSERT INTO usage_logs(user_id,account_id,group_id,model,created_at)
 SELECT 1,10,1,'a',$1::timestamptz FROM generate_series(1,70)`, at.Add(-time.Minute))
	mustExecDispatchIT(t, db, `INSERT INTO usage_logs(user_id,account_id,group_id,model,created_at) VALUES(1,10,1,'a',$1),(1,10,1,'a',$2)`, at, at.Add(-16*time.Minute))
	mustExecDispatchIT(t, db, `INSERT INTO ops_error_logs(account_id,group_id,model,created_at,status_code,error_phase,upstream_errors)
 SELECT 11,1,'a',$1::timestamptz,502,'upstream','[{"account_id":10,"upstream_status_code":402},{"account_id":11,"upstream_status_code":500}]'::jsonb FROM generate_series(1,30)`, at.Add(-15*time.Minute))
	got, err := incidentWindow(context.Background(), db, at, nil)
	if err != nil || got[10].ok != 70 || got[10].fail != 30 || got[11].fail != 30 || got[10].reason != "余额不足" {
		t.Fatal(got, err)
	}
}

func TestIncidentLegacyMuteAndActivity(t *testing.T) {
	db := incidentDB(t)
	ctx := context.Background()
	r := NewRepository(db)
	now := time.Now().UTC().Truncate(time.Second)
	mustExecDispatchIT(t, db, "INSERT INTO plus_dispatch_snooze(account_id,snooze_until,operator_id) VALUES (1,$1,67)", now.Add(time.Hour))
	a := &CatAccount{ID: 1, BaseURL: "https://up.test"}
	key := accountObservation(a, now, keyInvalid, "P0")
	key.Result = abnormal
	site := observation{IncidentKey: incidentSite(a), At: now, Members: []IncidentMember{{AccountID: 1, Result: abnormal, Priority: "P2"}, {AccountID: 2, Result: abnormal, Priority: "P1"}}}
	if err := r.applyIncidents(ctx, now, map[IncidentKey]observation{site.IncidentKey: site, key.IncidentKey: key}); err != nil {
		t.Fatal(err)
	}
	list, err := r.listIncidents(ctx, 1, 0, false)
	if err != nil || len(list) != 2 || list[0].Status != knownStatus || list[1].Status != openStatus {
		t.Fatal(err, list)
	}
	if err = r.noteAccount(ctx, 1, 7, "gate_ack"); err != nil {
		t.Fatal(err)
	}
	events, err := r.incidentActivity(ctx, 1)
	if err != nil || len(events) != 4 || events[0].Action != "gate_ack" {
		t.Fatal(err, events)
	}
	other, err := r.incidentActivity(ctx, 2)
	if err != nil || len(other) != 1 {
		t.Fatal(err, other)
	}
	now = now.Add(time.Minute)
	rate := rateObservation(a, now, rateFact{ok: 70, fail: 30, latest: now.Add(-time.Second)}, Agg{}, 50, "test", false)
	if err = r.applyIncidents(ctx, now, map[IncidentKey]observation{rate.IncidentKey: rate}); err != nil {
		t.Fatal(err)
	}
	list, err = r.listIncidents(ctx, 1, 0, false)
	if err != nil || len(list) != 3 {
		t.Fatal(list, err)
	}
	for _, x := range list {
		if x.Type == rateLow && (x.CauseID != 0 || x.Status != openStatus) {
			t.Fatal(x)
		}
	}
}

type tickConfig struct{ ConfigStore }

func (tickConfig) LoadConfig(context.Context) (Config, int64, error) { return DefaultConfig(), 1, nil }

type tickRules struct{ RuleStore }

func (tickRules) ListRules(context.Context) ([]Rule, error) { return nil, nil }

func TestIncidentBackgroundTick(t *testing.T) {
	db := incidentDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	ctx := context.Background()
	repo := NewRepository(db)
	cat := &Catalog{Accounts: map[int64]*CatAccount{}, Groups: map[int64]*CatGroup{}}
	for i := int64(1); i <= 5; i++ {
		cat.Accounts[i] = &CatAccount{ID: i, Platform: "anthropic", Type: "apikey", Status: "active", Schedulable: true, BaseURL: []string{"https://example.org/", "https://example.org/v1/"}[i%2]}
		cat.Accounts[i].CredKey = "fixture"
		mustExecDispatchIT(t, db, "INSERT INTO plus_dispatch_account_fp(account_id,fp) VALUES ($1,'fixture')", i)
		if err := repo.AddBillingReading(ctx, BillingReading{AccountID: i, At: now.Add(-time.Minute), Status: BillingOK, Balance: fptr(0)}); err != nil {
			t.Fatal(err)
		}
	}
	svc := &Service{
		DB: db, Config: tickConfig{}, Rules: tickRules{},
		Snap:   &Snapshotter{last: &Snapshot{At: now, Catalog: cat, Traffic: NewTrafficSet(now, nil)}},
		Detect: &DetectionLoader{last: &Detection{}, at: now},
	}
	// Missing traffic tables must leave rates unknown while billing progresses.
	tick := func() {
		t.Helper()
		mustExecDispatchIT(t, db, "UPDATE plus_dispatch_incident_clock SET evaluated_at=now()-interval '2 minutes'")
		if err := svc.incidentTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.incidentTick(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := svc.activeIncidents(ctx, 0)
	if err != nil || len(list) != 1 || len(list[0].Members) != 5 || list[0].Priority != "P0" {
		t.Fatal(list, err)
	}
	id := list[0].ID
	// Simulate a new poll, not an old result delivered after the first tick.
	now = time.Now().UTC()
	for i := int64(1); i <= 4; i++ {
		if err := repo.AddBillingReading(ctx, BillingReading{AccountID: i, At: now, incidentStarted: now, incidentFP: "fixture", Status: BillingOK, Balance: fptr(50)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.AddBillingReading(ctx, BillingReading{AccountID: 5, At: now, Status: BillingFailed}); err != nil {
		t.Fatal(err)
	}
	tick()
	list, err = svc.activeIncidents(ctx, 0)
	if err != nil || len(list) != 1 || list[0].ID != id || list[0].Result != unknown {
		t.Fatal(list, err)
	}
	for i := int64(1); i <= 5; i++ {
		items, err := svc.activeIncidents(ctx, i)
		if err != nil || (len(items) == 1) != (i == 5) {
			t.Fatal(i, items, err)
		}
	}
	if err := repo.AddBillingReading(ctx, BillingReading{AccountID: 5, incidentStarted: time.Now().UTC(), incidentFP: "fixture", At: time.Now().UTC(), Status: BillingOK, Balance: fptr(50)}); err != nil {
		t.Fatal(err)
	}
	tick()
	d, err := repo.incidentDetail(ctx, id, 0)
	if err != nil || d.Item.Status != resolvedStatus || len(d.Events) != 3 {
		t.Fatal(err, d)
	}
}

func TestIncidentConcurrentRecurrence(t *testing.T) {
	db := incidentDB(t)
	r := NewRepository(db)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour)
	k := IncidentKey{balanceLow, "site", "https://example.test"}
	tick := func(at time.Time, ids ...int64) {
		o := observation{At: at, IncidentKey: k}
		for _, id := range ids {
			m := IncidentMember{AccountID: id, Result: abnormal, Priority: "P0", Evidence: IncidentEvidence{SourceAt: at}}
			if id < 0 {
				m.AccountID = -id
				m.Result = normal
			}
			o.Members = append(o.Members, m)
		}
		if err := r.applyIncidents(ctx, at, map[IncidentKey]observation{k: o}); err != nil {
			t.Error(err)
		}
	}
	tick(at, 1, 2)
	live, err := r.listIncidents(ctx, 0, 0, false)
	if err != nil || len(live) != 1 {
		t.Fatal(err, live)
	}
	original := live[0]
	_, err = r.actIncident(ctx, original.ID, incidentCommand{Action: "dismiss", Version: 1, Reason: "no_action"}, 9)
	if err != nil {
		t.Fatal(err)
	}
	at = time.Now().UTC().Add(time.Minute)
	tick(at, 1, 2)
	tick(at.Add(time.Minute), 1, -2)
	live, err = r.listIncidents(ctx, 0, 0, false)
	if err != nil || len(live) != 0 {
		t.Fatal("persistent anomaly re-opened", err, live)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); tick(at.Add(2*time.Minute), 1, 2) }()
	}
	wg.Wait()
	live, err = r.listIncidents(ctx, 0, 0, false)
	if err != nil || len(live) != 1 || live[0].RecurrenceOf != original.ID {
		t.Fatal("recurrence", err, live)
	}
	first, err := r.incidentDetail(ctx, original.ID, 0)
	if err != nil || first.Item.Status != dismissedStatus || first.Events[0].Action != "superseded" || first.Item.Reason != "no_action" {
		t.Fatal(first, err)
	}
	_, err = r.actIncident(ctx, live[0].ID, incidentCommand{Action: "dismiss", Version: 1, Reason: "duplicate"}, 9)
	if err != nil {
		t.Fatal(err)
	}
	tick(at.Add(3*time.Minute), 1, 2, 3)
	next, err := r.listIncidents(ctx, 3, 0, false)
	if err != nil || len(next) != 1 || next[0].RecurrenceOf != live[0].ID {
		t.Fatal(next, err)
	}
	cat := &Catalog{complete: true, Accounts: map[int64]*CatAccount{}}
	if err = r.applyCatalog(ctx, at.Add(4*time.Minute), nil, cat); err != nil {
		t.Fatal(err)
	}
	d, err := r.incidentDetail(ctx, next[0].ID, 0)
	if err != nil || d.Item.ClearedAt == nil || d.Item.Members[2].ReleaseReason != "deleted" {
		t.Fatal(err, d)
	}
}
func TestIncidentReceiptWatermark(t *testing.T) {
	db := incidentDB(t)
	ctx := context.Background()
	r := NewRepository(db)
	mustExecDispatchIT(t, db, "CREATE TABLE users(id bigint,username text,deleted_at timestamptz)")
	mustExecDispatchIT(t, db, "INSERT INTO users VALUES(7,'Operator',NULL)")
	at := time.Now().UTC().Add(-time.Hour)
	k := IncidentKey{balanceLow, "site", "https://sample.test"}
	tick := func(tick time.Time, result string) error {
		return r.applyIncidents(ctx, tick, map[IncidentKey]observation{k: {At: tick, IncidentKey: k, Members: []IncidentMember{{AccountID: 1, Result: result, Priority: "P0", Evidence: IncidentEvidence{SourceAt: tick}}}}})
	}
	if err := tick(at, abnormal); err != nil {
		t.Fatal(err)
	}
	xs, err := r.listIncidents(ctx, 1, 0, false)
	if err != nil || len(xs) != 1 {
		t.Fatal(err)
	}
	// The evaluation sampled earlier, but commits after the manual action.
	sampled := at.Add(10 * time.Minute)
	route := gin.New()
	h := &Handler{S: &Service{DB: db}}
	group := route.Group("/admin", func(c *gin.Context) { c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7}) })
	h.Register(group)
	req := httptest.NewRequest("POST", "/admin/dispatch/accounts/1/gate/ack", strings.NewReader("{}"))
	w := httptest.NewRecorder()
	route.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	d, err := r.incidentDetail(ctx, xs[0].ID, 0)
	if err != nil || d.Item.Version != 1 || d.Events[0].Action != "gate_ack_failed" || d.Events[0].ActorName != "Operator" {
		t.Fatal(d, err)
	}
	if _, err = r.actIncident(ctx, xs[0].ID, incidentCommand{Action: "acknowledge", Version: 1}, 7); err != nil {
		t.Fatal(err)
	}
	started := time.Now().UTC()
	if err = tick(sampled, normal); err != nil {
		t.Fatal(err)
	}
	events, err := r.incidentActivity(ctx, 1)
	if err != nil || len(events) != 4 || events[0].Action != "resolved" || events[1].Action != "acknowledge" || events[0].At.Before(events[1].At) {
		t.Fatal(err, events)
	}
	d, err = r.incidentDetail(ctx, xs[0].ID, 0)
	if err != nil || !d.Item.ObservedAt.Equal(sampled) || !d.Item.Members[0].ReleasedAt.Equal(events[0].At) {
		t.Fatal(err, d)
	}
	// A read started on this episode; its result races the member's release.
	if err = r.noteAccountAt(ctx, 1, 7, "billing_read_success", started); err != nil {
		t.Fatal(err)
	}
	events, err = r.incidentActivity(ctx, 1)
	if err != nil || len(events) != 5 || events[0].Action != "billing_read_success" {
		t.Fatal(events, err)
	}
	if err = r.noteAccountAt(ctx, 1, 7, "billing_read_success", time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	events, err = r.incidentActivity(ctx, 1)
	if err != nil || len(events) != 5 {
		t.Fatal("receipt on already closed incident", events, err)
	}

}
func TestIncidentLargeHistoryPlan(t *testing.T) {
	db := incidentDB(t)
	mustExecDispatchIT(t, db, `INSERT INTO plus_dispatch_incident(id,snapshot)
 SELECT i,jsonb_build_object('id',i,'version',1,'type_code','BALANCE_LOW','scope_type','account','scope_key',i::text,'priority','P0',
 'status','resolved','cleared_at',now()) FROM generate_series(1,30000) i`)
	mustExecDispatchIT(t, db, `INSERT INTO plus_dispatch_incident(id,snapshot)
 SELECT i,jsonb_build_object('id',i,'version',1,'type_code','BALANCE_LOW','scope_type','account','scope_key',i::text,'priority','P1','status','open') FROM generate_series(30001,30020) i`)
	mustExecDispatchIT(t, db, `INSERT INTO plus_dispatch_incident_entity(incident_id,account_id,joined_at,released_at)
 SELECT id,id%100,now(),CASE WHEN status='resolved' THEN now() END FROM plus_dispatch_incident`)
	mustExecDispatchIT(t, db, "ANALYZE plus_dispatch_incident")
	mustExecDispatchIT(t, db, "ANALYZE plus_dispatch_incident_entity")
	for _, history := range []bool{false, true} {
		for _, id := range []int64{0, 1} {
			var before int64
			if history {
				before = 29500
			}
			q, args := incidentListSQL(id, before, history)
			rows, err := db.Query("EXPLAIN (ANALYZE,BUFFERS) "+q, args...)
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for rows.Next() {
				var line string
				if err = rows.Scan(&line); err != nil {
					t.Fatal(err)
				}
				lines = append(lines, line)
			}
			if err = rows.Err(); err != nil {
				t.Fatal(err)
			}
			rows.Close()
			plan := strings.Join(lines, "\n")
			t.Logf("history=%t account=%d\n%s", history, id, plan)
			if strings.Contains(plan, "Seq Scan on plus_dispatch_incident i") {
				t.Error("scanned full history")
			}
		}
	}
}
func TestIncidentCredentialPersistence(t *testing.T) {
	db := incidentDB(t)
	r := NewRepository(db)
	now := time.Now().UTC().Truncate(time.Second)
	ctx := context.Background()
	mustExecDispatchIT(t, db, "INSERT INTO plus_dispatch_account_fp VALUES (1,'current',$1)", now.Add(-time.Minute))
	mustExecDispatchIT(t, db, `INSERT INTO accounts(id,type,credentials) VALUES (1,'apikey','{"api_key":"fixture"}')`)
	cat, err := (SQLCatalog{DB: db}).LoadCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fp := cat.Accounts[1].incidentToken
	for _, p := range []usageProof{{1, "old", now.Add(-2 * time.Minute)}, {1, fp, now.Add(-time.Second)}, {1, fp, now.Add(-time.Hour)}} {
		if err := flushProofs(ctx, db, map[string]usageProof{p.FP: p}); err != nil {
			t.Fatal(err)
		}
	}
	m, err := r.credentialFacts(ctx, now)
	if err != nil || !m[1].success.Equal(now.Add(-time.Second)) {
		t.Fatal(err, m)
	}
}

func TestIncidentManualTickRace(t *testing.T) {
	db := incidentDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r := NewRepository(db)
	at := time.Now().UTC().Add(-time.Hour)
	key := IncidentKey{balanceLow, "site", "https://race.test"}
	observe := func(tick time.Time, result string) error {
		return r.applyIncidents(ctx, tick, map[IncidentKey]observation{key: {IncidentKey: key, At: tick, Members: []IncidentMember{{AccountID: 7, Priority: "P0", Result: result, Evidence: IncidentEvidence{SourceAt: tick}}}}})
	}
	for i := range 6 {
		begin := at.Add(time.Duration(i) * 2 * time.Minute)
		if err := observe(begin, abnormal); err != nil {
			t.Fatal(err)
		}
		list, err := r.listIncidents(ctx, 7, 0, false)
		if err != nil || len(list) != 1 {
			t.Fatal(err, list)
		}
		id := list[0].ID
		start := make(chan struct{})
		manualDone := make(chan error, 1)
		autoDone := make(chan error, 1)
		go func() {
			<-start
			_, err := r.actIncident(ctx, id, incidentCommand{Action: "acknowledge", Version: 1}, 7)
			manualDone <- err
		}()
		go func() { <-start; autoDone <- observe(begin.Add(time.Minute), normal) }()
		close(start)
		if err := <-autoDone; err != nil {
			t.Fatal(err)
		}
		manualErr := <-manualDone
		if manualErr != nil && !errors.Is(manualErr, ErrVersionMismatch) {
			t.Fatal(manualErr)
		}
		d, err := r.incidentDetail(ctx, id, 0)
		if err != nil || d.Item.Status != resolvedStatus || len(d.Events) < 2 {
			t.Fatal(err, d)
		}
		want := 2
		if manualErr == nil {
			want++
		}
		if len(d.Events) != want || d.Events[0].Action != "resolved" || d.Events[0].At.Before(d.Events[1].At) {
			t.Fatal("lost ordering", d)
		}
		events, err := r.incidentActivity(ctx, 7)
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, e := range events {
			if e.IncidentID == id {
				count++
			}
		}
		if count != want {
			t.Fatal("release boundary lost events", count, want)
		}
	}
}
