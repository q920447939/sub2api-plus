//go:build unit

package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestListActiveCooldowns(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	until := time.Now().Add(5 * time.Minute)
	mock.ExpectQuery(`(?s)SELECT account_id, model, upstream_model, code, status, until, observed_at\s+FROM plus_dispatch_lane_cooldown WHERE until > NOW\(\)`).
		WillReturnRows(sqlmock.NewRows([]string{"account_id", "model", "upstream_model", "code", "status", "until", "observed_at"}).
			AddRow(int64(10), "a", "up-a", "model_unavailable", 404, until, time.Now()))
	list, err := NewRepository(db).ListActiveCooldowns(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].AccountID != 10 || list[0].Code != ReasonModelUnavailable || list[0].Status != 404 {
		t.Fatalf("读出来的冷却不对：%+v", list)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpsertCooldown(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	e := CooldownEntry{AccountID: 10, Model: "a", UpstreamModel: "up-a", Code: ReasonNoChannel, Status: 503,
		Until: time.Now().Add(time.Minute), ObservedAt: time.Now()}
	mock.ExpectExec(`(?s)INSERT INTO plus_dispatch_lane_cooldown .*ON CONFLICT \(account_id, model\) DO UPDATE SET.*GREATEST`).
		WithArgs(e.AccountID, e.Model, e.UpstreamModel, string(e.Code), e.Status, e.Until, e.ObservedAt).
		WillReturnResult(sqlmock.NewResult(0, 1))
	if err := NewRepository(db).UpsertCooldown(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPruneCooldowns(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	mock.ExpectExec(`DELETE FROM plus_dispatch_lane_cooldown WHERE until <= NOW\(\)`).
		WillReturnResult(sqlmock.NewResult(0, 3))
	n, err := NewRepository(db).PruneCooldowns(context.Background())
	if err != nil || n != 3 {
		t.Fatalf("n=%d err=%v", n, err)
	}
}
