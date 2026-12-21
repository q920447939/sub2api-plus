package dispatch

import "time"

// GuardTag 故障保护在这个账号上的状态（只列要人看一眼的）
type GuardTag struct {
	Model   string     `json:"model"`
	Kind    string     `json:"kind"` // avoid 暂停分配中（几分钟就过去）| stalled 恢复期久未升档 | escalate 反复暂停，建议转入受限
	Until   *time.Time `json:"until,omitempty"`
	Tier    int        `json:"tier,omitempty"`
	Tiers   int        `json:"tiers,omitempty"`
	TierCap float64    `json:"tier_cap,omitempty"`
}

// guardTags 故障保护现在的状态，按账号归拢。故障保护关着时没有。
// cat 非 nil 时过滤掉目录里已不存在的（账号×模型），僵尸状态不再上页面。
func (s *Service) guardTags(cat *Catalog) map[int64][]GuardTag {
	out := map[int64][]GuardTag{}
	if s.Guard == nil {
		return out
	}
	if s.Guard.Config().Enabled {
		out = guardTagsOf(s.Guard.Snapshot(), out, cat)
	}
	return out
}

func attend(r *AccountRow, tags []GuardTag) {
	r.Guard = tags
	if tags == nil {
		r.Guard = []GuardTag{}
	}
}
