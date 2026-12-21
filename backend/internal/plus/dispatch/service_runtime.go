package dispatch

import (
	"context"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// RuntimeView 故障保护页：现在谁在被打折 / 避开，以及最近的履历
type RuntimeView struct {
	Squeezed []SqueezedRow   `json:"squeezed"` // 份额被故障保护压低的账号 × 线路（比同线路失败率高、恢复期上限）
	Apply    bool            `json:"apply"`    // 「权重设置生效」关着时故障保护不起作用
	Config   runtime.Config  `json:"config"`
	Items    []RuntimeRow    `json:"items"`
	Events   []TimelineEntry `json:"events"`
	Names    NameMap         `json:"names"`
	NowUnix  int64           `json:"now_unix"`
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
	v := &RuntimeView{Apply: st.cfg.Apply, Config: s.Guard.Config(), Items: s.runtimeRows(st), Events: []TimelineEntry{},
		Names: st.names(), NowUnix: time.Now().Unix(), Squeezed: s.squeezed(st)}
	if v.Items == nil {
		v.Items = []RuntimeRow{}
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

// RuntimeRow 故障保护里的一个账号 × 模型：内存里的实时状态 + 近 24 小时的真实成败（小时统计，服务重启不会清零）
type RuntimeRow struct {
	runtime.Status
	OK24   int64 `json:"ok24"`
	Fail24 int64 `json:"fail24"`
}

// runtimeRows 实时状态补上近 24 小时的成功 / 失败：实时窗口只有几分钟，请求少的账号常常是空的，不代表没被用过。
// 目录里已经不存在的（账号×模型）（模型从映射里删了、账号删了）不再上页面——僵尸状态不显示。
func (s *Service) runtimeRows(st *state) []RuntimeRow {
	snap := s.Guard.Snapshot()
	out := make([]RuntimeRow, 0, len(snap))
	from := st.tr.NowBucket() - 23*3600
	for _, x := range snap {
		if !laneExistsInCatalog(st.cat, x.AccountID, x.Model) {
			continue
		}
		d := st.tr.Sum(TFilter{Account: x.AccountID, Model: x.Model, From: from})
		out = append(out, RuntimeRow{Status: x, OK24: d.Requests, Fail24: d.Failed()})
	}
	return out
}

// TimelineOf 一个账号的履历（account = 0 表示全部）
func (s *Service) TimelineOf(ctx context.Context, accountID int64, days int) ([]TimelineEntry, error) {
	return s.TimelineList(ctx, accountID, days, 0, 500)
}

// TimelineList 分页查询账号履历（支持 beforeID 游标与 limit 上限）
func (s *Service) TimelineList(ctx context.Context, accountID int64, days int, beforeID int64, limit int) ([]TimelineEntry, error) {
	if s.Timeline == nil {
		return []TimelineEntry{}, nil
	}
	if days <= 0 || days > 180 {
		days = 30
	}
	if beforeID < 0 {
		beforeID = 0
	}
	if limit <= 0 {
		if beforeID == 0 {
			limit = 500
		} else {
			limit = 200
		}
	} else if limit > 1000 {
		limit = 1000
	}
	return s.Timeline.ListTimeline(ctx, TimelineFilter{
		AccountID: accountID,
		Since:     time.Now().AddDate(0, 0, -days),
		BeforeID:  beforeID,
		Limit:     limit,
	})
}
