//go:build unit

package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestLoadGateStates(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	now := time.Now()
	ackUntil := now.Add(time.Hour)
	mock.ExpectQuery(`(?s)SELECT g\.account_id, g\.kind, g\.state, g\.observed_at.*LEFT JOIN plus_dispatch_gate_ack`).
		WillReturnRows(sqlmock.NewRows([]string{"account_id", "kind", "state", "observed_at", "last_ok_at", "balance", "source", "status", "detail", "acked_at", "ack_until", "operator"}).
			AddRow(int64(10), "balance", "empty", now, nil, 0.0, "poll", 0, "", now, ackUntil, "ops@test"))
	list, err := NewRepository(db).LoadGateStates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].AccountID != 10 || list[0].State != GateStateEmpty || list[0].AckUntil == nil || list[0].AckedBy != "ops@test" {
		t.Fatalf("读出来的闸门证据不对：%+v", list)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSaveGateEvidenceDeletesOlderAck(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	now := time.Now()
	ev := GateEvidence{AccountID: 10, Kind: GateKindBalance, Empty: true, At: now, Source: GateSourceHot, Status: 402}
	mock.ExpectBegin()
	mock.ExpectExec(`(?s)INSERT INTO plus_dispatch_gate .*ON CONFLICT \(account_id\) DO UPDATE SET.*EXCLUDED\.observed_at >= plus_dispatch_gate\.observed_at`).
		WithArgs(int64(10), "balance", "empty", now, nil, nil, "hot_path", 402, "").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM plus_dispatch_gate_ack WHERE account_id = \$1 AND acked_at < \$2`).
		WithArgs(int64(10), now).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	if err := NewRepository(db).SaveGateEvidence(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSaveGateEvidenceOKKeepsAck(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	now := time.Now()
	ev := GateEvidence{AccountID: 10, Kind: GateKindBalance, Empty: false, At: now, Balance: fptr(3.5), Source: GateSourcePoll}
	mock.ExpectBegin()
	mock.ExpectExec(`(?s)INSERT INTO plus_dispatch_gate`).
		WithArgs(int64(10), "balance", "ok", now, now, 3.5, "poll", 0, "").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	if err := NewRepository(db).SaveGateEvidence(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
