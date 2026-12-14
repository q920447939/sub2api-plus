package service

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const bepusdtTxVerifiedAuditAction = "BEPUSDT_TX_VERIFIED"

func plusBalanceQuoteConfigForMethod(cfg *PaymentConfig, paymentType string) *PaymentConfig {
	if cfg == nil || NormalizeVisibleMethod(paymentType) != payment.TypeBepusdt {
		return cfg
	}
	cloned := *cfg
	cloned.BalanceRechargeMultiplier = defaultBalanceRechargeMultiplier
	return &cloned
}

func plusOrderTimeoutSeconds(order *dbent.PaymentOrder, cfg *PaymentConfig) int {
	if order != nil && !order.ExpiresAt.IsZero() {
		secs := int(math.Ceil(time.Until(order.ExpiresAt).Seconds()))
		if secs > 0 {
			return secs
		}
	}
	if cfg != nil && cfg.OrderTimeoutMin > 0 {
		return cfg.OrderTimeoutMin * 60
	}
	return defaultOrderTimeoutMin * 60
}

func plusApplyBepusdtOrderSnapshot(snapshot map[string]any, providerKey string, config map[string]string) {
	if snapshot == nil || !strings.EqualFold(strings.TrimSpace(providerKey), payment.TypeBepusdt) {
		return
	}
	snapshot["currency"] = "USD"
	if tradeType := strings.ToLower(strings.TrimSpace(config["tradeType"])); tradeType != "" {
		snapshot["trade_type"] = tradeType
	}
}

func plusValidateBepusdtSnapshotMetadata(snapshot *paymentOrderProviderSnapshot, metadata map[string]string) error {
	if snapshot == nil {
		return nil
	}
	if expected := strings.TrimSpace(snapshot.Currency); expected != "" {
		actual := strings.ToUpper(strings.TrimSpace(metadata["currency"]))
		if actual == "" {
			return fmt.Errorf("bepusdt notification missing currency")
		}
		if !strings.EqualFold(expected, actual) {
			return fmt.Errorf("bepusdt currency mismatch: expected %s, got %s", expected, actual)
		}
	}
	return nil
}

func (s *PaymentService) plusRecordBepusdtTxAudit(ctx context.Context, orderID int64, providerKey, tradeNo string, metadata map[string]string) {
	if s == nil || s.entClient == nil || !strings.EqualFold(strings.TrimSpace(providerKey), payment.TypeBepusdt) {
		return
	}
	if s.hasAuditLog(ctx, orderID, bepusdtTxVerifiedAuditAction) {
		return
	}
	resolvedTradeID := strings.TrimSpace(metadata["trade_id"])
	if resolvedTradeID == "" {
		resolvedTradeID = strings.TrimSpace(tradeNo)
	}
	currency := strings.ToUpper(strings.TrimSpace(metadata["currency"]))
	if currency == "" {
		currency = "USD"
	}
	s.writeAuditLog(ctx, orderID, bepusdtTxVerifiedAuditAction, payment.TypeBepusdt, map[string]any{
		"trade_id":             resolvedTradeID,
		"block_transaction_id": strings.TrimSpace(metadata["block_transaction_id"]),
		"actual_amount":        strings.TrimSpace(metadata["actual_amount"]),
		"token":                strings.TrimSpace(metadata["token"]),
		"currency":             currency,
	})
}

func plusValidateBepusdtRefundConfig(providerKey string, refundEnabled, allowUserRefund bool) error {
	if strings.EqualFold(strings.TrimSpace(providerKey), payment.TypeBepusdt) && (refundEnabled || allowUserRefund) {
		return infraerrors.BadRequest("REFUND_UNSUPPORTED", "bepusdt does not support automatic refunds")
	}
	return nil
}
