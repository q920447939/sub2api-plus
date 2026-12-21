package dispatch

import (
	"context"
	"sort"
	"time"
)

// SilenceView 账号「为什么没有流量」：每条线路现在会不会分到请求、为什么不会，最近一次有请求是什么时候
type SilenceView struct {
	AccountID   int64         `json:"account_id"`
	AccountName string        `json:"account_name"`
	Platform    string        `json:"platform"`
	AsOf        time.Time     `json:"as_of"`
	LastSeen    *time.Time    `json:"last_seen,omitempty"` // 网关最近一次请求（近 2 小时）
	Note        string        `json:"note,omitempty"`      // 账号已停用 / 调度已关闭
	Lanes       []SilenceLane `json:"lanes"`
}

// SilenceLane 一条线路上这个账号的情况
type SilenceLane struct {
	GroupID     int64      `json:"group_id"`
	GroupName   string     `json:"group_name"`
	Model       string     `json:"model"`
	Requests24h int64      `json:"requests_24h"`           // 近 24 小时这条线路分给它的请求
	LastTraffic *time.Time `json:"last_traffic,omitempty"` // 最近一次有请求（近 30 天流量里找）
	Gate        string     `json:"gate"`                   // open / fallback / block
	Share       float64    `json:"share"`                  // 如果现在来流量，能分到的份额（0 = 不会分到）
	Reason      *Reason    `json:"reason,omitempty"`
	Chain       []Reason   `json:"chain"`
}

// Silence 账号「为什么没有流量」。和 Explain 用同一份决策链，所以页面说「冷却中」就一定是因为冷却。
func (s *Service) Silence(ctx context.Context, accountID int64) (*SilenceView, error) {
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	a := st.cat.Accounts[accountID]
	if a == nil {
		return nil, ErrNotFound
	}
	v := &SilenceView{AccountID: a.ID, AccountName: a.Name, Platform: a.Platform, AsOf: st.now, Lanes: []SilenceLane{}}
	if !a.Serving() {
		v.Note = notServingText(a)
	}
	if seen := s.lastSeen(ctx); seen != nil {
		if t, ok := seen[a.ID]; ok && !t.IsZero() {
			v.LastSeen = &t
		}
	}

	// 线路：近 24 小时的流量 + 近 30 天出现过的 + 映射里声明的 + 启用计划里的
	type laneKey struct {
		group int64
		model string
	}
	keys := map[laneKey]bool{}
	for _, m := range st.accountModels(a) {
		for _, gid := range a.Groups {
			keys[laneKey{gid, m.Model}] = true
		}
	}
	st.tr.Each(TFilter{Account: a.ID}, func(r *TRow) {
		if a.Groups == nil || containsID(a.Groups, r.Group) {
			keys[laneKey{r.Group, r.Model}] = true
		}
	})
	from := st.tr.NowBucket() - 23*3600
	for k := range keys {
		// Chain 初始化：这条线路在这个账号上没算出原因时也要是 []，前端按数组渲染
		lane := SilenceLane{GroupID: k.group, GroupName: st.groupName(k.group), Model: k.model, Chain: []Reason{}}
		agg := st.tr.Sum(TFilter{Account: a.ID, Group: k.group, Model: k.model, From: from})
		lane.Requests24h = agg.Total()
		last := int64(0)
		st.tr.Each(TFilter{Account: a.ID, Group: k.group, Model: k.model}, func(r *TRow) {
			if r.Total() > 0 && r.Bucket > last {
				last = r.Bucket
			}
		})
		if last > 0 {
			t := time.Unix(last, 0)
			lane.LastTraffic = &t
		}
		// 用和热路径同一份决策链算「现在会不会分到」
		tmp := &ExplainView{Rows: []ExplainRow{}}
		s.explainLane(st, tmp, k.group, k.model, a.ID)
		for _, r := range tmp.Rows {
			if r.AccountID != a.ID {
				continue
			}
			lane.Gate, lane.Share, lane.Reason, lane.Chain = r.Gate, r.Pct, r.Reason, r.Chain
			break
		}
		v.Lanes = append(v.Lanes, lane)
	}
	sort.SliceStable(v.Lanes, func(i, j int) bool {
		if v.Lanes[i].Requests24h != v.Lanes[j].Requests24h {
			return v.Lanes[i].Requests24h < v.Lanes[j].Requests24h // 没流量的排前面
		}
		if v.Lanes[i].GroupID != v.Lanes[j].GroupID {
			return v.Lanes[i].GroupID < v.Lanes[j].GroupID
		}
		return v.Lanes[i].Model < v.Lanes[j].Model
	})
	return v, nil
}
