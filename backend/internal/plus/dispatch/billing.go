package dispatch

// [plus] 上游余额和实际倍率：用账号自己的 Key 只读请求它的上游（New API / Sub2API），读剩余额度和这个 Key 的累计扣费。
//
//	实际倍率 = 上游扣费的增量 ÷ 同一段时间我们按原价算的这个账号的费用（取近 24 小时）
//	消耗速度 = 余额下降的速度（余额是上游那个用户的，同用户别的 Key 花的也算进去，这样「还能用多久」才对）
//	还能用多久 = 余额 ÷ 消耗速度
//
// 读取频率：平时每 IntervalHours 小时一次；预计不到 AlertHours 小时用完时每 LowIntervalHours 小时一次。
// 两类上游的累计扣费口径不同：
//   - New API：Key 行上的累计已用额度，只增不减。
//   - Sub2API：/v1/usage 的「今天」实际扣费。它的「累计」是从请求日志现加出来的，上游删旧日志时会往回掉，
//     所以只用来核对：两次读数之间「今天」和「累计」涨的一样多，才说明中间没有跨零点、也没删日志。

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"
)

// 上游类型
const (
	BillingSub2API     = "sub2api"
	BillingNewAPI      = "newapi"
	BillingUnsupported = "unsupported"
)

// 一次读取的结果
const (
	BillingOK      = "ok"
	BillingFailed  = "failed"  // 请求出错，或者返回的内容看不懂
	BillingSkipped = "skipped" // 不读：官方地址、走代理、没有 Key
)

// rateWindow 实际倍率、消耗速度只看最近这么久的读数
const rateWindow = 24 * time.Hour

// BillingConfig 上游余额和实际倍率
type BillingConfig struct {
	Enabled          bool    `json:"enabled"`            // 定时读取（用账号自己的 Key 只读请求它的上游）
	IntervalHours    int     `json:"interval_hours"`     // 平时多久读一次
	LowIntervalHours int     `json:"low_interval_hours"` // 预计不到 AlertHours 小时用完时多久读一次
	AlertHours       int     `json:"alert_hours"`        // 预计不到这么多小时用完，就在待处理事项里提醒
	MinSampleUSD     float64 `json:"min_sample_usd"`     // 算实际倍率至少要有多少美元的请求（按原价），太少不算
}

// DefaultBillingConfig 默认值
func DefaultBillingConfig() BillingConfig {
	return BillingConfig{Enabled: true, IntervalHours: 6, LowIntervalHours: 1, AlertHours: 24, MinSampleUSD: 5}
}

// Normalize 补默认值、夹到合理范围
func (c *BillingConfig) Normalize() {
	d := DefaultBillingConfig()
	if c.IntervalHours <= 0 || c.IntervalHours > 72 {
		c.IntervalHours = d.IntervalHours
	}
	if c.LowIntervalHours <= 0 || c.LowIntervalHours > c.IntervalHours {
		c.LowIntervalHours = min(d.LowIntervalHours, c.IntervalHours)
	}
	if c.AlertHours <= 0 || c.AlertHours > 24*14 {
		c.AlertHours = d.AlertHours
	}
	if c.MinSampleUSD <= 0 || c.MinSampleUSD > 10000 {
		c.MinSampleUSD = d.MinSampleUSD
	}
}

// BillingReading 一次读取
type BillingReading struct {
	ID        int64
	AccountID int64
	At        time.Time
	Kind      string // sub2api | newapi | unsupported
	Status    string // ok | failed | skipped
	// KeyInvalid 上游明说这个 Key 已不可用（Sub2API 的 isValid=false：停用、过期或额度用完）。
	// 账上可能还有余额，但请求一定失败——不能因为读到余额就当成正常。
	KeyInvalid        bool
	incidentFP        string
	incidentStarted   time.Time // request start, distinct from completion/next poll
	incidentUncertain bool      // do not infer unsupported from a transient response
	Balance           *float64  // 剩余额度（美元）；额度不限或拿不到时为空
	Unlimited         bool      // 上游声明额度不限
	Used              *float64  // 这个 Key 的累计扣费（美元）：New API 是累计已用；Sub2API 是「今天」的实际扣费
	UsedTotal         *float64  // Sub2API 的「累计」实际扣费，只用来核对「今天」有没有清零、旧日志有没有被删
	OurCost           float64   // 从上一次读数到这一次，我们按原价算的这个账号的费用（美元）
	Plan              string    // 上游返回的套餐名（钱包余额 / 订阅名 / Key 配额）
	Message           string    // 出错或跳过的原因（给人看）
	NextAt            time.Time
}

func fptr(v float64) *float64 { return &v }

// ---------- 解析：Sub2API ----------

// parseSub2APIUsage Sub2API 的 GET /v1/usage（我们自己也是 Sub2API，字段见 handler.GatewayHandler.Usage）。
// ok = false：不是 Sub2API 的返回（比如别的程序在这个路径上返回了 200）。
func parseSub2APIUsage(body []byte) (BillingReading, bool) {
	var v struct {
		IsValid   *bool    `json:"isValid"`
		Remaining *float64 `json:"remaining"`
		Unit      string   `json:"unit"`
		PlanName  string   `json:"planName"`
		Usage     *struct {
			Today struct {
				ActualCost *float64 `json:"actual_cost"`
			} `json:"today"`
			Total struct {
				ActualCost *float64 `json:"actual_cost"`
			} `json:"total"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &v); err != nil || (v.IsValid == nil && v.Remaining == nil && v.Usage == nil) {
		return BillingReading{}, false
	}
	r := BillingReading{Kind: BillingSub2API, Status: BillingOK, Plan: v.PlanName}
	if v.Unit != "" && v.Unit != "USD" {
		r.Status, r.Message = BillingFailed, fmt.Sprintf("上游的额度单位是 %s，不是美元，暂不使用", v.Unit)
		return r, true
	}
	switch {
	case v.Remaining == nil:
	case *v.Remaining < 0:
		r.Unlimited = true // 订阅不限额度
	default:
		r.Balance = fptr(*v.Remaining)
	}
	if v.Usage != nil {
		r.Used, r.UsedTotal = v.Usage.Today.ActualCost, v.Usage.Total.ActualCost
	}
	if v.IsValid != nil && !*v.IsValid {
		r.KeyInvalid = true
		r.Message = "上游说这个 Key 已不可用（停用、过期或额度用完）"
	}
	return r, true
}

// ---------- 解析：New API ----------

// newAPIStatus New API 公开的 /api/status 里和额度单位有关的部分
type newAPIStatus struct {
	QuotaPerUnit float64 // 多少额度单位 = 1 美元（站内记账一律用额度单位，显示成人民币也只是换算展示）
	Display      string  // USD | CNY | TOKENS …（只用来提示）
	InCurrency   bool    // 兼容 OpenAI 的用量接口按货币返回（没有这个字段时按是）
}

// parseNewAPIStatus ok = false：不是 New API（没有 quota_per_unit）
func parseNewAPIStatus(body []byte) (newAPIStatus, bool) {
	var v struct {
		Data struct {
			QuotaPerUnit float64 `json:"quota_per_unit"`
			DisplayType  string  `json:"quota_display_type"`
			InCurrency   *bool   `json:"display_in_currency"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.Data.QuotaPerUnit <= 0 {
		return newAPIStatus{}, false
	}
	st := newAPIStatus{QuotaPerUnit: v.Data.QuotaPerUnit, Display: v.Data.DisplayType, InCurrency: true}
	if v.Data.InCurrency != nil {
		st.InCurrency = *v.Data.InCurrency
	}
	return st, true
}

// parseNewAPITokenUsage New API 的 GET /api/usage/token/（按 Key 统计）。
// 余额：Key 不限额度时看用户钱包；Key 有额度时取 Key 剩余和用户钱包里小的那个。
func parseNewAPITokenUsage(body []byte, st newAPIStatus) (BillingReading, error) {
	var v struct {
		Code *bool  `json:"code"`
		Msg  string `json:"message"`
		Data *struct {
			TotalUsed      *float64 `json:"total_used"`
			TotalAvailable *float64 `json:"total_available"`
			Unlimited      bool     `json:"unlimited_quota"`
			UserQuota      *struct {
				TotalAvailable *float64 `json:"total_available"`
			} `json:"user_quota"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.Data == nil || v.Data.TotalUsed == nil {
		if v.Msg != "" {
			return BillingReading{}, fmt.Errorf("上游返回：%s", v.Msg)
		}
		return BillingReading{}, errors.New("上游 /api/usage/token/ 的返回看不懂")
	}
	q := st.QuotaPerUnit
	// Key 上的「不限额度」只是说这个 Key 自己不封顶，花的仍是上游用户的钱包，钱包会用完，所以 New API 从不算「不限」
	r := BillingReading{Kind: BillingNewAPI, Status: BillingOK, Used: fptr(*v.Data.TotalUsed / q), Plan: "Key 用量"}
	// An unlimited key on an older server may have no wallet field at
	// all. A missing value on a metered key is instead inconclusive.
	r.incidentUncertain = v.Code != nil && !*v.Code || (!v.Data.Unlimited && v.Data.TotalAvailable == nil)
	var user *float64
	if v.Data.UserQuota != nil && v.Data.UserQuota.TotalAvailable != nil {
		user = fptr(*v.Data.UserQuota.TotalAvailable / q)
	}
	switch {
	case v.Data.Unlimited:
		r.Balance = user // 不限额度的 Key 用的是用户钱包
		if user == nil {
			r.Plan = "Key 不限额度"
			r.Message = "上游没有返回用户的钱包余额（较老的 New API 版本），余额拿不到；实际倍率照常按这个 Key 的扣费算"
		}
	case v.Data.TotalAvailable != nil:
		b := *v.Data.TotalAvailable / q
		if user != nil && *user < b {
			b = *user
		}
		r.Balance = fptr(b)
	}
	return r, nil
}

// parseNewAPIBillingUsage 老版本 New API 没有 /api/usage/token/ 时的兜底：兼容 OpenAI 的 /v1/dashboard/billing/usage
// （total_usage 的单位是「美分」；站点不按货币显示时是「额度单位 × 100」）。只有累计用量，拿不到余额。
func parseNewAPIBillingUsage(body []byte, st newAPIStatus, inCurrency bool) (BillingReading, error) {
	var v struct {
		TotalUsage *float64 `json:"total_usage"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.TotalUsage == nil {
		return BillingReading{}, errors.New("上游 /v1/dashboard/billing/usage 的返回看不懂")
	}
	used := *v.TotalUsage / 100
	if !inCurrency {
		used /= st.QuotaPerUnit
	}
	return BillingReading{Kind: BillingNewAPI, Status: BillingOK, Used: fptr(used), Plan: "Key 用量（拿不到余额）"}, nil
}

// ---------- 计算 ----------

// BillingSummary 一个账号的余额和实际倍率（页面用）
type BillingSummary struct {
	ReadResult  string     `json:"read_result,omitempty"`
	AccountID   int64      `json:"account_id"`
	Kind        string     `json:"kind"`              // sub2api | newapi | unsupported；空 = 还没读过
	Status      string     `json:"status"`            // ok | failed | skipped
	Message     string     `json:"message,omitempty"` // 最近一次出错或跳过的原因
	At          *time.Time `json:"at,omitempty"`      // 最近一次读取
	NextAt      *time.Time `json:"next_at,omitempty"` // 下一次读取
	Balance     *float64   `json:"balance,omitempty"` // 剩余额度（美元，最近一次读到的）
	BalanceAt   *time.Time `json:"balance_at,omitempty"`
	Unlimited   bool       `json:"unlimited,omitempty"`
	Plan        string     `json:"plan,omitempty"`
	BurnPerHour *float64   `json:"burn_per_hour,omitempty"` // 每小时花多少（美元）
	BurnSource  string     `json:"burn_source,omitempty"`   // balance 按余额下降（含同用户别的 Key）| key 只按这个 Key 的扣费
	HoursLeft   *float64   `json:"hours_left,omitempty"`    // 预计还能用多少小时
	Rate        *float64   `json:"rate,omitempty"`          // 实际倍率（近 24 小时）
	RateSample  float64    `json:"rate_sample"`             // 算倍率用到的请求，按原价是多少美元
	RateNote    string     `json:"rate_note,omitempty"`     // 算不出倍率的原因
	Low         bool       `json:"low,omitempty"`           // 预计不到 AlertHours 小时用完，或已用完
	Empty       bool       `json:"empty,omitempty"`         // 已经用完
	// 对照：上游自己声明的倍率（Sub2API 计费探测）、账号上手填的账号倍率
	DeclaredRate *float64 `json:"declared_rate,omitempty"`
	AccountRate  *float64 `json:"account_rate,omitempty"`
}

// summarizeBilling 从这个账号的读数（按时间倒序）算出页面要的东西
func summarizeBilling(accountID int64, rs []BillingReading, cfg BillingConfig, now time.Time) BillingSummary {
	s := BillingSummary{AccountID: accountID}
	if len(rs) == 0 {
		return s
	}
	last := rs[0]
	s.Kind, s.Status, s.Message, s.Plan = last.Kind, last.Status, last.Message, last.Plan
	s.At = &rs[0].At
	if !last.NextAt.IsZero() {
		s.NextAt = &rs[0].NextAt
	}
	// 余额用最近一次读到的：最近一次出错（超时之类）时给上一次成功的结果，页面写明时间；
	// 最近一次是「跳过」（改成了走代理、官方地址，或者上游已经读不了）时不再用旧余额，免得拿过时的数提醒
	for i := range rs {
		if last.Status == BillingSkipped {
			break
		}
		if rs[i].Status != BillingOK {
			continue
		}
		s.Balance, s.Unlimited = rs[i].Balance, rs[i].Unlimited
		if s.Balance != nil {
			s.BalanceAt = &rs[i].At
		}
		if s.Kind == BillingUnsupported || s.Kind == "" {
			s.Kind = rs[i].Kind
		}
		break
	}

	// 逐对比较相邻两次读数（旧 → 新），只看最近 24 小时
	since := now.Add(-rateWindow)
	var dUsed, ours, dBal, balHours, usedHours float64
	for i := len(rs) - 1; i > 0; i-- {
		a, b := rs[i], rs[i-1]
		if b.At.Before(since) || a.Status != BillingOK || b.Status != BillingOK || a.Kind != b.Kind {
			continue
		}
		h := b.At.Sub(a.At).Hours()
		if h <= 0 {
			continue
		}
		if d, ok := usedDelta(a, b); ok {
			dUsed += d
			ours += b.OurCost
			usedHours += h
		}
		if a.Balance != nil && b.Balance != nil && *b.Balance <= *a.Balance { // 余额涨了是充了值，这一段不算
			dBal += *a.Balance - *b.Balance
			balHours += h
		}
	}
	s.RateSample = round4(ours)
	switch {
	case ours >= cfg.MinSampleUSD:
		s.Rate = fptr(round4(dUsed / ours))
	case usedHours == 0:
		s.RateNote = "还没有两次可比较的读数"
	default:
		s.RateNote = fmt.Sprintf("样本不足：近 24 小时只有 $%.2f 的请求（按原价），至少要 $%.0f", ours, cfg.MinSampleUSD)
	}
	switch {
	case balHours > 0 && dBal > 0:
		s.BurnPerHour, s.BurnSource = fptr(round4(dBal/balHours)), "balance"
	case usedHours > 0 && dUsed > 0:
		s.BurnPerHour, s.BurnSource = fptr(round4(dUsed/usedHours)), "key"
	}
	if s.Balance != nil {
		if *s.Balance <= 0 {
			s.Empty, s.Low = true, true
			s.HoursLeft = fptr(0)
		} else if s.BurnPerHour != nil && *s.BurnPerHour > 0 {
			s.HoursLeft = fptr(math.Round(*s.Balance / *s.BurnPerHour * 10) / 10)
			s.Low = *s.HoursLeft < float64(cfg.AlertHours)
		}
	}
	return s
}

// usedDelta 两次读数之间这个 Key 被扣了多少；ok = false 表示这一段不能用
func usedDelta(a, b BillingReading) (float64, bool) {
	if a.Used == nil || b.Used == nil || *b.Used < *a.Used {
		return 0, false
	}
	d := *b.Used - *a.Used
	if a.Kind == BillingSub2API {
		// 「今天」和「累计」涨的一样多，才说明中间没有跨上游的零点、上游也没删旧日志
		if a.UsedTotal == nil || b.UsedTotal == nil {
			return 0, false
		}
		dt := *b.UsedTotal - *a.UsedTotal
		if math.Abs(dt-d) > math.Max(0.01, 0.02*d) {
			return 0, false
		}
	}
	return d, true
}

// nextBillingAt 读完这一次，下一次什么时候读
func nextBillingAt(s BillingSummary, cfg BillingConfig, now time.Time, first bool) time.Time {
	switch {
	case first || s.Low: // 第一次读：尽快读第二次，才算得出消耗速度
		return now.Add(time.Duration(cfg.LowIntervalHours) * time.Hour)
	case s.HoursLeft != nil && *s.HoursLeft < float64(cfg.AlertHours):
		return now.Add(time.Duration(cfg.LowIntervalHours) * time.Hour)
	}
	return now.Add(time.Duration(cfg.IntervalHours) * time.Hour)
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }
