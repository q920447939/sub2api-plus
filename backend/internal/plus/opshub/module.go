package opshub

import (
	"context"
	"database/sql"
	"log"
	"net"
	"os"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type dispatchBillingAdapter struct {
	svc *dispatch.BillingService
}

func (a dispatchBillingAdapter) Summaries(ctx context.Context) (map[int64]dispatch.BillingSummary, error) {
	if a.svc == nil {
		return nil, nil
	}
	return a.svc.Summaries(ctx)
}

func (a dispatchBillingAdapter) AccountRatesAll(ctx context.Context) (map[int64]dispatch.AccountRatePair, error) {
	if a.svc == nil || a.svc.Store == nil {
		return nil, nil
	}
	if batch, ok := a.svc.Store.(dispatch.BatchAccountRatesStore); ok {
		return batch.AccountRatesAll(ctx)
	}
	return map[int64]dispatch.AccountRatePair{}, nil
}

// Register mounts GET /api/v1/plus/ops-hub/snapshot directly on v1 with fail-closed ReadOnlyAuth.
func Register(v1 *gin.RouterGroup, db *sql.DB, ops *service.OpsService, csSvc *channelstatus.Service, dispSvc *dispatch.Service) {
	if v1 == nil {
		return
	}
	token := strings.TrimSpace(os.Getenv("OPSHUB_READ_TOKEN"))
	var cidrs []*net.IPNet
	if rawCIDRs := strings.TrimSpace(os.Getenv("OPSHUB_ALLOWED_CIDRS")); rawCIDRs != "" {
		parsed, err := ParseAllowedCIDRs(rawCIDRs)
		if err != nil {
			log.Printf("[plus.opshub] invalid OPSHUB_ALLOWED_CIDRS (failing closed): %v", err)
			token = ""
		} else {
			cidrs = parsed
		}
	}

	var deps Deps
	if ops != nil {
		deps.Ops = ops
	}
	if csSvc != nil {
		deps.ChannelStatus = csSvc
	}
	if dispSvc != nil {
		deps.Dispatch = dispSvc
		if dispSvc.Billing != nil {
			deps.Billing = dispatchBillingAdapter{svc: dispSvc.Billing}
		}
	}
	if db != nil {
		deps.Daily = &SQLDailyMetricsStore{DB: db}
	}

	h := NewHandler(deps)
	g := v1.Group("/plus/ops-hub")
	g.Use(ReadOnlyAuth(token, cidrs))
	g.GET("/snapshot", h.Snapshot)
}
