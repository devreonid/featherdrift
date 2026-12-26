package remoteconfig

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestGetConfigSuccessAndTraversalRejection(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "default.json"), []byte(`{"maintenance":false}`), 0o600); err != nil {
		t.Fatalf("write test config: %v", err)
	}

	h := NewHandler(dir)

	t.Run("valid config", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/config/default", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("name", "default")
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

		rec := httptest.NewRecorder()
		h.Get(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d (%s)", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("ETag") == "" {
			t.Fatalf("expected ETag header to be set")
		}
	})

	t.Run("path traversal rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/config/..", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("name", "../../etc/passwd")
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

		rec := httptest.NewRecorder()
		h.Get(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400, got %d", rec.Code)
		}
	})
}

func TestSessionCatalogAndAssets(t *testing.T) {
	cfgDir := t.TempDir()
	assetsDir := t.TempDir()

	h := NewHandlerWithOptions(cfgDir, Options{
		AssetsDir:     assetsDir,
		PublicBaseURL: "https://abgo.example.com",
	})

	t.Run("missing session.json falls back to {}", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.SessionConfig(rec, httptest.NewRequest(http.MethodGet, "/configuration/1.0/sessions/my", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != "{}" {
			t.Fatalf("expected 200 {}, got %d %q", rec.Code, rec.Body.String())
		}
	})

	t.Run("valid flat session.json", func(t *testing.T) {
		_ = os.WriteFile(filepath.Join(cfgDir, "session.json"), []byte(`{"motd":"hello","adsEnabled":false,"maxRetry":3}`), 0o600)
		rec := httptest.NewRecorder()
		h.SessionConfig(rec, httptest.NewRequest(http.MethodGet, "/configuration/1.0/sessions/my", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"motd":"hello"`) {
			t.Fatalf("expected session.json served, got %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("nested session.json rejected", func(t *testing.T) {
		_ = os.WriteFile(filepath.Join(cfgDir, "session.json"), []byte(`{"nested":{"bad":true}}`), 0o600)
		rec := httptest.NewRecorder()
		h.SessionConfig(rec, httptest.NewRequest(http.MethodGet, "/configuration/1.0/sessions/my", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 for non-flat session.json, got %d", rec.Code)
		}
	})

	t.Run("catalog.json", func(t *testing.T) {
		_ = os.WriteFile(filepath.Join(cfgDir, "catalog.json"), []byte(`{"products":[{"id":"starter_pack"}]}`), 0o600)
		rec := httptest.NewRecorder()
		h.CatalogProducts(rec, httptest.NewRequest(http.MethodGet, "/catalog/3.0/products", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"starter_pack"`) {
			t.Fatalf("expected catalog.json served, got %d %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("assets lookup and serve", func(t *testing.T) {
		_ = os.WriteFile(filepath.Join(assetsDir, "banner.bin"), []byte("ASSET-DATA"), 0o600)
		_ = os.WriteFile(filepath.Join(cfgDir, "assets.json"), []byte(`{"assets":[{"name":"banner","file":"banner.bin","os":"Android"}]}`), 0o600)

		rec := httptest.NewRecorder()
		h.AssetsLookup(rec, httptest.NewRequest(http.MethodGet, "/assets/2.0/asset?assetNames=banner", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"cdnURL":"https://abgo.example.com/assets/2.0/files/banner"`) || !strings.Contains(rec.Body.String(), `"size":10`) {
			t.Fatalf("unexpected assets lookup: %d %s", rec.Code, rec.Body.String())
		}

		r := chi.NewRouter()
		r.Get("/assets/2.0/files/{name}", h.ServeAssetFile)
		rec2 := httptest.NewRecorder()
		r.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/assets/2.0/files/banner", nil))
		if rec2.Code != http.StatusOK || rec2.Body.String() != "ASSET-DATA" {
			t.Fatalf("ServeAssetFile failed: %d %q", rec2.Code, rec2.Body.String())
		}
	})
}
