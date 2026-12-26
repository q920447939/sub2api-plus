package dispatch

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
)

func (h *Handler) incidents(c *gin.Context) {
	if _, ok := actorOf(c); !ok {
		return
	}
	if scopedDispatch(c) {
		page, err := NewRepository(h.S.DB).incidentSnapshots(c.Request.Context(), qInt(c, "account_id"), qInt(c, "before"), c.Query("view") == "history", c.Query("platform"))
		if err != nil {
			fail(c, err)
			return
		}
		items := projectIncidentsWithCatalog(page.Items, h.S.cachedMonitorCatalog())
		if c.Query("paged") == "1" {
			ok(c, gin.H{"items": items, "has_more": page.HasMore}, nil)
		} else {
			ok(c, items, nil)
		}
		return
	}
	page, err := NewRepository(h.S.DB).incidentPage(c.Request.Context(), qInt(c, "account_id"), qInt(c, "before"), c.Query("view") == "history", c.Query("platform"))
	if c.Query("paged") == "1" {
		ok(c, page, err)
		return
	}
	ok(c, page.Items, err)
}

func (h *Handler) incident(c *gin.Context) {
	if _, ok := actorOf(c); !ok {
		return
	}
	id, valid := idParam(c, "id")
	if !valid {
		return
	}
	d, err := NewRepository(h.S.DB).incidentDetail(c.Request.Context(), id, qInt(c, "before"))
	ok(c, d, err)
}

func (h *Handler) incidentAction(c *gin.Context) {
	actor, valid := actorOf(c)
	if !valid {
		return
	}
	id, valid := idParam(c, "id")
	if !valid {
		return
	}
	var cmd incidentCommand
	if !bind(c, &cmd) {
		return
	}
	x, err := NewRepository(h.S.DB).actIncident(c.Request.Context(), id, cmd, actor.ID)
	if errors.Is(err, ErrVersionMismatch) || errors.Is(err, ErrConflict) {
		response.Error(c, 409, "事项已更新或已关闭，请刷新后核对最新状态再操作")
		return
	}
	ok(c, x, err)
}

// Account commands have already executed: never return an audit-write
// error as a retryable command failure or repeat an external read.
func (h *Handler) receipt(c *gin.Context, id int64, actor Actor, action, result string, started time.Time) {
	if h.S.DB == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 3*time.Second)
	defer cancel()
	if err := NewRepository(h.S.DB).noteAccountAt(ctx, id, actor.ID, action+"_"+result, started); err != nil {
		log.Printf("[dispatch.incidents] receipt account=%d actor=%d action=%s result=%s: %v", id, actor.ID, action, result, err)
	}
}

func readResult(v BillingSummary, err error, started time.Time) string {
	if err != nil {
		return "failed"
	}
	if v.ReadResult != "" {
		return v.ReadResult
	}
	if v.At == nil || v.At.Before(started.Truncate(time.Microsecond)) {
		return "accepted"
	}
	switch v.Status {
	case BillingOK:
		return "success"
	case BillingSkipped:
		return "skipped"
	default:
		return "failed"
	}
}
