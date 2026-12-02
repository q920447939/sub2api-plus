//go:build unit

package dispatch

import (
	"context"
	"errors"
	"testing"
	"time"
)

// basisStore 只记录 Refresh 重算了哪些小时、口径存了什么
type basisStore struct {
	basis   string
	has     bool
	loadErr error
	since   time.Time
	saved   [][2]time.Time
	pruned  int
}

func (s *basisStore) Aggregate(context.Context, time.Time, time.Time, bool, []string) (map[TKey]map[int64]Agg, error) {
	return map[TKey]map[int64]Agg{}, nil
}
func (s *basisStore) SaveHourly(_ context.Context, from, to time.Time, _ map[TKey]map[int64]Agg) error {
	s.saved = append(s.saved, [2]time.Time{from, to})
	return nil
}
func (s *basisStore) LoadHourly(context.Context, time.Time, int64) (map[TKey]map[int64]Agg, error) {
	return nil, nil
}
func (s *basisStore) PruneHourly(context.Context, time.Time) error { s.pruned++; return nil }
func (s *basisStore) LoadBasis(context.Context) (string, bool, error) {
	return s.basis, s.has, s.loadErr
}
func (s *basisStore) SaveBasis(_ context.Context, b string) error {
	s.basis, s.has = b, true
	return nil
}
func (s *basisStore) SourceSince(context.Context) (time.Time, error) { return s.since, nil }

func (s *basisStore) earliest() time.Time { return s.saved[0][0] }

var basisNow = time.Date(2026, 12, 2, 20, 30, 0, 0, time.UTC)

// 生产的情况：成功明细只留 3 天多。重启时口径没变，就只重算最近两小时，不去碰更早的小时桶
func TestRefreshSameBasisOnlyRecomputesRecentHours(t *testing.T) {
	s := &basisStore{basis: trafficBasis(nil), has: true, since: basisNow.Add(-80 * time.Hour)}
	l := &TrafficLoader{Store: s}
	if err := l.Refresh(context.Background(), basisNow); err != nil {
		t.Fatal(err)
	}
	if want := basisNow.Truncate(time.Hour).Add(-time.Hour); !s.earliest().Equal(want) || len(s.saved) != 1 {
		t.Fatalf("口径没变只该重算最近两小时，实际 %v", s.saved)
	}
	if !l.Ready() || s.pruned != 1 {
		t.Fatalf("第一次刷新后要就绪并清一次过期桶：ready=%v pruned=%d", l.Ready(), s.pruned)
	}
}

// 库里没记过口径（这次上线后第一次启动）：要回填，但不能早于原始日志都还在的第一个完整小时，否则成功数会被算成 0
func TestRefreshUnknownBasisBackfillsOnlyWhereLogsExist(t *testing.T) {
	since := time.Date(2026, 11, 29, 0, 0, 0, 636000, time.UTC) // 那一小时只剩一部分
	s := &basisStore{since: since}
	l := &TrafficLoader{Store: s}
	if err := l.Refresh(context.Background(), basisNow); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 29, 1, 0, 0, 0, time.UTC); !s.earliest().Equal(want) {
		t.Fatalf("回填应从原始日志第一个完整小时 %v 开始，实际 %v", want, s.earliest())
	}
	if !s.has || s.basis != trafficBasis(nil) {
		t.Fatalf("回填完要记下口径：%q %v", s.basis, s.has)
	}

	// 记下以后再刷新（同一进程或重启后）都只算最近两小时
	s.saved = nil
	if err := (&TrafficLoader{Store: s}).Refresh(context.Background(), basisNow.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(s.saved) != 1 || !s.earliest().Equal(basisNow.Truncate(time.Hour).Add(-time.Hour)) {
		t.Fatalf("口径已记下，重启后不该再回填：%v", s.saved)
	}
}

// 原始日志足够长时，最多回填 8 天
func TestRefreshBackfillCappedAtEightDays(t *testing.T) {
	s := &basisStore{since: basisNow.Add(-60 * 24 * time.Hour)}
	if err := (&TrafficLoader{Store: s}).Refresh(context.Background(), basisNow); err != nil {
		t.Fatal(err)
	}
	if want := basisNow.Truncate(time.Hour).Add(-trafficBackfill); !s.earliest().Equal(want) {
		t.Fatalf("最多回填 8 天：want %v got %v", want, s.earliest())
	}
}

// 「不算失败」的错误类别改了：按新口径回填（同样受原始日志限制），并记下新口径
func TestRefreshBasisChangeBackfillsAndRemembers(t *testing.T) {
	s := &basisStore{basis: trafficBasis(nil), has: true, since: basisNow.Add(-50 * time.Hour)}
	l := &TrafficLoader{Store: s, Ignored: func(context.Context) []string { return []string{"b", "a"} }}
	if err := l.Refresh(context.Background(), basisNow); err != nil {
		t.Fatal(err)
	}
	if want := basisNow.Add(-50 * time.Hour).Truncate(time.Hour).Add(time.Hour); !s.earliest().Equal(want) {
		t.Fatalf("口径变了要回填到原始日志的第一个完整小时：want %v got %v", want, s.earliest())
	}
	if s.basis != trafficBasis([]string{"a", "b"}) {
		t.Fatalf("要记下新口径（和顺序无关）：%q", s.basis)
	}
}

// 读口径出错时按未知处理（回填一次），不能因此不刷新
func TestRefreshLoadBasisErrorStillRefreshes(t *testing.T) {
	s := &basisStore{basis: trafficBasis(nil), has: true, loadErr: errors.New("db down"), since: basisNow.Add(-30 * time.Hour)}
	if err := (&TrafficLoader{Store: s}).Refresh(context.Background(), basisNow); err != nil {
		t.Fatal(err)
	}
	if want := basisNow.Add(-30 * time.Hour).Truncate(time.Hour).Add(time.Hour); !s.earliest().Equal(want) {
		t.Fatalf("读口径失败按未知处理：want %v got %v", want, s.earliest())
	}
}

// 原始日志只剩最近不到一小时（或为空）时，至少还要重算最近两小时
func TestBackfillFromEdges(t *testing.T) {
	latest := basisNow.Truncate(time.Hour).Add(-time.Hour)
	if got := backfillFrom(basisNow, basisNow.Add(-10*time.Minute)); !got.Equal(latest) {
		t.Fatalf("日志很新时从最近两小时开始：%v", got)
	}
	if got := backfillFrom(basisNow, time.Time{}); !got.Equal(basisNow.Truncate(time.Hour).Add(-trafficBackfill)) {
		t.Fatalf("没有日志时按 8 天：%v", got)
	}
}
