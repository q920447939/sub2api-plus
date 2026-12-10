package dispatch

import (
	"context"
	"log"
	"sort"
	"time"
)

// DetectHealthView 检测健康：现在有没有在跑、排队等了多久、计划有没有到期、账号 × 模型的覆盖情况。
// 只读，页面「检测健康」卡和待处理事项共用这套口径。
type DetectHealthView struct {
	Enabled       bool               `json:"enabled"`     // 定时检测开关
	Concurrency   int                `json:"concurrency"` // 全局并发
	FaultRuns     int                `json:"fault_runs"`  // 连续出错几次算「测不了」
	Queued        int                `json:"queued"`      // 排队中的检测
	Running       int                `json:"running"`     // 正在跑的检测
	OldestQueued  *time.Time         `json:"oldest_queued,omitempty"`
	OldestWaitSec int                `json:"oldest_wait_seconds"` // 最老的一条排队等了多久
	Plans         DetectPlanHealth   `json:"plans"`
	Items         []DetectItemHealth `json:"items"`
	Coverage      DetectCoverage     `json:"coverage"`
	Runs24h       int                `json:"runs_24h"`
	Faults24h     int                `json:"faults_24h"`
	FaultRate     float64            `json:"fault_rate_24h"` // 0–1
}

// DetectPlanHealth 启用中的计划，以及到期还没跑的计划
type DetectPlanHealth struct {
	Enabled int               `json:"enabled"`
	Overdue []DetectPlanBrief `json:"overdue"`
}

// DetectPlanBrief 一个到期没跑的计划
type DetectPlanBrief struct {
	ID              int64     `json:"id"`
	ItemID          int64     `json:"item_id"`
	ItemName        string    `json:"item_name"`
	Platform        string    `json:"platform"`
	Models          []string  `json:"models"`
	IntervalMinutes int       `json:"interval_minutes"`
	NextRunAt       time.Time `json:"next_run_at"`
	LateSeconds     int       `json:"late_seconds"`
	Accounts        int       `json:"accounts,omitempty"` // 空 = 按平台全部账号
}

// DetectItemHealth 一个检测项的最近运行和覆盖
type DetectItemHealth struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Type       string     `json:"type"`
	Enabled    bool       `json:"enabled"`
	Judges     bool       `json:"judges"`
	LastRunAt  *time.Time `json:"last_run_at,omitempty"`
	AgeSeconds int        `json:"age_seconds"`
	Tested     int        `json:"tested"`
	Total      int        `json:"total"`
	Runs24h    int        `json:"runs_24h"`
	Faults24h  int        `json:"faults_24h"`
}

// DetectCoverage 启用中的检测项一共覆盖了多少 账号 × 模型
type DetectCoverage struct {
	Tested int `json:"tested"`
	Total  int `json:"total"`
}

// DetectHealth 检测健康（近 24 小时的运行统计 + 当前队列 + 计划到期情况）
func (s *Service) DetectHealth(ctx context.Context) (*DetectHealthView, error) {
	st, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	cfg := st.cfg
	v := &DetectHealthView{Enabled: cfg.Detect, Concurrency: cfg.Concurrency, FaultRuns: cfg.FaultRuns,
		Items: []DetectItemHealth{}, Plans: DetectPlanHealth{Overdue: []DetectPlanBrief{}}}
	if s.Runs != nil {
		if n, err := s.Runs.CountRunning(ctx); err == nil {
			v.Running = n
		} else {
			log.Printf("[plus.dispatch] count running: %v", err)
		}
		if n, err := s.Runs.CountQueued(ctx); err == nil {
			v.Queued = n
		} else {
			log.Printf("[plus.dispatch] count queued: %v", err)
		}
		if t, err := s.Runs.OldestQueued(ctx); err == nil && !t.IsZero() {
			v.OldestQueued = &t
			if d := int(st.now.Sub(t).Seconds()); d > 0 {
				v.OldestWaitSec = d
			}
		}
	}

	// 近 24 小时运行 / 出错（检测项维度）
	runs, faults := map[int64]int{}, map[int64]int{}
	if s.Runs != nil {
		if stats, err := s.Runs.RunStats(ctx, st.now.Add(-24*time.Hour)); err != nil {
			log.Printf("[plus.dispatch] run stats: %v", err)
		} else {
			for _, x := range stats {
				runs[x.ItemID] += x.N
				if x.Outcome == OutcomeError {
					faults[x.ItemID] += x.N
				}
				v.Runs24h += x.N
				if x.Outcome == OutcomeError {
					v.Faults24h += x.N
				}
			}
		}
	}
	if v.Runs24h > 0 {
		v.FaultRate = round2(float64(v.Faults24h) / float64(v.Runs24h))
	}

	// 各检测项最近一次运行（记录里 8 天内的排队时间）
	last := map[int64]time.Time{}
	if s.Runs != nil {
		if m, err := s.Runs.LastRunAt(ctx); err == nil {
			for k, at := range m {
				id, ok := itemSeqPrefix(k)
				if !ok {
					continue
				}
				if cur, has := last[id]; !has || at.After(cur) {
					last[id] = at
				}
			}
		} else {
			log.Printf("[plus.dispatch] last run at: %v", err)
		}
	}

	serving := st.serving("")
	for _, it := range st.det.Items {
		h := DetectItemHealth{ID: it.ID, Name: it.Name, Type: it.Type, Enabled: it.Enabled, Judges: s.Registry.Spec(it.Type).Judges,
			Runs24h: runs[it.ID], Faults24h: faults[it.ID]}
		if at, ok := last[it.ID]; ok {
			t := at
			h.LastRunAt = &t
			if d := int(st.now.Sub(at).Seconds()); d > 0 {
				h.AgeSeconds = d
			}
		}
		if it.Enabled && h.Judges {
			for _, a := range serving {
				for _, m := range st.accountModels(a) {
					if len(st.det.RunsFor(it.ID, a, m.Model)) > 0 {
						h.Tested++
					}
					h.Total++
				}
			}
			v.Coverage.Tested += h.Tested
			v.Coverage.Total += h.Total
		}
		v.Items = append(v.Items, h)
	}
	sort.SliceStable(v.Items, func(i, j int) bool {
		if v.Items[i].Enabled != v.Items[j].Enabled {
			return v.Items[i].Enabled
		}
		return v.Items[i].ID < v.Items[j].ID
	})

	// 计划：启用数 + 到期没跑的（超过一个完整间隔还没被领取，或者定时检测关着但已经到点）
	for _, p := range st.det.Plans {
		if !p.Enabled {
			continue
		}
		v.Plans.Enabled++
		late := st.now.Sub(p.NextRunAt)
		if p.NextRunAt.IsZero() || late <= time.Duration(p.IntervalMinutes)*time.Minute {
			continue
		}
		name := p.Platform
		if it := st.det.Item(p.ItemID); it != nil {
			name = it.Name
		}
		v.Plans.Overdue = append(v.Plans.Overdue, DetectPlanBrief{ID: p.ID, ItemID: p.ItemID, ItemName: name, Platform: p.Platform,
			Models: p.Models, IntervalMinutes: p.IntervalMinutes, NextRunAt: p.NextRunAt, LateSeconds: int(late.Seconds()),
			Accounts: len(p.AccountIDs)})
	}
	sort.Slice(v.Plans.Overdue, func(i, j int) bool {
		return v.Plans.Overdue[i].LateSeconds > v.Plans.Overdue[j].LateSeconds
	})
	return v, nil
}

// itemSeqPrefix 解析 LastRunAt 的键「检测项|凭证|模型」，取出检测项 id
func itemSeqPrefix(key string) (int64, bool) {
	for i := 0; i < len(key); i++ {
		if key[i] < '0' || key[i] > '9' {
			if i == 0 || key[i] != '|' {
				return 0, false
			}
			var id int64
			for j := 0; j < i; j++ {
				id = id*10 + int64(key[j]-'0')
			}
			return id, id > 0
		}
	}
	return 0, false
}
