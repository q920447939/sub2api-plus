package dispatch

// guardOf 账号在页面上要显示的故障保护状态。账号被人工锁定时系统不动它（不暂停、不压份额，恢复期档位也不起作用），
// 这些标签挂在锁定的账号上只会误导，所以不显示；锁定到期后系统状态还在的话，标签自然回来。
func (st *state) guardOf(accountID int64) []GuardTag {
	if _, locked := st.locks[accountID]; locked {
		return nil
	}
	return st.guard[accountID]
}
