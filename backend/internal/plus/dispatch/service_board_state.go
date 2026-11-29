package dispatch

import (
	"context"
	"log"
	"time"
)

// attachStates 给账号行补上两样东西：调度状态（和调度总览同一个口径：暂停分配、故障降权、零权重等），
// 以及近 24 小时最多的失败原因。分配结果和失败原因整张看板只各算一次，不是一行算一次。
func (s *Service) attachStates(ctx context.Context, st *state, rows []AccountRow) {
	if len(rows) == 0 {
		return
	}
	byAcc, _ := ruleCounts(st.rules)
	states := accountStates(st, s.allocationOf(st), byAcc)
	top := s.topFailures(ctx, st.now.Add(-24*time.Hour))
	for i := range rows {
		rows[i].State = states[rows[i].ID]
		rows[i].FailReason = top[rows[i].ID].Reason
	}
}

// topFailures 每个账号 since 以来最多的失败原因；没接失败原因来源或查询出错时返回空，页面照常显示
func (s *Service) topFailures(ctx context.Context, since time.Time) map[int64]TopFailure {
	if s.Failures == nil {
		return map[int64]TopFailure{}
	}
	m, err := s.Failures.TopFailures(ctx, since)
	if err != nil {
		log.Printf("[plus.dispatch] top failures: %v", err)
		return map[int64]TopFailure{}
	}
	return m
}
