//go:build embed

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/web"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubPublicSettingsProvider struct{}

func (stubPublicSettingsProvider) GetPublicSettingsForInjection(ctx context.Context) (any, error) {
	return map[string]any{"site_name": "Sub2API"}, nil
}

func TestSPAMissingAssetsReturn404AndClientRoutesServeIndex(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.True(t, web.HasEmbeddedFrontend(), "embedded frontend dist is required for embed tests")

	t.Run("frontend_server_middleware", func(t *testing.T) {
		frontendServer, err := web.NewFrontendServer(stubPublicSettingsProvider{})
		require.NoError(t, err)

		r := gin.New()
		r.Use(middleware2.SecurityHeaders(config.CSPConfig{Enabled: true}, nil))
		r.Use(frontendServer.Middleware())

		for _, assetPath := range []string{
			"/assets/missing-deadbeef.js",
			"/assets/missing-deadbeef.css",
			"/missing-bundle.js",
			"/assets",
		} {
			t.Run(assetPath, func(t *testing.T) {
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, assetPath, nil)
				r.ServeHTTP(w, req)

				assert.Equal(t, http.StatusNotFound, w.Code)
				assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
				assert.NotContains(t, w.Header().Get("Content-Type"), "text/html")
			})
		}

		for _, spaPath := range []string{
			"/admin/dispatch/overview",
			"/admin/dispatch/groups/1",
		} {
			t.Run(spaPath, func(t *testing.T) {
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, spaPath, nil)
				r.ServeHTTP(w, req)

				assert.Equal(t, http.StatusOK, w.Code)
				assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
				assert.Contains(t, w.Body.String(), "<!doctype html>")
			})
		}
	})

	t.Run("legacy_serve_embedded_frontend", func(t *testing.T) {
		r := gin.New()
		r.Use(middleware2.SecurityHeaders(config.CSPConfig{Enabled: true}, nil))
		r.Use(web.ServeEmbeddedFrontend())

		wAsset := httptest.NewRecorder()
		r.ServeHTTP(wAsset, httptest.NewRequest(http.MethodGet, "/assets/missing-deadbeef.js", nil))
		assert.Equal(t, http.StatusNotFound, wAsset.Code)
		assert.Equal(t, "no-store", wAsset.Header().Get("Cache-Control"))
		assert.NotContains(t, wAsset.Header().Get("Content-Type"), "text/html")

		wSPA := httptest.NewRecorder()
		r.ServeHTTP(wSPA, httptest.NewRequest(http.MethodGet, "/admin/dispatch/overview", nil))
		assert.Equal(t, http.StatusOK, wSPA.Code)
		assert.Contains(t, wSPA.Header().Get("Content-Type"), "text/html")
		assert.Contains(t, wSPA.Body.String(), "<!doctype html>")
	})
}
