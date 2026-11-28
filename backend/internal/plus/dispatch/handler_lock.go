package dispatch

import "github.com/gin-gonic/gin"

// lock 人工锁定 24 小时 / 解除
func (h *Handler) lock(c *gin.Context) {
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
	ok(c, gin.H{}, h.S.SetLock(c.Request.Context(), id, req.On, actor))
}
