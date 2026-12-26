package nebula

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVerifySignatureMiddleware(t *testing.T) {
	fixedNow := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return fixedNow }

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	})

	t.Run("disabled when key or secret empty", func(t *testing.T) {
		mw := verifySignatureMiddlewareWithClock("", "", 15*time.Minute, clock)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/createteam", strings.NewReader(`{"a":1}`))
		mw(okHandler).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 pass-through, got %d", rec.Code)
		}
	})

	mw := verifySignatureMiddlewareWithClock("test-access-key", "test-secret-key", 15*time.Minute, clock)

	t.Run("valid signed POST request preserves body", func(t *testing.T) {
		payload := []byte(`{"Leader":"p1"}`)
		req := httptest.NewRequest(http.MethodPost, "http://nebula.example.com/teamapi/abk/1.0/createteam?foo=bar", bytes.NewReader(payload))
		signXNRequest(req, payload, "test-access-key", "test-secret-key", fixedNow)

		rec := httptest.NewRecorder()
		mw(okHandler).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || rec.Body.String() != string(payload) {
			t.Fatalf("expected 200 with preserved body, got %d %q", rec.Code, rec.Body.String())
		}
	})

	t.Run("missing header rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "http://nebula.example.com/playerapi/abk/1.0/checkkey/p1", nil)
		rec := httptest.NewRecorder()
		mw(okHandler).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	})

	t.Run("tampered body rejected", func(t *testing.T) {
		payload := []byte(`{"Leader":"p1"}`)
		req := httptest.NewRequest(http.MethodPost, "http://nebula.example.com/teamapi/abk/1.0/createteam", bytes.NewReader([]byte(`{"Leader":"attacker"}`)))
		signXNRequest(req, payload, "test-access-key", "test-secret-key", fixedNow)

		rec := httptest.NewRecorder()
		mw(okHandler).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on tampered body, got %d", rec.Code)
		}
	})

	t.Run("wrong secret rejected", func(t *testing.T) {
		payload := []byte(`{}`)
		req := httptest.NewRequest(http.MethodPut, "http://nebula.example.com/messagingserver/abk/1.0/", bytes.NewReader(payload))
		signXNRequest(req, payload, "test-access-key", "wrong-secret", fixedNow)

		rec := httptest.NewRecorder()
		mw(okHandler).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on wrong secret, got %d", rec.Code)
		}
	})

	t.Run("expired timestamp rejected", func(t *testing.T) {
		payload := []byte(`{}`)
		req := httptest.NewRequest(http.MethodPost, "http://nebula.example.com/teamapi/abk/1.0/textsearch", bytes.NewReader(payload))
		signXNRequest(req, payload, "test-access-key", "test-secret-key", fixedNow.Add(-20*time.Minute))

		rec := httptest.NewRecorder()
		mw(okHandler).ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on expired timestamp, got %d", rec.Code)
		}
	})
}
