package dispatch

import "time"

// recentWindow 人工设定刚调整过的时间：规则建立不足这么久，近 24 小时的实际份额里还有调整前的流量
const recentWindow = 24 * time.Hour

// recentRule 这个账号在这条线路上的人工设定是不是刚调整过（先看这个模型自己的设定，再看全部模型的设定）。
// 只看人工设定：切换时按近 7 天占比写的初始基线本来就和实际份额一致，不存在调整前后的差别。
func recentRule(rules []Rule, groupID int64, model string, accountID int64, now time.Time) bool {
	r := exactRule(rules, accountID, groupID, model)
	if r == nil {
		r = exactRule(rules, accountID, groupID, "")
	}
	return r != nil && r.Source == SourceManual && !r.CreatedAt.IsZero() && now.Sub(r.CreatedAt) < recentWindow
}
