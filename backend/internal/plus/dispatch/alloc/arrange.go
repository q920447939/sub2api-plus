package alloc

import (
	"math"
	"sort"
)

// Arrangement 这一次请求的候选顺序，和 Plan.Entries 一一对应。
//
//	Keep[i] = 是否留在名单里
//	Rank[i] = 顺序，从 1 开始，越小越先（执行层把它写成名单副本的 Priority）
type Arrangement struct {
	Keep []bool
	Rank []int
}

// Arrange 按份额做一次加权随机排列（Efraimidis–Spirakis：每个账号取 log(u)/份额，从大到小）。
// 排第一的概率等于份额；第一个接不了时，第二个在剩下的账号里同样按份额——这正是「满了立即按比例换下一个」。
//
// 名单只去掉不该接的：Block（全停、故障保护暂停分配）。零权重的账号（Fallback）不分份额，但留在名单最后：
// 前面的账号都失败、被排除或被网关熔断拦住时，请求还能换到它。不支持这个模型的原样留着排在最后（上游自己会过滤），
// 这样上游的粘性层、重试排除名单、并发满跳过都照常工作，不需要认老会话和重试。
func (p *Plan) Arrange(rnd func() float64) Arrangement {
	n := len(p.Entries)
	a := Arrangement{Keep: make([]bool, n), Rank: make([]int, n)}
	type keyed struct {
		i   int
		key float64
	}
	ranked := make([]keyed, 0, n)
	for i := range p.Entries {
		e := &p.Entries[i]
		if !e.Supports {
			a.Keep[i] = true
			continue
		}
		if p.Mode == Serving && e.Gate == Fallback {
			a.Keep[i] = true // 零权重：留在名单里，不参与排序，下面统一排在最后
			continue
		}
		in := (p.Mode == Serving && e.Gate == Open) || (p.Mode == FallbackOnly && e.Gate == Fallback)
		if !in {
			continue
		}
		a.Keep[i] = true
		key := math.Inf(-1)
		if e.Share > 0 {
			u := 1 - rnd() // (0, 1]
			key = math.Log(u) / e.Share
		}
		ranked = append(ranked, keyed{i, key})
	}
	sort.SliceStable(ranked, func(x, y int) bool { return ranked[x].key > ranked[y].key })
	for r, k := range ranked {
		a.Rank[k.i] = r + 1
	}
	last := len(ranked) + 1
	for i := range p.Entries {
		if a.Keep[i] && a.Rank[i] == 0 {
			a.Rank[i] = last
		}
	}
	return a
}
