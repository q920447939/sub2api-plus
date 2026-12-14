//go:build unit

package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/paymentauditlog"
	"github.com/Wei-Shaw/sub2api/ent/paymentorder"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/payment/provider"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type bepusdtMockState struct {
	mu          sync.Mutex
	createCalls []map[string]any
	cancelCalls []map[string]any
	nextTradeID string
	apiToken    string
}

func newBepusdtMockServer(t *testing.T, state *bepusdtMockState) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)

		var body map[string]any
		require.NoError(t, json.Unmarshal(raw, &body))
		if state.apiToken != "" {
			require.Equal(t, provider.EpusdtSign(body, state.apiToken), body["signature"])
		}

		state.mu.Lock()
		defer state.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/order/create-order", "/api/v1/order/create-transaction":
			state.createCalls = append(state.createCalls, body)
			tradeID := state.nextTradeID
			if tradeID == "" {
				tradeID = "bepusdt_trade_default"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status_code": 200,
				"message":     "success",
				"data": map[string]any{
					"trade_id":    tradeID,
					"payment_url": "http://bepusdt:8080/pay/checkout-counter/" + tradeID,
				},
			})
		case "/api/v1/order/cancel-transaction":
			state.cancelCalls = append(state.cancelCalls, body)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status_code": 200,
				"message":     "ok",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func signBepusdtWebhookPayload(t *testing.T, fields map[string]any, token string) string {
	t.Helper()
	rawNoSig, err := json.Marshal(fields)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(rawNoSig, &m))
	fields["signature"] = provider.EpusdtSign(m, token)
	raw, err := json.Marshal(fields)
	require.NoError(t, err)
	return string(raw)
}

func setupBepusdtServiceHarness(t *testing.T, settings map[string]string) (
	*dbent.Client,
	*PaymentConfigService,
	*PaymentService,
	*mockUserRepo,
	*paymentFulfillmentRedeemRepo,
) {
	t.Helper()
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	ensurePaymentAuditOrderActionUniqueIndex(t, ctx, client)

	userRepo := &mockUserRepo{}
	userRepo.updateBalanceFn = func(_ context.Context, id int64, amount float64) error {
		if userRepo.getByIDUser != nil && userRepo.getByIDUser.ID == id {
			userRepo.getByIDUser.Balance += amount
		}
		return nil
	}
	redeemRepo := &paymentFulfillmentRedeemRepo{}
	redeemSvc := NewRedeemService(redeemRepo, userRepo, nil, &paymentFulfillmentRedeemCacheStub{}, nil, client, nil, nil)
	subRepo := newSubscriptionUserSubRepoStub()
	groupRepo := &subscriptionGroupRepoStub{
		group: &Group{
			ID:               7,
			Status:           payment.EntityStatusActive,
			SubscriptionType: SubscriptionTypeSubscription,
		},
	}
	subSvc := NewSubscriptionService(groupRepo, subRepo, nil, nil, nil)

	encKey := []byte("0123456789abcdef0123456789abcdef")
	settingRepo := &paymentConfigSettingRepoStub{values: settings}
	cfgSvc := NewPaymentConfigService(client, settingRepo, encKey)
	lb := payment.NewDefaultLoadBalancer(client, encKey)
	registry := payment.NewRegistry()
	paySvc := NewPaymentService(client, registry, lb, redeemSvc, subSvc, cfgSvc, userRepo, groupRepo, nil)
	return client, cfgSvc, paySvc, userRepo, redeemRepo
}

func createTestServiceUser(t *testing.T, ctx context.Context, client *dbent.Client, userRepo *mockUserRepo, email string) *dbent.User {
	t.Helper()
	u, err := client.User.Create().
		SetEmail(email).
		SetPasswordHash("hash").
		SetUsername(email).
		Save(ctx)
	require.NoError(t, err)
	userRepo.getByIDUser = &User{
		ID:       u.ID,
		Email:    u.Email,
		Username: u.Username,
		Status:   payment.EntityStatusActive,
		Balance:  0,
	}
	return u
}

func TestBepusdtCreateOrderBalanceUSD1To1IgnoresCNYMultiplier(t *testing.T) {
	t.Parallel()

	for _, multiplier := range []string{"0.14", "7.2"} {
		multiplier := multiplier
		t.Run("multiplier="+multiplier, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			state := &bepusdtMockState{apiToken: "tok-mult", nextTradeID: "tr_mult_1"}
			srv := newBepusdtMockServer(t, state)
			defer srv.Close()

			client, cfgSvc, paySvc, userRepo, _ := setupBepusdtServiceHarness(t, map[string]string{
				SettingPaymentEnabled:      "true",
				SettingEnabledPaymentTypes: "bepusdt,stripe",
				SettingBalanceRechargeMult: multiplier,
				SettingMinRechargeAmount:   "1",
				SettingMaxPendingOrders:    "10",
			})
			user := createTestServiceUser(t, ctx, client, userRepo, "mult-"+multiplier+"@example.com")

			_, err := cfgSvc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
				ProviderKey:    payment.TypeBepusdt,
				Name:           "BEpusdt USD",
				SupportedTypes: []string{payment.TypeBepusdt},
				Enabled:        true,
				Config: map[string]string{
					"apiBase":         srv.URL,
					"apiToken":        "tok-mult",
					"notifyUrl":       "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
					"returnUrl":       "https://sub2.example.com/payment/result",
					"checkoutBaseUrl": "https://pay.example.com",
				},
			})
			require.NoError(t, err)

			// Stripe instance with USD currency (missing secretKey so CreateProvider errors before any network call,
			// while still exercising CreateOrder's persisted Amount calculation).
			_, err = client.PaymentProviderInstance.Create().
				SetProviderKey(payment.TypeStripe).
				SetName("Stripe USD").
				SetConfig(`{"currency":"USD"}`).
				SetSupportedTypes("card").
				SetEnabled(true).
				Save(ctx)
			require.NoError(t, err)

			// 1. BEpusdt balance order ignores global BalanceRechargeMultiplier -> 1:1 USD
			bepResp, err := paySvc.CreateOrder(ctx, CreateOrderRequest{
				UserID:      user.ID,
				Amount:      100,
				PaymentType: payment.TypeBepusdt,
				OrderType:   payment.OrderTypeBalance,
				ClientIP:    "127.0.0.1",
				SrcHost:     "sub2.example.com",
			})
			require.NoError(t, err)
			assert.InDelta(t, 100.0, bepResp.Amount, 1e-9, "bepusdt must credit 1:1 USD ignoring BalanceRechargeMultiplier")
			assert.InDelta(t, 100.0, bepResp.PayAmount, 1e-9)
			assert.Equal(t, "USD", bepResp.Currency)
			assert.Equal(t, "https://pay.example.com/pay/checkout-counter/tr_mult_1", bepResp.PayURL)

			bepOrder, err := client.PaymentOrder.Get(ctx, bepResp.OrderID)
			require.NoError(t, err)
			assert.InDelta(t, 100.0, bepOrder.Amount, 1e-9)
			assert.Equal(t, "USD", PaymentOrderCurrency(bepOrder))

			// 2. Stripe balance order under the same config MUST still apply BalanceRechargeMultiplier
			_, stripeErr := paySvc.CreateOrder(ctx, CreateOrderRequest{
				UserID:      user.ID,
				Amount:      100,
				PaymentType: payment.TypeStripe,
				OrderType:   payment.OrderTypeBalance,
				ClientIP:    "127.0.0.1",
				SrcHost:     "sub2.example.com",
			})
			require.Error(t, stripeErr) // fails at CreateProvider due to missing secretKey, zero network calls

			stripeOrder, err := client.PaymentOrder.Query().
				Where(paymentorder.PaymentTypeEQ(payment.TypeStripe)).
				Only(ctx)
			require.NoError(t, err)
			multVal, err := strconv.ParseFloat(multiplier, 64)
			require.NoError(t, err)
			assert.InDelta(t, 100.0*multVal, stripeOrder.Amount, 1e-2, "stripe must still apply BalanceRechargeMultiplier")
		})
	}
}

func TestBepusdtCreateOrderSubscriptionUSD1To1(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	state := &bepusdtMockState{apiToken: "tok-sub", nextTradeID: "tr_sub_1"}
	srv := newBepusdtMockServer(t, state)
	defer srv.Close()

	client, cfgSvc, paySvc, userRepo, _ := setupBepusdtServiceHarness(t, map[string]string{
		SettingPaymentEnabled:           "true",
		SettingEnabledPaymentTypes:      "bepusdt",
		SettingSubscriptionUSDToCNYRate: "7.2",
		SettingBalanceRechargeMult:      "0.14",
	})
	user := createTestServiceUser(t, ctx, client, userRepo, "sub-usd@example.com")

	_, err := cfgSvc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey:    payment.TypeBepusdt,
		Name:           "BEpusdt Sub",
		SupportedTypes: []string{payment.TypeBepusdt},
		Enabled:        true,
		Config: map[string]string{
			"apiBase":   srv.URL,
			"apiToken":  "tok-sub",
			"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
			"returnUrl": "https://sub2.example.com/payment/result",
		},
	})
	require.NoError(t, err)

	plan, err := client.SubscriptionPlan.Create().
		SetGroupID(7).
		SetName("Pro Monthly").
		SetPrice(29.99).
		SetValidityDays(30).
		SetValidityUnit("day").
		SetForSale(true).
		Save(ctx)
	require.NoError(t, err)

	resp, err := paySvc.CreateOrder(ctx, CreateOrderRequest{
		UserID:      user.ID,
		PaymentType: payment.TypeBepusdt,
		OrderType:   payment.OrderTypeSubscription,
		PlanID:      plan.ID,
		ClientIP:    "127.0.0.1",
		SrcHost:     "sub2.example.com",
	})
	require.NoError(t, err)
	assert.InDelta(t, 29.99, resp.Amount, 1e-9)
	assert.InDelta(t, 29.99, resp.PayAmount, 1e-9, "subscription with bepusdt must charge 1:1 USD without SubscriptionUSDToCNYRate")
	assert.Equal(t, "USD", resp.Currency)
	require.Len(t, state.createCalls, 1)
	assert.InDelta(t, 29.99, state.createCalls[0]["amount"], 1e-9)
	assert.Equal(t, "USD", state.createCalls[0]["fiat"])
}

func TestBepusdtEndToEndLifecycleCreateWebhookMultiInstanceAuditAndPaid(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	state := &bepusdtMockState{apiToken: "tok-inst-2", nextTradeID: "tr_e2e_222"}
	srv := newBepusdtMockServer(t, state)
	defer srv.Close()

	client, cfgSvc, paySvc, userRepo, redeemRepo := setupBepusdtServiceHarness(t, map[string]string{
		SettingPaymentEnabled:      "true",
		SettingEnabledPaymentTypes: "bepusdt",
		SettingBalanceRechargeMult: "0.14",
	})
	user := createTestServiceUser(t, ctx, client, userRepo, "e2e@example.com")

	// Instance 1 (different token, disabled after order or kept enabled via least-amount/limits):
	// Make instance 1 have SingleMin=1000 so round-robin/limits pick instance 2 for $50,
	// while keeping BOTH instances enabled to prove multi-instance webhook routing by order_id!
	inst1, err := cfgSvc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey:    payment.TypeBepusdt,
		Name:           "BEpusdt Inst 1",
		SupportedTypes: []string{payment.TypeBepusdt},
		Enabled:        true,
		Limits:         `{"bepusdt":{"singleMin":1000}}`,
		Config: map[string]string{
			"apiBase":   srv.URL,
			"apiToken":  "tok-inst-1",
			"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
			"returnUrl": "https://sub2.example.com/payment/result",
		},
	})
	require.NoError(t, err)

	inst2, err := cfgSvc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey:    payment.TypeBepusdt,
		Name:           "BEpusdt Inst 2",
		SupportedTypes: []string{payment.TypeBepusdt},
		Enabled:        true,
		Limits:         `{"bepusdt":{"singleMax":500}}`,
		Config: map[string]string{
			"apiBase":         srv.URL,
			"apiToken":        "tok-inst-2",
			"notifyUrl":       "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
			"returnUrl":       "https://sub2.example.com/payment/result",
			"checkoutBaseUrl": "https://checkout.example.com/crypto",
		},
	})
	require.NoError(t, err)
	require.NotEqual(t, inst1.ID, inst2.ID)

	createResp, err := paySvc.CreateOrder(ctx, CreateOrderRequest{
		UserID:      user.ID,
		Amount:      50,
		PaymentType: payment.TypeBepusdt,
		OrderType:   payment.OrderTypeBalance,
		ClientIP:    "127.0.0.1",
		SrcHost:     "sub2.example.com",
	})
	require.NoError(t, err)
	assert.Equal(t, "https://checkout.example.com/crypto/pay/checkout-counter/tr_e2e_222", createResp.PayURL)

	// Multi-instance webhook routing by order_id (out_trade_no): must resolve inst2 (tok-inst-2), NOT inst1 (tok-inst-1)
	providers, err := paySvc.GetWebhookProviders(ctx, payment.TypeBepusdt, createResp.OutTradeNo)
	require.NoError(t, err)
	require.Len(t, providers, 1)

	webhookRaw := signBepusdtWebhookPayload(t, map[string]any{
		"trade_id":             "tr_e2e_222",
		"order_id":             createResp.OutTradeNo,
		"amount":               50.0,
		"actual_amount":        50.0123,
		"token":                "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		"block_transaction_id": "0xchainhash_e2e_abc",
		"status":               2,
	}, "tok-inst-2")

	notification, err := providers[0].VerifyNotification(ctx, webhookRaw, nil)
	require.NoError(t, err)
	require.NotNil(t, notification)

	require.NoError(t, paySvc.HandlePaymentNotification(ctx, notification, providers[0].ProviderKey()))
	// Duplicate webhook delivery must be idempotent
	require.NoError(t, paySvc.HandlePaymentNotification(ctx, notification, providers[0].ProviderKey()))

	reloaded, err := client.PaymentOrder.Get(ctx, createResp.OrderID)
	require.NoError(t, err)
	assert.Equal(t, OrderStatusCompleted, reloaded.Status)
	assert.Equal(t, "tr_e2e_222", reloaded.PaymentTradeNo)
	assert.InDelta(t, 50.0, userRepo.getByIDUser.Balance, 1e-9)
	assert.Len(t, redeemRepo.useCalls, 1)

	// Audit logs: BEPUSDT_TX_VERIFIED (recorded once) and ORDER_PAID
	txAudits, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(createResp.OrderID, 10)),
			paymentauditlog.ActionEQ(bepusdtTxVerifiedAuditAction),
		).
		All(ctx)
	require.NoError(t, err)
	require.Len(t, txAudits, 1)
	assert.Contains(t, txAudits[0].Detail, `"trade_id":"tr_e2e_222"`)
	assert.Contains(t, txAudits[0].Detail, `"block_transaction_id":"0xchainhash_e2e_abc"`)
	assert.Contains(t, txAudits[0].Detail, `"currency":"USD"`)

	paidAuditCount, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(createResp.OrderID, 10)),
			paymentauditlog.ActionEQ("ORDER_PAID"),
		).
		Count(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, paidAuditCount)
}

func TestBepusdtCancelOrderReleasesLock(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	state := &bepusdtMockState{apiToken: "tok-cancel", nextTradeID: "tr_cancel_lock_1"}
	srv := newBepusdtMockServer(t, state)
	defer srv.Close()

	client, cfgSvc, paySvc, userRepo, _ := setupBepusdtServiceHarness(t, map[string]string{
		SettingPaymentEnabled:      "true",
		SettingEnabledPaymentTypes: "bepusdt",
	})
	user := createTestServiceUser(t, ctx, client, userRepo, "cancel@example.com")

	_, err := cfgSvc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey:    payment.TypeBepusdt,
		Name:           "BEpusdt Cancel",
		SupportedTypes: []string{payment.TypeBepusdt},
		Enabled:        true,
		Config: map[string]string{
			"apiBase":   srv.URL,
			"apiToken":  "tok-cancel",
			"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
			"returnUrl": "https://sub2.example.com/payment/result",
		},
	})
	require.NoError(t, err)

	createResp, err := paySvc.CreateOrder(ctx, CreateOrderRequest{
		UserID:      user.ID,
		Amount:      20,
		PaymentType: payment.TypeBepusdt,
		OrderType:   payment.OrderTypeBalance,
		ClientIP:    "127.0.0.1",
		SrcHost:     "sub2.example.com",
	})
	require.NoError(t, err)

	result, err := paySvc.CancelOrder(ctx, createResp.OrderID, user.ID)
	require.NoError(t, err)
	assert.Equal(t, checkPaidResultCancelled, result)

	state.mu.Lock()
	cancelCalls := append([]map[string]any(nil), state.cancelCalls...)
	state.mu.Unlock()
	require.Len(t, cancelCalls, 1)
	assert.Equal(t, "tr_cancel_lock_1", cancelCalls[0]["trade_id"])

	reloaded, err := client.PaymentOrder.Get(ctx, createResp.OrderID)
	require.NoError(t, err)
	assert.Equal(t, OrderStatusCancelled, reloaded.Status)
}

func TestBepusdtExpireTimedOutOrdersNotBlockedByQueryOrder(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	state := &bepusdtMockState{apiToken: "tok-expire", nextTradeID: "tr_expire_lock_1"}
	srv := newBepusdtMockServer(t, state)
	defer srv.Close()

	client, cfgSvc, paySvc, userRepo, _ := setupBepusdtServiceHarness(t, map[string]string{
		SettingPaymentEnabled:      "true",
		SettingEnabledPaymentTypes: "bepusdt",
	})
	user := createTestServiceUser(t, ctx, client, userRepo, "expire@example.com")

	_, err := cfgSvc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey:    payment.TypeBepusdt,
		Name:           "BEpusdt Expire",
		SupportedTypes: []string{payment.TypeBepusdt},
		Enabled:        true,
		Config: map[string]string{
			"apiBase":   srv.URL,
			"apiToken":  "tok-expire",
			"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
			"returnUrl": "https://sub2.example.com/payment/result",
		},
	})
	require.NoError(t, err)

	createResp, err := paySvc.CreateOrder(ctx, CreateOrderRequest{
		UserID:      user.ID,
		Amount:      35,
		PaymentType: payment.TypeBepusdt,
		OrderType:   payment.OrderTypeBalance,
		ClientIP:    "127.0.0.1",
		SrcHost:     "sub2.example.com",
	})
	require.NoError(t, err)

	// Expire 1 minute ago (well inside 1h paymentExpiryQueryRetryWindow) — defensive QueryOrder must NOT block expiry.
	_, err = client.PaymentOrder.UpdateOneID(createResp.OrderID).
		SetExpiresAt(time.Now().Add(-time.Minute)).
		Save(ctx)
	require.NoError(t, err)

	expired, err := paySvc.ExpireTimedOutOrders(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, expired)

	state.mu.Lock()
	cancelCalls := append([]map[string]any(nil), state.cancelCalls...)
	state.mu.Unlock()
	require.Len(t, cancelCalls, 1)
	assert.Equal(t, "tr_expire_lock_1", cancelCalls[0]["trade_id"])

	reloaded, err := client.PaymentOrder.Get(ctx, createResp.OrderID)
	require.NoError(t, err)
	assert.Equal(t, OrderStatusExpired, reloaded.Status)
}

func TestBepusdtRefundConfigAndPrepareRefundRejected(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	client, cfgSvc, paySvc, userRepo, _ := setupBepusdtServiceHarness(t, map[string]string{
		SettingPaymentEnabled:      "true",
		SettingEnabledPaymentTypes: "bepusdt",
	})
	user := createTestServiceUser(t, ctx, client, userRepo, "refund-reject@example.com")

	validCfg := map[string]string{
		"apiBase":   "http://bepusdt:8080",
		"apiToken":  "tok-refund",
		"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
		"returnUrl": "https://sub2.example.com/payment/result",
	}

	// CreateProviderInstance rejects refund_enabled=true or allow_user_refund=true
	for _, tc := range []struct {
		name            string
		refundEnabled   bool
		allowUserRefund bool
	}{
		{name: "refund_enabled=true", refundEnabled: true, allowUserRefund: false},
		{name: "allow_user_refund=true", refundEnabled: false, allowUserRefund: true},
		{name: "both true", refundEnabled: true, allowUserRefund: true},
	} {
		_, err := cfgSvc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
			ProviderKey:     payment.TypeBepusdt,
			Name:            "BEpusdt " + tc.name,
			SupportedTypes:  []string{payment.TypeBepusdt},
			Enabled:         true,
			RefundEnabled:   tc.refundEnabled,
			AllowUserRefund: tc.allowUserRefund,
			Config:          validCfg,
		})
		require.Error(t, err, tc.name)
		assert.Equal(t, "REFUND_UNSUPPORTED", infraerrors.Reason(err))
	}

	inst, err := cfgSvc.CreateProviderInstance(ctx, CreateProviderInstanceRequest{
		ProviderKey:    payment.TypeBepusdt,
		Name:           "BEpusdt Valid",
		SupportedTypes: []string{payment.TypeBepusdt},
		Enabled:        true,
		Config:         validCfg,
	})
	require.NoError(t, err)

	// UpdateProviderInstance rejects refund_enabled=true or allow_user_refund=true
	_, err = cfgSvc.UpdateProviderInstance(ctx, inst.ID, UpdateProviderInstanceRequest{
		RefundEnabled: boolPtrValue(true),
	})
	require.Error(t, err)
	assert.Equal(t, "REFUND_UNSUPPORTED", infraerrors.Reason(err))

	_, err = cfgSvc.UpdateProviderInstance(ctx, inst.ID, UpdateProviderInstanceRequest{
		AllowUserRefund: boolPtrValue(true),
	})
	require.Error(t, err)
	assert.Equal(t, "REFUND_UNSUPPORTED", infraerrors.Reason(err))

	// PrepareRefund rejects bepusdt orders with REFUND_DISABLED
	instIDStr := strconv.FormatInt(inst.ID, 10)
	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(50).
		SetPayAmount(50).
		SetFeeRate(0).
		SetRechargeCode("BEP-REFUND-TEST").
		SetOutTradeNo("sub2_bep_refund_1").
		SetPaymentType(payment.TypeBepusdt).
		SetPaymentTradeNo("tr_bep_refund_1").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusCompleted).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetPaidAt(time.Now()).
		SetClientIP("127.0.0.1").
		SetSrcHost("sub2.example.com").
		SetProviderInstanceID(instIDStr).
		SetProviderKey(payment.TypeBepusdt).
		Save(ctx)
	require.NoError(t, err)

	plan, res, err := paySvc.PrepareRefund(ctx, order.ID, 0, "user requested", false, false)
	assert.Nil(t, plan)
	assert.Nil(t, res)
	require.Error(t, err)
	assert.Equal(t, "REFUND_DISABLED", infraerrors.Reason(err))
}
