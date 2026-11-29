//go:build unit

package service

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeAttemptObserver struct {
	begun    []string // requestID|model
	ended    []bool
	failed   []int
	messages []string // 上游原话
}

func (f *fakeAttemptObserver) BeginAttempt(requestID string, _ int64, model string) func(bool) {
	f.begun = append(f.begun, requestID+"|"+model)
	return func(canceled bool) { f.ended = append(f.ended, canceled) }
}

func (f *fakeAttemptObserver) AttemptFailed(_ string, _ int64, status int, _, _, message string) {
	f.failed = append(f.failed, status)
	f.messages = append(f.messages, message)
}

func usePlusAttemptObserver(t *testing.T, o PlusAttemptObserver) {
	t.Helper()
	prev := plusAttempts.Load()
	SetPlusAttemptObserver(o)
	t.Cleanup(func() { plusAttempts.Store(prev) })
}

func TestPlusRuntimeAcquireSlotSettlesOnRelease(t *testing.T) {
	f := &fakeAttemptObserver{}
	usePlusAttemptObserver(t, f)
	svc := NewConcurrencyService(stubConcurrencyCache{})
	ctx, cancel := context.WithCancel(context.WithValue(withModel("claude-sonnet-5"), ctxkey.RequestID, "rid-1"))

	res, err := svc.AcquireAccountSlot(ctx, 7, 3)
	require.NoError(t, err)
	require.True(t, res.Acquired)
	require.Equal(t, []string{"rid-1|claude-sonnet-5"}, f.begun)
	require.Empty(t, f.ended, "settled only when the slot is released")
	cancel()
	res.ReleaseFunc()
	require.Equal(t, []bool{true}, f.ended, "client went away")

	// 不限并发（maxConcurrency <= 0）也算一次尝试
	res, err = svc.AcquireAccountSlot(withModel("m"), 7, 0)
	require.NoError(t, err)
	res.ReleaseFunc()
	require.Equal(t, []bool{true, false}, f.ended)
}

func TestPlusRuntimeUpstreamErrorReported(t *testing.T) {
	f := &fakeAttemptObserver{}
	usePlusAttemptObserver(t, f)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/messages", nil).WithContext(context.WithValue(context.Background(), ctxkey.RequestID, "rid-2"))

	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{AccountID: 7, UpstreamStatusCode: 503, Message: "No available channel for model m"})
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{UpstreamStatusCode: 502}) // 不知道账号：不报
	require.Equal(t, []int{503}, f.failed)
	require.Equal(t, []string{"No available channel for model m"}, f.messages, "upstream message reaches the observer")
	v, _ := c.Get(OpsUpstreamErrorsKey)
	require.Len(t, v.([]*OpsUpstreamErrorEvent), 2, "upstream bookkeeping unchanged")
}

func TestPlusRuntimeNoObserverIsUpstreamBehaviour(t *testing.T) {
	prev := plusAttempts.Load()
	plusAttempts.Store(nil)
	t.Cleanup(func() { plusAttempts.Store(prev) })
	res, err := NewConcurrencyService(stubConcurrencyCache{}).AcquireAccountSlot(context.Background(), 7, 3)
	require.NoError(t, err)
	require.True(t, res.Acquired)
	res.ReleaseFunc()
}
