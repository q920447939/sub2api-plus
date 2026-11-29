package runtime

import (
	"slices"
	"strconv"
	"strings"
)

// Upstream 上游一次失败的原始信息（service 记录上游失败时的字段，原样传进来）
type Upstream struct {
	Status  int    // 上游状态码；0 = 没拿到响应（连不上、读失败）
	Kind    string // http_error / request_error / failover / first_output_timeout / stream_error …
	Scope   string // account / provider / request；provider、request 表示和这个账号无关
	Message string // 上游原话（只在内存里用来认原因，不保存、不展示）；用来把同一个状态码下不同的原因分开（例如 403 余额不足 / 被站点拦截）。可以为空
}

// CauseStuck 「卡住」：上游没有在时限内出字（首字超时）。和其他失败一样计入失败率，不单独触发暂停。
const CauseStuck = "首字超时"

// Attribution 哪些失败算账号的问题：按状态码判断的那一部分规则（管理员可改；零值 = 默认规则）。
//
// 默认：连不上、408 / 504、429、529、5xx、401、402、403 算，其余 4xx 不算。
// 首字超时、流中断永远算；签名 / 超长类和上游标成「和账号无关」的永远不算，这两张名单改不了它们。
type Attribution struct {
	// IgnoreStatuses 这些状态码不算账号的问题（例如上游站点用 403 拦我们的请求、账号本身没问题）；两张名单都写了时以这张为准
	IgnoreStatuses []int `json:"ignore_statuses"`
	// CountStatuses 默认不算、但要算的状态码（例如某个上游用 400 / 404 表示账号不可用）
	CountStatuses []int `json:"count_statuses"`
}

// normalize 只留合法的状态码（100–599），去重排序；空名单也是空数组（前端按数组读）
func (a *Attribution) normalize() {
	a.IgnoreStatuses = cleanStatuses(a.IgnoreStatuses)
	a.CountStatuses = cleanStatuses(a.CountStatuses)
}

func cleanStatuses(in []int) []int {
	out := make([]int, 0, len(in))
	for _, s := range in {
		if s >= 100 && s <= 599 {
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Classify 按默认规则判断，等同于零值的 Attribution
func Classify(u Upstream) (reason string, counts bool) { return Attribution{}.Classify(u) }

// Classify 这次失败算不算账号的问题，以及一句原因。
//
// 只算可以归到账号身上的：连不上、超时、5xx / 529、429、凭证或余额问题、流中断、首字超时。
// 请求本身的问题（其余 4xx、内容超长、签名问题）和上游明确标成「和账号无关」的不算——换哪个账号结果都一样。
func (a Attribution) Classify(u Upstream) (reason string, counts bool) {
	scope := strings.ToLower(strings.TrimSpace(u.Scope))
	if scope == "request" || scope == "provider" {
		return "", false
	}
	kind := strings.ToLower(strings.TrimSpace(u.Kind))
	switch {
	case kind == "first_output_timeout":
		return CauseStuck, true
	case kind == "stream_error", kind == "stream_failed":
		return "流中断", true
	case strings.HasPrefix(kind, "signature"), kind == "prompt_too_long", kind == "budget_constraint_error":
		return "", false
	}
	s := u.Status
	if c := messageCause(u.Message); c != "" && (s == 402 || s == 403 || s >= 500) && !slices.Contains(a.IgnoreStatuses, s) {
		return c, true
	}
	if s > 0 && slices.Contains(a.IgnoreStatuses, s) {
		return "", false
	}
	switch {
	case s == 0:
		return "连不上", true
	case s == 408 || s == 504 || s == 524:
		return CauseTimeout, true
	case s == 429:
		return "限流", true
	case s == 529:
		return CauseOverload, true
	case s == 401:
		return "鉴权失败", true
	case s == 403:
		// 可能是封号，也可能是上游站点的 Cloudflare 拦了我们的请求（1010，账号本身没问题）。网关记录的失败事件里
		// 通常没有响应体，分不出来，所以只写实情；默认计入，确认是站点拦截的可以把 403 写进「不算」的名单。
		return "上游拒绝（403）", true
	case s == 402:
		return "余额不足", true
	case s >= 500:
		return "上游 " + strconv.Itoa(s), true
	}
	if slices.Contains(a.CountStatuses, s) {
		return "上游 " + strconv.Itoa(s), true
	}
	return "", false
}
