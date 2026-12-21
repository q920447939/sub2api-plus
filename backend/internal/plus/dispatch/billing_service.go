package dispatch

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"sync"
	"time"
)

// BillingService 上游余额和实际倍率：后台按时读取（到点才读，见 nextBillingAt），页面取摘要
type BillingService struct {
	Store      BillingStore
	HTTP       httpGetter
	Config     func(ctx context.Context) BillingConfig
	IsOfficial func(baseURL string) bool // 官方地址不读（不把 Key 发给官方）
	DB         *sql.DB                   // 多个实例时用数据库锁，同一时间只有一个在读
	Now        func() time.Time
	// OnReading 每次成功读到余额后回调（闸门用它记证据）；不能阻塞
	OnReading func(accountID int64, r BillingReading)

	mu       sync.Mutex
	cacheAt  time.Time
	cache    map[int64]BillingSummary
	inflight map[int64]bool // 正在读的账号：同一个账号不同时读两次
	runMu    sync.Mutex     // 同一时间只跑一轮定时读取（上一轮没跑完就跳过）
}

const (
	billingTick      = 5 * time.Minute
	billingKeepDays  = 30
	billingWorkers   = 4
	billingLockKey   = 7_016_272 // pg_advisory_lock 的键（plus 迁移 272）
	billingCacheTTL  = time.Minute
	billingMinManual = time.Minute // 「立即读取」一分钟内不重复请求上游
)

// ErrBillingNotEligible 这个账号不在读取范围里（不是 API Key 账号、没配上游地址或已停用）
var ErrBillingNotEligible = fmt.Errorf("%w：这个账号不读上游余额（只读配了上游地址、状态正常的 API Key 账号）", ErrInvalid)

func (b *BillingService) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func (b *BillingService) config(ctx context.Context) BillingConfig {
	if b.Config == nil {
		return DefaultBillingConfig()
	}
	c := b.Config(ctx)
	c.Normalize()
	return c
}

// Start 后台每 5 分钟看一次哪些账号到点了（第一次在启动 1 分钟后）
func (b *BillingService) Start(ctx context.Context) {
	go func() {
		timer := time.NewTimer(time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			if err := b.RunDue(ctx); err != nil {
				log.Printf("[plus.dispatch] upstream billing: %v", err)
			}
			timer.Reset(billingTick)
		}
	}()
}

// RunDue 读所有到点的账号
func (b *BillingService) RunDue(ctx context.Context) error {
	cfg := b.config(ctx)
	if !cfg.Enabled {
		return nil
	}
	if !b.runMu.TryLock() {
		return nil
	}
	defer b.runMu.Unlock()
	release, ok, err := b.lock(ctx)
	if err != nil || !ok {
		return err
	}
	defer release()

	accts, err := b.Store.BillingAccounts(ctx)
	if err != nil {
		return err
	}
	latest, err := b.Store.LatestBilling(ctx)
	if err != nil {
		return err
	}
	now := b.now()
	var due []billingAccount
	for _, a := range accts {
		if l, has := latest[a.ID]; !has || l.NextAt.IsZero() || !now.Before(l.NextAt) {
			due = append(due, a)
		}
	}
	if len(due) > 0 {
		jobs := make(chan billingAccount)
		var wg sync.WaitGroup
		for w := 0; w < billingWorkers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for a := range jobs {
					var prev *BillingReading
					if l, has := latest[a.ID]; has {
						prev = &l
					}
					if _, err := b.readOne(ctx, a, cfg, prev); err != nil {
						log.Printf("[plus.dispatch] upstream billing account=%d: %v", a.ID, err)
					}
				}
			}()
		}
		for _, a := range due {
			jobs <- a
		}
		close(jobs)
		wg.Wait()
		b.invalidate()
	}
	return b.Store.PruneBilling(ctx, now.AddDate(0, 0, -billingKeepDays))
}

// readOne 读一个账号并存下来；下一次什么时候读按读完后的摘要定。这个账号正在被别处读时什么都不做（done = false）
func (b *BillingService) readOne(ctx context.Context, a billingAccount, cfg BillingConfig, prev *BillingReading) (done bool, err error) {
	if !b.claim(a.ID) {
		return false, nil
	}
	defer b.unclaim(a.ID)
	rctx, cancel := context.WithTimeout(ctx, 3*billingTimeout)
	started := b.now()
	r := readUpstreamBilling(rctx, b.HTTP, a, b.IsOfficial)
	r.incidentStarted = started
	cancel()
	now := b.now()
	r.AccountID, r.At = a.ID, now
	r.incidentFP = credKey(a.ID, "apikey", a.BaseURL, a.APIKey)
	if prev != nil && r.Status == BillingOK && prev.At.Before(now) {
		cost, err := b.Store.OurCost(ctx, a.ID, prev.At, now)
		if err != nil {
			return true, err
		}
		r.OurCost = cost
	}
	switch r.Status {
	case BillingOK:
		hist, err := b.Store.BillingReadings(ctx, now.Add(-rateWindow-time.Hour), a.ID)
		if err != nil {
			return true, err
		}
		rs := append([]BillingReading{r}, hist[a.ID]...)
		first := !hasOK(hist[a.ID])
		r.NextAt = nextBillingAt(summarizeBilling(a.ID, rs, cfg, now), cfg, now, first)
	case BillingSkipped:
		r.NextAt = now.Add(24 * time.Hour) // 官方地址、走代理、不支持：一天看一次有没有变
	default:
		r.NextAt = now.Add(time.Duration(cfg.IntervalHours) * time.Hour)
	}
	return true, b.save(ctx, a.ID, r)
}

// save 先落读数，再回调闸门（顺序反过来时读取失败会留下假的闸门证据）
func (b *BillingService) save(ctx context.Context, accountID int64, r BillingReading) error {
	if err := b.Store.AddBillingReading(ctx, r); err != nil {
		return err
	}
	if b.OnReading != nil && r.Status == BillingOK && (r.Balance != nil || r.KeyInvalid) {
		b.OnReading(accountID, r)
	}
	return nil
}

func (b *BillingService) claim(id int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.inflight == nil {
		b.inflight = map[int64]bool{}
	}
	if b.inflight[id] {
		return false
	}
	b.inflight[id] = true
	return true
}

func (b *BillingService) unclaim(id int64) {
	b.mu.Lock()
	delete(b.inflight, id)
	b.mu.Unlock()
}

func hasOK(rs []BillingReading) bool {
	for _, r := range rs {
		if r.Status == BillingOK {
			return true
		}
	}
	return false
}

// ReadNow 「立即读取」：一分钟内读过、或者后台正在读这个账号时，直接给现在的结果，不重复请求上游
func (b *BillingService) ReadNow(ctx context.Context, accountID int64) (BillingSummary, error) {
	accts, err := b.Store.BillingAccounts(ctx)
	if err != nil {
		return BillingSummary{}, err
	}
	var acc *billingAccount
	for i := range accts {
		if accts[i].ID == accountID {
			acc = &accts[i]
			break
		}
	}
	if acc == nil {
		return BillingSummary{}, ErrBillingNotEligible
	}
	latest, err := b.Store.LatestBilling(ctx)
	if err != nil {
		return BillingSummary{}, err
	}
	var prev *BillingReading
	if l, has := latest[accountID]; has {
		prev = &l
	}
	var done bool
	if prev == nil || b.now().Sub(prev.At) >= billingMinManual {
		done, err = b.readOne(ctx, *acc, b.config(ctx), prev)
		if err != nil {
			return BillingSummary{}, err
		}
		b.invalidate()
	}
	v, err := b.Summary(ctx, accountID)
	v.ReadResult = "accepted"
	if done {
		switch v.Status {
		case BillingOK:
			v.ReadResult = "success"
		case BillingSkipped:
			v.ReadResult = "skipped"
		default:
			v.ReadResult = "failed"
		}
	}
	return v, err
}

// Summaries 所有账号的摘要（缓存一分钟：上游账号页、调度总览会频繁要）
func (b *BillingService) Summaries(ctx context.Context) (map[int64]BillingSummary, error) {
	b.mu.Lock()
	if b.cache != nil && b.now().Sub(b.cacheAt) < billingCacheTTL {
		c := b.cache
		b.mu.Unlock()
		return c, nil
	}
	b.mu.Unlock()
	now := b.now()
	cfg := b.config(ctx)
	// 往回取 49 小时：够算近 24 小时的倍率，也能拿到一天读一次的账号（不支持、官方地址）最近的状态
	all, err := b.Store.BillingReadings(ctx, now.Add(-49*time.Hour), 0)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]BillingSummary, len(all))
	for id, rs := range all {
		out[id] = summarizeBilling(id, rs, cfg, now)
	}
	b.mu.Lock()
	b.cache, b.cacheAt = out, now
	b.mu.Unlock()
	return out, nil
}

// Summary 一个账号的摘要，带上对照用的声明倍率和账号倍率
func (b *BillingService) Summary(ctx context.Context, accountID int64) (BillingSummary, error) {
	all, err := b.Summaries(ctx)
	if err != nil {
		return BillingSummary{}, err
	}
	s, has := all[accountID]
	if !has {
		s = BillingSummary{AccountID: accountID}
	}
	if s.DeclaredRate, s.AccountRate, err = b.Store.AccountRates(ctx, accountID); err != nil {
		return BillingSummary{}, err
	}
	return s, nil
}

func (b *BillingService) invalidate() {
	b.mu.Lock()
	b.cache = nil
	b.mu.Unlock()
}

// lock 多个实例时只让一个去读（拿不到锁就跳过这一轮）
func (b *BillingService) lock(ctx context.Context) (func(), bool, error) {
	if b.DB == nil {
		return func() {}, true, nil
	}
	conn, err := b.DB.Conn(ctx)
	if err != nil {
		return nil, false, err
	}
	var got bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock($1)`, billingLockKey).Scan(&got); err != nil {
		_ = conn.Close()
		return nil, false, err
	}
	if !got {
		_ = conn.Close()
		return nil, false, nil
	}
	return func() {
		_, _ = conn.ExecContext(context.Background(), `SELECT pg_advisory_unlock($1)`, billingLockKey)
		_ = conn.Close()
	}, true, nil
}

// lowBalanceText 待处理事项里的说明
func lowBalanceText(s BillingSummary) string {
	at := ""
	if s.BalanceAt != nil {
		at = "（" + s.BalanceAt.Local().Format("01-02 15:04") + " 读取）"
	}
	if s.Empty {
		return "上游余额已用完" + at + "，这个账号的请求会失败，需要充值"
	}
	who := "按近 24 小时余额下降的速度"
	if s.BurnSource == "key" {
		who = "按这个 Key 近 24 小时的扣费"
	}
	return fmt.Sprintf("上游余额约 $%.2f%s，%s每小时约 $%.2f，预计约 %s用完", *s.Balance, at, who, *s.BurnPerHour, hoursText(*s.HoursLeft))
}

func hoursText(h float64) string {
	if h < 1 {
		return fmt.Sprintf("%.0f 分钟", h*60)
	}
	if h < 48 {
		return fmt.Sprintf("%.0f 小时", h)
	}
	return fmt.Sprintf("%.0f 天", h/24)
}
