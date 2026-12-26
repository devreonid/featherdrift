package capture

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestCaptureModeRedactsHeadersAndWritesFile(t *testing.T) {
	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	h := NewHandler(true, dir, logger)
	req := httptest.NewRequest(http.MethodPost, "/unknown/path?token=abc&v=2", bytes.NewBufferString(`{"hello":"world"}`))
	req.Header.Set("Authorization", "Bearer secret-token")
	req.Header.Set("Cookie", "session=xyz")
	req.Header.Set("X-Client-Version", "2.9.2")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read capture dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 capture file, got %d", len(entries))
	}

	raw, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatalf("read capture file: %v", err)
	}

	var parsed captureRecord
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal capture file: %v", err)
	}
	if vals := parsed.Headers["Authorization"]; len(vals) != 1 || vals[0] != "[REDACTED]" {
		t.Fatalf("expected Authorization to be redacted, got %v", vals)
	}
	if vals := parsed.Headers["Cookie"]; len(vals) != 1 || vals[0] != "[REDACTED]" {
		t.Fatalf("expected Cookie to be redacted, got %v", vals)
	}
	if vals := parsed.Headers["X-Client-Version"]; len(vals) != 1 || vals[0] != "2.9.2" {
		t.Fatalf("expected X-Client-Version to be preserved, got %v", vals)
	}
}

func TestCaptureDisabledWritesNoFiles(t *testing.T) {
	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	h := NewHandler(false, dir, logger)
	req := httptest.NewRequest(http.MethodGet, "/unknown", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read capture dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected 0 capture files when disabled, got %d", len(entries))
	}
}
