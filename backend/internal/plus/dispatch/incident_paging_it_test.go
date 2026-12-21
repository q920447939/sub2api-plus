//go:build integration

package dispatch

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

func TestIncidentFilteredPages(t *testing.T) {
	db := incidentDB(t)
	r := NewRepository(db)
	ctx := context.Background()
	// Matching sites alternate with unrelated accounts. Two matching members
	// and repeated membership intervals must never double-count a site.
	mustExecDispatchIT(t, db, `INSERT INTO plus_dispatch_incident(id,snapshot)
      SELECT n,jsonb_build_object('id',n,'type_code','BALANCE_LOW','priority','P1','version',1,
      'status','resolved','platform','other','scope_type',CASE WHEN n%2=0 THEN 'site' ELSE 'account' END,
      'scope_key',n::text,'members','[{"account_id":1,"platform":"other"},{"account_id":2,"platform":"target"},{"account_id":3,"platform":"target"}]'::jsonb)
      FROM generate_series(1,202) n;
      INSERT INTO plus_dispatch_incident_entity(incident_id,account_id,joined_at,released_at)
      SELECT id,2,now()-n*interval '1 hour',now() FROM plus_dispatch_incident CROSS JOIN generate_series(1,2) n;
      INSERT INTO plus_dispatch_incident_event(incident_id,at,action,after_state)
      SELECT 2,now(),'billing_read_success',snapshot FROM plus_dispatch_incident CROSS JOIN generate_series(1,101) n WHERE id=2;
      INSERT INTO plus_dispatch_incident(id,snapshot)
      SELECT 203,jsonb_build_object('id',203,'type_code','LANE_DEAD','priority','P0','version',1,'status','resolved',
         'platform','lane','scope_type','group_model','scope_key','lane','members','[]'::jsonb);`)
	router := gin.New()
	admin := router.Group("/admin", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
	})
	(&Handler{S: &Service{DB: db}}).Register(admin)
	get := func(path string, data any) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/admin/dispatch/incidents"+path, nil))
		var envelope struct{ Data json.RawMessage }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &envelope) != nil || json.Unmarshal(envelope.Data, data) != nil {
			t.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
		}
	}
	var first, second incidentPage
	get("?view=history&paged=1&platform=target", &first)
	get("?view=history&paged=1&platform=target&before=104", &second)
	if len(first.Items) != 50 || !first.HasMore || first.Items[49].ID != 104 || len(second.Items) != 50 || second.Items[0].ID != 102 || !second.HasMore {
		t.Fatal("unexpected page boundaries")
	}
	var legacy []Incident
	get("?view=history&platform=lane", &legacy)
	if len(legacy) != 1 || legacy[0].ID != 203 {
		t.Fatal("legacy list layout")
	}
	var eventPage incidentDetail
	get("/2?before=51", &eventPage)
	if len(eventPage.Events) != 50 || eventPage.HasMore || eventPage.Events[49].ID != 1 {
		t.Fatal("unexpected event boundaries")
	}
	for _, account := range []int64{0, 2} {
		for _, n := range []int64{50, 51, 100, 101} {
			left := n
			cursor := 2*n + 1
			for left > 0 {
				p, err := r.incidentPage(ctx, account, cursor, true, "target")
				if err != nil || int64(len(p.Items)) != min(left, 50) || p.HasMore != (left > 50) {
					t.Fatalf("n=%d account=%d cursor=%d count=%d more=%v err=%v", n, account, cursor, len(p.Items), p.HasMore, err)
				}
				for _, x := range p.Items {
					if x.ID != 2*left || len(x.Members) != 3 {
						t.Fatal(left, x)
					}
					cursor = x.ID
					left--
				}
			}
		}
	}
	for _, n := range []int64{50, 51, 100, 101} {
		left, cursor := n, n+1
		for left > 0 {
			d, err := r.incidentDetail(ctx, 2, cursor)
			if err != nil || int64(len(d.Events)) != min(left, 50) || d.HasMore != (left > 50) {
				t.Fatal(n, cursor, err)
			}
			for _, e := range d.Events {
				if e.ID != left {
					t.Fatal(left, e.ID)
				}
				cursor = e.ID
				left--
			}
		}
	}
	if p, err := r.incidentPage(ctx, 0, 0, true, "lane"); err != nil || len(p.Items) != 1 || p.Items[0].ID != 203 {
		t.Fatal(p, err)
	}
	if p, err := r.incidentPage(ctx, 0, 0, true, "empty"); err != nil || len(p.Items) != 0 || p.HasMore {
		t.Fatal(p, err)
	}
}

func TestIncidentAcknowledgementAndNextEvaluation(t *testing.T) {
	db := incidentDB(t)
	r := NewRepository(db)
	ctx := context.Background()
	mustExecDispatchIT(t, db, "CREATE TABLE users(id bigint,username text,deleted_at timestamptz); INSERT INTO users VALUES(41,'Lina',NULL)")
	k := IncidentKey{balanceLow, "site", "sample"}
	now := time.Now().UTC().Add(-time.Minute)
	eval := func(at time.Time, result string) {
		o := observation{IncidentKey: k, At: at, Platform: "other", Members: []IncidentMember{
			{AccountID: 7, Platform: "target", Priority: "P1", Result: result, Evidence: IncidentEvidence{SourceAt: at}},
		}}
		if err := r.applyIncidents(ctx, at, map[IncidentKey]observation{k: o}); err != nil {
			t.Fatal(err)
		}
	}
	eval(now, abnormal)
	live, err := r.incidentPage(ctx, 0, 0, false, "target")
	if err != nil || len(live.Items) != 1 {
		t.Fatal(live, err)
	}
	x := live.Items[0]
	ack, err := r.actIncident(ctx, x.ID, incidentCommand{Version: x.Version, Action: "acknowledge"}, 41)
	if err != nil || !ack.needs() || ack.ClosedAt != nil || ack.SnoozeUntil != nil || ack.Status != ackStatus || !ack.ObservedAt.Equal(now) {
		t.Fatal(ack, err)
	}
	eval(now.Add(2*time.Minute), abnormal)
	list, err := r.listIncidents(ctx, 7, 0, false)
	if err != nil || len(list) != 1 || list[0].AcknowledgedName != "Lina" || !list[0].ObservedAt.After(ack.ObservedAt) || !list[0].needs() {
		t.Fatal(list, err)
	}
	eval(now.Add(3*time.Minute), normal)
	past, err := r.listIncidents(ctx, 7, 0, true)
	if err != nil || len(past) != 1 || past[0].Status != resolvedStatus || past[0].AcknowledgedBy != 41 {
		t.Fatal(past, err)
	}
	mustExecDispatchIT(t, db, "UPDATE plus_dispatch_incident SET snapshot=snapshot || jsonb_build_object('actor_id',99)")
	d, err := r.incidentDetail(ctx, x.ID, 0)
	if err != nil || d.Item.AcknowledgedBy != 41 || d.Item.ActorID != 99 || len(d.Events) != 3 || d.Events[1].Action != "acknowledge" {
		t.Fatal(d, err)
	}
}

func TestIncidentAccountActivityUsesMemberEvidence(t *testing.T) {
	db := incidentDB(t)
	r := NewRepository(db)
	ctx := context.Background()
	k := IncidentKey{balanceLow, "site", "sample"}
	now := time.Now().UTC().Add(-time.Minute)
	o := observation{IncidentKey: k, At: now, Members: []IncidentMember{
		{AccountID: 7, Platform: "a", Priority: "P0", Result: abnormal, Evidence: IncidentEvidence{SourceAt: now}},
		{AccountID: 8, Platform: "b", Priority: "P2", Result: abnormal, Evidence: IncidentEvidence{SourceAt: now}},
	}}
	if err := r.applyIncidents(ctx, now, map[IncidentKey]observation{k: o}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]string{7: "P0", 8: "P2"} {
		events, err := r.incidentActivity(ctx, id)
		if err != nil || len(events) != 1 || events[0].MemberPriority != want {
			t.Fatal(id, events, err)
		}
	}
	o.At = now.Add(2 * time.Minute)
	for i := range o.Members {
		o.Members[i].Result = normal
		o.Members[i].Evidence.SourceAt = o.At
	}
	if err := r.applyIncidents(ctx, o.At, map[IncidentKey]observation{k: o}); err != nil {
		t.Fatal(err)
	}
	events, err := r.incidentActivity(ctx, 7)
	if err != nil || len(events) != 2 || events[0].MemberPriority != "" || events[1].MemberPriority != "P0" {
		t.Fatal(events, err)
	}
}

// Exercise a real HTTP acknowledgement between two scheduled evaluations.
// Advance only the test database's lease clock; use local readings, not a provider.
func TestIncidentHTTPAcknowledgementThenTick(t *testing.T) {
	db := incidentDB(t)
	ctx := context.Background()
	r := NewRepository(db)
	now := time.Now().UTC().Truncate(time.Second)
	cat := &Catalog{Accounts: map[int64]*CatAccount{}, Groups: map[int64]*CatGroup{}}
	for i, platform := range []string{"openai", "anthropic"} {
		id := int64(i + 1)
		cat.Accounts[id] = &CatAccount{ID: id, Platform: platform, Type: "apikey", Status: "active", Schedulable: true, BaseURL: []string{"https://site.test/", "https://site.test/v1/"}[i]}
		cat.Accounts[id].CredKey = "fixture"
		mustExecDispatchIT(t, db, "INSERT INTO plus_dispatch_account_fp(account_id,fp) VALUES ($1,'fixture')", id)
		if err := r.AddBillingReading(ctx, BillingReading{AccountID: id, At: now.Add(-time.Minute), Status: BillingOK, Balance: fptr(0)}); err != nil {
			t.Fatal(err)
		}
	}
	svc := &Service{DB: db, Config: tickConfig{}, Rules: tickRules{},
		Snap:   &Snapshotter{last: &Snapshot{At: now, Catalog: cat, Traffic: NewTrafficSet(now, nil)}},
		Detect: &DetectionLoader{last: &Detection{}, at: now}}
	tick := func() {
		t.Helper()
		mustExecDispatchIT(t, db, "UPDATE plus_dispatch_incident_clock SET evaluated_at=now()-interval '2 minutes'")
		if err := svc.incidentTick(ctx); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	first, err := svc.activeIncidents(ctx, 0)
	if err != nil || len(first) != 1 || len(first[0].Members) != 2 || first[0].Status != openStatus {
		t.Fatal(first, err)
	}
	x := first[0]
	router := gin.New()
	admin := router.Group("/admin", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 41})
	})
	(&Handler{S: svc}).Register(admin)
	for _, want := range []int{200, 409} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/admin/dispatch/incidents/"+itoa(x.ID)+"/actions", strings.NewReader(`{"action":"acknowledge","version":`+itoa(x.Version)+`}`))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	tick()
	for _, platform := range []string{"openai", "anthropic"} {
		page, err := r.incidentPage(ctx, 0, 0, false, platform)
		if err != nil || len(page.Items) != 1 {
			t.Fatal(page, err)
		}
		current := page.Items[0]
		if current.ID != x.ID || len(current.Members) != 2 || !current.ObservedAt.After(x.ObservedAt) || current.Status != ackStatus || current.AcknowledgedBy != 41 || !current.needs() || current.SnoozeUntil != nil {
			t.Fatal(current)
		}
	}
	for id := int64(1); id <= 2; id++ {
		if err := r.AddBillingReading(ctx, BillingReading{AccountID: id, incidentStarted: time.Now().UTC(), incidentFP: "fixture", At: time.Now().UTC(), Status: BillingOK, Balance: fptr(50)}); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	detail, err := r.incidentDetail(ctx, x.ID, 0)
	if err != nil || detail.Item.Status != resolvedStatus || detail.Item.AcknowledgedBy != 41 || len(detail.Events) != 3 || detail.Events[1].Action != "acknowledge" || detail.Events[0].Action != "resolved" {
		t.Fatal(detail, err)
	}
}
