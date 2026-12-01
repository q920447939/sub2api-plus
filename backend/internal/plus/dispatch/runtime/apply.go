package runtime

import (
	"fmt"
	"sort"

	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
)

// cand 线路上一个参与分配的账号
type cand struct {
	i      int     // 在 es 里的位置
	w      float64 // 人工基准权重 × 之前各层的折扣
	base   float64 // 去掉被暂停的账号以后，只按 w 算出来的份额
	v      view
	locked bool
	probe  float64 // 放量保底：这条线路上「每小时 ProbePerHour 次」折成的份额
}

// Name 层名
func (g *Guard) Name() string { return "故障保护" }

// Apply 压低出问题的账号的份额上限，几乎全挂的暂停分配。规则见包说明；只往下压，不会超过人工基准。
// 锁定的账号由 alloc 的 guard 挡住，这里不用管。
func (g *Guard) Apply(l alloc.Lane, es []alloc.Entry, n *alloc.Notes) {
	cfg := g.Config()
	model := normModel(l.Model)
	if !cfg.Enabled || model == "" {
		return
	}
	cs := g.candidates(model, es, cfg)
	if len(cs) < 2 || !hasTrouble(cs) {
		return
	}
	probe := g.probeShare(l, cfg)
	for k := range cs {
		cs[k].probe = probe
	}

	// 1. 谁暂停分配：至少保留 KeepHealthy 个账号，不够时把失败率最低的几个放回来（只压低份额上限，不暂停）
	var paused []int
	for k := range cs {
		if cs[k].v.avoiding && !cs[k].locked {
			paused = append(paused, k)
		}
	}
	blocked := make([]bool, len(cs))
	if healthy := len(cs) - len(paused); healthy > 0 {
		sort.SliceStable(paused, func(a, b int) bool { return cs[paused[a]].v.rate < cs[paused[b]].v.rate })
		for j, k := range paused {
			blocked[k] = j >= cfg.KeepHealthy-healthy
		}
	}
	setBase(cs, blocked)

	// 2. 其余账号：和同线路其他账号的失败率比，决定份额上限
	rates := make([]float64, 0, len(cs))
	for k, c := range cs {
		if !blocked[k] && !c.v.avoiding && c.v.attempts >= cfg.MinSamples {
			rates = append(rates, c.v.rate)
		}
	}
	sort.Float64s(rates)
	caps := make([]float64, len(cs)) // 1 = 不压
	notes := make([]string, len(cs))
	for k := range cs {
		switch {
		case blocked[k]:
			caps[k] = 1
			notes[k] = fmt.Sprintf("近期故障集中，暂停分配至 %s", cs[k].v.until.Local().Format("15:04:05"))
		case cs[k].locked:
			caps[k] = 1
		default:
			caps[k], notes[k] = judge(cs[k], cfg, rates)
		}
	}

	// 3. 线路上所有账号都有问题：谁都不比别人差，不调整，保持人工基准
	free := 0
	for k, c := range cs {
		if !blocked[k] && caps[k] >= c.base {
			free++
		}
	}
	if free == 0 {
		for k := range cs {
			if notes[k] != "" {
				n.Add(cs[k].i, "线路上所有账号都有问题，不调整，保持人工基准")
			}
		}
		return
	}

	for k, c := range cs {
		switch {
		case blocked[k]:
			es[c.i].Gate = alloc.Block
		case caps[k] < c.base:
			es[c.i].Cap = min(es[c.i].Cap, caps[k])
		}
		if notes[k] != "" {
			n.Add(c.i, notes[k])
		}
	}
}

var _ alloc.Layer = (*Guard)(nil)

// candidates 线路上参与分配的账号（支持这个模型、闸门是开的），带上各自的运行时状态
func (g *Guard) candidates(model string, es []alloc.Entry, cfg Config) []cand {
	now := g.now()
	out := make([]cand, 0, len(es))
	for i := range es {
		e := &es[i]
		if !e.Supports || e.Gate != alloc.Open {
			continue
		}
		c := cand{i: i, w: e.Weight * e.Factor, locked: e.Locked}
		newcomer := g.isNewcomer(e.AccountID, model) // 最近没验证过：第一次出现在线路上就建状态，从最低一档开始放量
		if s := g.get(e.AccountID, model, newcomer); s != nil {
			s.mu.Lock()
			switch {
			case newcomer && !s.welcomed:
				s.welcomed, s.fresh = true, true
				s.startRamp(cfg, now)
				if s.lastSeen.IsZero() {
					// 还没真收到请求：从开始放量算起。不记的话页面写成「公元 1 年」，后台清理还会把它当成 7 天没动静删掉、下一分钟重建，放量永远从头来
					s.lastSeen = now
				}
			case !newcomer && s.welcomed && !s.ramping:
				// 放量走完、也有了成功记录：清掉标记，以后很久没流量再回来时重新验证。
				// 放量途中有了第一次成功不会提前结束放量——每一档照样要攒够成功次数
				s.welcomed = false
			}
			c.v = s.view(cfg, now)
			s.mu.Unlock()
		}
		out = append(out, c)
	}
	return out
}

// hasTrouble 线路上有没有谁在暂停、恢复期或者窗口里有过失败；没有就什么都不用做（热路径上的快速返回）
func hasTrouble(cs []cand) bool {
	for _, c := range cs {
		if c.v.avoiding || c.v.ramping || c.v.failures > 0 {
			return true
		}
	}
	return false
}

// setBase 算基准份额：只按 w、去掉 skip 里的账号
func setBase(cs []cand, skip []bool) {
	total, k := 0.0, 0
	for j := range cs {
		if !skip[j] {
			total += cs[j].w
			k++
		}
	}
	for j := range cs {
		switch {
		case skip[j]:
			cs[j].base = 0
		case total > 0:
			cs[j].base = cs[j].w / total
		default:
			cs[j].base = 1 / float64(k)
		}
	}
}

// judge 一个账号的份额上限（1 = 不压）和原因。上限不会低于 min(基准份额, MinShare)，也不会高于基准份额。
func judge(c cand, cfg Config, rates []float64) (float64, string) {
	floor := min(c.base, cfg.MinShare)
	capv, why := 1.0, ""
	limit := func(cp float64, reason string) {
		if cp < capv && cp < c.base {
			capv, why = cp, reason
		}
	}
	if c.v.avoiding { // 被「至少保留」放回来的：不暂停，只压到最低
		limit(floor, fmt.Sprintf("近期故障集中，但线路上正常的账号不够，不暂停分配，分配上限降至 %.1f%%", floor*100))
		return capv, why
	}
	if c.v.ramping {
		cp := max(c.v.tierCap, floor, min(c.base, c.probe)) // 小流量线路：最低一档也保证每小时有几次真实请求，攒得够证据
		if c.v.fresh {
			limit(cp, fmt.Sprintf(NewcomerNote+"第 %d/%d 档，分配上限 %.1f%%（攒够成功次数自动升档）", c.v.tier, c.v.tiers, cp*100))
		} else {
			limit(cp, fmt.Sprintf("恢复期第 %d/%d 档，分配上限 %.1f%%", c.v.tier, c.v.tiers, cp*100))
		}
	}
	if c.v.attempts >= cfg.MinSamples {
		if ex := c.v.rate - medianWithout(rates, sort.SearchFloat64s(rates, c.v.rate)); ex >= cfg.DeadZone {
			cp := max(c.base*(1-ex), floor)
			limit(cp, fmt.Sprintf("最近 %s的失败率 %.0f%%，比同线路其他账号高 %.0f 个百分点，分配上限降至 %.1f%%", lookText(c.v.span, cfg.WindowSeconds), c.v.rate*100, ex*100, cp*100))
		}
	}
	return capv, why
}

// medianWithout 升序数组去掉 pos 位置的元素以后的中位数（没有其他元素时为 0）
func medianWithout(sorted []float64, pos int) float64 {
	m := len(sorted) - 1
	if m <= 0 {
		return 0
	}
	at := func(k int) float64 {
		if k >= pos {
			return sorted[k+1]
		}
		return sorted[k]
	}
	if m%2 == 1 {
		return at(m / 2)
	}
	return (at(m/2-1) + at(m/2)) / 2
}
