//go:build unit

package dispatch

import (
	"slices"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
)

func TestHealthTimeline_SlotFailedAndReasonsOrder(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()
	rules := channelstatus.DefaultRules() // HistoryMinSample=10
	h := Health{Rules: rules}

	// 1. Account-scoped: 失败总计 = AttemptErrors(18) + AttemptLimited(7) = 25
	// 分类计数: AuthFail=5, AttemptLimited=7, Upstream5xx=7 (与 429 限流同票，按 order 429 在前), TimeoutFail=2, 剩余 other=4 -> "上游报错 4"
	// 期望顺序: "429 限流 7", "上游 5xx 7", "鉴权/余额 5", "上游报错 4", "超时/断流 2"
	tr := NewTrafficSet(now, []TRow{
		{
			Bucket: nb,
			TKey:   TKey{Group: 1, Account: 10, Model: "a"},
			Agg: Agg{
				Requests:       30,
				AttemptErrors:  18,
				AttemptLimited: 7,
				ClientLimited:  1, // accountScoped 应读 AttemptLimited 而非 ClientLimited
				AuthFail:       5,
				Upstream5xx:    7,
				TimeoutFail:    2,
			},
		},
		// 2 小时前：旧口径夹具（AttemptFails=0, Limited=3, Errors=2 -> failed=5，无细分列，应归入 429 限流 3 + 上游报错 2）
		{
			Bucket: nb - 2*3600,
			TKey:   TKey{Group: 1, Account: 10, Model: "a"},
			Agg: Agg{
				Requests: 20,
				Errors:   2,
				Limited:  3,
			},
		},
		// 3 小时前：0 失败，Reasons 应为空且 Failed=0
		{
			Bucket: nb - 3*3600,
			TKey:   TKey{Group: 1, Account: 10, Model: "a"},
			Agg:    Agg{Requests: 15},
		},
		// Group-scoped 专用无账号拒绝行 (Account=0)
		{
			Bucket: nb,
			TKey:   TKey{Group: 1, Account: 0, Model: "a"},
			Agg: Agg{
				Errors:        10,
				ClientErrors:  10,
				NoAccountFail: 10,
			},
		},
	})

	accBars := h.Timeline(tr, TFilter{Account: 10}, GranHour, 6)
	curAcc := accBars[len(accBars)-1]
	if curAcc.Failed != 25 || curAcc.N != 55 {
		t.Fatalf("账号级当前格 Failed/N 错误: %+v", curAcc)
	}
	wantAccReasons := []string{"429 限流 7", "上游 5xx 7", "鉴权/余额 5", "上游报错 4", "超时/断流 2"}
	if !slices.Equal(curAcc.Reasons, wantAccReasons) {
		t.Fatalf("账号级 Reasons 排序错误: want=%v got=%v", wantAccReasons, curAcc.Reasons)
	}

	legacyAcc := accBars[len(accBars)-3]
	wantLegacy := []string{"429 限流 3", "上游报错 2"}
	if legacyAcc.Failed != 5 || !slices.Equal(legacyAcc.Reasons, wantLegacy) {
		t.Fatalf("旧口径夹具账号级 Reasons 错误: want=%v got=%+v", wantLegacy, legacyAcc)
	}

	okAcc := accBars[len(accBars)-4]
	if okAcc.Failed != 0 || len(okAcc.Reasons) != 0 {
		t.Fatalf("无失败槽位不应带 Failed 或 Reasons: %+v", okAcc)
	}

	// 2. Group-scoped (f.Group=1, f.Account=0): 使用 a.Failed() 和 ClientLimited，包含 NoAccountFail
	// 当前格总计: Requests=30, Errors=10 (NoAccountFail=10), Limited=0 -> failed=10;
	// ClientLimited=1, AuthFail=5, Upstream5xx=7, TimeoutFail=2, NoAccountFail=10 => known=25 > failed=10 -> other=0
	// 验证：1) group-scoped 读 ClientLimited=1（而非 AttemptLimited=7），2) 含「无可用账号 10」，3) known>failed 时不出现「上游报错」
	grpBars := h.Timeline(tr, TFilter{Group: 1}, GranHour, 6)
	curGrp := grpBars[len(grpBars)-1]
	wantGrpReasons := []string{"无可用账号 10", "上游 5xx 7", "鉴权/余额 5", "超时/断流 2", "429 限流 1"}
	if curGrp.Failed != 10 || !slices.Equal(curGrp.Reasons, wantGrpReasons) {
		t.Fatalf("分组级 Reasons 错误: want=%v got=%+v", wantGrpReasons, curGrp)
	}
}

func TestHealthTimeline_UnknownSmallSampleStillPopulatesFailedAndReasons(t *testing.T) {
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	nb := now.UTC().Truncate(time.Hour).Unix()
	rules := channelstatus.DefaultRules() // HistoryMinSample = 10
	h := Health{Rules: rules}

	// 仅 4 次请求（< HistoryMinSample），Score=nil 且 Status=StatusUnknown，但 Failed=3 仍必须填充 Failed 与 Reasons
	tr := NewTrafficSet(now, []TRow{
		{
			Bucket: nb,
			TKey:   TKey{Group: 1, Account: 10, Model: "a"},
			Agg: Agg{
				Requests:      1,
				AttemptErrors: 3,
				AuthFail:      1,
				TimeoutFail:   2,
			},
		},
	})
	bars := h.Timeline(tr, TFilter{Account: 10}, GranHour, 4)
	last := bars[len(bars)-1]
	if last.Status != channelstatus.StatusUnknown || last.Score != nil {
		t.Fatalf("样本不足时应为 StatusUnknown 且 Score=nil: %+v", last)
	}
	if last.N != 4 || last.Failed != 3 {
		t.Fatalf("样本不足时仍应填充 N=4, Failed=3: %+v", last)
	}
	wantReasons := []string{"超时/断流 2", "鉴权/余额 1"}
	if !slices.Equal(last.Reasons, wantReasons) {
		t.Fatalf("样本不足有失败时仍应输出 Reasons: want=%v got=%v", wantReasons, last.Reasons)
	}

	// 0 请求格：StatusUnknown, Failed=0, Reasons=nil
	empty := bars[0]
	if empty.N != 0 || empty.Failed != 0 || empty.Status != channelstatus.StatusUnknown || len(empty.Reasons) != 0 {
		t.Fatalf("0 请求格状态异常: %+v", empty)
	}
}
