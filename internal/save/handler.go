package save

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"soapbox-server/internal/auth"
	"soapbox-server/internal/httpx"
)

var slotPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// Options configures optional save handler behavior.
type Options struct {
	SeedDummyRivals   bool
	SaveBlockXXTEAKey [4]uint32
	HasXXTEAKey       bool
}

// Handler serves cloud save endpoints.
type Handler struct {
	repo Repository
	opts Options
}

// NewHandler creates a cloud save Handler with default options.
func NewHandler(repo Repository) *Handler {
	return NewHandlerWithOptions(repo, Options{})
}

// NewHandlerWithOptions creates a cloud save Handler with explicit options.
func NewHandlerWithOptions(repo Repository, opts Options) *Handler {
	return &Handler{repo: repo, opts: opts}
}

// List returns metadata for all save slots owned by the authenticated player.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	playerID, ok := auth.PlayerIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	slots, err := h.repo.ListSlots(r.Context(), playerID)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "save_list_failed", "failed to list save slots")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{"slots": slots})
}

// Get fetches a single cloud save slot and returns it with ETag and revision headers.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	playerID, ok := auth.PlayerIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	slot := chi.URLParam(r, "slot")
	if !slotPattern.MatchString(slot) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_slot", "slot must match [a-zA-Z0-9_-]{1,64}")
		return
	}

	saved, err := h.repo.GetSlot(r.Context(), playerID, slot)
	if errors.Is(err, ErrNotFound) {
		httpx.WriteError(w, http.StatusNotFound, "save_not_found", "save slot not found")
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "save_load_failed", "failed to load save slot")
		return
	}

	w.Header().Set("ETag", quoteETag(saved.ETag))
	w.Header().Set("X-Save-Revision", strconv.FormatInt(saved.Revision, 10))

	if saved.ContentType == ContentTypeJSON {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(saved.PayloadJSON)
		return
	}

	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(saved.PayloadRaw)
}

// Put creates or updates a cloud save slot with optional If-Match optimistic concurrency.
func (h *Handler) Put(w http.ResponseWriter, r *http.Request) {
	playerID, ok := auth.PlayerIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	slot := chi.URLParam(r, "slot")
	if !slotPattern.MatchString(slot) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_slot", "slot must match [a-zA-Z0-9_-]{1,64}")
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpx.WriteError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "save payload exceeds maximum allowed size")
			return
		}
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", "failed to read request body")
		return
	}
	if len(body) == 0 {
		httpx.WriteError(w, http.StatusBadRequest, "empty_body", "save payload cannot be empty")
		return
	}

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	var (
		saveType    string
		payloadJSON []byte
		payloadRaw  []byte
	)

	switch {
	case strings.HasPrefix(ct, "application/json"):
		if !json.Valid(body) {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}
		saveType = ContentTypeJSON
		payloadJSON = body
	case ct == "" || strings.HasPrefix(ct, "application/octet-stream"):
		saveType = ContentTypeBinary
		payloadRaw = body
	default:
		httpx.WriteError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json or application/octet-stream")
		return
	}

	expectedETag := unquoteETag(r.Header.Get("If-Match"))
	newETag := computeETag(body)

	saved, err := h.repo.UpsertSlot(r.Context(), playerID, slot, saveType, payloadJSON, payloadRaw, newETag, expectedETag)
	if errors.Is(err, ErrConflict) {
		httpx.WriteError(w, http.StatusConflict, "etag_conflict", "save slot was modified by another request")
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "save_write_failed", "failed to store save slot")
		return
	}

	w.Header().Set("ETag", quoteETag(saved.ETag))
	w.Header().Set("X-Save-Revision", strconv.FormatInt(saved.Revision, 10))
	httpx.WriteJSON(w, http.StatusOK, SlotMetadata{
		Slot:        saved.Slot,
		ContentType: saved.ContentType,
		Revision:    saved.Revision,
		ETag:        saved.ETag,
		UpdatedAt:   saved.UpdatedAt,
	})
}

func computeETag(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

func quoteETag(etag string) string {
	return `"` + etag + `"`
}

func unquoteETag(header string) string {
	trimmed := strings.TrimSpace(header)
	trimmed = strings.TrimPrefix(trimmed, "W/")
	return strings.Trim(trimmed, `"`)
}

func normalizeRCSKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return "rcs_" + hex.EncodeToString(sum[:16])
}

// GetRCSState loads a Rovio Cloud Storage state value by query parameter key (GET /storage/1.0/state).
func (h *Handler) GetRCSState(w http.ResponseWriter, r *http.Request) {
	playerID, ok := auth.PlayerIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	slot := normalizeRCSKey(r.URL.Query().Get("key"))
	if slot == "" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_key", "key query parameter is required")
		return
	}

	saved, err := h.repo.GetSlot(r.Context(), playerID, slot)
	if errors.Is(err, ErrNotFound) {
		httpx.WriteError(w, http.StatusNotFound, "state_not_found", "state key not found")
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "state_load_failed", "failed to load state")
		return
	}

	w.Header().Set("ETag", quoteETag(saved.ETag))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(saved.PayloadRaw)
}

// PostRCSState stores a Rovio Cloud Storage state value from form key/value (POST /storage/1.0/state).
func (h *Handler) PostRCSState(w http.ResponseWriter, r *http.Request) {
	playerID, ok := auth.PlayerIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	if err := r.ParseForm(); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_form", "invalid form payload")
		return
	}

	slot := normalizeRCSKey(r.FormValue("key"))
	val := r.FormValue("value")
	if slot == "" || val == "" {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_state", "key and value are required")
		return
	}

	raw := []byte(val)
	if _, err := h.repo.UpsertSlot(r.Context(), playerID, slot, ContentTypeBinary, nil, raw, computeETag(raw), ""); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "state_write_failed", "failed to store state")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// GetRCSFriendState loads friend state values for requested account IDs (GET /storage/1.0/friendState).
func (h *Handler) GetRCSFriendState(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.PlayerIDFromContext(r.Context()); !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	key := strings.TrimSpace(r.URL.Query().Get("key"))
	if key == "" {
		key = "SaveData"
	}
	slot := normalizeRCSKey(key)

	rawIDs := make([]string, 0)
	seen := make(map[string]struct{})
	for _, param := range []string{"targetAccountId", "accountId", "accountIds"} {
		for _, v := range r.URL.Query()[param] {
			for _, part := range strings.Split(v, ",") {
				id := strings.TrimSpace(part)
				if id == "" {
					continue
				}
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
				rawIDs = append(rawIDs, id)
			}
		}
	}

	now := time.Now().UTC()
	isSaveData := strings.Contains(strings.ToLower(key), "savedata")
	result := make([]map[string]any, 0, len(rawIDs))
	for _, idStr := range rawIDs {
		if uid, err := uuid.Parse(idStr); err == nil {
			saved, err := h.repo.GetSlot(r.Context(), uid, slot)
			if err != nil || len(saved.PayloadRaw) == 0 {
				continue
			}
			result = append(result, map[string]any{
				"accountId": idStr,
				"states": []map[string]string{
					{"key": key, "value": string(saved.PayloadRaw)},
				},
			})
			continue
		}

		if isSaveData && h.opts.SeedDummyRivals && h.opts.HasXXTEAKey {
			if rivalSave, ok := BuildRivalWeeklySave(h.opts.SaveBlockXXTEAKey, idStr, now); ok {
				result = append(result, map[string]any{
					"accountId": idStr,
					"states": []map[string]string{
						{"key": key, "value": rivalSave},
					},
				})
			}
		}
	}

	slog.Info("rcs_friend_state", "key", key, "requested", len(rawIDs), "returned", len(result))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"result": result})
}
