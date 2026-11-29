package dispatch

import "github.com/gin-gonic/gin"

// allocation 分配表：每条线路上每个账号为什么是这个比例
func (h *Handler) allocation(c *gin.Context) {
	v, err := h.S.Allocation(c.Request.Context())
	ok(c, v, err)
}
