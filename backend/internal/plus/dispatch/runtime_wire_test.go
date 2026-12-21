//go:build unit

package dispatch

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestTimelineWriter_CanPauseFalseHonestCopyAndDedup(t *testing.T) {
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	mkEvent := func(kind runtime.EventKind, acc int64, model string, at time.Time) runtime.Event {
		return runtime.Event{
			Kind:          kind,
			AccountID:     acc,
			Model:         model,
			At:            at,
			Until:         at.Add(time.Minute),
			Attempts:      5,
			Failures:      5,
			Cause:         "上游 503",
			Count:         2,
			WindowMinutes: 30,
		}
	}

	w := newTimelineWriter(nil)
	w.canPause = func(int64, string) bool { return false }

	// 1. 首次 EventAvoid -> 写「保底继续承接未暂停」+ detail.paused=false
	w.OnEvent(mkEvent(runtime.EventAvoid, 10, "claude-sonnet", base))
	got1 := <-w.ch
	if !strings.Contains(got1.Summary, "保底继续承接未暂停") || strings.Contains(got1.Summary, "暂停分配") {
		t.Fatalf("canPause=false 文案不符: %+v", got1)
	}
	var d1 map[string]any
	if err := json.Unmarshal(got1.Detail, &d1); err != nil {
		t.Fatal(err)
	}
	if paused, ok := d1["paused"].(bool); !ok || paused {
		t.Fatalf("canPause=false detail 应包含 paused=false: %s", got1.Detail)
	}

	// 2. 30 分钟内相同 (accountID, model(忽略大小写/空白), kind) 必须去重丢弃
	w.OnEvent(mkEvent(runtime.EventAvoid, 10, " CLAUDE-SONNET ", base.Add(29*time.Minute+59*time.Second)))
	select {
	case extra := <-w.ch:
		t.Fatalf("30 分钟内重复事件应被去重，却写入了: %+v", extra)
	default:
	}

	// 3. 不同 kind (EventEscalate) 允许写入，且同样使用保底未暂停文案 + paused=false
	w.OnEvent(mkEvent(runtime.EventEscalate, 10, "claude-sonnet", base.Add(5*time.Minute)))
	gotEsc := <-w.ch
	if !strings.Contains(gotEsc.Summary, "保底继续承接未暂停") || !strings.Contains(string(gotEsc.Detail), `"paused":false`) {
		t.Fatalf("EventEscalate canPause=false 文案或 detail 错误: %+v", gotEsc)
	}

	// 4. 不同 model 或不同 accountID 允许写入
	w.OnEvent(mkEvent(runtime.EventAvoid, 10, "claude-opus", base.Add(6*time.Minute)))
	_ = <-w.ch
	w.OnEvent(mkEvent(runtime.EventAvoid, 11, "claude-sonnet", base.Add(6*time.Minute)))
	_ = <-w.ch

	// 5. 超过 30 分钟后相同 (accountID, model, kind) 允许再次写入
	w.OnEvent(mkEvent(runtime.EventAvoid, 10, "claude-sonnet", base.Add(30*time.Minute)))
	gotAfter := <-w.ch
	if !strings.Contains(gotAfter.Summary, "保底继续承接未暂停") {
		t.Fatalf("超过 30 分钟后应允许再次写入: %+v", gotAfter)
	}

	// 6. EventReduce 在 canPause=false 时也必须写保底未暂停文案
	w.OnEvent(mkEvent(runtime.EventReduce, 10, "claude-sonnet", base.Add(10*time.Minute)))
	gotRed := <-w.ch
	if !strings.Contains(gotRed.Summary, "保底继续承接未暂停") {
		t.Fatalf("EventReduce canPause=false 应写保底继续承接未暂停: %+v", gotRed)
	}
}

func TestCanPauseInCatalog(t *testing.T) {
	if !canPauseInCatalog(nil, 2, 10, "a") {
		t.Fatal("cat == nil 时应保守返回 true")
	}
	cat := testCatalog()
	cat.Groups[1].Status = "active"
	if !canPauseInCatalog(cat, 2, 999, "a") {
		t.Fatal("未知账号应保守返回 true")
	}
	// 账号 10 与 11 都支持 a：keepHealthy=1 时可暂停 10；keepHealthy=2 时保底不暂停
	if !canPauseInCatalog(cat, 1, 10, "a") {
		t.Fatal("keepHealthy=1 且有 1 个同线候选账号 11 时应可暂停")
	}
	if canPauseInCatalog(cat, 2, 10, "a") {
		t.Fatal("keepHealthy=2 但只有 1 个其他候选时应保底不可暂停")
	}
	// 模型 b 只有账号 10 支持：单账号线路不可暂停
	if canPauseInCatalog(cat, 1, 10, "b") {
		t.Fatal("单账号模型线路应不可暂停")
	}
	// 分组停用时，即使有其他账号也不算可暂停线路
	cat.Groups[1].Status = "disabled"
	if canPauseInCatalog(cat, 1, 10, "a") {
		t.Fatal("停用分组不能计入可暂停线路")
	}
}

type blockingCatalogSource struct {
	CatalogSource
	mu      sync.Mutex
	cat     *Catalog
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingCatalogSource) LoadCatalog(ctx context.Context) (*Catalog, error) {
	b.mu.Lock()
	entered := b.entered
	release := b.release
	cat := b.cat
	b.mu.Unlock()
	if entered != nil {
		b.once.Do(func() { close(entered) })
	}
	if release != nil {
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return cat, nil
}

type noopTrafficStore struct{ TrafficStore }

func (noopTrafficStore) LoadHourly(context.Context, time.Time, int64) (map[TKey]map[int64]Agg, error) {
	return map[TKey]map[int64]Agg{}, nil
}

func TestSnapshotter_CachedCatalogLockFreeAcrossInvalidate(t *testing.T) {
	var nilSnap *Snapshotter
	if nilSnap.CachedCatalog() != nil {
		t.Fatal("nil Snapshotter.CachedCatalog() 应返回 nil")
	}

	cat1 := testCatalog()
	src := &blockingCatalogSource{cat: cat1}
	snap := &Snapshotter{
		Catalog: src,
		Traffic: &TrafficLoader{Store: noopTrafficStore{}},
		TTL:     time.Minute,
	}
	if snap.CachedCatalog() != nil {
		t.Fatal("未加载前 CachedCatalog() 应为 nil")
	}
	if _, err := snap.Get(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if snap.CachedCatalog() != cat1 {
		t.Fatalf("Get 后 CachedCatalog() 应返回 cat1: got %v", snap.CachedCatalog())
	}

	// Invalidate 清空 TTL 快照但必须保留 CachedCatalog()
	snap.Invalidate()
	if snap.CachedCatalog() != cat1 {
		t.Fatal("Invalidate 后 CachedCatalog() 必须保留最近目录快照")
	}

	// 模拟并发 Get 持锁慢查库期间，CachedCatalog() 必须无锁立即返回
	cat2 := testCatalog()
	entered := make(chan struct{})
	release := make(chan struct{})
	src.mu.Lock()
	src.cat = cat2
	src.entered = entered
	src.release = release
	src.once = sync.Once{}
	src.mu.Unlock()

	done := make(chan error, 1)
	go func() {
		_, err := snap.Get(context.Background(), true)
		done <- err
	}()
	<-entered

	gotCh := make(chan *Catalog, 1)
	go func() {
		gotCh <- snap.CachedCatalog()
	}()
	select {
	case got := <-gotCh:
		if got != cat1 {
			t.Fatalf("慢 Get 持锁期间 CachedCatalog 应立即返回旧快照 cat1: got %v", got)
		}
	case <-time.After(200 * time.Millisecond):
		close(release)
		t.Fatal("CachedCatalog() 阻塞在了 Snapshotter 锁上")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if snap.CachedCatalog() != cat2 {
		t.Fatal("新 Get 完成后 CachedCatalog() 应原子更新为 cat2")
	}
}

type captureTimelineStore struct {
	TimelineStore
	gotFilter TimelineFilter
	entries   []TimelineEntry
}

func (c *captureTimelineStore) ListTimeline(_ context.Context, f TimelineFilter) ([]TimelineEntry, error) {
	c.gotFilter = f
	return c.entries, nil
}

func TestTimelineCursorPaginationAndServiceCompatibility(t *testing.T) {
	// 1. Repository.ListTimeline: 验证 BeforeID ($4) 与 Limit ($5) SQL 参数及默认上限
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	at1 := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`(?s)SELECT id, account_id, model, kind, summary, detail, at FROM plus_dispatch_timeline.*AND \(\$4 = 0 OR id < \$4\).*ORDER BY at DESC, id DESC LIMIT \$5`).
		WithArgs(int64(10), sqlmock.AnyArg(), since, int64(50), 25).
		WillReturnRows(sqlmock.NewRows([]string{"id", "account_id", "model", "kind", "summary", "detail", "at"}).
			AddRow(int64(49), int64(10), "a", "avoid", "summary", []byte(`{"paused":false}`), at1))

	rows, err := NewRepository(db).ListTimeline(context.Background(), TimelineFilter{
		AccountID: 10,
		Since:     since,
		BeforeID:  50,
		Limit:     25,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != 49 || rows[0].AccountID != 10 {
		t.Fatalf("ListTimeline 返回行不对: %+v", rows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}

	// 2. Service.TimelineOf 与 Service.TimelineList 兼容性及边界夹紧
	store := &captureTimelineStore{entries: []TimelineEntry{{ID: 1}}}
	svc := &Service{Timeline: store}

	if got, err := svc.TimelineOf(context.Background(), 10, 30); err != nil || len(got) != 1 {
		t.Fatalf("TimelineOf 调用失败: got=%+v err=%v", got, err)
	}
	if store.gotFilter.BeforeID != 0 || store.gotFilter.Limit != 500 || store.gotFilter.AccountID != 10 {
		t.Fatalf("TimelineOf 应透传 BeforeID=0, Limit=500: %+v", store.gotFilter)
	}

	if _, err := svc.TimelineList(context.Background(), 10, 0, 120, 50); err != nil {
		t.Fatal(err)
	}
	if store.gotFilter.BeforeID != 120 || store.gotFilter.Limit != 50 {
		t.Fatalf("TimelineList 游标与页大小未透传: %+v", store.gotFilter)
	}

	if _, err := svc.TimelineList(context.Background(), 10, 7, 120, 0); err != nil {
		t.Fatal(err)
	}
	if store.gotFilter.BeforeID != 120 || store.gotFilter.Limit != 200 {
		t.Fatalf("TimelineList beforeID>0 且 limit<=0 应默认 200: %+v", store.gotFilter)
	}

	if _, err := svc.TimelineList(context.Background(), 10, 7, -9, 5000); err != nil {
		t.Fatal(err)
	}
	if store.gotFilter.BeforeID != 0 || store.gotFilter.Limit != 1000 {
		t.Fatalf("TimelineList 负数 beforeID 归零、超限 limit 应钳制到 1000: %+v", store.gotFilter)
	}

	if gotNil, err := (&Service{}).TimelineList(context.Background(), 10, 30, 0, 50); err != nil || gotNil == nil || len(gotNil) != 0 {
		t.Fatalf("Timeline 未配置时应返回空切片而非 nil: got=%#v err=%v", gotNil, err)
	}
}

func TestBillingFetch_UnsupportedCopy(t *testing.T) {
	f := &fakeGetter{}
	r := readUpstreamBilling(context.Background(), f, acct("https://plain.example.com"), service.PlusIsOfficialAPIBaseURL)
	want := "该上游不支持主动查询账单余额（仅支持 Sub2API / New API）"
	if r.Kind != BillingUnsupported || r.Status != BillingSkipped || r.Message != want {
		t.Fatalf("不支持查余额文案不符: got=%+v wantMsg=%q", r, want)
	}
}
