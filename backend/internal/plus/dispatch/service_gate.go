package dispatch

import (
	"context"
	"strconv"
	"time"
)

// GateView 账号页余额卡里的闸门状态
type GateView struct {
	ReadResult string     `json:"read_result,omitempty"`
	AccountID  int64      `json:"account_id"`
	State      *GateState `json:"state,omitempty"`
	Blocked    bool       `json:"blocked"`
	Config     GateConfig `json:"config"`
}

// gateViewAt 用已经读到的配置拼闸门状态（账号详情里不额外查库）
func (s *Service) gateViewAt(accountID int64, cfg GateConfig) *GateView {
	cfg.Normalize()
	v := &GateView{AccountID: accountID, Config: cfg}
	if s.GateLayer == nil {
		return v
	}
	if st, ok := s.GateLayer.State(accountID); ok {
		v.State = &st
		v.Blocked = st.Blocked(time.Now(), cfg)
	}
	return v
}

func (s *Service) gateView(ctx context.Context, accountID int64) (*GateView, error) {
	cfg, _, err := s.Config.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	cfg.Gate.Normalize()
	return s.gateViewAt(accountID, cfg.Gate), nil
}

// Gate 一个账号现在的闸门状态
func (s *Service) GateStatus(ctx context.Context, accountID int64) (*GateView, error) {
	if accountID <= 0 {
		return nil, ErrInvalid
	}
	return s.gateView(ctx, accountID)
}

// GateAck 人工确认已充值 / 已换 Key：压住比现在更早的耗尽证据
func (s *Service) GateAck(ctx context.Context, accountID int64, hours int, actor Actor) (*GateView, error) {
	if accountID <= 0 || s.GateLayer == nil || s.Gates == nil {
		return nil, ErrInvalid
	}
	cfg, _, err := s.Config.LoadConfig(ctx)
	if err != nil {
		return nil, err
	}
	cfg.Gate.Normalize()
	if hours <= 0 {
		hours = cfg.Gate.AckHours
	}
	if hours < 1 {
		hours = 1
	}
	if hours > 168 {
		hours = 168
	}
	until := time.Now().Add(time.Duration(hours) * time.Hour)
	who := s.operator(ctx, actor)
	if err := s.Gates.SaveGateAck(ctx, accountID, until, actor.ID, who); err != nil {
		return nil, err
	}
	s.GateLayer.Ack(accountID, until, who)
	s.audit(ctx, actor, "config", "gate_ack", strconv.FormatInt(accountID, 10),
		"已人工确认恢复分配，"+strconv.Itoa(hours)+" 小时内忽略之前的异常记录，新异常仍会生效", nil, map[string]any{"hours": hours, "until": until})
	if s.OnRules != nil {
		s.OnRules()
	}
	return s.gateViewAt(accountID, cfg.Gate), nil
}

// GateClearAck 取消人工确认（有新的耗尽证据时也会自动取消）
func (s *Service) GateClearAck(ctx context.Context, accountID int64, actor Actor) (*GateView, error) {
	if accountID <= 0 || s.GateLayer == nil || s.Gates == nil {
		return nil, ErrInvalid
	}
	if err := s.Gates.DeleteGateAck(ctx, accountID); err != nil {
		return nil, err
	}
	s.GateLayer.ClearAck(accountID)
	s.audit(ctx, actor, "config", "gate_clear_ack", strconv.FormatInt(accountID, 10), "已取消恢复分配确认，按最新检测结果分配", nil, nil)
	if s.OnRules != nil {
		s.OnRules()
	}
	// Failure to refresh the view must not invite a duplicate mutation.
	v, err := s.gateView(ctx, accountID)
	if err != nil {
		return s.gateViewAt(accountID, s.GateLayer.Config()), nil
	}
	return v, nil
}

// GateProbe 立即读一次上游余额，并把它记为闸门证据
func (s *Service) GateProbe(ctx context.Context, accountID int64) (*GateView, error) {
	v, _, err := s.gateProbeResult(ctx, accountID)
	return v, err
}
func (s *Service) gateProbeResult(ctx context.Context, accountID int64) (*GateView, BillingSummary, error) {
	if accountID <= 0 || s.Billing == nil {
		return nil, BillingSummary{}, ErrInvalid
	}
	b, err := s.Billing.ReadNow(ctx, accountID)
	if err != nil {
		return nil, b, err
	}
	v, err := s.gateView(ctx, accountID)
	if v != nil {
		v.ReadResult = b.ReadResult
	}
	return v, b, err
}
