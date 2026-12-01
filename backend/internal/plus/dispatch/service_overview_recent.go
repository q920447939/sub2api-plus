package dispatch

import "time"

// recentWindow 人工设定刚调整过的时间：规则建立不足这么久，近 24 小时的实际份额里还有调整前的流量
const recentWindow = 2 * time.Hour // 实际份额看最近（上一个整点起，最长 2 小时）：调整超过 2 小时，实际份额里就没有调整前的流量了

// recentRule 这个账号在这条线路上生效的人工设定是不是刚调整过（和执行层同一个顺序找生效的那条，见 effectiveRule）。
// 只看人工设定：切换时按近 7 天占比写的初始基线本来就和实际份额一致，不存在调整前后的差别。
func recentRule(rules []Rule, groupID int64, model string, accountID int64, now time.Time) bool {
	r := effectiveRule(rules, accountID, groupID, model)
	return r != nil && r.Source == SourceManual && !r.CreatedAt.IsZero() && now.Sub(r.CreatedAt) < recentWindow
}
