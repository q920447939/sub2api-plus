// plus_effort_tier.go — [plus] 按思考等级选上游档位（实现在 plus/efforttier）。
//
// 上游映射完成后调一次 plusEffortTierModel：映射结果是「不带档位的名字」、且账号已知模型里
// 有它的档位变体（xxx-low / xxx-medium / xxx-high）时，按请求的思考等级换成具体某一档。
// 其余情况原样返回，行为和上游完全一致。
//
// 接入点（各一行，标 [plus]）：gateway_forward.go（透传 + 主路径）、
// gateway_forward_as_chat_completions.go、gateway_forward_as_responses.go。
package service

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/plus/efforttier"
)

// plusEffortTierModel 返回最终发给上游的模型名。requestedModel 是客户端请求的模型名，
// mapped 是账号映射后的名字，body 是客户端原始请求体（任意协议）。
func plusEffortTierModel(account *Account, requestedModel string, body []byte, mapped string) string {
	if account == nil || account.Type != AccountTypeAPIKey || strings.TrimSpace(mapped) == "" {
		return mapped
	}
	mapping := account.GetModelMapping()
	if len(mapping) == 0 {
		return mapped
	}
	// 已知模型 = 映射表的来源模型（白名单 + 映射的左边，「同步上游模型」拉进来的都在这里）。
	// 映射的目标（右边）不算：claude-opus-5-5 → ag-claude-opus-5-5 里的右边正是要选档的名字。
	known := make([]string, 0, len(mapping))
	for from := range mapping {
		if !strings.Contains(from, "*") {
			known = append(known, from)
		}
	}
	res := efforttier.Resolve(requestedModel, mapped, known, body)
	if res.Changed {
		requested := res.Requested
		if requested == "" {
			requested = "default"
		}
		logger.LegacyPrintf("service.gateway", "[plus] effort tier: %s -> %s (requested=%s applied=%s account=%s)",
			mapped, res.Model, requested, res.Applied, account.Name)
	}
	return res.Model
}
