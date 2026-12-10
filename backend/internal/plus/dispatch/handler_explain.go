package dispatch

import (
	"strconv"

	"github.com/gin-gonic/gin"
)

// explain GET /explain?account_id=&group_id=&model=：统一解释入口
func (h *Handler) explain(c *gin.Context) {
	accountID, _ := strconv.ParseInt(c.Query("account_id"), 10, 64)
	groupID, _ := strconv.ParseInt(c.Query("group_id"), 10, 64)
	v, err := h.S.Explain(c.Request.Context(), accountID, groupID, c.Query("model"))
	ok(c, v, err)
}

// explainAccount GET /explain/account/:id：这个账号在每个分组的每条线路上为什么接 / 不接
func (h *Handler) explainAccount(c *gin.Context) {
	id, okI := idParam(c, "id")
	if !okI {
		return
	}
	v, err := h.S.Explain(c.Request.Context(), id, 0, c.Query("model"))
	ok(c, v, err)
}

// explainLane GET /explain/lane?group_id=&model=：这条线路上每个账号为什么是这个结果
func (h *Handler) explainLane(c *gin.Context) {
	groupID, _ := strconv.ParseInt(c.Query("group_id"), 10, 64)
	model := c.Query("model")
	if groupID <= 0 || model == "" {
		ok(c, nil, ErrInvalid)
		return
	}
	v, err := h.S.Explain(c.Request.Context(), 0, groupID, model)
	ok(c, v, err)
}
