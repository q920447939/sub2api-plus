package dispatch

import "github.com/gin-gonic/gin"

// billing 一个账号的上游余额和实际倍率
func (h *Handler) billing(c *gin.Context) {
	id, idOK := idParam(c, "id")
	if !idOK {
		return
	}
	if h.S.Billing == nil {
		ok(c, BillingSummary{AccountID: id}, nil)
		return
	}
	v, err := h.S.Billing.Summary(c.Request.Context(), id)
	ok(c, v, err)
}

// billingRead 「立即读取」：用账号自己的 Key 只读读一次它的上游（一分钟内读过就直接给结果）
func (h *Handler) billingRead(c *gin.Context) {
	id, idOK := idParam(c, "id")
	if !idOK {
		return
	}
	if h.S.Billing == nil {
		ok(c, BillingSummary{AccountID: id}, nil)
		return
	}
	v, err := h.S.Billing.ReadNow(c.Request.Context(), id)
	ok(c, v, err)
}
