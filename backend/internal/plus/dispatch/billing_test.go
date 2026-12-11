//go:build unit

package dispatch

import (
	"math"
	"strings"
	"testing"
	"time"
)

func near4(a, b float64) bool { return math.Abs(a-b) < 1e-4 }

// ---------- 解析 ----------

func TestParseSub2APIUsage(t *testing.T) {
	wallet := `{"isValid":true,"planName":"钱包余额","remaining":12.5,"unit":"USD",
		"usage":{"today":{"cost":10,"actual_cost":1.2},"total":{"cost":200,"actual_cost":30}}}`
	r, ok := parseSub2APIUsage([]byte(wallet))
	if !ok || r.Kind != BillingSub2API || r.Status != BillingOK || r.Balance == nil || *r.Balance != 12.5 ||
		r.Used == nil || *r.Used != 1.2 || r.UsedTotal == nil || *r.UsedTotal != 30 || r.Plan != "钱包余额" {
		t.Fatalf("钱包模式：%+v %v", r, ok)
	}
	if r, ok := parseSub2APIUsage([]byte(`{"isValid":true,"planName":"Pro","remaining":-1,"unit":"USD"}`)); !ok || !r.Unlimited || r.Balance != nil {
		t.Fatalf("不限额度的订阅：%+v", r)
	}
	if r, ok := parseSub2APIUsage([]byte(`{"isValid":true,"remaining":3,"unit":"CNY"}`)); !ok || r.Status != BillingFailed {
		t.Fatalf("单位不是美元不用：%+v", r)
	}
	// Key 被停用 / 过期：账上还有余额也不能当正常（余额轮询不能把 401 的证据洗白）
	if r, ok := parseSub2APIUsage([]byte(`{"isValid":false,"remaining":50,"unit":"USD"}`)); !ok || !r.KeyInvalid || r.Status != BillingOK || r.Balance == nil || *r.Balance != 50 {
		t.Fatalf("停用的 Key：%+v", r)
	}
	if _, ok := parseSub2APIUsage([]byte(`{"error":{"message":"Invalid URL"}}`)); ok {
		t.Fatal("别的程序的返回不能当成 Sub2API")
	}
}

// 一个 New API v1.0.0-rc.49 上游实际返回过的内容（只有数字，没有 Key）
const newAPITokenUsageReal = `{"code":true,"data":{"expires_at":0,"model_limits":{},"model_limits_enabled":false,"name":"123",
	"object":"token_usage","total_available":-4718889114,"total_granted":0,"total_used":4718889114,"unlimited_quota":true,
	"user_quota":{"total_available":165644506,"total_used":5834341111}},"message":"ok"}`

func TestParseNewAPI(t *testing.T) {
	st, ok := parseNewAPIStatus([]byte(`{"data":{"quota_per_unit":500000,"quota_display_type":"USD","display_in_currency":true},"success":true}`))
	if !ok || st.QuotaPerUnit != 500000 || !st.InCurrency {
		t.Fatalf("状态：%+v %v", st, ok)
	}
	if _, ok := parseNewAPIStatus([]byte(`{"data":{"system_name":"x"}}`)); ok {
		t.Fatal("没有 quota_per_unit 不算 New API")
	}
	r, err := parseNewAPITokenUsage([]byte(newAPITokenUsageReal), st)
	if err != nil || r.Kind != BillingNewAPI || !near4(*r.Used, 9437.778228) || r.Balance == nil || !near4(*r.Balance, 331.289012) || r.Unlimited {
		t.Fatalf("不限额度的 Key：余额看用户钱包 $331.29，累计 $9437.78：%+v %v", r, err)
	}
	limited := `{"code":true,"data":{"total_used":1000000,"total_available":1000000,"unlimited_quota":false,"user_quota":{"total_available":165644506}}}`
	if r, err := parseNewAPITokenUsage([]byte(limited), st); err != nil || !near4(*r.Balance, 2) || !near4(*r.Used, 2) {
		t.Fatalf("有额度的 Key：取 Key 剩余和钱包里小的那个（$2）：%+v %v", r, err)
	}
	old := `{"code":true,"data":{"total_used":1000000,"total_available":-1000000,"unlimited_quota":true}}`
	if r, err := parseNewAPITokenUsage([]byte(old), st); err != nil || r.Unlimited || r.Balance != nil || !near4(*r.Used, 2) || r.Plan != "Key 不限额度" || r.Message == "" {
		t.Fatalf("Key 不封顶、上游没回钱包：不算「不限」，余额拿不到并写明原因，累计照记：%+v %v", r, err)
	}
	if _, err := parseNewAPITokenUsage([]byte(`{"code":false,"message":"无效的令牌"}`), st); err == nil || !strings.Contains(err.Error(), "无效的令牌") {
		t.Fatalf("上游的报错要写出来：%v", err)
	}
	if r, err := parseNewAPIBillingUsage([]byte(`{"object":"list","total_usage":943734.3534}`), st, true); err != nil || !near4(*r.Used, 9437.343534) || r.Balance != nil {
		t.Fatalf("老版本兜底：美分换成美元，拿不到余额：%+v %v", r, err)
	}
}

// ---------- 计算 ----------

var t0 = time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)

func rd(h float64, kind string, bal, used, usedTotal *float64, ours float64) BillingReading {
	return BillingReading{At: t0.Add(time.Duration(h * float64(time.Hour))), Kind: kind, Status: BillingOK, Balance: bal, Used: used, UsedTotal: usedTotal, OurCost: ours}
}

// 读数按时间倒序传进去
func rev(rs ...BillingReading) []BillingReading {
	out := make([]BillingReading, len(rs))
	for i := range rs {
		out[len(rs)-1-i] = rs[i]
	}
	return out
}

func TestSummarizeNewAPIRateAndHoursLeft(t *testing.T) {
	cfg := DefaultBillingConfig()
	rs := rev(
		rd(0, BillingNewAPI, fptr(300), fptr(1000), nil, 0),
		rd(1, BillingNewAPI, fptr(240), fptr(1050), nil, 1000), // 这个 Key 扣 $50，我们按原价 $1000 → 0.05
		rd(2, BillingNewAPI, fptr(180), fptr(1100), nil, 1000),
	)
	s := summarizeBilling(1, rs, cfg, t0.Add(2*time.Hour))
	if s.Rate == nil || !near4(*s.Rate, 0.05) || s.RateSample != 2000 {
		t.Fatalf("实际倍率 0.05：%+v", s)
	}
	if s.BurnPerHour == nil || !near4(*s.BurnPerHour, 60) || s.BurnSource != "balance" {
		t.Fatalf("按余额下降，每小时 $60（同用户别的 Key 也在花）：%+v", s)
	}
	if s.HoursLeft == nil || *s.HoursLeft != 3 || !s.Low || s.Empty {
		t.Fatalf("$180 ÷ $60 = 3 小时，不到 24 小时要提醒：%+v", s)
	}
	if next := nextBillingAt(s, cfg, t0.Add(2*time.Hour), false); !next.Equal(t0.Add(3 * time.Hour)) {
		t.Fatalf("快用完了：每小时读一次：%v", next)
	}
}

func TestSummarizeIgnoresTopUpAndSmallSample(t *testing.T) {
	cfg := DefaultBillingConfig()
	rs := rev(
		rd(0, BillingNewAPI, fptr(100), fptr(10), nil, 0),
		rd(1, BillingNewAPI, fptr(500), fptr(11), nil, 2), // 充了值：这一段不算消耗速度
		rd(2, BillingNewAPI, fptr(440), fptr(12), nil, 2),
	)
	s := summarizeBilling(1, rs, cfg, t0.Add(2*time.Hour))
	if s.BurnPerHour == nil || !near4(*s.BurnPerHour, 60) {
		t.Fatalf("充值那一段不算，只有后一段：每小时 $60：%+v", s)
	}
	if s.Rate != nil || !strings.Contains(s.RateNote, "样本不足") {
		t.Fatalf("按原价只有 $4 的请求，不到 $5，不算倍率：%+v", s)
	}
	if s.HoursLeft == nil || !near4(*s.HoursLeft, 7.3) {
		t.Fatalf("$440 ÷ $60 ≈ 7.3 小时：%+v", s)
	}
}

func TestSummarizeSub2APIDropsResetAndPrunedPairs(t *testing.T) {
	cfg := DefaultBillingConfig()
	rs := rev(
		rd(0, BillingSub2API, fptr(80), fptr(50), fptr(500), 0),
		rd(1, BillingSub2API, fptr(79), fptr(5), fptr(560), 100),  // 跨了上游的零点：「今天」清零 → 丢掉
		rd(2, BillingSub2API, fptr(78), fptr(25), fptr(580), 400), // 正常：「今天」和「累计」都涨 $20
		rd(3, BillingSub2API, fptr(77), fptr(45), fptr(300), 400), // 上游删了旧日志：「累计」往回掉 → 丢掉
	)
	s := summarizeBilling(1, rs, cfg, t0.Add(3*time.Hour))
	if s.Rate == nil || !near4(*s.Rate, 0.05) || s.RateSample != 400 {
		t.Fatalf("只有中间那一段能用：$20 ÷ $400 = 0.05：%+v", s)
	}
}

func TestSummarizeEmptyAndFailedLatest(t *testing.T) {
	cfg := DefaultBillingConfig()
	failed := BillingReading{At: t0.Add(2 * time.Hour), Kind: BillingNewAPI, Status: BillingFailed, Message: "请求上游失败：超时"}
	rs := []BillingReading{failed, rd(1, BillingNewAPI, fptr(0), fptr(20), nil, 10), rd(0, BillingNewAPI, fptr(5), fptr(15), nil, 0)}
	s := summarizeBilling(1, rs, cfg, t0.Add(2*time.Hour))
	if s.Status != BillingFailed || s.Message == "" {
		t.Fatalf("最近一次失败要写出来：%+v", s)
	}
	if s.Balance == nil || *s.Balance != 0 || !s.Empty || !s.Low || s.BalanceAt == nil || !s.BalanceAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("余额给上一次成功读到的（已用完），写明读取时间：%+v", s)
	}
	if txt := lowBalanceText(s); !strings.Contains(txt, "已用完") {
		t.Fatalf("待处理事项的说明：%s", txt)
	}
}

func TestSummarizeSkippedLatestDropsOldBalance(t *testing.T) {
	cfg := DefaultBillingConfig()
	skipped := BillingReading{At: t0.Add(2 * time.Hour), Kind: BillingUnsupported, Status: BillingSkipped, Message: "上游不是 Sub2API 或 New API，读不了余额"}
	rs := []BillingReading{skipped, rd(1, BillingNewAPI, fptr(1), fptr(20), nil, 10), rd(0, BillingNewAPI, fptr(5), fptr(15), nil, 0)}
	s := summarizeBilling(1, rs, cfg, t0.Add(2*time.Hour))
	if s.Balance != nil || s.Low || s.Status != BillingSkipped {
		t.Fatalf("最近一次是跳过：不拿旧余额提醒：%+v", s)
	}
}

func TestNextBillingAt(t *testing.T) {
	cfg := DefaultBillingConfig()
	if n := nextBillingAt(BillingSummary{}, cfg, t0, true); !n.Equal(t0.Add(time.Hour)) {
		t.Fatalf("第一次读完一小时后再读（才算得出消耗速度）：%v", n)
	}
	if n := nextBillingAt(BillingSummary{HoursLeft: fptr(100)}, cfg, t0, false); !n.Equal(t0.Add(6 * time.Hour)) {
		t.Fatalf("余额充足：6 小时一次：%v", n)
	}
	if n := nextBillingAt(BillingSummary{HoursLeft: fptr(20)}, cfg, t0, false); !n.Equal(t0.Add(time.Hour)) {
		t.Fatalf("撑不过 1 天：每小时一次：%v", n)
	}
}

func TestBillingConfigNormalize(t *testing.T) {
	c := BillingConfig{Enabled: true, IntervalHours: 0, LowIntervalHours: 9, AlertHours: -1, MinSampleUSD: 0}
	c.Normalize()
	if c.IntervalHours != 6 || c.LowIntervalHours != 1 || c.AlertHours != 24 || c.MinSampleUSD != 5 {
		t.Fatalf("%+v", c)
	}
}
