package runtime

import "slices"

// Upstream 上游一次失败的原始信息（service 记录上游失败时的字段，原样传进来）
type Upstream struct {
	Status  int    // 上游状态码；0 = 没拿到响应（连不上、读失败）
	Kind    string // http_error / request_error / failover / first_output_timeout / stream_error …
	Scope   string // account / provider / request；provider、request 表示和这个账号无关
	Message string // 上游原话（只在内存里用来认原因，不保存、不展示）；用来把同一个状态码下不同的原因分开（例如 403 余额不足 / 被站点拦截）。可以为空
	// Code / Type 上游结构化错误码（body 里的 error.code / error.type）。比原话可靠：同一句话各家措辞不同，
	// 而 code 是机器写的。多数上游只给其中一个（OpenAI 给 code，Anthropic 与部分中转给 type），两个都认。
	Code string
	Type string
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

// Classify 按默认规则判断，等同于零值的 Attribution。
// 结果和 Judge(u).Cause / Judge(u).Account 一致。
func Classify(u Upstream) (reason string, counts bool) { return Attribution{}.Classify(u) }

// Classify 这次失败算不算账号的问题，以及一句原因。
// 只算可以归到账号身上的失败（Account=true）；线路级错误（Lane=true）和请求级错误不计入。
// 注意：404 模型不可用属于线路级错误，counts=false，不计入账号健康。
func (a Attribution) Classify(u Upstream) (reason string, counts bool) {
	v := a.Judge(u)
	return v.Cause, v.Account
}
