package skynestmsg

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"soapbox-server/internal/auth"
)

type memoryMsgStore struct {
	mu   sync.Mutex
	msgs map[string]Message
}

func newMemoryMsgStore() *memoryMsgStore {
	return &memoryMsgStore{msgs: make(map[string]Message)}
}

func (m *memoryMsgStore) CreateMessage(_ context.Context, msg Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.msgs[msg.ID] = msg
	return nil
}

func (m *memoryMsgStore) ListMessages(_ context.Context, actorHandle string) ([]Message, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	var out []Message
	for _, msg := range m.msgs {
		if msg.ActorHandle != actorHandle {
			continue
		}
		if msg.ExpiresAt != nil && !msg.ExpiresAt.After(now) {
			continue
		}
		out = append(out, msg)
	}
	return out, nil
}

func (m *memoryMsgStore) DeleteMessage(_ context.Context, actorHandle, messageID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if msg, ok := m.msgs[messageID]; ok && msg.ActorHandle == actorHandle {
		delete(m.msgs, messageID)
	}
	return nil
}

func (m *memoryMsgStore) PruneExpired(_ context.Context, maxAge time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	cutoff := now.Add(-maxAge)
	var n int64
	for id, msg := range m.msgs {
		if (msg.ExpiresAt != nil && !msg.ExpiresAt.After(now)) || msg.CreatedAt.Before(cutoff) {
			delete(m.msgs, id)
			n++
		}
	}
	return n, nil
}

func TestSkynestMessagingAndAnnouncements(t *testing.T) {
	cfgDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(cfgDir, "announcements.json"), []byte(`{
		"announcements": [
			{"id":"ann-enabled","enabled":true,"sender":"admin","class":"announcement","content":"Welcome!","timestamp":1735689600000},
			{"id":"ann-disabled","enabled":false,"sender":"admin","class":"announcement","content":"Hidden","timestamp":1735689600001}
		]
	}`), 0o600)

	store := newMemoryMsgStore()
	h := NewHandler(store, cfgDir)

	r := chi.NewRouter()
	r.Get("/messaging/1.0/actor/{handle}/message", h.GetMessages)
	r.Post("/messaging/1.0/actor/{handle}/message", h.PostMessage)
	r.Delete("/messaging/1.0/actor/{handle}/message/{id}", h.DeleteMessage)

	playerID := uuid.New()
	req := httptest.NewRequest(http.MethodPost, "/messaging/1.0/actor/u/message", strings.NewReader(`{"class":"gift","content":"Hello","sender":"friend-1"}`))
	req = req.WithContext(auth.WithAuthContext(req.Context(), playerID, uuid.New()))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PostMessage failed: %d %s", rec.Code, rec.Body.String())
	}
	var postResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &postResp)

	// Fetch merges player message + enabled announcement only
	getReq := httptest.NewRequest(http.MethodGet, "/messaging/1.0/actor/u/message?amount=10", nil)
	getReq = getReq.WithContext(auth.WithAuthContext(getReq.Context(), playerID, uuid.New()))
	getRec := httptest.NewRecorder()
	r.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), "Welcome!") || !strings.Contains(getRec.Body.String(), "Hello") || strings.Contains(getRec.Body.String(), "Hidden") {
		t.Fatalf("unexpected GetMessages output: %d %s", getRec.Code, getRec.Body.String())
	}

	// Delete player message
	delReq := httptest.NewRequest(http.MethodDelete, "/messaging/1.0/actor/u/message/"+postResp.ID, nil)
	delReq = delReq.WithContext(auth.WithAuthContext(delReq.Context(), playerID, uuid.New()))
	delRec := httptest.NewRecorder()
	r.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DeleteMessage failed: %d", delRec.Code)
	}

	getRec2 := httptest.NewRecorder()
	r.ServeHTTP(getRec2, getReq)
	if strings.Contains(getRec2.Body.String(), "Hello") {
		t.Fatalf("expected deleted message gone, got %s", getRec2.Body.String())
	}

	// Prune expired
	_ = store.CreateMessage(context.Background(), Message{
		ID:          "expired-1",
		ActorHandle: playerID.String(),
		Content:     "old",
		CreatedAt:   time.Now().UTC().Add(-40 * 24 * time.Hour),
	})
	pruned, err := h.PruneExpired(context.Background(), 30*24*time.Hour)
	if err != nil || pruned != 1 {
		t.Fatalf("expected 1 pruned message, got %d err=%v", pruned, err)
	}
}
