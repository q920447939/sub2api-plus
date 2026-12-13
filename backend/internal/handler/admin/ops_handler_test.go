package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type opsErrorCaptureRepo struct {
	service.OpsRepository
	lastFilter *service.OpsErrorLogFilter
}

func (r *opsErrorCaptureRepo) ListErrorLogs(_ context.Context, filter *service.OpsErrorLogFilter) (*service.OpsErrorLogList, error) {
	r.lastFilter = filter
	return &service.OpsErrorLogList{
		Errors:   []*service.OpsErrorLog{},
		Total:    0,
		Page:     filter.Page,
		PageSize: filter.PageSize,
	}, nil
}

func newOpsErrorsTestRouter(handler *OpsHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/request-errors", handler.ListRequestErrors)
	r.GET("/upstream-errors", handler.ListUpstreamErrors)
	return r
}

func TestOpsHandler_ListRequestAndUpstreamErrors_UserIDFilter(t *testing.T) {
	for _, path := range []string{"/request-errors", "/upstream-errors"} {
		t.Run(path, func(t *testing.T) {
			repo := &opsErrorCaptureRepo{}
			svc := service.NewOpsService(repo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			h := NewOpsHandler(svc)
			r := newOpsErrorsTestRouter(h)

			// 1. 合法正整数 user_id 应透传给 OpsErrorLogFilter.UserID
			wOK := httptest.NewRecorder()
			r.ServeHTTP(wOK, httptest.NewRequest(http.MethodGet, path+"?user_id=1000042", nil))
			if wOK.Code != http.StatusOK {
				t.Fatalf("valid user_id status=%d, want 200: %s", wOK.Code, wOK.Body.String())
			}
			if repo.lastFilter == nil || repo.lastFilter.UserID == nil || *repo.lastFilter.UserID != 1000042 {
				t.Fatalf("UserID filter=%+v, want 1000042", repo.lastFilter)
			}

			// 2. 空 user_id 应忽略
			repo.lastFilter = nil
			wEmpty := httptest.NewRecorder()
			r.ServeHTTP(wEmpty, httptest.NewRequest(http.MethodGet, path+"?user_id=", nil))
			if wEmpty.Code != http.StatusOK {
				t.Fatalf("empty user_id status=%d, want 200", wEmpty.Code)
			}
			if repo.lastFilter == nil || repo.lastFilter.UserID != nil {
				t.Fatalf("empty user_id should leave filter.UserID nil, got %+v", repo.lastFilter)
			}

			// 3. 非法 user_id（非数字 / 0 / 负数）返回 400 Invalid user_id
			for _, bad := range []string{"abc", "0", "-5"} {
				wBad := httptest.NewRecorder()
				r.ServeHTTP(wBad, httptest.NewRequest(http.MethodGet, path+"?user_id="+bad, nil))
				if wBad.Code != http.StatusBadRequest {
					t.Fatalf("user_id=%q status=%d, want 400: %s", bad, wBad.Code, wBad.Body.String())
				}
			}
		})
	}
}
