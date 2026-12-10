package dispatch

import (
	"context"
	"log"
	"time"
)

// attachBilling 上游余额快用完（或已用完）的账号，在行上带一个「余额不足」摘要
func (s *Service) attachBilling(ctx context.Context, rows []AccountRow) {
	if s.Billing == nil || len(rows) == 0 {
		return
	}
	sums, err := s.Billing.Summaries(ctx)
	if err != nil {
		log.Printf("[plus.dispatch] billing summaries: %v", err)
		return
	}
	for i := range rows {
		if b, has := sums[rows[i].ID]; has && b.Low {
			rows[i].Billing = &BillingBrief{Balance: b.Balance, HoursLeft: b.HoursLeft, Empty: b.Empty}
		}
	}
}

// attachGate 余额 / Key 闸门的账号行摘要（列表上亮「已停分配」）
func (s *Service) attachGate(rows []AccountRow) {
	if s.GateLayer == nil || len(rows) == 0 {
		return
	}
	now := time.Now()
	cfg := s.GateLayer.Config()
	for i := range rows {
		st, ok := s.GateLayer.State(rows[i].ID)
		if !ok {
			continue
		}
		g := &GateBrief{Kind: st.Kind, State: st.State, Source: st.Source, Blocked: st.Blocked(now, cfg)}
		if !st.ObservedAt.IsZero() {
			t := st.ObservedAt
			g.ObservedAt = &t
		}
		if st.AckUntil != nil && st.AckUntil.After(now) {
			g.Acked = true
			t := *st.AckUntil
			g.AckUntil = &t
		}
		rows[i].Gate = g
	}
}

// billingSummaries 待处理事项用（读不到时当没有，不影响别的事项）
func (s *Service) billingSummaries(ctx context.Context) map[int64]BillingSummary {
	if s.Billing == nil {
		return nil
	}
	sums, err := s.Billing.Summaries(ctx)
	if err != nil {
		log.Printf("[plus.dispatch] billing summaries: %v", err)
		return nil
	}
	return sums
}
