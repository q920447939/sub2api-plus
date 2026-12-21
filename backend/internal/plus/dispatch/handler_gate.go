package dispatch

import (
	"time"

	"github.com/gin-gonic/gin"
)

// gate 账号页余额卡：闸门状态 + 配置
func (h *Handler) gate(c *gin.Context) {
	id, idOK := idParam(c, "id")
	if !idOK {
		return
	}
	v, err := h.S.GateStatus(c.Request.Context(), id)
	ok(c, v, err)
}

// gateAck 人工确认已充值 / 已换 Key（默认按配置的小时数，最长 7 天）
func (h *Handler) gateAck(c *gin.Context) {
	id, idOK := idParam(c, "id")
	if !idOK {
		return
	}
	var req struct {
		Hours int `json:"hours"`
	}
	if !bind(c, &req) {
		return
	}
	actor, actorOK := actorOf(c)
	if !actorOK {
		return
	}
	started := time.Now()
	v, err := h.S.GateAck(c.Request.Context(), id, req.Hours, actor)
	outcome := "success"
	if err != nil {
		outcome = "failed"
	}
	h.receipt(c, id, actor, "gate_ack", outcome, started)
	ok(c, v, err)
}

// gateClearAck 取消人工确认
func (h *Handler) gateClearAck(c *gin.Context) {
	id, idOK := idParam(c, "id")
	if !idOK {
		return
	}
	actor, actorOK := actorOf(c)
	if !actorOK {
		return
	}
	started := time.Now()
	v, err := h.S.GateClearAck(c.Request.Context(), id, actor)
	outcome := "success"
	if err != nil {
		outcome = "failed"
	}
	h.receipt(c, id, actor, "gate_clear_ack", outcome, started)
	ok(c, v, err)
}

// gateProbe 立即读取余额并记一条证据
func (h *Handler) gateProbe(c *gin.Context) {
	id, idOK := idParam(c, "id")
	if !idOK {
		return
	}
	actor, valid := actorOf(c)
	if !valid {
		return
	}
	started := time.Now()
	v, b, err := h.S.gateProbeResult(c.Request.Context(), id)
	h.receipt(c, id, actor, "gate_probe", readResult(b, err, started), started)
	ok(c, v, err)
}
