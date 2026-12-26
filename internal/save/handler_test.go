package save

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"soapbox-server/internal/auth"
)

type mockSaveRepo struct {
	slots map[string]CloudSave
}

func newMockSaveRepo() *mockSaveRepo {
	return &mockSaveRepo{slots: make(map[string]CloudSave)}
}

func (m *mockSaveRepo) ListSlots(_ context.Context, _ uuid.UUID) ([]SlotMetadata, error) {
	out := make([]SlotMetadata, 0, len(m.slots))
	for _, s := range m.slots {
		out = append(out, SlotMetadata{
			Slot:        s.Slot,
			ContentType: s.ContentType,
			Revision:    s.Revision,
			ETag:        s.ETag,
			UpdatedAt:   s.UpdatedAt,
		})
	}
	return out, nil
}

func (m *mockSaveRepo) GetSlot(_ context.Context, _ uuid.UUID, slot string) (CloudSave, error) {
	s, ok := m.slots[slot]
	if !ok {
		return CloudSave{}, ErrNotFound
	}
	return s, nil
}

func (m *mockSaveRepo) UpsertSlot(
	_ context.Context,
	playerID uuid.UUID,
	slot, contentType string,
	payloadJSON, payloadRaw []byte,
	newETag, expectedETag string,
) (CloudSave, error) {
	existing, exists := m.slots[slot]
	if !exists {
		if expectedETag != "" && expectedETag != "*" {
			return CloudSave{}, ErrConflict
		}
		saved := CloudSave{
			ID:          uuid.New(),
			PlayerID:    playerID,
			Slot:        slot,
			ContentType: contentType,
			PayloadJSON: payloadJSON,
			PayloadRaw:  payloadRaw,
			Revision:    1,
			ETag:        newETag,
			UpdatedAt:   time.Now().UTC(),
		}
		m.slots[slot] = saved
		return saved, nil
	}

	if expectedETag != "" && expectedETag != "*" && expectedETag != existing.ETag {
		return CloudSave{}, ErrConflict
	}

	existing.ContentType = contentType
	existing.PayloadJSON = payloadJSON
	existing.PayloadRaw = payloadRaw
	existing.Revision++
	existing.ETag = newETag
	existing.UpdatedAt = time.Now().UTC()
	m.slots[slot] = existing
	return existing, nil
}

func withSlotAndAuth(req *http.Request, playerID uuid.UUID, slot string) *http.Request {
	ctx := auth.WithAuthContext(req.Context(), playerID, uuid.New())
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("slot", slot)
	ctx = context.WithValue(ctx, chi.RouteCtxKey, rctx)
	return req.WithContext(ctx)
}

func TestSaveJSONBinaryConflictAndValidation(t *testing.T) {
	repo := newMockSaveRepo()
	h := NewHandler(repo)
	playerID := uuid.New()

	// 1. Put JSON save
	req := httptest.NewRequest(http.MethodPut, "/api/v1/saves/default", bytes.NewBufferString(`{"coins":100}`))
	req.Header.Set("Content-Type", "application/json")
	req = withSlotAndAuth(req, playerID, "default")
	rec := httptest.NewRecorder()
	h.Put(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for JSON save, got %d (%s)", rec.Code, rec.Body.String())
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag header")
	}

	// 2. Conflict on wrong If-Match
	reqConflict := httptest.NewRequest(http.MethodPut, "/api/v1/saves/default", bytes.NewBufferString(`{"coins":200}`))
	reqConflict.Header.Set("Content-Type", "application/json")
	reqConflict.Header.Set("If-Match", `"wrong-etag"`)
	reqConflict = withSlotAndAuth(reqConflict, playerID, "default")
	recConflict := httptest.NewRecorder()
	h.Put(recConflict, reqConflict)
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict, got %d", recConflict.Code)
	}

	// 3. Binary save
	reqBin := httptest.NewRequest(http.MethodPut, "/api/v1/saves/bin_slot", bytes.NewReader([]byte{0x01, 0x02, 0x03}))
	reqBin.Header.Set("Content-Type", "application/octet-stream")
	reqBin = withSlotAndAuth(reqBin, playerID, "bin_slot")
	recBin := httptest.NewRecorder()
	h.Put(recBin, reqBin)
	if recBin.Code != http.StatusOK {
		t.Fatalf("expected 200 for binary save, got %d", recBin.Code)
	}

	// 4. Invalid slot name
	reqBadSlot := httptest.NewRequest(http.MethodGet, "/api/v1/saves/bad..slot", nil)
	reqBadSlot = withSlotAndAuth(reqBadSlot, playerID, "bad..slot")
	recBadSlot := httptest.NewRecorder()
	h.Get(recBadSlot, reqBadSlot)
	if recBadSlot.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid slot, got %d", recBadSlot.Code)
	}
}

func TestGetRCSFriendState(t *testing.T) {
	repo := newMockSaveRepo()
	hWithRivals := NewHandlerWithOptions(repo, Options{
		SeedDummyRivals:   true,
		SaveBlockXXTEAKey: testXXTEAKey,
		HasXXTEAKey:       true,
	})
	hNoRivals := NewHandler(repo)

	playerID := uuid.New()
	friendID := uuid.New()
	_, _ = repo.UpsertSlot(context.Background(), friendID, normalizeRCSKey("SaveData"), ContentTypeBinary, nil, []byte("FRIEND_SAVE"), "etag1", "")

	req := httptest.NewRequest(
		http.MethodGet,
		"/storage/1.0/friendState?key=SaveData&targetAccountId="+friendID.String()+"&targetAccountId=rovio-rival-100000000000002&targetAccountId=not-a-uuid",
		nil,
	)
	req = req.WithContext(auth.WithAuthContext(req.Context(), playerID, uuid.New()))
	rec := httptest.NewRecorder()
	hWithRivals.GetRCSFriendState(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"FRIEND_SAVE"`) || !strings.Contains(body, `"rovio-rival-100000000000002"`) {
		t.Fatalf("GetRCSFriendState with rivals failed: %d %s", rec.Code, body)
	}

	// Without XXTEA key / SeedDummyRivals, real player saves still return, dummy rivals are omitted.
	recNoRivals := httptest.NewRecorder()
	hNoRivals.GetRCSFriendState(recNoRivals, req)
	bodyNoRivals := recNoRivals.Body.String()
	if recNoRivals.Code != http.StatusOK || !strings.Contains(bodyNoRivals, `"FRIEND_SAVE"`) || strings.Contains(bodyNoRivals, "rovio-rival-100000000000002") {
		t.Fatalf("GetRCSFriendState without rivals failed: %d %s", recNoRivals.Code, bodyNoRivals)
	}

	// Non-SaveData keys must not synthesize rival saves.
	reqOther := httptest.NewRequest(http.MethodGet, "/storage/1.0/friendState?key=OtherKey&targetAccountId=rovio-rival-100000000000002", nil)
	reqOther = reqOther.WithContext(auth.WithAuthContext(reqOther.Context(), playerID, uuid.New()))
	recOther := httptest.NewRecorder()
	hWithRivals.GetRCSFriendState(recOther, reqOther)
	if recOther.Code != http.StatusOK || strings.Contains(recOther.Body.String(), "rovio-rival-100000000000002") {
		t.Fatalf("expected non-SaveData key to skip rival synthesis, got %d %s", recOther.Code, recOther.Body.String())
	}
}
