package capture

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	chimw "github.com/go-chi/chi/v5/middleware"

	"soapbox-server/internal/httpx"
)

const maxCapturePreviewBytes = 16 * 1024

var sensitiveHeaders = map[string]struct{}{
	"authorization":   {},
	"cookie":          {},
	"set-cookie":      {},
	"x-session-token": {},
	"x-api-key":       {},
	"x-forwarded-for": {},
	"x-real-ip":       {},
}

// Handler logs unknown endpoints and optionally writes sanitized capture files when CAPTURE_MODE=true.
type Handler struct {
	enabled    bool
	captureDir string
	logger     *slog.Logger
}

// NewHandler constructs a catch-all capture Handler.
func NewHandler(enabled bool, captureDir string, logger *slog.Logger) *Handler {
	return &Handler{
		enabled:    enabled,
		captureDir: captureDir,
		logger:     logger,
	}
}

type captureRecord struct {
	Timestamp     time.Time           `json:"timestamp"`
	RequestID     string              `json:"request_id"`
	Method        string              `json:"method"`
	Host          string              `json:"host"`
	Path          string              `json:"path"`
	QueryKeys     []string            `json:"query_keys"`
	ContentType   string              `json:"content_type"`
	ContentLength int64               `json:"content_length"`
	Headers       map[string][]string `json:"headers"`
	BodyPreview   string              `json:"body_preview,omitempty"`
	BodyTruncated bool                `json:"body_truncated"`
}

// ServeHTTP handles unmatched routes, logs sanitized metadata, and returns 404 JSON.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reqID := chimw.GetReqID(r.Context())
	queryKeys := extractQueryKeys(r)

	h.logger.Info("unknown_endpoint",
		slog.String("request_id", reqID),
		slog.String("method", r.Method),
		slog.String("host", r.Host),
		slog.String("path", r.URL.Path),
		slog.Any("query_keys", queryKeys),
		slog.String("content_type", r.Header.Get("Content-Type")),
		slog.Int64("content_length", r.ContentLength),
	)

	if h.enabled {
		if err := h.writeCaptureFile(reqID, r, queryKeys); err != nil {
			h.logger.Warn("capture_write_failed",
				slog.String("request_id", reqID),
				slog.String("error", err.Error()),
			)
		}
	}

	httpx.WriteError(w, http.StatusNotFound, "not_found", "endpoint not implemented")
}

func (h *Handler) writeCaptureFile(reqID string, r *http.Request, queryKeys []string) error {
	if err := os.MkdirAll(h.captureDir, 0o750); err != nil {
		return err
	}

	var preview string
	var truncated bool
	if r.Body != nil {
		buf, err := io.ReadAll(io.LimitReader(r.Body, maxCapturePreviewBytes+1))
		if err != nil {
			var maxErr *http.MaxBytesError
			if !errors.As(err, &maxErr) {
				return err
			}
		}
		if len(buf) > maxCapturePreviewBytes {
			truncated = true
			buf = buf[:maxCapturePreviewBytes]
		}
		preview = string(buf)
	}

	rec := captureRecord{
		Timestamp:     time.Now().UTC(),
		RequestID:     reqID,
		Method:        r.Method,
		Host:          r.Host,
		Path:          r.URL.Path,
		QueryKeys:     queryKeys,
		ContentType:   r.Header.Get("Content-Type"),
		ContentLength: r.ContentLength,
		Headers:       sanitizeHeaders(r.Header),
		BodyPreview:   preview,
		BodyTruncated: truncated,
	}

	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}

	safeID := sanitizeFilenamePart(reqID)
	if safeID == "" {
		safeID = "req"
	}
	filename := time.Now().UTC().Format("20060102T150405.000000000Z") + "_" + safeID + ".json"
	target := filepath.Join(h.captureDir, filename)
	return os.WriteFile(target, data, 0o600)
}

func sanitizeHeaders(hdr http.Header) map[string][]string {
	out := make(map[string][]string, len(hdr))
	for k, vals := range hdr {
		if _, sensitive := sensitiveHeaders[strings.ToLower(k)]; sensitive {
			out[k] = []string{"[REDACTED]"}
			continue
		}
		copied := make([]string, len(vals))
		copy(copied, vals)
		out[k] = copied
	}
	return out
}

func extractQueryKeys(r *http.Request) []string {
	q := r.URL.Query()
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func sanitizeFilenamePart(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}
