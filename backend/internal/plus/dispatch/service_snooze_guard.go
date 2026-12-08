package dispatch

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/runtime"
)

// guardTagsOf 把故障保护的实时状态整理成账号上要人看一眼的标签（纯函数，便于单测）。
// 新接入放量里的「久未升档」只是流量少、成功次数攒得慢，不是故障：不出标签、不算需要处理；
// 故障后的恢复期久未升档照旧提示。
//
// cat 非 nil 时会过滤掉目录里已经不存在的 (账号×模型)——账号已删除、或模型已从账号映射里移除——
// 避免「僵尸状态」（例如运营删了模型映射却还显示「恢复期久未升档」）。
func guardTagsOf(snap []runtime.Status, out map[int64][]GuardTag, cat *Catalog) map[int64][]GuardTag {
	for _, x := range snap {
		if cat != nil && !laneExistsInCatalog(cat, x.AccountID, x.Model) {
			continue // 目录里已不存在，跳过；guard 内存状态等 staleAfter 自然老化
		}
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

// laneExistsInCatalog 检查 (accountID, model) 在当前目录中是否有效。
// model 为空串时表示账号整体（guard 对整个账号记的状态），只检查账号是否存在。
// 账号有模型映射时，只有映射里存在的模型才算有效；没配映射时，任意模型都有效。
//
// 必须复用网关选号的同一个判断（CatAccount.Supports）：模型映射支持通配符（claude-*）、
// [1m] 后缀归一化、OpenAI 透传账号忽略残留映射，字面相等比对会把这些账号的状态每 60 秒清一次。
// guard 内部存的是 normModel（小写），映射键可能带大写，所以再按小写比一遍兜底。
func laneExistsInCatalog(cat *Catalog, accountID int64, model string) bool {
	a := cat.Accounts[accountID]
	if a == nil {
		return false
	}
	if model == "" {
		return true
	}
	if len(a.Models) == 0 {
		return true
	}
	if a.Supports(model) || a.Supports(normModel(model)) {
		return true
	}
	lower := strings.ToLower(model)
	for _, m := range a.Models {
		if strings.ToLower(m) == lower {
			return true
		}
	}
	return false
}

// normModel 和 runtime.normModel 一致（这里不 import runtime 只为一行小写，避免环形依赖）
func normModel(m string) string { return strings.ToLower(strings.TrimSpace(m)) }
