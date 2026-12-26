package skynestmsg

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"soapbox-server/internal/auth"
	"soapbox-server/internal/httpx"
)

const (
	maxSkynestContentBytes = 16384
	defaultFetchAmount     = 20
	maxFetchAmount         = 100
)

// Handler serves /messaging/1.0/actor/{handle}/message and file-backed server announcements.
type Handler struct {
	store     Store
	configDir string
}

// NewHandler creates a Skynest messaging Handler.
func NewHandler(store Store, configDir string) *Handler {
	return &Handler{store: store, configDir: configDir}
}

type announcementFile struct {
	Announcements []announcementItem `json:"announcements"`
}

type announcementItem struct {
	ID        string `json:"id"`
	Enabled   bool   `json:"enabled"`
	Sender    string `json:"sender"`
	Class     string `json:"class"`
	Content   string `json:"content"`
	Timestamp int64  `json:"timestamp"`
}

type wireMessage struct {
	ID        string         `json:"id"`
	Cursor    string         `json:"cursor"`
	Class     string         `json:"class"`
	From      string         `json:"from,omitempty"`
	Sender    string         `json:"sender"`
	Content   string         `json:"content"`
	Timestamp int64          `json:"timestamp"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

func resolveActorHandle(r *http.Request) string {
	handle := strings.TrimSpace(chi.URLParam(r, "handle"))
	if handle == "" || handle == "u" {
		if pid, ok := auth.PlayerIDFromContext(r.Context()); ok {
			return pid.String()
		}
		return "u"
	}
	return handle
}

// GetMessages returns actor messages merged with enabled server announcements (GET /messaging/1.0/actor/{handle}/message).
func (h *Handler) GetMessages(w http.ResponseWriter, r *http.Request) {
	handle := resolveActorHandle(r)
	q := r.URL.Query()
	cursor, _ := strconv.ParseInt(strings.TrimSpace(q.Get("cursor")), 10, 64)
	backwards := strings.EqualFold(strings.TrimSpace(q.Get("backwards")), "true")
	amount, err := strconv.Atoi(strings.TrimSpace(q.Get("amount")))
	if err != nil || amount <= 0 {
		amount = defaultFetchAmount
	}
	if amount > maxFetchAmount {
		amount = maxFetchAmount
	}

	items := make([]wireMessage, 0)
	if h.store != nil {
		stored, err := h.store.ListMessages(r.Context(), handle)
		if err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "messaging_error", "failed to load messages")
			return
		}
		for _, m := range stored {
			ts := m.CreatedAt.UTC().UnixMilli()
			items = append(items, wireMessage{
				ID:        m.ID,
				Cursor:    strconv.FormatInt(ts, 10),
				Class:     m.Class,
				From:      m.SenderID,
				Sender:    m.SenderID,
				Content:   m.Content,
				Timestamp: ts,
				Metadata:  m.Metadata,
			})
		}
	}

	for _, ann := range h.loadEnabledAnnouncements() {
		ts := ann.Timestamp
		if ts <= 0 {
			ts = time.Now().UTC().UnixMilli()
		}
		sender := ann.Sender
		if sender == "" {
			sender = "server"
		}
		cls := ann.Class
		if cls == "" {
			cls = "announcement"
		}
		items = append(items, wireMessage{
			ID:        ann.ID,
			Cursor:    strconv.FormatInt(ts, 10),
			Class:     cls,
			From:      sender,
			Sender:    sender,
			Content:   ann.Content,
			Timestamp: ts,
		})
	}

	filtered := make([]wireMessage, 0, len(items))
	for _, item := range items {
		if cursor > 0 {
			if backwards {
				if item.Timestamp >= cursor {
					continue
				}
			} else if item.Timestamp <= cursor {
				continue
			}
		}
		filtered = append(filtered, item)
	}

	sort.Slice(filtered, func(i, j int) bool {
		if backwards {
			return filtered[i].Timestamp > filtered[j].Timestamp
		}
		return filtered[i].Timestamp < filtered[j].Timestamp
	})

	if len(filtered) > amount {
		filtered = filtered[:amount]
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{"messages": filtered})
}

type postMessageRequest struct {
	ID       string         `json:"id"`
	Class    string         `json:"class"`
	Content  string         `json:"content"`
	Sender   string         `json:"sender"`
	Metadata map[string]any `json:"metadata"`
	TTL      int64          `json:"ttl"`
}

// PostMessage stores a message for an actor (POST /messaging/1.0/actor/{handle}/message).
func (h *Handler) PostMessage(w http.ResponseWriter, r *http.Request) {
	handle := resolveActorHandle(r)
	var req postMessageRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_json", "invalid message payload")
			return
		}
	}

	if len(req.Content) > maxSkynestContentBytes {
		httpx.WriteError(w, http.StatusBadRequest, "message_too_large", "message content exceeds 16KB limit")
		return
	}

	now := time.Now().UTC()
	msgID := strings.TrimSpace(req.ID)
	if msgID == "" {
		msgID = uuid.NewString()
	}
	cls := strings.TrimSpace(req.Class)
	if cls == "" {
		cls = "message"
	}
	sender := strings.TrimSpace(req.Sender)
	if sender == "" {
		if pid, ok := auth.PlayerIDFromContext(r.Context()); ok {
			sender = pid.String()
		}
	}

	var expiresAt *time.Time
	if req.TTL > 0 {
		t := now.Add(time.Duration(req.TTL) * time.Second)
		expiresAt = &t
	}

	msg := Message{
		ID:          msgID,
		ActorHandle: handle,
		SenderID:    sender,
		Class:       cls,
		Content:     req.Content,
		Metadata:    req.Metadata,
		CreatedAt:   now,
		ExpiresAt:   expiresAt,
	}

	if h.store != nil {
		if err := h.store.CreateMessage(r.Context(), msg); err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "messaging_error", "failed to store message")
			return
		}
	}

	ts := now.UnixMilli()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"id":     msg.ID,
		"cursor": strconv.FormatInt(ts, 10),
		"message": wireMessage{
			ID:        msg.ID,
			Cursor:    strconv.FormatInt(ts, 10),
			Class:     msg.Class,
			From:      msg.SenderID,
			Sender:    msg.SenderID,
			Content:   msg.Content,
			Timestamp: ts,
			Metadata:  msg.Metadata,
		},
	})
}

// DeleteMessage deletes an actor-scoped message (DELETE /messaging/1.0/actor/{handle}/message/{id}).
func (h *Handler) DeleteMessage(w http.ResponseWriter, r *http.Request) {
	handle := resolveActorHandle(r)
	msgID := strings.TrimSpace(chi.URLParam(r, "id"))
	if msgID == "" {
		msgID = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if msgID == "" {
		httpx.WriteError(w, http.StatusBadRequest, "missing_message_id", "message id is required")
		return
	}

	if h.store != nil {
		if err := h.store.DeleteMessage(r.Context(), handle, msgID); err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "messaging_error", "failed to delete message")
			return
		}
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// PruneExpired removes expired or old Skynest messages from storage.
func (h *Handler) PruneExpired(ctx context.Context, maxAge time.Duration) (int64, error) {
	if h.store == nil {
		return 0, nil
	}
	if maxAge <= 0 {
		maxAge = 30 * 24 * time.Hour
	}
	return h.store.PruneExpired(ctx, maxAge)
}

func (h *Handler) loadEnabledAnnouncements() []announcementItem {
	if strings.TrimSpace(h.configDir) == "" {
		return nil
	}
	path := filepath.Join(h.configDir, "announcements.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) || err != nil {
		return nil
	}
	var file announcementFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil
	}
	out := make([]announcementItem, 0, len(file.Announcements))
	for _, a := range file.Announcements {
		if a.Enabled && a.ID != "" && a.Content != "" {
			out = append(out, a)
		}
	}
	return out
}
