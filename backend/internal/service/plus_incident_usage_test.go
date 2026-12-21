//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Use the real forward and settlement paths with an in-process transport.
// A different final request models a token provider refresh or redirect.
type incidentTransport struct {
	*anthropicHTTPUpstreamRecorder
	mode string
}

func (u *incidentTransport) DoWithTLS(req *http.Request, proxyURL string, id int64, n int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	resp, err := u.Do(req, proxyURL, id, n)
	resp.Request = req.Clone(req.Context())
	switch u.mode {
	case "unbound":
		resp.Request = nil
	case "rotated":
		resp.Request.Header.Del("x-api-key")
		resp.Request.Header.Set("Authorization", "Bearer different-fixture")
	}
	return resp, err
}

func TestPlusIncidentUsage(t *testing.T) {
	before := plusUsage.Load()
	t.Cleanup(func() { plusUsage.Store(before) })
	for _, typ := range []string{AccountTypeOAuth, AccountTypeSetupToken, AccountTypeAPIKey} {
		for _, mode := range []string{"success", "rotated", "unbound", "partial", "other-account", "changed-at-settlement", "no-start"} {
			t.Run(typ+"/"+mode, func(t *testing.T) {
				a := newAnthropicOAuthAccountForPartialUsageTest()
				a.Type = typ
				if typ == AccountTypeAPIKey {
					a = newAnthropicAPIKeyAccountForTest()
				}
				start := time.Now().Add(-time.Second)
				if mode == "no-start" {
					start = time.Time{}
				}
				calls := 0
				SetPlusUsageObserver(func(got *Account, at time.Time) {
					calls++
					if got.ID != a.ID || !at.Equal(start) {
						t.Error("wrong account or start time")
					}
				})
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				stream := "false"
				content := "application/json"
				data := "{\"type\":\"message\",\"model\":\"claude-sonnet-4\",\"content\":[{\"type\":\"text\",\"text\":\"ok\"}],\"usage\":{\"input_tokens\":11,\"output_tokens\":5}}"
				if mode == "partial" {
					stream = "true"
					content = "text/event-stream"
					data = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"usage\":{\"input_tokens\":11}}}\n\n"
				}
				req, err := ParseGatewayRequest(NewRequestBodyRef([]byte("{\"model\":\"claude-sonnet-4\",\"stream\":"+stream+",\"messages\":[{\"role\":\"user\",\"content\":\"ok\"}]}")), PlatformAnthropic)
				require.NoError(t, err)
				svc := newForwardPartialUsageServiceForTest(nil)
				svc.httpUpstream = &incidentTransport{&anthropicHTTPUpstreamRecorder{resp: &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{content}}, Body: io.NopCloser(strings.NewReader(data))}}, mode}
				result, err := svc.Forward(context.Background(), c, a, req)
				if mode == "partial" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
				require.NotNil(t, result)
				if mode == "changed-at-settlement" {
					a.Credentials = map[string]any{"api_key": "after", "access_token": "after"}
				}
				if mode == "other-account" {
					a.ID++
				}
				logs := &openAIRecordUsageLogRepoStub{inserted: true}
				bill := newGatewayRecordUsageServiceForTest(logs, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
				bill.cfg.RunMode = config.RunModeSimple
				require.NoError(t, bill.RecordUsage(context.Background(), &RecordUsageInput{Result: result, APIKey: &APIKey{ID: 1}, User: &User{ID: 2}, Account: a, PricingAt: start}))
				require.Equal(t, 1, logs.calls, "billing unchanged")
				want := 0
				if mode == "success" {
					want = 1
				}
				require.Equal(t, want, calls, "only successful, bound exchanges prove recovery")
			})
		}
	}
}
