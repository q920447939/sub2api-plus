//go:build integration

package dispatch

import (
	"context"
	"testing"
	"time"
)

func TestIncidentLaneFacts(t *testing.T) {
	db := incidentDB(t)
	mustExecDispatchIT(t, db, `
CREATE TABLE usage_logs(created_at timestamptz, group_id bigint, account_id bigint, model text, requested_model text);
CREATE TABLE ops_error_logs(created_at timestamptz, group_id bigint, account_id bigint, model text, requested_model text,
  is_count_tokens boolean, error_owner text, error_phase text, status_code int);`)
	at := time.Date(2026, 12, 23, 2, 0, 0, 0, time.UTC)
	old := at.Add(-25 * time.Hour)
	recent := at.Add(-time.Hour)
	mustExecDispatchIT(t, db, `
INSERT INTO usage_logs VALUES
 ($1, 1, 10, 'm1', ''),
 ($2, 1, 10, 'm1', 'm1'),
 ($3, 1, 10, 'm1', 'm1'),
 ($4, NULL, 10, 'm1', 'm1'),
 ($5, 2, 0, 'm2', '')`, recent, recent.Add(time.Minute), old, recent, recent)
	mustExecDispatchIT(t, db, `
INSERT INTO ops_error_logs VALUES
 ($1, 1, NULL, 'm1', '', false, 'platform', 'routing', 404),  -- reject
 ($2, 1, 0, 'm1', '', false, 'platform', 'routing', 503),     -- reject
 ($3, 1, 0, 'm1', '', false, 'client', 'routing', 404),       -- client error: ignored
 ($4, 1, 0, 'm1', '', true, 'platform', 'routing', 404),      -- count_tokens: ignored
 ($5, 1, 10, 'm1', '', false, 'platform', 'upstream', 404),  -- account error: latest only
 ($6, 2, NULL, 'm2', '', false, 'platform', 'routing', 404), -- err-only lane
 ($7, 1, 0, 'm1', '', false, 'platform', 'routing', 404);    -- outside window`,
		recent.Add(2*time.Minute), recent.Add(3*time.Minute), recent.Add(4*time.Minute), recent.Add(5*time.Minute),
		recent.Add(6*time.Minute), recent.Add(7*time.Minute), old)
	got, err := incidentLaneFacts(context.Background(), db, at)
	if err != nil {
		t.Fatal(err)
	}
	f1 := got[laneKey{1, "m1"}]
	if f1.OK != 2 || f1.Rejects != 2 || f1.Rejects503 != 1 || !f1.LastOK.Equal(recent.Add(time.Minute)) || !f1.LastReq.Equal(recent.Add(6*time.Minute)) {
		t.Fatalf("m1 facts wrong: %+v", f1)
	}
	f2 := got[laneKey{2, "m2"}]
	if f2.OK != 0 || f2.Rejects != 1 || !f2.LastReq.Equal(recent.Add(7*time.Minute)) {
		t.Fatalf("m2 facts wrong: %+v", f2)
	}
	if len(got) != 2 {
		t.Fatalf("unexpected lanes: %+v", got)
	}
}
