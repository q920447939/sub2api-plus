//go:build unit

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/ent/paymentauditlog"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/payment/provider"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "modernc.org/sqlite"
)

type bepusdtWebhookUserRepoStub struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *bepusdtWebhookUserRepoStub) GetByID(_ context.Context, id int64) (*service.User, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

func (r *bepusdtWebhookUserRepoStub) UpdateBalance(_ context.Context, id int64, amount float64) error {
	u, ok := r.users[id]
	if !ok {
		return service.ErrUserNotFound
	}
	u.Balance += amount
	return nil
}

type bepusdtWebhookRedeemRepoStub struct {
	service.RedeemCodeRepository
	codes map[string]*service.RedeemCode
	seq   int64
}

func (r *bepusdtWebhookRedeemRepoStub) Create(_ context.Context, code *service.RedeemCode) error {
	if r.codes == nil {
		r.codes = make(map[string]*service.RedeemCode)
	}
	r.seq++
	cp := *code
	cp.ID = r.seq
	code.ID = cp.ID
	r.codes[cp.Code] = &cp
	return nil
}

func (r *bepusdtWebhookRedeemRepoStub) GetByID(_ context.Context, id int64) (*service.RedeemCode, error) {
	for _, rc := range r.codes {
		if rc.ID == id {
			cp := *rc
			return &cp, nil
		}
	}
	return nil, service.ErrRedeemCodeNotFound
}

func (r *bepusdtWebhookRedeemRepoStub) GetByCode(_ context.Context, code string) (*service.RedeemCode, error) {
	rc, ok := r.codes[code]
	if !ok {
		return nil, service.ErrRedeemCodeNotFound
	}
	cp := *rc
	return &cp, nil
}

func (r *bepusdtWebhookRedeemRepoStub) Use(_ context.Context, id, userID int64) error {
	for k, rc := range r.codes {
		if rc.ID != id {
			continue
		}
		now := time.Now().UTC()
		rc.Status = service.StatusUsed
		rc.UsedBy = &userID
		rc.UsedAt = &now
		r.codes[k] = rc
		return nil
	}
	return service.ErrRedeemCodeNotFound
}

type bepusdtWebhookRedeemCacheStub struct{}

func (c *bepusdtWebhookRedeemCacheStub) GetRedeemAttemptCount(context.Context, int64) (int, error) {
	return 0, nil
}
func (c *bepusdtWebhookRedeemCacheStub) IncrementRedeemAttemptCount(context.Context, int64) error {
	return nil
}
func (c *bepusdtWebhookRedeemCacheStub) AcquireRedeemLock(context.Context, string, time.Duration) (bool, error) {
	return true, nil
}
func (c *bepusdtWebhookRedeemCacheStub) ReleaseRedeemLock(context.Context, string) error {
	return nil
}

func newBepusdtWebhookTestClient(t *testing.T) *dbent.Client {
	t.Helper()
	dbName := fmt.Sprintf(
		"file:%s?mode=memory&cache=shared",
		strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()),
	)
	db, err := sql.Open("sqlite", dbName)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func signBepusdtHandlerWebhook(t *testing.T, fields map[string]any, token string) []byte {
	t.Helper()
	rawNoSig, err := json.Marshal(fields)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(rawNoSig, &m))
	fields["signature"] = provider.EpusdtSign(m, token)
	raw, err := json.Marshal(fields)
	require.NoError(t, err)
	return raw
}

func TestBepusdtWebhookHelpers(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	assert.Equal(t, "sub2_bep_123", extractOutTradeNo(`{"order_id":" sub2_bep_123 ","trade_id":"tr_1"}`, payment.TypeBepusdt))
	assert.Equal(t, "", extractOutTradeNo(`invalid-json`, payment.TypeBepusdt))

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	writeSuccessResponse(c, payment.TypeBepusdt)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "ok", w.Body.String())
}

func TestBepusdtWebhookHandlerRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)

	setupRouter := func(t *testing.T, multiInstance bool) (*gin.Engine, *dbent.Client, *bepusdtWebhookUserRepoStub, *dbent.PaymentOrder) {
		t.Helper()
		ctx := context.Background()
		client := newBepusdtWebhookTestClient(t)
		_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
		require.NoError(t, err)

		encKey := []byte("0123456789abcdef0123456789abcdef")
		cfgSvc := service.NewPaymentConfigService(client, nil, encKey)

		if multiInstance {
			_, err = cfgSvc.CreateProviderInstance(ctx, service.CreateProviderInstanceRequest{
				ProviderKey:    payment.TypeBepusdt,
				Name:           "BEpusdt Alpha",
				SupportedTypes: []string{payment.TypeBepusdt},
				Enabled:        true,
				Config: map[string]string{
					"apiBase":   "http://bepusdt-a:8080",
					"apiToken":  "tok-alpha",
					"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
				},
			})
			require.NoError(t, err)
		}

		instBeta, err := cfgSvc.CreateProviderInstance(ctx, service.CreateProviderInstanceRequest{
			ProviderKey:    payment.TypeBepusdt,
			Name:           "BEpusdt Beta",
			SupportedTypes: []string{payment.TypeBepusdt},
			Enabled:        true,
			Config: map[string]string{
				"apiBase":   "http://bepusdt-b:8080",
				"apiToken":  "tok-beta",
				"notifyUrl": "https://sub2.example.com/api/v1/payment/webhook/bepusdt",
			},
		})
		require.NoError(t, err)

		u, err := client.User.Create().
			SetEmail("wh-user@example.com").
			SetPasswordHash("hash").
			SetUsername("wh-user").
			Save(ctx)
		require.NoError(t, err)

		userRepo := &bepusdtWebhookUserRepoStub{
			users: map[int64]*service.User{
				u.ID: {
					ID:       u.ID,
					Email:    u.Email,
					Username: u.Username,
					Status:   payment.EntityStatusActive,
					Balance:  0,
				},
			},
		}
		redeemRepo := &bepusdtWebhookRedeemRepoStub{}
		redeemSvc := service.NewRedeemService(redeemRepo, userRepo, nil, &bepusdtWebhookRedeemCacheStub{}, nil, client, nil, nil)
		lb := payment.NewDefaultLoadBalancer(client, encKey)
		registry := payment.NewRegistry()
		paySvc := service.NewPaymentService(client, registry, lb, redeemSvc, nil, cfgSvc, userRepo, nil, nil)

		instIDStr := strconv.FormatInt(instBeta.ID, 10)
		order, err := client.PaymentOrder.Create().
			SetUserID(u.ID).
			SetUserEmail(u.Email).
			SetUserName(u.Username).
			SetAmount(42).
			SetPayAmount(42).
			SetFeeRate(0).
			SetRechargeCode("WH-RC-1").
			SetOutTradeNo("sub2_wh_order_beta").
			SetPaymentType(payment.TypeBepusdt).
			SetPaymentTradeNo("tr_wh_init").
			SetOrderType(payment.OrderTypeBalance).
			SetStatus(service.OrderStatusPending).
			SetExpiresAt(time.Now().Add(time.Hour)).
			SetClientIP("127.0.0.1").
			SetSrcHost("sub2.example.com").
			SetProviderInstanceID(instIDStr).
			SetProviderKey(payment.TypeBepusdt).
			SetProviderSnapshot(map[string]any{
				"schema_version":       2,
				"provider_instance_id": instIDStr,
				"provider_key":         payment.TypeBepusdt,
				"currency":             "USD",
			}).
			Save(ctx)
		require.NoError(t, err)

		whHandler := NewPaymentWebhookHandler(paySvc, registry)
		r := gin.New()
		r.POST("/api/v1/payment/webhook/bepusdt", whHandler.BepusdtWebhook)
		return r, client, userRepo, order
	}

	postWebhook := func(r *gin.Engine, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/payment/webhook/bepusdt", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	t.Run("multi-instance order_id routing handles status=1, status=3, invalid sig, and status=2 paid", func(t *testing.T) {
		r, client, userRepo, order := setupRouter(t, true)
		ctx := context.Background()

		// 1. status=1 waiting -> HTTP 200 "ok", order stays PENDING
		w1 := postWebhook(r, signBepusdtHandlerWebhook(t, map[string]any{
			"trade_id": "tr_wh_init",
			"order_id": order.OutTradeNo,
			"amount":   42,
			"status":   1,
		}, "tok-beta"))
		assert.Equal(t, http.StatusOK, w1.Code)
		assert.Equal(t, "ok", w1.Body.String())

		// 2. status=3 timeout -> HTTP 200 "ok", order stays PENDING
		w3 := postWebhook(r, signBepusdtHandlerWebhook(t, map[string]any{
			"trade_id": "tr_wh_init",
			"order_id": order.OutTradeNo,
			"amount":   42,
			"status":   3,
		}, "tok-beta"))
		assert.Equal(t, http.StatusOK, w3.Code)
		assert.Equal(t, "ok", w3.Body.String())

		// 3. invalid signature (signed with wrong instance token tok-alpha) -> HTTP 400
		wBad := postWebhook(r, signBepusdtHandlerWebhook(t, map[string]any{
			"trade_id":             "tr_wh_paid_1",
			"order_id":             order.OutTradeNo,
			"amount":               42,
			"actual_amount":        42.01,
			"block_transaction_id": "0xbad",
			"status":               2,
		}, "tok-alpha"))
		assert.Equal(t, http.StatusBadRequest, wBad.Code)
		assert.Equal(t, "verify failed", wBad.Body.String())

		stillPending, err := client.PaymentOrder.Get(ctx, order.ID)
		require.NoError(t, err)
		assert.Equal(t, service.OrderStatusPending, stillPending.Status)

		// 4. status=2 paid (signed with pinned instance token tok-beta) -> HTTP 200 "ok", COMPLETED + audit
		wPaid := postWebhook(r, signBepusdtHandlerWebhook(t, map[string]any{
			"trade_id":             "tr_wh_paid_1",
			"order_id":             order.OutTradeNo,
			"amount":               42,
			"actual_amount":        42.005,
			"token":                "USDT",
			"block_transaction_id": "0xchain_wh_paid_1",
			"status":               2,
		}, "tok-beta"))
		assert.Equal(t, http.StatusOK, wPaid.Code)
		assert.Equal(t, "ok", wPaid.Body.String())

		completed, err := client.PaymentOrder.Get(ctx, order.ID)
		require.NoError(t, err)
		assert.Equal(t, service.OrderStatusCompleted, completed.Status)
		assert.Equal(t, "tr_wh_paid_1", completed.PaymentTradeNo)
		assert.InDelta(t, 42.0, userRepo.users[order.UserID].Balance, 1e-9)

		txAudit, err := client.PaymentAuditLog.Query().
			Where(
				paymentauditlog.OrderIDEQ(strconv.FormatInt(order.ID, 10)),
				paymentauditlog.ActionEQ("BEPUSDT_TX_VERIFIED"),
			).
			Only(ctx)
		require.NoError(t, err)
		assert.Contains(t, txAudit.Detail, `"block_transaction_id":"0xchain_wh_paid_1"`)
	})

	t.Run("unknown order_id acks with HTTP 200 ok", func(t *testing.T) {
		r, _, _, _ := setupRouter(t, false)

		wUnknown := postWebhook(r, signBepusdtHandlerWebhook(t, map[string]any{
			"trade_id":             "tr_unknown",
			"order_id":             "sub2_nonexistent_order",
			"amount":               10,
			"actual_amount":        10,
			"block_transaction_id": "0xunknown",
			"status":               2,
		}, "tok-beta"))
		assert.Equal(t, http.StatusOK, wUnknown.Code)
		assert.Equal(t, "ok", wUnknown.Body.String())
	})
}
