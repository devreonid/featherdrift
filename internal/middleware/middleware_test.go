package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRateLimit(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	limited := RateLimit(1, 2)(okHandler)

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
		req.RemoteAddr = "203.0.113.10:12345"
		rec := httptest.NewRecorder()
		limited.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("burst request %d expected 200, got %d", i+1, rec.Code)
		}
	}

	// 3rd immediate request should be rejected with 429
	req3 := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
	req3.RemoteAddr = "203.0.113.10:12345"
	rec3 := httptest.NewRecorder()
	limited.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusTooManyRequests || rec3.Header().Get("Retry-After") != "1" {
		t.Fatalf("expected 429 with Retry-After:1, got %d (%q)", rec3.Code, rec3.Header().Get("Retry-After"))
	}

	// Health probes are exempt
	reqHealth := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	reqHealth.RemoteAddr = "203.0.113.10:12345"
	recHealth := httptest.NewRecorder()
	limited.ServeHTTP(recHealth, reqHealth)
	if recHealth.Code != http.StatusOK {
		t.Fatalf("expected /healthz exempt from rate limit, got %d", recHealth.Code)
	}

	// Disabled when rps == 0
	disabled := RateLimit(0, 1)(okHandler)
	for i := 0; i < 5; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
		req.RemoteAddr = "203.0.113.10:12345"
		rec := httptest.NewRecorder()
		disabled.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("disabled rate limit expected 200, got %d", rec.Code)
		}
	}
}
