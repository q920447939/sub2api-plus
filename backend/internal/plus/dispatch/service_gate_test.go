//go:build unit

package dispatch

import (
	"context"
	"testing"
	"time"
)

// 闸门的人工确认：确认后立即恢复分配；比确认更新的耗尽证据会推翻确认；取消确认后旧证据重新生效。
// 用内存里的闸门和假存储，不碰数据库（立即读取余额要通过上游 HTTP，走 E2E 脚本验证）。

type gateStore struct {
	GateStore
	acks    map[int64]time.Time
	deleted []int64
}

func (f *gateStore) SaveGateAck(_ context.Context, accountID int64, until time.Time, _ int64, _ string) error {
	if f.acks == nil {
		f.acks = map[int64]time.Time{}
	}
	f.acks[accountID] = until
	return nil
}

func (f *gateStore) DeleteGateAck(_ context.Context, accountID int64) error {
	delete(f.acks, accountID)
	f.deleted = append(f.deleted, accountID)
	return nil
}

func gateService(g *AccountGate, gs *gateStore) (*Service, *restoreAudit) {
	au := &restoreAudit{}
	return &Service{Config: restoreConfig{}, GateLayer: g, Gates: gs, AuditDB: au}, au
}

func TestGateAckRestoresAndNewEvidenceOverrides(t *testing.T) {
	now := time.Now()
	g := NewAccountGate()
	g.now = func() time.Time { return now }
	g.Set([]GateState{{
		AccountID: 7, Kind: GateKindBalance, State: GateStateEmpty,
		ObservedAt: now.Add(-time.Minute), Source: GateSourcePoll,
	}})
	gs := &gateStore{}
	s, au := gateService(g, gs)

	if v, _ := s.GateStatus(context.Background(), 7); !v.Blocked {
		t.Fatalf("前置：余额耗尽证据应该正在拦它")
	}

	v, err := s.GateAck(context.Background(), 7, 2, Actor{Email: "ops@test"})
	if err != nil {
		t.Fatalf("确认已充值失败：%v", err)
	}
	if v.Blocked {
		t.Fatalf("确认后不应再拦它：%+v", v.State)
	}
	if v.State == nil || v.State.AckedAt == nil || v.State.AckUntil == nil {
		t.Fatalf("确认时间 / 到期时间没写进状态：%+v", v.State)
	}
	if _, ok := gs.acks[7]; !ok {
		t.Fatalf("确认应该落库")
	}
	if len(au.entries) != 1 || au.entries[0].Action != "gate_ack" {
		t.Fatalf("确认应该记一条操作日志：%+v", au.entries)
	}

	// 比确认更新的耗尽证据：确认被推翻，重新拦
	zero := 0.0
	g.ObserveBilling(7, &zero, true, now.Add(time.Minute), GateSourcePoll)
	st, has := g.State(7)
	if !has || !st.Blocked(now.Add(2*time.Minute), g.Config()) {
		t.Fatalf("新的耗尽证据应该推翻人工确认：%+v", st)
	}

	// 取消确认：旧证据重新生效
	if _, err := s.GateClearAck(context.Background(), 7, Actor{Email: "ops@test"}); err != nil {
		t.Fatalf("取消确认失败：%v", err)
	}
	if _, ok := gs.acks[7]; ok {
		t.Fatalf("取消确认应该从库里删掉")
	}
}

// 凭证（地址 / Key）换了：旧 Key / 旧上游账号的耗尽证据和窗口计数必须一起清掉。
// 不清的话新 Key 一开始就被排到最后（「完全不分配」时直接不接），要等证据过期才可能恢复。
func TestAccountGateResetForgetsOldCredential(t *testing.T) {
	now := time.Now()
	g := NewAccountGate()
	g.now = func() time.Time { return now }
	g.Set([]GateState{
		{AccountID: 1, Kind: GateKindBalance, State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), Source: GateSourcePoll},
		{AccountID: 2, Kind: GateKindKey, State: GateStateEmpty, ObservedAt: now.Add(-time.Minute), Source: GateSourceHot},
	})
	// 账号 1 还有一次没到阈值的 Key 鉴权失败：换 Key 后这段计数也不能带过去
	g.Observe(1, true, "鉴权失败")

	g.Reset(1)
	g.Reset(99) // 没有证据的账号，不能出事
	g.Reset(0)

	if st, ok := g.State(1); ok {
		t.Fatalf("换 Key 后旧证据应该清掉：%+v", st)
	}
	if st, ok := g.State(2); !ok || st.State != GateStateEmpty {
		t.Fatalf("别的账号的证据不应受影响：%+v", st)
	}
	g.hitsMu.Lock()
	n := len(g.hits)
	g.hitsMu.Unlock()
	if n != 0 {
		t.Fatalf("账号 1 的窗口计数也应该清掉，还剩 %d 条", n)
	}
}

// 余额轮询读到「这个 Key 不可用」（isValid=false）：和热路径 401 同一种证据，不能因为账上还有余额就当正常。
func TestAccountGateObserveKey(t *testing.T) {
	now := time.Now()
	g := NewAccountGate()
	g.now = func() time.Time { return now }
	bal := 50.0
	g.ObserveKey(7, now, GateSourcePoll)
	st, ok := g.State(7)
	if !ok || st.State != GateStateEmpty || st.Kind != GateKindKey {
		t.Fatalf("读到 Key 不可用应该记成 Key 失效：%+v", st)
	}
	// 之后上游说 Key 又能用了、余额正常：下一次正常读取解除
	g.ObserveBilling(7, &bal, false, now.Add(time.Minute), GateSourcePoll)
	if st, ok := g.State(7); !ok || st.State != GateStateOK {
		t.Fatalf("读到正常应该解除：%+v", st)
	}
}

// 余额轮询：上游说 Key 已停用（isValid=false，账上还有 50 美元）不能把 401 记下的 Key 失效洗白。
func TestObserveBillingReadingKeepsDisabledKeyBlocked(t *testing.T) {
	now := time.Now()
	g := NewAccountGate()
	g.now = func() time.Time { return now }
	bal := 50.0
	g.ObserveKey(7, now.Add(-time.Hour), GateSourceHot)
	observeBillingReading(g, 7, BillingReading{Kind: BillingSub2API, Status: BillingOK, KeyInvalid: true, Balance: &bal, At: now, Message: "上游说这个 Key 已不可用"})
	if st, ok := g.State(7); !ok || st.State != GateStateEmpty || st.Kind != GateKindKey {
		t.Fatalf("停用的 Key 被余额轮询洗白了：%+v", st)
	}
	// Key 恢复后：读到的余额正常，下一次读取解除
	observeBillingReading(g, 7, BillingReading{Kind: BillingSub2API, Status: BillingOK, Balance: &bal, At: now.Add(time.Minute)})
	if st, ok := g.State(7); !ok || st.State != GateStateOK {
		t.Fatalf("Key 恢复后应该解除：%+v", st)
	}
}
