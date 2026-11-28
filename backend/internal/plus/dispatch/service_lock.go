package dispatch

import (
	"context"
	"fmt"
	"log"
	"time"
)

// 人工锁定：账号级。锁定后 24 小时内系统（故障保护等）不再自动调整这个账号，只在页面上提示问题；到期自动解除。
// 人工设置的权重、暂停照常生效，锁定只管系统层。
const lockFor = 24 * time.Hour

// lockMap 账号 → 锁到什么时候
func lockMap(list []AccountLock) map[int64]time.Time {
	out := make(map[int64]time.Time, len(list))
	for _, x := range list {
		out[x.AccountID] = x.Until
	}
	return out
}

// lockedUntil 还没到期的锁定（读不到时按没锁处理并记日志）
func (s *Service) lockedUntil(ctx context.Context) map[int64]time.Time {
	if s.Locks == nil {
		return map[int64]time.Time{}
	}
	list, err := s.Locks.ListLocks(ctx)
	if err != nil {
		log.Printf("[plus.dispatch] list locks: %v", err)
		return map[int64]time.Time{}
	}
	return lockMap(list)
}

// SetLock on = 锁定 24 小时；off = 解除。保存后立即刷新执行层。
func (s *Service) SetLock(ctx context.Context, accountID int64, on bool, actor Actor) error {
	if s.Locks == nil {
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
		if err := s.Locks.DeleteLock(ctx, accountID); err != nil {
			return err
		}
		s.audit(ctx, actor, "weight", "unlock", itoa(accountID), name+"：解除锁定，系统可以自动调整", nil, nil)
		s.rulesChanged()
		return nil
	}
	until := time.Now().Add(lockFor)
	actor.Email = s.operator(ctx, actor)
	if err := s.Locks.SetLock(ctx, accountID, until, actor); err != nil {
		return err
	}
	s.audit(ctx, actor, "weight", "lock", itoa(accountID), fmt.Sprintf("%s：已锁定，%s 前系统不再自动调整", name, until.Local().Format("01-02 15:04")), nil, nil)
	s.rulesChanged()
	return nil
}
