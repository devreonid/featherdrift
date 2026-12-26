package telemetry

import (
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"soapbox-server/internal/httpx"
)

// Handler acts as a clean sink for client analytics/telemetry requests.
type Handler struct{}

// NewHandler creates a telemetry sink Handler.
func NewHandler() *Handler {
	return &Handler{}
}

// Ingest drains the bounded request body and acknowledges receipt.
func (h *Handler) Ingest(w http.ResponseWriter, r *http.Request) {
	if r.Body != nil {
		_, _ = io.Copy(io.Discard, r.Body)
	}
	httpx.WriteJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
}

// EligoOK returns HTTP 200 OK for Exient Eligo analytics and crash endpoints,
// logging and persisting any uploaded crash dump payloads for inspection.
func (h *Handler) EligoOK(w http.ResponseWriter, r *http.Request) {
	var body []byte
	if r.Body != nil {
		body, _ = io.ReadAll(r.Body)
	}
	if r.URL.Path == "/crashes/abk/" && (r.Method == http.MethodPut || r.Method == http.MethodPost || len(body) > 0 || r.URL.RawQuery != "") {
		slog.Info("eligo_crash_dump",
			"method", r.Method,
			"path", r.URL.Path,
			"query", r.URL.RawQuery,
			"verify", r.Header.Get("X-Eligo-Verify"),
			"bytes", len(body),
			"body_b64", base64.StdEncoding.EncodeToString(body),
		)
		if len(body) > 0 {
			outPath := filepath.Join("/app/logs/captures", fmt.Sprintf("crash_%d.bin", time.Now().UnixNano()))
			_ = os.WriteFile(outPath, body, 0o644)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
