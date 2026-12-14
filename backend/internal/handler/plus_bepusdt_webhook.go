package handler

import (
	"encoding/json"
	"strings"
)

func extractBepusdtOutTradeNo(rawBody string) string {
	var payload struct {
		OrderID string `json:"order_id"`
	}
	if err := json.Unmarshal([]byte(rawBody), &payload); err == nil {
		return strings.TrimSpace(payload.OrderID)
	}
	return ""
}
