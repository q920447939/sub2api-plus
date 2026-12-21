package dispatch

// TodoItem 待处理事项：一个账号一条，一句结论加一个去处
type TodoItem struct {
	Platform  string   `json:"platform"`
	Level     string   `json:"level"` // bad | warn
	Kind      string   `json:"kind"`  // 标签：具体失败原因 / 成功率偏低 / 反复暂停 / 零权重
	AccountID int64    `json:"account_id"`
	Name      string   `json:"name"`
	GroupID   int64    `json:"group_id,omitempty"` // 线路类待办才有（没有具体账号）
	Model     string   `json:"model,omitempty"`
	Groups    []string `json:"groups"`
	OK        int64    `json:"ok"`
	Fail      int64    `json:"fail"`
	Detail    string   `json:"detail"`
}

// Legacy Go-only projection for the existing read-only consumer. Never used
// for incident evaluation, counters or the dispatch HTTP response.
func (v *Overview) projectLegacy(cat *Catalog) {
	labels := map[string]string{balanceLow: "上游余额不足", keyInvalid: "Key 失效", rateLow: "成功率偏低", laneDead: "线路没有账号可接", detectFail: "检测测不了", detectStale: "没有在检测", zeroWeight: "零权重", repeatPause: "反复暂停"}
	for _, x := range v.Incidents {
		if x.Status == knownStatus {
			v.Snoozed++
			continue
		}
		if !x.needs() {
			continue
		}
		t := TodoItem{Kind: labels[x.Type], Name: x.Key, Level: "warn", Groups: []string{}, Platform: x.Platform, OK: x.Evidence.DayOK, Fail: x.Evidence.DayFail, GroupID: x.Evidence.GroupID, Model: x.Evidence.Model}
		t.Detail = t.Kind
		if x.Priority <= "P1" {
			t.Level = "bad"
		}
		if x.Type == laneDead {
			if g := cat.Groups[t.GroupID]; g != nil {
				t.Name = g.Name + " · " + t.Model
				t.Groups = []string{g.Name}
			}
		} else {
			for _, m := range x.Members {
				if m.ReleasedAt == nil {
					t.AccountID = m.AccountID
					t.Platform = m.Platform
					if a := cat.Accounts[m.AccountID]; a != nil {
						t.Groups = cat.GroupNames(a.Groups)
						if x.Scope != "site" {
							t.Name = a.Name
						}
					}
					break
				}
			}
		}
		v.Todo = append(v.Todo, t)
	}
}
