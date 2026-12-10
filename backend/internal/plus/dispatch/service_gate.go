package dispatch

import (
	"context"
	"strconv"
	"time"
)

// GateView 账号页余额卡里的闸门状态
type GateView struct {
	AccountID int64      `json:"account_id"`
	State     *GateState `json:"state,omitempty"`
	Blocked   bool       `json:"blocked"`
	Config    GateConfig `json:"config"`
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
		"确认已充值 / 已恢复："+strconv.Itoa(hours)+" 小时内不再按之前的证据拦它", nil, map[string]any{"hours": hours, "until": until})
	if s.OnRules != nil {
		s.OnRules()
	}
	return s.gateView(ctx, accountID)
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
	s.audit(ctx, actor, "config", "gate_clear_ack", strconv.FormatInt(accountID, 10), "取消「确认已充值」", nil, nil)
	if s.OnRules != nil {
		s.OnRules()
	}
	return s.gateView(ctx, accountID)
}

// GateProbe 立即读一次上游余额，并把它记为闸门证据
func (s *Service) GateProbe(ctx context.Context, accountID int64) (*GateView, error) {
	if accountID <= 0 {
		return nil, ErrInvalid
	}
	if s.Billing == nil {
		return nil, ErrInvalid
	}
	if _, err := s.Billing.ReadNow(ctx, accountID); err != nil {
		return nil, err
	}
	return s.gateView(ctx, accountID)
}
