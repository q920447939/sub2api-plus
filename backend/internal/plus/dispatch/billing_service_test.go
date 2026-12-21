//go:build unit

package dispatch

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"
)

// memBilling 内存里的读数存储
type memBilling struct {
	mu    sync.Mutex
	accts []billingAccount
	rs    []BillingReading
	cost  float64
	spans [][2]time.Time // OurCost 被问过的区间
}

func (m *memBilling) BillingAccounts(context.Context) ([]billingAccount, error) { return m.accts, nil }
func (m *memBilling) AddBillingReading(_ context.Context, r BillingReading) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.ID = int64(len(m.rs) + 1)
	m.rs = append(m.rs, r)
	return nil
}
func (m *memBilling) BillingReadings(_ context.Context, since time.Time, accountID int64) (map[int64][]BillingReading, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[int64][]BillingReading{}
	for _, r := range m.rs {
		if !r.At.Before(since) && (accountID == 0 || r.AccountID == accountID) {
			out[r.AccountID] = append(out[r.AccountID], r)
		}
	}
	for id := range out {
		sort.SliceStable(out[id], func(i, j int) bool { return out[id][i].At.After(out[id][j].At) })
	}
	return out, nil
}
func (m *memBilling) LatestBilling(ctx context.Context) (map[int64]BillingReading, error) {
	all, _ := m.BillingReadings(ctx, time.Time{}, 0)
	out := map[int64]BillingReading{}
	for id, rs := range all {
		out[id] = rs[0]
	}
	return out, nil
}
func (m *memBilling) PruneBilling(context.Context, time.Time) error { return nil }
func (m *memBilling) OurCost(_ context.Context, _ int64, from, to time.Time) (float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.spans = append(m.spans, [2]time.Time{from, to})
	return m.cost, nil
}
func (m *memBilling) AccountRates(context.Context, int64) (*float64, *float64, error) {
	return fptr(0.06), fptr(1), nil
}

// sub2Getter 每个账号都是 Sub2API：余额 $1000，「今天」「累计」每次读都涨 $1
type sub2Getter struct {
	mu sync.Mutex
	n  int
}

func (g *sub2Getter) Get(_ context.Context, _ string, _ string) (int, []byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	used := float64(g.n)
	body := `{"isValid":true,"planName":"钱包余额","remaining":1000,"unit":"USD","usage":{"today":{"actual_cost":` +
		ftoa(used) + `},"total":{"actual_cost":` + ftoa(100+used) + `}}}`
	return 200, []byte(body), nil
}

func ftoa(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func newBillingTest(now *time.Time, store *memBilling, http httpGetter) *BillingService {
	return &BillingService{Store: store, HTTP: http, Now: func() time.Time { return *now }}
}

func TestRunDueReadsOnlyDueAccounts(t *testing.T) {
	now := t0
	store := &memBilling{accts: []billingAccount{acct("https://a.example.com"), acct("https://b.example.com"), acct("https://c.example.com")}}
	store.accts[0].ID, store.accts[1].ID, store.accts[2].ID = 1, 2, 3
	store.rs = []BillingReading{
		{AccountID: 2, At: t0.Add(-time.Hour), Kind: BillingSub2API, Status: BillingOK, NextAt: t0.Add(time.Hour)},                                                                // 还没到点
		{AccountID: 3, At: t0.Add(-7 * time.Hour), Kind: BillingSub2API, Status: BillingOK, Balance: fptr(1000), Used: fptr(0), UsedTotal: fptr(100), NextAt: t0.Add(-time.Hour)}, // 到点了
	}
	g := &sub2Getter{}
	b := newBillingTest(&now, store, g)
	if err := b.RunDue(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := map[int64]int{}
	for _, r := range store.rs[2:] {
		got[r.AccountID]++
	}
	if got[1] != 1 || got[3] != 1 || got[2] != 0 || g.n != 2 {
		t.Fatalf("只读到点的账号 1 和 3：%v，请求 %d 次", got, g.n)
	}
	for _, r := range store.rs[2:] {
		switch r.AccountID {
		case 1:
			if !r.NextAt.Equal(now.Add(time.Hour)) {
				t.Errorf("第一次读：一小时后再读：%v", r.NextAt)
			}
		case 3:
			if !r.NextAt.Equal(now.Add(6 * time.Hour)) {
				t.Errorf("以前读过、余额充足：6 小时后再读：%v", r.NextAt)
			}
		}
	}
}

func TestReadOneUsesOurCostSincePreviousAndBacksOff(t *testing.T) {
	now := t0
	store := &memBilling{accts: []billingAccount{acct("https://a.example.com")}, cost: 50}
	store.accts[0].ID = 1
	g := &sub2Getter{}
	b := newBillingTest(&now, store, g)
	ctx := context.Background()
	if _, err := b.ReadNow(ctx, 1); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(30 * time.Second)
	if cached, err := b.ReadNow(ctx, 1); err != nil || g.n != 1 || cached.ReadResult != "accepted" {
		t.Fatalf("一分钟内再点「立即读取」不重复请求上游：%d %v", g.n, err)
	}
	now = t0.Add(time.Hour)
	s, err := b.ReadNow(ctx, 1)
	if err != nil || g.n != 2 {
		t.Fatalf("过了一分钟再读：%d %v", g.n, err)
	}
	if len(store.spans) != 1 || !store.spans[0][0].Equal(t0) || !store.spans[0][1].Equal(t0.Add(time.Hour)) {
		t.Fatalf("我们按原价算的费用取上一次读数到这一次：%v", store.spans)
	}
	last := store.rs[len(store.rs)-1]
	if last.OurCost != 50 || !last.NextAt.Equal(now.Add(6*time.Hour)) {
		t.Fatalf("有过成功的读数、余额充足：6 小时后再读：%+v", last)
	}
	if s.DeclaredRate == nil || *s.DeclaredRate != 0.06 || s.Kind != BillingSub2API || s.Balance == nil || *s.Balance != 1000 {
		t.Fatalf("摘要带上对照用的声明倍率：%+v", s)
	}
	if _, err := b.ReadNow(ctx, 99); !errors.Is(err, ErrBillingNotEligible) {
		t.Fatalf("不在读取范围的账号：%v", err)
	}
}

func TestRunDueDisabled(t *testing.T) {
	now := t0
	store := &memBilling{accts: []billingAccount{acct("https://a.example.com")}}
	g := &sub2Getter{}
	b := newBillingTest(&now, store, g)
	off := DefaultBillingConfig()
	off.Enabled = false
	b.Config = func(context.Context) BillingConfig { return off }
	if err := b.RunDue(context.Background()); err != nil || g.n != 0 || len(store.rs) != 0 {
		t.Fatalf("关掉以后不读：%d %v", g.n, err)
	}
}
