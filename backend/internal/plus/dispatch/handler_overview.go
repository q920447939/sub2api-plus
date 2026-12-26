package dispatch

import "github.com/gin-gonic/gin"

func windowParam(c *gin.Context) int {
	switch c.Query("window") {
	case "300":
		return 300
	case "3600":
		return 3600
	case "86400":
		return 86400
	default:
		return 900
	}
}

// 调度总览：平台 → 分组 → 待处理事项（分组页的线路明细在 overviewGroup）
func (h *Handler) overview(c *gin.Context) {
	if scopedDispatch(c) {
		v, err := h.S.scopedOverview(c.Request.Context(), windowParam(c))
		ok(c, v, err)
		return
	}
	v, err := h.S.Overview(c.Request.Context(), windowParam(c))
	ok(c, v, err)
}

// 分组页：这个分组里每个账号承接多少，以及每条线路上各账号的目标份额 / 实际份额 / 份额偏差
func (h *Handler) overviewGroup(c *gin.Context) {
	id, okI := idParam(c, "id")
	if !okI {
		return
	}
	v, err := h.S.GroupDetail(c.Request.Context(), id, windowParam(c))
	ok(c, v, err)
}
