// Package channelstatus — [plus] 默认评分策略：错误率 + TTFT P50 加权平均；缺失的维度按权重重新归一化。
// 缓存命中率不参与：它取决于用户的使用方式（是否复用上下文等），不反映渠道是否可用。
package channelstatus

// DefaultScorer 是 Scorer 的默认实现，无状态，可并发使用
type DefaultScorer struct{}

func (DefaultScorer) Score(s Signal, r Rules) *float64 {
	if s.Requests < r.MinSample || s.Requests <= 0 {
		return nil
	}
	var weightSum, scoreSum float64
	add := func(score, weight float64) {
		weightSum += weight
		scoreSum += weight * score
	}

	errRate := float64(s.Errors) / float64(s.Requests)
	add(errorRateScore(errRate, r.CriticalErrorRate), r.ErrorWeight)

	ttftApplied := false
	if s.TTFTP50Ms != nil && s.TTFTSamples >= r.MinSample && r.TTFTWeight > 0 {
		add(ttftScore(float64(*s.TTFTP50Ms), float64(r.TargetTTFTMs), float64(r.CriticalTTFTMs)), r.TTFTWeight)
		ttftApplied = true
	}
	if weightSum <= 0 {
		return nil
	}
	v := scoreSum / weightSum

	// R3-2: 低错误率 (< warning_error_rate) 下的深度思考模型保护：
	// 仅当理想 TTFT (100 分) 下本应处于正常区 (vBest >= UpMin)、但当前慢 TTFT 把总分拉破 UpMin 时才托底至 UpMin，
	// 避免在自定义高 warning_error_rate 下把错误率本身已不达标的分组抬回正常。
	vBest := (r.ErrorWeight*errorRateScore(errRate, r.CriticalErrorRate) + r.TTFTWeight*100) / weightSum
	if ttftApplied && r.ErrorWeight > 0 && r.WarningErrorRate > 0 && errRate < r.WarningErrorRate && vBest >= r.UpMin && v < r.UpMin {
		v = r.UpMin
	}

	// R3-4: 接入 warning_error_rate：错误率达到告警线时不得维持绿灯正常 (>= UpMin)。
	if r.ErrorWeight > 0 && r.WarningErrorRate > 0 && errRate >= r.WarningErrorRate && v >= r.UpMin {
		capScore := r.UpMin - 1
		if capScore < r.WarnMin {
			capScore = (r.UpMin + r.WarnMin) / 2
		}
		v = capScore
	}
	return &v
}

// errorRateScore：0% 得 100，达到严重阈值得 0，中间线性
func errorRateScore(rate, critical float64) float64 {
	if critical <= 0 {
		critical = 0.05
	}
	if rate <= 0 {
		return 100
	}
	if rate >= critical {
		return 0
	}
	return 100 * (1 - rate/critical)
}

// ttftScore：不高于目标得 100，不低于严重阈值得 0，中间线性
func ttftScore(p50, target, critical float64) float64 {
	if p50 <= target {
		return 100
	}
	if p50 >= critical {
		return 0
	}
	return 100 * (1 - (p50-target)/(critical-target))
}
