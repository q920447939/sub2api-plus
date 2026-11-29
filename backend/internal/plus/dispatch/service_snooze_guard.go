package dispatch

import "github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"

// guardTagsOf 把故障保护的实时状态整理成账号上要人看一眼的标签（纯函数，便于单测）。
// 新接入放量里的「久未升档」只是流量少、成功次数攒得慢，不是故障：不出标签、不算需要处理；
// 故障后的恢复期久未升档照旧提示。
func guardTagsOf(snap []runtime.Status, out map[int64][]GuardTag) map[int64][]GuardTag {
	for _, x := range snap {
		if x.EscalatedAt != nil {
			out[x.AccountID] = append(out[x.AccountID], GuardTag{Model: x.Model, Kind: "escalate", Until: x.EscalatedAt})
		}
		if x.AvoidUntil != nil {
			out[x.AccountID] = append(out[x.AccountID], GuardTag{Model: x.Model, Kind: "avoid", Until: x.AvoidUntil})
		}
		if x.Ramping && x.Stalled && !x.Fresh {
			out[x.AccountID] = append(out[x.AccountID], GuardTag{Model: x.Model, Kind: "stalled", Tier: x.Tier, Tiers: x.Tiers, TierCap: x.TierCap})
		}
	}
	return out
}
