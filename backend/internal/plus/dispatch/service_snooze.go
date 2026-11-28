package dispatch

import (
	"context"
	"fmt"
	"log"
	"time"
)

// 「已知，24 小时内不提醒」：运营看过了（额度用完、等充值之类），到期之前这个账号不再亮「需要处理」，到期后问题还在就再亮。
// 账号关了调度，列表里本来就不显示，不用另外清。
const snoozeFor = 24 * time.Hour

// SetSnooze on = 已知，24 小时内不提醒；off = 取消，重新提醒
func (s *Service) SetSnooze(ctx context.Context, accountID int64, on bool, actor Actor) error {
	if s.Snoozes == nil {
		return ErrNotFound
	}
	st, err := s.load(ctx)
	if err != nil {
		return err
	}
	if st.cat.Accounts[accountID] == nil {
		return ErrNotFound
	}
	name := st.accountName(accountID)
	if !on {
		if err := s.Snoozes.DeleteSnooze(ctx, accountID); err != nil {
			return err
		}
		s.audit(ctx, actor, "config", "unsnooze", itoa(accountID), name+"：取消「已知」，重新提醒", nil, nil)
		return nil
	}
	until := time.Now().Add(snoozeFor)
	actor.Email = s.operator(ctx, actor)
	if err := s.Snoozes.SetSnooze(ctx, accountID, until, actor); err != nil {
		return err
	}
	s.audit(ctx, actor, "config", "snooze", itoa(accountID), fmt.Sprintf("%s：已知，%s 前不提醒", name, until.Local().Format("01-02 15:04")), nil, nil)
	return nil
}

// GuardTag 故障保护在这个账号上的状态（只列要人看一眼的）
type GuardTag struct {
	Model   string     `json:"model"`
	Kind    string     `json:"kind"` // avoid 暂停分配中（几分钟就过去）| stalled 恢复期久未升档 | escalate 反复暂停，建议转入受限
	Until   *time.Time `json:"until,omitempty"`
	Tier    int        `json:"tier,omitempty"`
	Tiers   int        `json:"tiers,omitempty"`
	TierCap float64    `json:"tier_cap,omitempty"`
}

// guardTags 故障保护现在的状态，按账号归拢。故障保护关着时没有
func (s *Service) guardTags() map[int64][]GuardTag {
	out := map[int64][]GuardTag{}
	if s.Guard == nil || !s.Guard.Config().Enabled {
		return out
	}
	for _, x := range s.Guard.Snapshot() {
		if x.EscalatedAt != nil {
			out[x.AccountID] = append(out[x.AccountID], GuardTag{Model: x.Model, Kind: "escalate", Until: x.EscalatedAt})
		}
		if x.AvoidUntil != nil {
			out[x.AccountID] = append(out[x.AccountID], GuardTag{Model: x.Model, Kind: "avoid", Until: x.AvoidUntil})
		}
		if x.Ramping && x.Stalled {
			out[x.AccountID] = append(out[x.AccountID], GuardTag{Model: x.Model, Kind: "stalled", Tier: x.Tier, Tiers: x.Tiers, TierCap: x.TierCap})
		}
	}
	return out
}

// snoozedUntil 还没到期的「已知」：账号 → 到什么时候
func (s *Service) snoozedUntil(ctx context.Context) map[int64]time.Time {
	out := map[int64]time.Time{}
	if s.Snoozes == nil {
		return out
	}
	list, err := s.Snoozes.ListSnoozes(ctx)
	if err != nil {
		log.Printf("[plus.dispatch] list snoozes: %v", err)
		return out
	}
	for _, z := range list {
		out[z.AccountID] = z.Until
	}
	return out
}

// attend 把故障保护的状态和「已知」并进账号行：久未升档、反复暂停要人处理，计入「需要处理」（暂停分配几分钟就过去，不算）；
// 「已知」期间整行不再亮，到期后问题还在就再亮
func attend(r *AccountRow, tags []GuardTag, until time.Time) {
	r.Guard = tags
	if r.Guard == nil {
		r.Guard = []GuardTag{}
	}
	for _, t := range tags {
		if t.Kind != "avoid" {
			r.Needs = true
		}
	}
	if !until.IsZero() {
		r.SnoozeUntil = &until
		r.Needs = false
	}
}
