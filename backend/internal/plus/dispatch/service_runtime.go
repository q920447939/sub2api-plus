package dispatch

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// RuntimeView 故障保护页：现在谁在被打折 / 避开，以及最近的履历
type RuntimeView struct {
	Squeezed []SqueezedRow    `json:"squeezed"` // 份额被故障保护压低的账号 × 线路（比同线路失败率高、恢复期上限）
	Apply    bool             `json:"apply"`    // 「权重设置生效」关着时故障保护不起作用
	Config   runtime.Config   `json:"config"`
	Items    []runtime.Status `json:"items"`
	Events   []TimelineEntry  `json:"events"`
	Names    NameMap          `json:"names"`
	NowUnix  int64            `json:"now_unix"`
}

// Runtime 现在的情况；events 取最近 24 小时
func (s *Service) Runtime(ctx context.Context) (*RuntimeView, error) {
	if s.Guard == nil {
		return nil, ErrNotFound
	}
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	v := &RuntimeView{Apply: st.cfg.Apply, Config: s.Guard.Config(), Items: s.Guard.Snapshot(), Events: []TimelineEntry{},
		Names: st.names(), NowUnix: time.Now().Unix(), Squeezed: s.squeezed(st)}
	if v.Items == nil {
		v.Items = []runtime.Status{}
	}
	if s.Timeline != nil {
		ev, err := s.Timeline.ListTimeline(ctx, TimelineFilter{Since: time.Now().Add(-24 * time.Hour), Limit: 200})
		if err != nil {
			return nil, err
		}
		v.Events = ev
	}
	return v, nil
}

// Timeline 一个账号的履历（account = 0 表示全部）
func (s *Service) TimelineOf(ctx context.Context, accountID int64, days int) ([]TimelineEntry, error) {
	if s.Timeline == nil {
		return []TimelineEntry{}, nil
	}
	if days <= 0 || days > 180 {
		days = 30
	}
	return s.Timeline.ListTimeline(ctx, TimelineFilter{AccountID: accountID, Since: time.Now().AddDate(0, 0, -days), Limit: 500})
}
