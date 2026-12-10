package dispatch

import "github.com/gin-gonic/gin"

// 检测健康：队列、计划到期、各检测项最近运行和覆盖
func (h *Handler) detectHealth(c *gin.Context) {
	v, err := h.S.DetectHealth(c.Request.Context())
	ok(c, v, err)
}

// 账号「为什么没有流量」：每条线路现在会不会分到、为什么不会
func (h *Handler) silence(c *gin.Context) {
	id, okI := idParam(c, "id")
	if !okI {
		return
	}
	v, err := h.S.Silence(c.Request.Context(), id)
	ok(c, v, err)
}

// 线路份额历史（自动分配写下的快照）
func (h *Handler) allocHistory(c *gin.Context) {
	gid := qInt(c, "group_id")
	model := c.Query("model")
	hours := int(qInt(c, "hours"))
	v, err := h.S.AllocHistory(c.Request.Context(), gid, model, hours)
	ok(c, v, err)
}
