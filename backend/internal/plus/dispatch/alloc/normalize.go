package alloc

const eps = 1e-12

// normalize 把叠加后的结果归一成份额（写进 Entry.Share），返回线路的整体情况。
//
//  1. 有 Open 的账号：按 Weight × Factor 归一，再按 Cap 注水——超过上限的固定在上限，多出来的按权重分给其余账号，
//     重复到没有超限为止。所有账号都封顶仍凑不满 100% 时按上限的比例放大：线路上只剩受限账号时请求不能无处可去。
//  2. 没有 Open 的：Fallback 的账号一起按 Weight 接（上限不再起作用）。
//  3. 都没有：Dead。
//
// 权重全为 0 时均分。
func normalize(es []Entry) Mode {
	for i := range es {
		es[i].Share = 0
	}
	open := pick(es, Open)
	if len(open) > 0 {
		fill(es, open, func(e *Entry) float64 { return e.Weight * e.Factor }, true)
		return Serving
	}
	fb := pick(es, Fallback)
	if len(fb) > 0 {
		fill(es, fb, func(e *Entry) float64 { return e.Weight }, false)
		return FallbackOnly
	}
	return Dead
}

func pick(es []Entry, g Gate) []int {
	var out []int
	for i := range es {
		if es[i].Supports && es[i].Gate == g {
			out = append(out, i)
		}
	}
	return out
}

func fill(es []Entry, idx []int, weight func(*Entry) float64, capped bool) {
	w := make(map[int]float64, len(idx))
	total := 0.0
	for _, i := range idx {
		v := weight(&es[i])
		if v < 0 {
			v = 0
		}
		w[i] = v
		total += v
	}
	if total <= eps {
		for _, i := range idx {
			w[i] = 1
		}
	}
	if !capped {
		spread(es, idx, w, 1)
		return
	}
	active := append([]int(nil), idx...)
	remaining := 1.0
	for len(active) > 0 {
		sum := 0.0
		for _, i := range active {
			sum += w[i]
		}
		if sum <= eps {
			// 剩下的都是 0 权重：剩余部分在它们之间均分（上限照顾不到了）
			for _, i := range active {
				es[i].Share = remaining / float64(len(active))
			}
			return
		}
		var over, rest []int
		for _, i := range active {
			if remaining*w[i]/sum > es[i].Cap+eps {
				over = append(over, i)
			} else {
				rest = append(rest, i)
			}
		}
		if len(over) == 0 {
			for _, i := range active {
				es[i].Share = remaining * w[i] / sum
			}
			return
		}
		for _, i := range over {
			es[i].Share = es[i].Cap
			remaining -= es[i].Cap
		}
		active = rest
	}
	if remaining > eps {
		// 都封顶了还凑不满：按上限的比例放大
		caps := make(map[int]float64, len(idx))
		for _, i := range idx {
			caps[i] = es[i].Cap
		}
		spread(es, idx, caps, 1)
	}
}

// spread 按 w 把 total 分给 idx（w 全为 0 时均分）
func spread(es []Entry, idx []int, w map[int]float64, total float64) {
	sum := 0.0
	for _, i := range idx {
		sum += w[i]
	}
	for _, i := range idx {
		if sum <= eps {
			es[i].Share = total / float64(len(idx))
		} else {
			es[i].Share = total * w[i] / sum
		}
	}
}
