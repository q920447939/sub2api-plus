//go:build unit

package dispatch

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestDeleteOrphanManualRules(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	mock.ExpectExec(`(?s)DELETE FROM plus_dispatch_base b\s+WHERE b.source = 'manual'\s+AND NOT EXISTS .*account_groups`).
		WillReturnResult(sqlmock.NewResult(0, 4))
	n, err := NewRepository(db).DeleteOrphanManualRules(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 4 {
		t.Fatalf("应该返回删掉的条数 4，实际 %d", n)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogFingerprint(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	// 指纹只由绑定行数和校验和、账号数、分组数组成；打流量推高的 updated_at 不在里面
	mock.ExpectQuery(`(?s)SELECT .*count\(\*\) FROM account_groups.*sum\(account_id \* 1000003.*count\(\*\) FROM accounts WHERE deleted_at IS NULL.*count\(\*\) FROM groups WHERE deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"fp"}).AddRow("12:345678:100:8"))
	fp, err := NewRepository(db).CatalogFingerprint(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if fp != "12:345678:100:8" {
		t.Fatalf("指纹不对：%q", fp)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// watchCatalog：第一次跑当变化处理（清一次旧设定并把快照作废）；指纹没变时什么都不做
func TestWatchCatalog(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	snap := &Snapshotter{}
	snap.last = &Snapshot{} // 先塞一份，看它会不会被作废
	a := &AutoService{Repo: NewRepository(db), DB: db, Snap: snap}

	fpQuery := `(?s)SELECT .*count\(\*\) FROM account_groups.*`
	mock.ExpectQuery(fpQuery).WillReturnRows(sqlmock.NewRows([]string{"fp"}).AddRow("1:100:10:2"))
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock`).WithArgs(lockSweep).WillReturnRows(sqlmock.NewRows([]string{"ok"}).AddRow(true))
	mock.ExpectExec(`(?s)DELETE FROM plus_dispatch_base b`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	a.watchCatalog(context.Background())
	if snap.last != nil {
		t.Fatal("目录变了，快照应该作废")
	}

	snap.last = &Snapshot{}
	mock.ExpectQuery(fpQuery).WillReturnRows(sqlmock.NewRows([]string{"fp"}).AddRow("1:100:10:2"))
	a.watchCatalog(context.Background())
	if snap.last == nil {
		t.Fatal("指纹没变，不该动快照")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
