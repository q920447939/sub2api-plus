package provider

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func md5HexLower(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func signBepusdtTestJSON(t *testing.T, rawJSON []byte, token string) string {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(rawJSON, &m))
	return EpusdtSign(m, token)
}

func TestEpusdtSign(t *testing.T) {
	t.Parallel()

	t.Run("excludes nil, empty string, and signature; keeps 0 and false; sorts ASCII; appends token without ampersand", func(t *testing.T) {
		t.Parallel()

		params := map[string]any{
			"z_key":     "last",
			"B_key":     "upper-before-lower",
			"a_zero":    0,
			"a_false":   false,
			"empty_str": "",
			"nil_val":   nil,
			"signature": "must-be-ignored",
			"amount":    10.5,
		}
		token := "secret-token-123"
		// ASCII order: B_key < a_false < a_zero < amount < z_key
		expectedCanonical := "B_key=upper-before-lower&a_false=false&a_zero=0&amount=10.5&z_key=last" + token
		want := md5HexLower(expectedCanonical)

		got := EpusdtSign(params, token)
		assert.Equal(t, want, got)
		assert.Len(t, got, 32)
		assert.Equal(t, strings.ToLower(got), got)
	})

	t.Run("JSON number 10.00 normalizes to 10 across marshal/unmarshal", func(t *testing.T) {
		t.Parallel()

		token := "tok-num"
		wire := []byte(`{"order_id":"sub2_100","amount":10.00,"fiat":"USD","timeout":1800}`)
		var serverMap map[string]any
		require.NoError(t, json.Unmarshal(wire, &serverMap))

		payload := bepusdtCreateOrderRequest{
			OrderID: "sub2_100",
			Amount:  10.00,
			Fiat:    "USD",
			Timeout: 1800,
		}
		clientSig, err := signBepusdtStruct(payload, token)
		require.NoError(t, err)

		// Verify canonical string uses amount=10 (not 10.00)
		expectedStr := "amount=10&fiat=USD&order_id=sub2_100&timeout=1800" + token
		assert.Equal(t, md5HexLower(expectedStr), EpusdtSign(serverMap, token))

		// Note: payload has Currencies="" (omitted), NotifyURL="" (not omitted -> empty string excluded by EpusdtSign)
		assert.Equal(t, EpusdtSign(serverMap, token), clientSig)
	})
}

func TestNewBepusdtValidationAndNormalization(t *testing.T) {
	t.Parallel()

	baseCfg := func() map[string]string {
		return map[string]string{
			"apiBase":   "http://bepusdt:8080",
			"apiToken":  "tok-abc",
			"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
			"returnUrl": "https://sub2.example.com/payment/result",
		}
	}

	t.Run("valid config normalizes apiBase suffix, currencies, and tradeType", func(t *testing.T) {
		t.Parallel()

		cfg := baseCfg()
		cfg["apiBase"] = "http://bepusdt:8080/prefix/api/v1/order/create-order/"
		cfg["checkoutBaseUrl"] = "https://pay.example.com/bepusdt/"
		cfg["currencies"] = " usdt , usdc , usdt , -eth "
		cfg["tradeType"] = " USDT.TRC20 "

		p, err := NewBepusdt("inst-1", cfg)
		require.NoError(t, err)
		assert.Equal(t, "http://bepusdt:8080/prefix", p.config["apiBase"])
		assert.Equal(t, "https://pay.example.com/bepusdt", p.config["checkoutBaseUrl"])
		assert.Equal(t, "USDT,USDC,-ETH", p.config["currencies"])
		assert.Equal(t, "usdt.trc20", p.config["tradeType"])
		assert.Equal(t, map[string]string{
			"currency":   "USD",
			"trade_type": "usdt.trc20",
		}, p.MerchantIdentityMetadata())
	})

	t.Run("defaults currencies to USDT when empty or whitespace", func(t *testing.T) {
		t.Parallel()

		cfg := baseCfg()
		cfg["currencies"] = " , , "
		p, err := NewBepusdt("inst-default", cfg)
		require.NoError(t, err)
		assert.Equal(t, "USDT", p.config["currencies"])
		assert.Equal(t, map[string]string{"currency": "USD"}, p.MerchantIdentityMetadata())
	})

	invalidCases := []struct {
		name      string
		mutate    func(map[string]string)
		errSubstr string
	}{
		{
			name:      "missing apiBase",
			mutate:    func(c map[string]string) { c["apiBase"] = "" },
			errSubstr: "apiBase",
		},
		{
			name:      "invalid apiBase scheme",
			mutate:    func(c map[string]string) { c["apiBase"] = "ftp://bepusdt:8080" },
			errSubstr: "apiBase",
		},
		{
			name:      "apiBase missing host",
			mutate:    func(c map[string]string) { c["apiBase"] = "https:///only-path" },
			errSubstr: "apiBase",
		},
		{
			name:      "missing apiToken",
			mutate:    func(c map[string]string) { c["apiToken"] = "   " },
			errSubstr: "apiToken",
		},
		{
			name:      "missing notifyUrl",
			mutate:    func(c map[string]string) { c["notifyUrl"] = "" },
			errSubstr: "notifyUrl",
		},
		{
			name:      "invalid notifyUrl",
			mutate:    func(c map[string]string) { c["notifyUrl"] = "not-a-url" },
			errSubstr: "notifyUrl",
		},
		{
			name:      "invalid returnUrl when provided",
			mutate:    func(c map[string]string) { c["returnUrl"] = "javascript:alert(1)" },
			errSubstr: "returnUrl",
		},
		{
			name:      "invalid checkoutBaseUrl",
			mutate:    func(c map[string]string) { c["checkoutBaseUrl"] = "://bad" },
			errSubstr: "checkoutBaseUrl",
		},
		{
			name:      "invalid currencies token",
			mutate:    func(c map[string]string) { c["currencies"] = "USDT,bad$coin" },
			errSubstr: "currencies",
		},
		{
			name:      "invalid tradeType",
			mutate:    func(c map[string]string) { c["tradeType"] = "usdt/trc20" },
			errSubstr: "tradeType",
		},
	}

	for _, tc := range invalidCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseCfg()
			tc.mutate(cfg)
			_, err := NewBepusdt("inst-err", cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.errSubstr)
		})
	}
}

func TestBepusdtCreatePayment(t *testing.T) {
	t.Parallel()

	const apiToken = "bepusdt-test-token"

	t.Run("default create-order with USDT, USD fiat, timeout clamping >= 180, and signature verification", func(t *testing.T) {
		t.Parallel()

		var capturedPath string
		var capturedBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capturedPath = r.URL.Path
			raw, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(raw, &capturedBody))

			assert.Equal(t, EpusdtSign(capturedBody, apiToken), capturedBody["signature"])
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"status_code": 200,
				"message": "success",
				"data": {
					"trade_id": "trade_order_001",
					"payment_url": "http://bepusdt:8080/pay/checkout-counter/trade_order_001?token=abc#section"
				}
			}`))
		}))
		defer srv.Close()

		prov, err := CreateProvider(payment.TypeBepusdt, "inst-1", map[string]string{
			"apiBase":         srv.URL,
			"apiToken":        apiToken,
			"notifyUrl":       "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
			"returnUrl":       "https://sub2.example.com/payment/result",
			"checkoutBaseUrl": "https://pay.example.com",
		})
		require.NoError(t, err)
		assert.Equal(t, "BEpusdt", prov.Name())
		assert.Equal(t, payment.TypeBepusdt, prov.ProviderKey())
		assert.Equal(t, []payment.PaymentType{payment.TypeBepusdt}, prov.SupportedTypes())

		resp, err := prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{
			OrderID:        "sub2_20261213_001",
			Amount:         "10.00",
			PaymentType:    payment.TypeBepusdt,
			Subject:        "Sub2API 10.00 USD",
			TimeoutSeconds: 60, // below 180 -> clamped to 180
		})
		require.NoError(t, err)
		assert.Equal(t, "/api/v1/order/create-order", capturedPath)
		assert.Equal(t, "sub2_20261213_001", capturedBody["order_id"])
		assert.Equal(t, float64(10), capturedBody["amount"])
		assert.Equal(t, "USD", capturedBody["fiat"])
		assert.Equal(t, "USDT", capturedBody["currencies"])
		assert.Equal(t, float64(180), capturedBody["timeout"])
		_, hasTradeType := capturedBody["trade_type"]
		assert.False(t, hasTradeType)

		assert.Equal(t, "trade_order_001", resp.TradeNo)
		assert.Equal(t, "https://pay.example.com/pay/checkout-counter/trade_order_001?token=abc#section", resp.PayURL)
		assert.Equal(t, "USD", resp.Currency)
		assert.Equal(t, payment.CreatePaymentResultOrderCreated, resp.ResultType)
	})

	t.Run("custom currencies normalization & deduplication sent on create-order", func(t *testing.T) {
		t.Parallel()

		var capturedBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(raw, &capturedBody))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status_code":200,"message":"ok","data":{"trade_id":"t_curr","payment_url":"https://pay.example.com/pay/t_curr"}}`))
		}))
		defer srv.Close()

		prov, err := NewBepusdt("inst-curr", map[string]string{
			"apiBase":    srv.URL,
			"apiToken":   apiToken,
			"notifyUrl":  "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
			"returnUrl":  "https://sub2.example.com/payment/result",
			"currencies": " usdt , usdc, usdt , usdt.polygon ",
		})
		require.NoError(t, err)

		_, err = prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{
			OrderID: "sub2_curr",
			Amount:  "25.5",
		})
		require.NoError(t, err)
		assert.Equal(t, "USDT,USDC,USDT.POLYGON", capturedBody["currencies"])
		assert.Equal(t, float64(1800), capturedBody["timeout"])
	})

	t.Run("single-chain tradeType routes to create-transaction with timeout >= 120", func(t *testing.T) {
		t.Parallel()

		var capturedPath string
		var capturedBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capturedPath = r.URL.Path
			raw, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(raw, &capturedBody))
			assert.Equal(t, EpusdtSign(capturedBody, apiToken), capturedBody["signature"])
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status_code":200,"message":"ok","data":{"trade_id":"t_tx_1","payment_url":"/pay/checkout-counter/t_tx_1"}}`))
		}))
		defer srv.Close()

		prov, err := NewBepusdt("inst-tx", map[string]string{
			"apiBase":         srv.URL,
			"apiToken":        apiToken,
			"notifyUrl":       "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
			"returnUrl":       "https://sub2.example.com/payment/result",
			"checkoutBaseUrl": "https://gateway.example.com/bepusdt",
			"tradeType":       "USDT.TRC20",
		})
		require.NoError(t, err)

		resp, err := prov.CreatePayment(context.Background(), payment.CreatePaymentRequest{
			OrderID:        "sub2_tx_001",
			Amount:         "19.99",
			TimeoutSeconds: 45, // below 120 -> clamped to 120
		})
		require.NoError(t, err)
		assert.Equal(t, "/api/v1/order/create-transaction", capturedPath)
		assert.Equal(t, "usdt.trc20", capturedBody["trade_type"])
		assert.Equal(t, float64(120), capturedBody["timeout"])
		_, hasCurrencies := capturedBody["currencies"]
		assert.False(t, hasCurrencies)
		assert.Equal(t, "https://gateway.example.com/bepusdt/pay/checkout-counter/t_tx_1", resp.PayURL)
	})

	t.Run("PayURL alignment with and without prefix, relative URLs, query and fragment", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name            string
			apiBase         string
			checkoutBaseURL string
			rawPaymentURL   string
			want            string
		}{
			{
				name:            "absolute internal URL rewritten to checkoutBaseUrl origin",
				apiBase:         "http://bepusdt:8080",
				checkoutBaseURL: "https://pay.example.com",
				rawPaymentURL:   "http://bepusdt:8080/pay/checkout-counter/abc?lang=zh#hash",
				want:            "https://pay.example.com/pay/checkout-counter/abc?lang=zh#hash",
			},
			{
				name:            "absolute URL prepends checkoutBaseUrl path prefix",
				apiBase:         "http://bepusdt:8080",
				checkoutBaseURL: "https://example.com/bepusdt/",
				rawPaymentURL:   "http://127.0.0.1:8080/pay/checkout-counter/abc?x=1#top",
				want:            "https://example.com/bepusdt/pay/checkout-counter/abc?x=1#top",
			},
			{
				name:            "does not double-prepend existing path prefix",
				apiBase:         "http://bepusdt:8080",
				checkoutBaseURL: "https://example.com/bepusdt",
				rawPaymentURL:   "http://bepusdt:8080/bepusdt/pay/checkout-counter/abc",
				want:            "https://example.com/bepusdt/pay/checkout-counter/abc",
			},
			{
				name:            "relative URL resolved against checkoutBaseUrl when present",
				apiBase:         "http://bepusdt:8080",
				checkoutBaseURL: "https://example.com/bepusdt",
				rawPaymentURL:   "/pay/checkout-counter/rel?a=1#frag",
				want:            "https://example.com/bepusdt/pay/checkout-counter/rel?a=1#frag",
			},
			{
				name:            "relative URL falls back to apiBase when checkoutBaseUrl empty",
				apiBase:         "http://bepusdt:8080/sub",
				checkoutBaseURL: "",
				rawPaymentURL:   "/pay/checkout-counter/rel?a=1",
				want:            "http://bepusdt:8080/sub/pay/checkout-counter/rel?a=1",
			},
			{
				name:            "absolute URL kept unchanged when checkoutBaseUrl empty",
				apiBase:         "http://bepusdt:8080",
				checkoutBaseURL: "",
				rawPaymentURL:   "https://public.example.com/pay/123?k=v#h",
				want:            "https://public.example.com/pay/123?k=v#h",
			},
		}

		for _, tc := range cases {
			tc := tc
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, tc.want, alignCheckoutURL(tc.apiBase, tc.checkoutBaseURL, tc.rawPaymentURL))
			})
		}
	})

	t.Run("CreatePayment validation and upstream error handling", func(t *testing.T) {
		t.Parallel()

		srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status_code":400,"message":"invalid signature or amount"}`))
		}))
		defer srvErr.Close()

		// Missing redirect_url when neither config.returnUrl nor req.ReturnURL is set
		provNoReturn, err := NewBepusdt("inst-noreturn", map[string]string{
			"apiBase":   srvErr.URL,
			"apiToken":  apiToken,
			"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
		})
		require.NoError(t, err)

		_, err = provNoReturn.CreatePayment(context.Background(), payment.CreatePaymentRequest{
			OrderID: "sub2_missing_return",
			Amount:  "10.00",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "redirect_url")

		// Invalid per-request NotifyURL
		_, err = provNoReturn.CreatePayment(context.Background(), payment.CreatePaymentRequest{
			OrderID:   "sub2_bad_notify",
			Amount:    "10.00",
			NotifyURL: "ftp://invalid",
			ReturnURL: "https://sub2.example.com/payment/result",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "notify_url")

		// Negative and zero amounts
		for _, amt := range []string{"", "0", "-5.00", "NaN", "abc"} {
			_, err = provNoReturn.CreatePayment(context.Background(), payment.CreatePaymentRequest{
				OrderID:   "sub2_bad_amt",
				Amount:    amt,
				ReturnURL: "https://sub2.example.com/payment/result",
			})
			require.Error(t, err, "amount=%q should error", amt)
		}

		// Missing order_id
		_, err = provNoReturn.CreatePayment(context.Background(), payment.CreatePaymentRequest{
			OrderID:   "  ",
			Amount:    "10.00",
			ReturnURL: "https://sub2.example.com/payment/result",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "order_id")

		// Non-200 status_code from BEpusdt
		_, err = provNoReturn.CreatePayment(context.Background(), payment.CreatePaymentRequest{
			OrderID:   "sub2_upstream_400",
			Amount:    "10.00",
			ReturnURL: "https://sub2.example.com/payment/result",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "status_code 400")
	})
}

func TestBepusdtVerifyNotification(t *testing.T) {
	t.Parallel()

	const apiToken = "notify-secret-token"
	prov, err := NewBepusdt("inst-notify", map[string]string{
		"apiBase":   "http://bepusdt:8080",
		"apiToken":  apiToken,
		"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
	})
	require.NoError(t, err)

	makeSignedBody := func(fields map[string]any) string {
		rawWithoutSig, err := json.Marshal(fields)
		require.NoError(t, err)
		sig := signBepusdtTestJSON(t, rawWithoutSig, apiToken)
		fields["signature"] = sig
		raw, err := json.Marshal(fields)
		require.NoError(t, err)
		return string(raw)
	}

	t.Run("status=2 with JSON numbers returns PaymentNotification and audit metadata", func(t *testing.T) {
		t.Parallel()

		body := makeSignedBody(map[string]any{
			"trade_id":             "tr_123456",
			"order_id":             "sub2_order_1",
			"amount":               25.50,
			"actual_amount":        25.5001,
			"token":                "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
			"block_transaction_id": "0xblocktxhash999",
			"status":               2,
		})

		n, err := prov.VerifyNotification(context.Background(), body, nil)
		require.NoError(t, err)
		require.NotNil(t, n)
		assert.Equal(t, "tr_123456", n.TradeNo)
		assert.Equal(t, "sub2_order_1", n.OrderID)
		assert.InDelta(t, 25.5, n.Amount, 1e-9)
		assert.Equal(t, payment.NotificationStatusSuccess, n.Status)
		assert.Equal(t, map[string]string{
			"currency":             "USD",
			"trade_id":             "tr_123456",
			"block_transaction_id": "0xblocktxhash999",
			"actual_amount":        "25.5001",
			"token":                "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		}, n.Metadata)
	})

	t.Run("status=2 tolerates JSON string values for status, amount, and actual_amount", func(t *testing.T) {
		t.Parallel()

		body := makeSignedBody(map[string]any{
			"trade_id":             "tr_str_789",
			"order_id":             "sub2_order_str",
			"amount":               "10.00",
			"actual_amount":        "10.0023",
			"token":                "USDT",
			"block_transaction_id": "txhash_str",
			"status":               "2",
		})

		n, err := prov.VerifyNotification(context.Background(), body, nil)
		require.NoError(t, err)
		require.NotNil(t, n)
		assert.Equal(t, "tr_str_789", n.TradeNo)
		assert.Equal(t, "sub2_order_str", n.OrderID)
		assert.InDelta(t, 10.0, n.Amount, 1e-9)
		assert.Equal(t, "10.0023", n.Metadata["actual_amount"])
		assert.Equal(t, "USD", n.Metadata["currency"])
	})

	t.Run("status=1 waiting and status=3 expired return nil, nil", func(t *testing.T) {
		t.Parallel()

		for _, status := range []any{1, 3, "1", "3"} {
			body := makeSignedBody(map[string]any{
				"trade_id": "tr_wait",
				"order_id": "sub2_wait",
				"amount":   10,
				"status":   status,
			})
			n, err := prov.VerifyNotification(context.Background(), body, nil)
			require.NoError(t, err)
			assert.Nil(t, n)
		}
	})

	t.Run("invalid or missing signature is rejected", func(t *testing.T) {
		t.Parallel()

		_, err := prov.VerifyNotification(context.Background(), `{"trade_id":"t","order_id":"o","amount":10,"status":2,"signature":"deadbeef"}`, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid signature")

		_, err = prov.VerifyNotification(context.Background(), `{"trade_id":"t","order_id":"o","amount":10,"status":2}`, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "missing signature")
	})
}

func TestBepusdtCancelQueryAndRefund(t *testing.T) {
	t.Parallel()

	const apiToken = "cancel-secret-token"

	t.Run("CancelPayment sends signed cancel-transaction and skips empty tradeNo", func(t *testing.T) {
		t.Parallel()

		calls := 0
		var capturedPath string
		var capturedBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			capturedPath = r.URL.Path
			raw, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(raw, &capturedBody))
			assert.Equal(t, EpusdtSign(capturedBody, apiToken), capturedBody["signature"])
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status_code":200,"message":"ok"}`))
		}))
		defer srv.Close()

		prov, err := NewBepusdt("inst-cancel", map[string]string{
			"apiBase":   srv.URL,
			"apiToken":  apiToken,
			"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
		})
		require.NoError(t, err)

		// Empty tradeNo is a no-op
		require.NoError(t, prov.CancelPayment(context.Background(), "   "))
		assert.Zero(t, calls)

		// Non-empty tradeNo posts signed cancel-transaction
		require.NoError(t, prov.CancelPayment(context.Background(), "trade_cancel_42"))
		assert.Equal(t, 1, calls)
		assert.Equal(t, "/api/v1/order/cancel-transaction", capturedPath)
		assert.Equal(t, "trade_cancel_42", capturedBody["trade_id"])
	})

	t.Run("QueryOrder returns defensive pending without blocking error", func(t *testing.T) {
		t.Parallel()

		prov, err := NewBepusdt("inst-query", map[string]string{
			"apiBase":   "http://127.0.0.1:1", // unreachable — QueryOrder must not make blocking network calls
			"apiToken":  apiToken,
			"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
		})
		require.NoError(t, err)

		resp, err := prov.QueryOrder(context.Background(), "trade_query_1")
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, "trade_query_1", resp.TradeNo)
		assert.Equal(t, payment.ProviderStatusPending, resp.Status)
		assert.Equal(t, "USD", resp.Metadata["currency"])
	})

	t.Run("Refund always returns REFUND_UNSUPPORTED", func(t *testing.T) {
		t.Parallel()

		prov, err := NewBepusdt("inst-refund", map[string]string{
			"apiBase":   "http://bepusdt:8080",
			"apiToken":  apiToken,
			"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
		})
		require.NoError(t, err)

		resp, err := prov.Refund(context.Background(), payment.RefundRequest{
			TradeNo: "trade_1",
			OrderID: "sub2_1",
			Amount:  "10.00",
			Reason:  "requested",
		})
		assert.Nil(t, resp)
		require.Error(t, err)
		assert.Equal(t, "REFUND_UNSUPPORTED", infraerrors.Reason(err))
	})
}
