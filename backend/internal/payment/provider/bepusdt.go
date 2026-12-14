package provider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	bepusdtHTTPTimeout             = 10 * time.Second
	maxBepusdtResponseSize         = 1 << 20 // 1MB
	maxBepusdtErrorSummary         = 512
	bepusdtDefaultCurrency         = "USD"
	bepusdtDefaultCryptoCurrencies = "USDT"
	bepusdtDefaultTimeoutSeconds   = 1800
	bepusdtMinCreateOrderTimeout   = 180
	bepusdtMinCreateTxTimeout      = 120

	bepusdtStatusWaiting = 1
	bepusdtStatusPaid    = 2
	bepusdtStatusExpired = 3
)

var (
	bepusdtCurrencyTokenPattern = regexp.MustCompile(`^-?[A-Z0-9._-]+$`)
	bepusdtTradeTypePattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
)

// Bepusdt implements payment.Provider, payment.CancelableProvider, and
// payment.MerchantIdentityProvider for the native BEpusdt protocol.
type Bepusdt struct {
	instanceID string
	config     map[string]string
	httpClient *http.Client
}

// NewBepusdt creates a new BEpusdt provider instance and validates its config.
func NewBepusdt(instanceID string, config map[string]string) (*Bepusdt, error) {
	cfg := make(map[string]string, len(config))
	for k, v := range config {
		cfg[k] = v
	}

	apiBase, err := normalizeBepusdtAPIBase(cfg["apiBase"])
	if err != nil {
		return nil, err
	}
	cfg["apiBase"] = apiBase

	apiToken := strings.TrimSpace(cfg["apiToken"])
	if apiToken == "" {
		return nil, fmt.Errorf("bepusdt config missing required key: apiToken")
	}
	cfg["apiToken"] = apiToken

	notifyURL, err := validateBepusdtHTTPURL(cfg["notifyUrl"], "notifyUrl", true)
	if err != nil {
		return nil, err
	}
	cfg["notifyUrl"] = notifyURL

	returnURL, err := validateBepusdtHTTPURL(cfg["returnUrl"], "returnUrl", false)
	if err != nil {
		return nil, err
	}
	cfg["returnUrl"] = returnURL

	checkoutBaseURL, err := normalizeBepusdtCheckoutBaseURL(cfg["checkoutBaseUrl"])
	if err != nil {
		return nil, err
	}
	cfg["checkoutBaseUrl"] = checkoutBaseURL

	currencies, err := normalizeBepusdtCurrencies(cfg["currencies"])
	if err != nil {
		return nil, err
	}
	cfg["currencies"] = currencies

	tradeType, err := normalizeBepusdtTradeType(cfg["tradeType"])
	if err != nil {
		return nil, err
	}
	cfg["tradeType"] = tradeType

	return &Bepusdt{
		instanceID: instanceID,
		config:     cfg,
		httpClient: &http.Client{Timeout: bepusdtHTTPTimeout},
	}, nil
}

func (b *Bepusdt) Name() string        { return "BEpusdt" }
func (b *Bepusdt) ProviderKey() string { return payment.TypeBepusdt }
func (b *Bepusdt) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{payment.TypeBepusdt}
}

func (b *Bepusdt) MerchantIdentityMetadata() map[string]string {
	if b == nil {
		return nil
	}
	metadata := map[string]string{
		"currency": bepusdtDefaultCurrency,
	}
	if tradeType := strings.TrimSpace(b.config["tradeType"]); tradeType != "" {
		metadata["trade_type"] = tradeType
	}
	return metadata
}

type bepusdtCreateOrderRequest struct {
	OrderID     string  `json:"order_id"`
	Amount      float64 `json:"amount"`
	Fiat        string  `json:"fiat"`
	Currencies  string  `json:"currencies,omitempty"`
	TradeType   string  `json:"trade_type,omitempty"`
	NotifyURL   string  `json:"notify_url"`
	RedirectURL string  `json:"redirect_url"`
	Name        string  `json:"name,omitempty"`
	Timeout     int     `json:"timeout"`
	Signature   string  `json:"signature,omitempty"`
}

type bepusdtCancelTransactionRequest struct {
	TradeID   string `json:"trade_id"`
	Signature string `json:"signature,omitempty"`
}

type bepusdtAPIResponse struct {
	StatusCode int    `json:"status_code"`
	Message    string `json:"message"`
	Data       struct {
		TradeID    string `json:"trade_id"`
		PaymentURL string `json:"payment_url"`
	} `json:"data"`
}

func (b *Bepusdt) CreatePayment(ctx context.Context, req payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	if b == nil {
		return nil, fmt.Errorf("bepusdt provider is nil")
	}
	orderID := strings.TrimSpace(req.OrderID)
	if orderID == "" {
		return nil, fmt.Errorf("bepusdt create payment: order_id is required")
	}

	amount, err := parseBepusdtPositiveAmount(req.Amount)
	if err != nil {
		return nil, fmt.Errorf("bepusdt create payment: %w", err)
	}

	notifyURL, err := validateBepusdtHTTPURL(firstNonEmptyBepusdt(req.NotifyURL, b.config["notifyUrl"]), "notify_url", true)
	if err != nil {
		return nil, fmt.Errorf("bepusdt create payment: %w", err)
	}
	redirectURL, err := validateBepusdtHTTPURL(firstNonEmptyBepusdt(req.ReturnURL, b.config["returnUrl"]), "redirect_url", true)
	if err != nil {
		return nil, fmt.Errorf("bepusdt create payment: %w", err)
	}

	tradeType := strings.TrimSpace(b.config["tradeType"])
	timeout := req.TimeoutSeconds
	if timeout <= 0 {
		timeout = bepusdtDefaultTimeoutSeconds
	}

	endpointPath := "/api/v1/order/create-order"
	payload := bepusdtCreateOrderRequest{
		OrderID:     orderID,
		Amount:      amount,
		Fiat:        bepusdtDefaultCurrency,
		NotifyURL:   notifyURL,
		RedirectURL: redirectURL,
		Name:        strings.TrimSpace(req.Subject),
		Timeout:     timeout,
	}
	if tradeType != "" {
		endpointPath = "/api/v1/order/create-transaction"
		if payload.Timeout < bepusdtMinCreateTxTimeout {
			payload.Timeout = bepusdtMinCreateTxTimeout
		}
		payload.TradeType = tradeType
	} else {
		if payload.Timeout < bepusdtMinCreateOrderTimeout {
			payload.Timeout = bepusdtMinCreateOrderTimeout
		}
		currencies := strings.TrimSpace(b.config["currencies"])
		if currencies == "" {
			currencies = bepusdtDefaultCryptoCurrencies
		}
		payload.Currencies = currencies
	}

	sig, err := signBepusdtStruct(payload, b.config["apiToken"])
	if err != nil {
		return nil, fmt.Errorf("bepusdt create payment sign: %w", err)
	}
	payload.Signature = sig

	var apiResp bepusdtAPIResponse
	if err := b.postJSON(ctx, endpointPath, payload, &apiResp); err != nil {
		return nil, fmt.Errorf("bepusdt create payment: %w", err)
	}

	tradeID := strings.TrimSpace(apiResp.Data.TradeID)
	rawPaymentURL := strings.TrimSpace(apiResp.Data.PaymentURL)
	if tradeID == "" || rawPaymentURL == "" {
		return nil, fmt.Errorf("bepusdt create payment: missing trade_id or payment_url")
	}

	alignedPayURL := alignCheckoutURL(b.config["apiBase"], b.config["checkoutBaseUrl"], rawPaymentURL)
	return &payment.CreatePaymentResponse{
		TradeNo:    tradeID,
		PayURL:     alignedPayURL,
		Currency:   bepusdtDefaultCurrency,
		ResultType: payment.CreatePaymentResultOrderCreated,
	}, nil
}

// QueryOrder returns a defensive pending response so order expiration is never
// blocked on BEpusdt query unavailability; late completions are recovered via
// BEpusdt webhook retries.
func (b *Bepusdt) QueryOrder(_ context.Context, tradeNo string) (*payment.QueryOrderResponse, error) {
	return &payment.QueryOrderResponse{
		TradeNo:  strings.TrimSpace(tradeNo),
		Status:   payment.ProviderStatusPending,
		Metadata: map[string]string{"currency": bepusdtDefaultCurrency},
	}, nil
}

func (b *Bepusdt) VerifyNotification(_ context.Context, rawBody string, _ map[string]string) (*payment.PaymentNotification, error) {
	if b == nil {
		return nil, fmt.Errorf("bepusdt provider is nil")
	}
	var payloadMap map[string]any
	if err := json.Unmarshal([]byte(rawBody), &payloadMap); err != nil {
		return nil, fmt.Errorf("bepusdt parse webhook: %w", err)
	}
	if len(payloadMap) == 0 {
		return nil, fmt.Errorf("bepusdt webhook payload is empty")
	}

	actualSig := strings.ToLower(strings.TrimSpace(bepusdtMapString(payloadMap, "signature")))
	if actualSig == "" {
		return nil, fmt.Errorf("bepusdt webhook missing signature")
	}
	expectedSig := EpusdtSign(payloadMap, b.config["apiToken"])
	if !hmac.Equal([]byte(actualSig), []byte(expectedSig)) {
		return nil, fmt.Errorf("bepusdt webhook invalid signature")
	}

	status, ok := bepusdtMapInt(payloadMap, "status")
	if !ok {
		return nil, fmt.Errorf("bepusdt webhook missing or invalid status")
	}

	switch status {
	case bepusdtStatusWaiting, bepusdtStatusExpired:
		return nil, nil
	case bepusdtStatusPaid:
		orderID := strings.TrimSpace(bepusdtMapString(payloadMap, "order_id"))
		tradeID := strings.TrimSpace(bepusdtMapString(payloadMap, "trade_id"))
		if orderID == "" || tradeID == "" {
			return nil, fmt.Errorf("bepusdt webhook missing order_id or trade_id")
		}
		amount, ok := bepusdtMapFloat(payloadMap, "amount")
		if !ok || math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0 {
			return nil, fmt.Errorf("bepusdt webhook invalid amount")
		}
		blockTxID := strings.TrimSpace(bepusdtMapString(payloadMap, "block_transaction_id"))
		actualAmountStr := strings.TrimSpace(bepusdtMapScalarString(payloadMap, "actual_amount"))
		token := strings.TrimSpace(bepusdtMapString(payloadMap, "token"))

		return &payment.PaymentNotification{
			TradeNo: tradeID,
			OrderID: orderID,
			Amount:  amount,
			Status:  payment.NotificationStatusSuccess,
			RawData: rawBody,
			Metadata: map[string]string{
				"currency":             bepusdtDefaultCurrency,
				"trade_id":             tradeID,
				"block_transaction_id": blockTxID,
				"actual_amount":        actualAmountStr,
				"token":                token,
			},
		}, nil
	default:
		return nil, nil
	}
}

func (b *Bepusdt) CancelPayment(ctx context.Context, tradeNo string) error {
	if b == nil {
		return nil
	}
	tradeID := strings.TrimSpace(tradeNo)
	if tradeID == "" {
		return nil
	}
	payload := bepusdtCancelTransactionRequest{TradeID: tradeID}
	sig, err := signBepusdtStruct(payload, b.config["apiToken"])
	if err != nil {
		return fmt.Errorf("bepusdt cancel payment sign: %w", err)
	}
	payload.Signature = sig

	var apiResp bepusdtAPIResponse
	if err := b.postJSON(ctx, "/api/v1/order/cancel-transaction", payload, &apiResp); err != nil {
		return fmt.Errorf("bepusdt cancel payment: %w", err)
	}
	return nil
}

func (b *Bepusdt) Refund(_ context.Context, _ payment.RefundRequest) (*payment.RefundResponse, error) {
	return nil, infraerrors.BadRequest("REFUND_UNSUPPORTED", "bepusdt does not support automatic refunds")
}

// EpusdtSign computes the canonical BEpusdt/Epusdt lowercase MD5 signature.
func EpusdtSign(params map[string]any, apiToken string) string {
	keys := make([]string, 0, len(params))
	for k, v := range params {
		if k == "signature" || v == nil {
			continue
		}
		if fmt.Sprintf("%v", v) == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buf strings.Builder
	for i, k := range keys {
		if i > 0 {
			_ = buf.WriteByte('&')
		}
		_, _ = buf.WriteString(k)
		_ = buf.WriteByte('=')
		_, _ = buf.WriteString(fmt.Sprintf("%v", params[k]))
	}
	_, _ = buf.WriteString(apiToken)

	sum := md5.Sum([]byte(buf.String()))
	return hex.EncodeToString(sum[:])
}

func signBepusdtStruct(payload any, apiToken string) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return "", err
	}
	return EpusdtSign(m, apiToken), nil
}

func (b *Bepusdt) postJSON(ctx context.Context, path string, payload any, out *bepusdtAPIResponse) error {
	rawReq, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	endpoint := strings.TrimRight(b.config["apiBase"], "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawReq))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	client := b.httpClient
	if client == nil {
		client = &http.Client{Timeout: bepusdtHTTPTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBepusdtResponseSize))
	if err != nil {
		return err
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, summarizeBepusdtResponse(body))
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("parse response: %w (%s)", err, summarizeBepusdtResponse(body))
	}
	if out.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(out.Message)
		if msg == "" {
			msg = summarizeBepusdtResponse(body)
		} else {
			msg = truncateBepusdtString(msg, maxBepusdtErrorSummary)
		}
		return fmt.Errorf("status_code %d: %s", out.StatusCode, msg)
	}
	return nil
}

func alignCheckoutURL(apiBase, checkoutBaseURL, rawPaymentURL string) string {
	trimmed := strings.TrimSpace(rawPaymentURL)
	if trimmed == "" {
		return ""
	}

	if strings.HasPrefix(trimmed, "/") {
		targetBase := strings.TrimSpace(checkoutBaseURL)
		if targetBase == "" {
			targetBase = strings.TrimSpace(apiBase)
		}
		return rewriteURLAgainstBase(targetBase, trimmed)
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return trimmed
	}

	targetBase := strings.TrimSpace(checkoutBaseURL)
	if targetBase == "" {
		return trimmed
	}
	return rewriteURLAgainstBase(targetBase, trimmed)
}

func rewriteURLAgainstBase(baseRaw, targetRaw string) string {
	baseParsed, err := url.Parse(strings.TrimSpace(baseRaw))
	if err != nil || baseParsed.Scheme == "" || baseParsed.Host == "" {
		return targetRaw
	}
	targetParsed, err := url.Parse(strings.TrimSpace(targetRaw))
	if err != nil {
		return targetRaw
	}

	basePath := strings.TrimRight(baseParsed.Path, "/")
	targetPath := targetParsed.Path
	if targetPath == "" {
		targetPath = "/"
	} else if !strings.HasPrefix(targetPath, "/") {
		targetPath = "/" + targetPath
	}

	finalPath := targetPath
	if basePath != "" && targetPath != basePath && !strings.HasPrefix(targetPath, basePath+"/") {
		finalPath = basePath + targetPath
	}

	rewritten := url.URL{
		Scheme:   baseParsed.Scheme,
		Host:     baseParsed.Host,
		Path:     finalPath,
		RawQuery: targetParsed.RawQuery,
		Fragment: targetParsed.Fragment,
	}
	return rewritten.String()
}

func normalizeBepusdtAPIBase(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("bepusdt config missing required key: apiBase")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("bepusdt apiBase must be a valid http/https URL")
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	parsed.RawPath = ""
	path := strings.TrimRight(parsed.Path, "/")
	lower := strings.ToLower(path)
	if idx := strings.Index(lower, "/api/v1/order"); idx >= 0 {
		path = strings.TrimRight(path[:idx], "/")
	}
	parsed.Path = path
	return strings.TrimRight(parsed.String(), "/"), nil
}

func normalizeBepusdtCheckoutBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("bepusdt checkoutBaseUrl must be a valid http/https URL")
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	parsed.RawPath = ""
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return strings.TrimRight(parsed.String(), "/"), nil
}

func validateBepusdtHTTPURL(raw, field string, required bool) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		if required {
			return "", fmt.Errorf("bepusdt config missing required key: %s", field)
		}
		return "", nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("bepusdt %s must be a valid http/https URL", field)
	}
	return trimmed, nil
}

func normalizeBepusdtCurrencies(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return bepusdtDefaultCryptoCurrencies, nil
	}
	parts := strings.Split(trimmed, ",")
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		token := strings.ToUpper(strings.TrimSpace(part))
		if token == "" {
			continue
		}
		if !bepusdtCurrencyTokenPattern.MatchString(token) {
			return "", fmt.Errorf("bepusdt currencies contains invalid token: %s", token)
		}
		if _, exists := seen[token]; exists {
			continue
		}
		seen[token] = struct{}{}
		out = append(out, token)
	}
	if len(out) == 0 {
		return bepusdtDefaultCryptoCurrencies, nil
	}
	return strings.Join(out, ","), nil
}

func normalizeBepusdtTradeType(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", nil
	}
	if !bepusdtTradeTypePattern.MatchString(trimmed) {
		return "", fmt.Errorf("bepusdt tradeType is invalid: %s", trimmed)
	}
	return trimmed, nil
}

func parseBepusdtPositiveAmount(raw string) (float64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, fmt.Errorf("amount is required")
	}
	val, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0, fmt.Errorf("invalid amount: %s", raw)
	}
	rounded, err := strconv.ParseFloat(strconv.FormatFloat(val, 'f', 2, 64), 64)
	if err != nil || math.IsNaN(rounded) || math.IsInf(rounded, 0) || rounded <= 0 {
		return 0, fmt.Errorf("invalid amount: %s", raw)
	}
	return rounded, nil
}

func firstNonEmptyBepusdt(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func bepusdtMapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return s
}

func bepusdtMapScalarString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	switch typed := v.(type) {
	case string:
		return strings.TrimSpace(typed)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case json.Number:
		return typed.String()
	default:
		return strings.TrimSpace(fmt.Sprintf("%v", typed))
	}
}

func bepusdtMapInt(m map[string]any, key string) (int, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch typed := v.(type) {
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed != math.Trunc(typed) {
			return 0, false
		}
		return int(typed), true
	case int:
		return typed, true
	case int64:
		return int(typed), true
	case json.Number:
		n, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		return int(n), true
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0, false
		}
		return n, true
	default:
		return 0, false
	}
}

func bepusdtMapFloat(m map[string]any, key string) (float64, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch typed := v.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		f, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		return f, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err != nil {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func summarizeBepusdtResponse(body []byte) string {
	summary := strings.Join(strings.Fields(string(body)), " ")
	if summary == "" {
		return "<empty>"
	}
	return truncateBepusdtString(summary, maxBepusdtErrorSummary)
}

func truncateBepusdtString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	truncated := s[:maxLen]
	for len(truncated) > 0 && !utf8.ValidString(truncated) {
		truncated = truncated[:len(truncated)-1]
	}
	return truncated + "..."
}

var (
	_ payment.Provider                 = (*Bepusdt)(nil)
	_ payment.CancelableProvider       = (*Bepusdt)(nil)
	_ payment.MerchantIdentityProvider = (*Bepusdt)(nil)
)
