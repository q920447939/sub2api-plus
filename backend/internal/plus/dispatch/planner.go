package dispatch

import (
	"context"
	"sort"
)

// CoverRow 计划落到的一个 账号 × 模型（或者测不了的原因）
type CoverRow struct {
	AccountID int64  `json:"account_id"`
	Model     string `json:"model"`
	OK        bool   `json:"ok"`
	Why       string `json:"why,omitempty"`
	SameAs    int64  `json:"same_as,omitempty"` // 和哪个账号凭证相同（只测那一个，结果共用）
	credKey   string
}

// Planner 计划覆盖：
//   - 只测调度开着的账号（调度已关闭的不测；被调度台暂停 / 调低权重的照常测）
//   - 只测账号自己提供的模型
//   - 计划指定了账号就只测这些账号
//   - 同一个凭证（地址 + Key）挂在多个账号上只测一次，结果共用
//
// 所有账号按计划频率一视同仁地测，不区分有没有流量。
type Planner struct {
	Registry *Registry
}

// Cover 计划覆盖哪些 账号 × 模型
func (p Planner) Cover(ctx context.Context, plan Plan, item Item, cat *Catalog) []CoverRow {
	det, _ := p.Registry.Get(item.Type)
	only := map[int64]bool{}
	for _, id := range plan.AccountIDs {
		only[id] = true
	}
	var ids []int64
	for id, a := range cat.Accounts {
		if a.Platform == plan.Platform && (len(only) == 0 || only[id]) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	tested := map[string]int64{}
	var out []CoverRow
	for _, id := range ids {
		a := cat.Accounts[id]
		for _, m := range plan.Models {
			row := CoverRow{AccountID: id, Model: m, credKey: a.CredKey}
			switch {
			case !a.Serving():
				if len(only) == 0 {
					continue // 没指定账号时，调度已关闭的不列出来
				}
				row.Why = "调度已关闭"
			case !a.Supports(m):
				if len(only) == 0 {
					continue
				}
				row.Why = "账号没有这个模型"
			case !a.Direct:
				row.Why = a.DirectWhy
			case det == nil:
				row.Why = "检测项类型已不支持"
			default:
				var ok bool
				var why string
				if is, has := det.(ItemSupporter); has {
					ok, why = is.SupportsItem(ctx, item, plan.Platform, m)
				} else {
					ok, why = det.Supports(ctx, plan.Platform, m)
				}
				if !ok {
					row.Why = why
					break
				}
				row.OK = true
				if rep, dup := tested[a.CredKey+"|"+m]; dup {
					row.SameAs = rep
				} else {
					tested[a.CredKey+"|"+m] = id
				}
			}
			out = append(out, row)
		}
	}
	return out
}

type pairKey struct {
	Account int64
	Model   string
}

// Due 这一轮实际要发请求的：每个凭证只测一次
func (p Planner) Due(ctx context.Context, plan Plan, item Item, cat *Catalog) []CoverRow {
	var out []CoverRow
	for _, r := range p.Cover(ctx, plan, item, cat) {
		if r.OK && r.SameAs == 0 {
			out = append(out, r)
		}
	}
	return out
}
