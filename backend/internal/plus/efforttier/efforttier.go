// Package efforttier 按请求的思考等级，把「不带档位的上游模型名」落到上游实际提供的某一档上。
//
// 场景：有的上游把思考等级写进模型名，只提供 xxx-low / xxx-medium / xxx-high，
// 不接受不带档位的 xxx（例如 vm2api 的 ag-claude-opus-5-5-high）。管理员在账号上把
// claude-opus-5-5 映射到 ag-claude-opus-5-5（不带档位），这里再按请求选出具体哪一档。
//
// 生效条件（全部自动判断，不需要额外配置）：
//   - 映射后的模型名本身不在账号已知模型里；
//   - 已知模型里存在「映射后的模型名-档位」这样的变体。
//
// 已知模型由调用方提供（通常是账号白名单 / 映射表的来源模型，即「同步上游模型」拉进来的那些）。
// 档位列表从已知模型里识别，不写死。
//
// 选档规则：
//  1. 请求明确给了思考等级 → 用它；上游没有这一档就取最接近的（距离相同取较高一档）。
//  2. 请求表示关闭思考 → 上游最低一档。
//  3. 老式 budget_tokens → 按预算换算成等级。
//  4. 什么都没给 → 按官方默认值：Opus 5.5 / Haiku 5.5 是 medium，其余是 high。
package efforttier

import (
	"strings"

	"github.com/tidwall/gjson"
)

// Levels 按从低到高排列的思考等级。
var Levels = []string{"minimal", "low", "medium", "high", "xhigh", "max"}

// Off 表示请求关闭了思考。
const Off = "off"

func rank(level string) int {
	for i, l := range Levels {
		if l == level {
			return i
		}
	}
	return -1
}

// normalizeLevel 把各协议里的写法统一成 Levels 里的值；关闭思考返回 Off；认不出返回 ""。
func normalizeLevel(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, "thinking_level_")
	switch s {
	case "":
		return ""
	case "none", "off", "disabled":
		return Off
	case "min", "minimal":
		return "minimal"
	case "low":
		return "low"
	case "med", "medium":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "extra_high", "extra-high":
		return "xhigh"
	case "max":
		return "max"
	}
	return ""
}

// levelFromBudget 把思考预算 token 数换算成等级（与常见网关的换算口径一致）。
func levelFromBudget(budget int64) string {
	switch {
	case budget == 0:
		return Off
	case budget < 0: // Gemini 的 -1 = 动态
		return ""
	case budget <= 1024:
		return "minimal"
	case budget <= 4096:
		return "low"
	case budget <= 12288:
		return "medium"
	case budget <= 24576:
		return "high"
	default:
		return "xhigh"
	}
}

// RequestedLevel 从请求体里读出思考等级。支持 Anthropic、OpenAI（Chat Completions / Responses）、
// Gemini 三种写法。返回 Levels 中的值、Off，或 ""（请求没有表达）。
func RequestedLevel(body []byte) string {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return ""
	}
	// 明确的等级优先
	for _, path := range []string{
		"output_config.effort",                          // Anthropic
		"reasoning_effort",                              // OpenAI Chat Completions
		"reasoning.effort",                              // OpenAI Responses
		"generationConfig.thinkingConfig.thinkingLevel", // Gemini
		"generation_config.thinking_config.thinking_level",
	} {
		if v := gjson.GetBytes(body, path); v.Exists() {
			if lvl := normalizeLevel(v.String()); lvl != "" {
				return lvl
			}
		}
	}
	// Anthropic thinking
	switch strings.ToLower(gjson.GetBytes(body, "thinking.type").String()) {
	case "disabled", "between_tools":
		return Off
	case "enabled":
		if b := gjson.GetBytes(body, "thinking.budget_tokens"); b.Exists() {
			return levelFromBudget(b.Int())
		}
	}
	// Gemini 预算
	for _, path := range []string{
		"generationConfig.thinkingConfig.thinkingBudget",
		"generation_config.thinking_config.thinking_budget",
	} {
		if b := gjson.GetBytes(body, path); b.Exists() {
			return levelFromBudget(b.Int())
		}
	}
	return ""
}

// DefaultLevel 请求没有表达思考等级时，按官方对该模型的默认值。
// Opus 5.5 与 Haiku 5.5 默认 medium，其余现行模型默认 high。
func DefaultLevel(requestedModel string) string {
	m := strings.ToLower(requestedModel)
	if strings.Contains(m, "opus-5-5") || strings.Contains(m, "opus-5.5") ||
		strings.Contains(m, "haiku-5-5") || strings.Contains(m, "haiku-5.5") {
		return "medium"
	}
	return "high"
}

// Variants 在已知模型里找出 base-<等级> 形式的变体，返回 等级 → 实际模型名（保留原大小写）。
func Variants(base string, known []string) map[string]string {
	base = strings.TrimSpace(base)
	if base == "" {
		return nil
	}
	prefix := strings.ToLower(base) + "-"
	out := map[string]string{}
	for _, k := range known {
		lk := strings.ToLower(strings.TrimSpace(k))
		if !strings.HasPrefix(lk, prefix) {
			continue
		}
		if lvl := strings.TrimPrefix(lk, prefix); rank(lvl) >= 0 {
			out[lvl] = strings.TrimSpace(k)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// nearest 在可用等级里找离 want 最近的一档；距离相同取较高一档。
func nearest(want string, variants map[string]string) string {
	wr := rank(want)
	best, bestDist := "", 1<<30
	for _, lvl := range Levels { // 从低到高遍历，`<=` 让距离相同时较高一档胜出
		model, ok := variants[lvl]
		if !ok {
			continue
		}
		d := rank(lvl) - wr
		if d < 0 {
			d = -d
		}
		if d <= bestDist {
			best, bestDist = model, d
		}
	}
	return best
}

func lowest(variants map[string]string) string {
	for _, lvl := range Levels {
		if m, ok := variants[lvl]; ok {
			return m
		}
	}
	return ""
}

// Result 选档结果，供调用方记日志。
type Result struct {
	Model     string // 最终发给上游的模型名
	Changed   bool   // 是否发生了改写
	Requested string // 从请求里读到的等级（"" = 未表达，Off = 关闭）
	Applied   string // 实际采用的等级
}

// Resolve 对映射后的模型名做选档。requestedModel 是客户端请求的模型名（用于官方默认值），
// mapped 是账号映射后的上游模型名，known 是账号已知的模型名，body 是原始请求体。
func Resolve(requestedModel, mapped string, known []string, body []byte) Result {
	res := Result{Model: mapped}
	if strings.TrimSpace(mapped) == "" {
		return res
	}
	for _, k := range known {
		if strings.EqualFold(strings.TrimSpace(k), mapped) {
			return res // 上游本身就提供这个名字，不改
		}
	}
	variants := Variants(mapped, known)
	if len(variants) == 0 {
		return res
	}
	res.Requested = RequestedLevel(body)
	var model string
	switch res.Requested {
	case Off:
		model = lowest(variants)
	case "":
		model = nearest(DefaultLevel(requestedModel), variants)
	default:
		model = nearest(res.Requested, variants)
	}
	if model == "" {
		return res
	}
	for lvl, m := range variants {
		if m == model {
			res.Applied = lvl
		}
	}
	res.Model = model
	res.Changed = model != mapped
	return res
}
