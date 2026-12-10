// Package alloc — [plus] 线路分配：一条线路（分组 × 模型）上每个账号接多少。
//
// 只有这里决定比例。执行层（hook）、调权弹层的「现在 → 预计」、调整记录、账号页用的都是同一个 Policy.Plan。
//
// 一个账号在线路上的结果由若干层按固定顺序叠加出来（产品规则见 docs-fork/dispatch-spec.md）：
//
//	基准层（人 / 自动）：Weight —— 分组里几个账号之间怎么分；零权重 / 全停；锁定
//	系统层（按序）：     Factor（折扣，相乘）、Cap（份额上限，取小）、Gate（闸门，往严里改）
//	                     现在只有：线路冷却 → 余额 / Key 闸门 → 故障保护
//	                     生命周期阶段、资格、系统调整没有实现（资格已决定不做，见 spec 第 9 节）
//	归一：              按 Weight × Factor 归一成份额，再按 Cap 注水
//
// 「系统可以比人更保守，不能比人更激进」由 Policy 在结构上保证：系统层改不了 Weight，Factor / Cap 只降不升，
// Gate 只严不松。锁定的账号只豁免「质量 / 故障」类的层，余额 / Key 这类可用性判定照样生效（见 guard）。
//
// 不依赖数据库和 service 包，热路径上不分配解释信息（Notes 为 nil）。
package alloc

import "math"

// Gate 闸门
type Gate uint8

const (
	// Open 正常参与分配
	Open Gate = iota
	// Fallback 零权重：不分份额，留在名单最后；线路上没有 Open 的账号时由它们承接
	Fallback
	// Block 不接（一起停掉、避开中）
	Block
)

func (g Gate) String() string {
	switch g {
	case Open:
		return "open"
	case Fallback:
		return "fallback"
	default:
		return "block"
	}
}

// Lane 线路
type Lane struct {
	GroupID int64
	Model   string // 客户端请求的模型；空 = 不知道模型
}

// Candidate 线路上的一个候选
type Candidate struct {
	AccountID int64
	Supports  bool // 支不支持这次请求的模型（不支持的不参与分配，原样留给上游过滤）
}

// Entry 一个候选在叠加过程中的状态，Share 是归一后的结果
type Entry struct {
	AccountID int64
	Supports  bool
	Weight    float64 // 基准权重（只有基准层能设）
	Factor    float64 // 折扣 0–1，各系统层相乘
	Cap       float64 // 份额上限 0–1，各系统层取小；1 = 不限
	Gate      Gate
	Locked    bool    // 人工锁定：质量 / 故障类的系统层不起作用；可用性（余额 / Key）照样生效
	Share     float64 // 归一后的份额 0–1
	Trace     []Step  // 只在解释模式下有
}

// Step 解释：哪一层做了什么
type Step struct {
	Layer string `json:"layer"`
	Note  string `json:"note"`
}

// Layer 一层。Apply 原地修改 es；n 为 nil 时不记解释。
type Layer interface {
	Name() string
	Apply(l Lane, es []Entry, n *Notes)
}

// Mode 线路的整体情况
type Mode uint8

const (
	// Serving 有正常参与分配的账号
	Serving Mode = iota
	// FallbackOnly 只剩零权重的账号在接
	FallbackOnly
	// Dead 没有账号能接（都被一起停掉或避开）
	Dead
)

// Plan 一条线路的分配结果
type Plan struct {
	Lane    Lane
	Entries []Entry
	Mode    Mode
}

// Share 某个账号的份额（不在线路上为 0）
func (p *Plan) Share(accountID int64) float64 {
	for i := range p.Entries {
		if p.Entries[i].AccountID == accountID {
			return p.Entries[i].Share
		}
	}
	return 0
}

// Policy 分层叠加
type Policy struct {
	Base   Layer   // 人设的基准；nil = 均分
	System []Layer // 按顺序叠加的系统层
}

// Plan 算一条线路。explain = true 时每个 Entry 带 Trace（页面用；热路径传 false）。
func (p *Policy) Plan(l Lane, cands []Candidate, explain bool) Plan {
	es := make([]Entry, len(cands))
	for i, c := range cands {
		es[i] = Entry{AccountID: c.AccountID, Supports: c.Supports, Weight: 1, Factor: 1, Cap: 1}
	}
	var n *Notes
	if explain {
		n = &Notes{}
	}
	if p != nil && p.Base != nil {
		p.Base.Apply(l, es, n)
		n.layer(p.Base.Name())
	}
	if p != nil && len(p.System) > 0 {
		prev := make([]Entry, len(es))
		for _, layer := range p.System {
			copy(prev, es)
			layer.Apply(l, es, n)
			guard(prev, es)
			n.layer(layer.Name())
		}
	}
	mode := normalize(es)
	if n != nil {
		for i := range es {
			es[i].Trace = n.steps[i]
		}
	}
	return Plan{Lane: l, Entries: es, Mode: mode}
}

// Clamp 把系统层的改动限制在「更保守」的方向（组合层内部逐层钳制时用，语义同 Policy.Plan）
func Clamp(prev, es []Entry) { guard(prev, es) }

// guard 把系统层的改动限制在「更保守」的方向。
//
// 人工锁定的账号：质量 / 故障类（Factor、Cap）冻结在人工基准，但可用性（Gate）照常生效——
// 余额用完、Key 失效是硬门槛，锁定了也必须停分配（docs-fork/dispatch-spec.md 第 8 节）。
func guard(prev, es []Entry) {
	for i := range es {
		p := prev[i]
		e := &es[i]
		e.AccountID, e.Supports, e.Weight, e.Locked, e.Share = p.AccountID, p.Supports, p.Weight, p.Locked, p.Share
		if p.Locked {
			e.Factor, e.Cap = p.Factor, p.Cap
		} else {
			e.Factor = math.Min(clamp01(e.Factor), p.Factor)
			e.Cap = math.Min(clamp01(e.Cap), p.Cap)
		}
		if e.Gate < p.Gate {
			e.Gate = p.Gate
		}
	}
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// Notes 解释收集器；nil 安全，热路径传 nil
type Notes struct {
	steps   map[int][]Step
	pending map[int][]string
}

// Add 给第 i 个候选记一句
func (n *Notes) Add(i int, note string) {
	if n == nil {
		return
	}
	if n.pending == nil {
		n.pending = map[int][]string{}
	}
	n.pending[i] = append(n.pending[i], note)
}

// Layer 把刚才这一层记的话归到这一层名下（端到端策略注册表把内部各层分开记时用）
func (n *Notes) Layer(name string) { n.layer(name) }

// layer 把刚才这一层记的话归到这一层名下
func (n *Notes) layer(name string) {
	if n == nil || len(n.pending) == 0 {
		return
	}
	if n.steps == nil {
		n.steps = map[int][]Step{}
	}
	for i, notes := range n.pending {
		for _, s := range notes {
			n.steps[i] = append(n.steps[i], Step{Layer: name, Note: s})
		}
	}
	n.pending = nil
}
