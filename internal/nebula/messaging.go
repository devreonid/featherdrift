package nebula

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"soapbox-server/internal/httpx"
)

const (
	maxMessagesPerBatch   = 50
	maxMessageContentLen  = 8192
	maxGetMessagesResults = 100
)

type messageRecord struct {
	UniqueMessageID string    `json:"UniqueMessageID"`
	SenderID        string    `json:"SenderID"`
	RecipientID     string    `json:"RecipientID"`
	Subject         string    `json:"Subject"`
	MessageContent  string    `json:"MessageContent"`
	IsBinaryMessage bool      `json:"IsBinaryMessage"`
	Tags            []string  `json:"Tags"`
	MessageLifetime string    `json:"MessageLifetime"`
	IsRead          bool      `json:"IsRead"`
	CreatedAt       time.Time `json:"-"`
}

func cloneMessageRecord(m *messageRecord) *messageRecord {
	if m == nil {
		return nil
	}
	tags := make([]string, len(m.Tags))
	copy(tags, m.Tags)
	return &messageRecord{
		UniqueMessageID: m.UniqueMessageID,
		SenderID:        m.SenderID,
		RecipientID:     m.RecipientID,
		Subject:         m.Subject,
		MessageContent:  m.MessageContent,
		IsBinaryMessage: m.IsBinaryMessage,
		Tags:            tags,
		MessageLifetime: m.MessageLifetime,
		IsRead:          m.IsRead,
		CreatedAt:       m.CreatedAt,
	}
}

type flexString string

func (f *flexString) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	*f = flexString(string(trimmed))
	return nil
}

type incomingMessage struct {
	UniqueMessageID string     `json:"UniqueMessageID"`
	SenderID        string     `json:"SenderID"`
	RecipientID     string     `json:"RecipientID"`
	Subject         string     `json:"Subject"`
	MessageContent  string     `json:"MessageContent"`
	IsBinaryMessage bool       `json:"IsBinaryMessage"`
	Tags            []string   `json:"Tags"`
	MessageLifetime flexString `json:"MessageLifetime"`
}

type sendMessagesRequest struct {
	Messages []incomingMessage `json:"Messages"`
}

// SendMessages stores outgoing Nebula messages (PUT /messagingserver/abk/1.0/).
func (h *Handler) SendMessages(w http.ResponseWriter, r *http.Request) {
	var req sendMessagesRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	if len(req.Messages) > maxMessagesPerBatch {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{
			"success": false,
			"message": "too_many_messages",
		})
		return
	}
	for _, item := range req.Messages {
		if len(item.MessageContent) > maxMessageContentLen {
			httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{
				"success": false,
				"message": "message_too_large",
			})
			return
		}
	}

	now := time.Now().UTC()
	defaultLifetime := strconv.FormatInt(now.Unix(), 10)
	createdIDs := make([]string, 0, len(req.Messages))
	toPersist := make([]*messageRecord, 0, len(req.Messages))

	h.mu.Lock()
	for _, item := range req.Messages {
		recipientID := h.resolvePublicIDLocked(item.RecipientID)
		if recipientID == "" {
			continue
		}
		senderID := h.resolvePublicIDLocked(item.SenderID)
		msgID := strings.TrimSpace(item.UniqueMessageID)
		if msgID == "" {
			msgID = uuid.NewString()
		}
		lifetime := strings.TrimSpace(string(item.MessageLifetime))
		if lifetime == "" {
			lifetime = defaultLifetime
		}
		tags := make([]string, 0, len(item.Tags))
		for _, t := range item.Tags {
			if trimmed := strings.TrimSpace(t); trimmed != "" {
				tags = append(tags, trimmed)
			}
		}

		rec := &messageRecord{
			UniqueMessageID: msgID,
			SenderID:        senderID,
			RecipientID:     recipientID,
			Subject:         item.Subject,
			MessageContent:  item.MessageContent,
			IsBinaryMessage: item.IsBinaryMessage,
			Tags:            tags,
			MessageLifetime: lifetime,
			IsRead:          false,
			CreatedAt:       now,
		}
		if _, exists := h.messages[msgID]; !exists {
			h.recipientMessages[recipientID] = append(h.recipientMessages[recipientID], msgID)
		}
		h.messages[msgID] = rec
		createdIDs = append(createdIDs, msgID)
		toPersist = append(toPersist, cloneMessageRecord(rec))
	}
	h.mu.Unlock()

	for _, snap := range toPersist {
		h.persistMessage(r.Context(), snap)
	}

	slog.Info("nebula_message_sent", "count", len(createdIDs))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"UniqueMessageIDs": createdIDs,
		},
	})
}

type getUserMessagesRequest struct {
	UserID             string `json:"UserID"`
	RecipientID        string `json:"RecipientID"`
	UnreadMessagesOnly bool   `json:"UnreadMessagesOnly"`
	MaxResults         int    `json:"MaxResults"`
	HasTags            string `json:"HasTags"`
}

func parseHasTagsFilter(raw string) []string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return nil
	}
	parts := strings.Split(cleaned, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		tag := strings.Trim(strings.TrimSpace(p), `"`)
		if tag != "" {
			out = append(out, tag)
		}
	}
	return out
}

func hasAnyTag(msgTags, required []string) bool {
	if len(required) == 0 {
		return true
	}
	for _, reqTag := range required {
		for _, mt := range msgTags {
			if mt == reqTag {
				return true
			}
		}
	}
	return false
}

// GetUserMessages returns persisted Nebula messages for a user (POST /messagingserver/abk/1.0/getusermessages).
func (h *Handler) GetUserMessages(w http.ResponseWriter, r *http.Request) {
	var req getUserMessagesRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	userID := strings.TrimSpace(req.UserID)
	if userID == "" {
		userID = strings.TrimSpace(req.RecipientID)
	}
	requiredTags := parseHasTagsFilter(req.HasTags)

	maxResults := req.MaxResults
	if maxResults > maxGetMessagesResults {
		maxResults = maxGetMessagesResults
	}

	out := make([]*messageRecord, 0)
	if userID != "" {
		h.mu.RLock()
		resolvedUserID := h.resolvePublicIDLocked(userID)
		for _, msgID := range h.recipientMessages[resolvedUserID] {
			msg, ok := h.messages[msgID]
			if !ok {
				continue
			}
			if req.UnreadMessagesOnly && msg.IsRead {
				continue
			}
			if !hasAnyTag(msg.Tags, requiredTags) {
				continue
			}
			out = append(out, cloneMessageRecord(msg))
			if maxResults > 0 && len(out) >= maxResults {
				break
			}
		}
		h.mu.RUnlock()
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    out,
	})
}

type markReadItem struct {
	RecipientID     string `json:"RecipientID"`
	UniqueMessageID string `json:"UniqueMessageID"`
}

type markAsReadRequest struct {
	Messages        []markReadItem `json:"Messages"`
	RecipientID     string         `json:"RecipientID"`
	UniqueMessageID string         `json:"UniqueMessageID"`
}

// MarkAsRead marks Nebula messages as read (POST /messagingserver/abk/1.0/markasread).
func (h *Handler) MarkAsRead(w http.ResponseWriter, r *http.Request) {
	var req markAsReadRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	items := req.Messages
	if len(items) == 0 && strings.TrimSpace(req.UniqueMessageID) != "" {
		items = []markReadItem{{
			RecipientID:     req.RecipientID,
			UniqueMessageID: req.UniqueMessageID,
		}}
	}

	marked := make([]markReadItem, 0, len(items))
	forbidden := false
	h.mu.Lock()
	for _, item := range items {
		msgID := strings.TrimSpace(item.UniqueMessageID)
		recipientID := h.resolvePublicIDLocked(item.RecipientID)
		if msgID == "" {
			continue
		}
		msg, ok := h.messages[msgID]
		if !ok {
			continue
		}
		if h.enforceAuth && (recipientID == "" || msg.RecipientID != recipientID) {
			forbidden = true
			continue
		}
		if recipientID == "" || msg.RecipientID == recipientID {
			msg.IsRead = true
			marked = append(marked, markReadItem{
				RecipientID:     msg.RecipientID,
				UniqueMessageID: msgID,
			})
		}
	}
	h.mu.Unlock()

	if forbidden && len(marked) == 0 {
		httpx.WriteJSON(w, http.StatusForbidden, map[string]any{
			"success": false,
			"message": "unauthorized",
		})
		return
	}

	for _, item := range marked {
		h.persistMarkMessageRead(r.Context(), item.UniqueMessageID, item.RecipientID)
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
	})
}

// PushSkynest acknowledges Nebula->Skynest push registration (POST /messagingserver/abk/1.0/pushskynest).
func (h *Handler) PushSkynest(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
	})
}
