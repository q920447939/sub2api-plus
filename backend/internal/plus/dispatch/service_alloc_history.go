package dispatch

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// AllocHistoryView 一条线路的份额历史（自动分配每隔几分钟写一份快照）
type AllocHistoryView struct {
	GroupID int64               `json:"group_id"`
	Model   string              `json:"model"`
	Hours   int                 `json:"hours"`
	AsOf    time.Time           `json:"as_of"`
	Points  []AllocHistoryPoint `json:"points"`
	Names   NameMap             `json:"names"`
}

// AllocHistory 一条线路在不同时间点各账号的权重和份额。hours 默认 24，最多 168（7 天）。
func (s *Service) AllocHistory(ctx context.Context, groupID int64, model string, hours int) (*AllocHistoryView, error) {
	if s.History == nil {
		return nil, fmt.Errorf("%w：份额历史没有接上", ErrInvalid)
	}
	model = strings.TrimSpace(model)
	if groupID <= 0 || model == "" {
		return nil, fmt.Errorf("%w：需要 group_id 和 model", ErrInvalid)
	}
	if hours <= 0 {
		hours = 24
	}
	if hours > 168 {
		hours = 168
	}
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	pts, err := s.History.AllocHistory(ctx, groupID, model, st.now.Add(-time.Duration(hours)*time.Hour))
	if err != nil {
		return nil, err
	}
	if pts == nil {
		pts = []AllocHistoryPoint{}
	}
	return &AllocHistoryView{GroupID: groupID, Model: model, Hours: hours, AsOf: st.now, Points: pts, Names: st.names()}, nil
}
