package dispatch

import "github.com/gin-gonic/gin"

// snooze 「已知，24 小时内不提醒」/ 取消
func (h *Handler) snooze(c *gin.Context) {
	id, idOK := idParam(c, "id")
	if !idOK {
		return
	}
	var req struct {
		On bool `json:"on"`
	}
	if !bind(c, &req) {
		return
	}
	actor, actorOK := actorOf(c)
	if !actorOK {
		return
	}
	ok(c, gin.H{}, h.S.SetSnooze(c.Request.Context(), id, req.On, actor))
}
