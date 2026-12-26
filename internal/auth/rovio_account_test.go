package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type memoryAuthRepo struct {
	mu       sync.Mutex
	players  map[uuid.UUID]Player
	devices  map[string]uuid.UUID
	sessions map[string]Session
}

func newMemoryAuthRepo() *memoryAuthRepo {
	return &memoryAuthRepo{
		players:  make(map[uuid.UUID]Player),
		devices:  make(map[string]uuid.UUID),
		sessions: make(map[string]Session),
	}
}

func (m *memoryAuthRepo) FindOrCreateGuest(_ context.Context, deviceHash, _, _ string) (Player, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id, ok := m.devices[deviceHash]; ok {
		return m.players[id], nil
	}
	id := uuid.New()
	p := Player{
		ID:          id,
		DisplayName: "Racer-" + id.String()[:6],
		ProfileMeta: make(map[string]any),
		Status:      "active",
		CreatedAt:   time.Now().UTC(),
		UpdatedAt:   time.Now().UTC(),
	}
	m.players[id] = p
	m.devices[deviceHash] = id
	return p, nil
}

func (m *memoryAuthRepo) CreateSession(_ context.Context, playerID uuid.UUID, tokenHash string, expiresAt time.Time) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Session{ID: uuid.New(), PlayerID: playerID, TokenHash: tokenHash, ExpiresAt: expiresAt, CreatedAt: time.Now().UTC()}
	m.sessions[tokenHash] = s
	return s, nil
}

func (m *memoryAuthRepo) GetSessionByTokenHash(_ context.Context, tokenHash string) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[tokenHash]
	if !ok {
		return Session{}, ErrNotFound
	}
	if s.RevokedAt != nil || time.Now().UTC().After(s.ExpiresAt) {
		return Session{}, ErrSessionClosed
	}
	return s, nil
}

func (m *memoryAuthRepo) BindCredentials(_ context.Context, playerID uuid.UUID, username, passwordHash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.players[playerID]
	if !ok {
		return ErrNotFound
	}
	if p.Username != nil {
		return ErrAlreadyBound
	}
	p.Username = &username
	p.PasswordHash = &passwordHash
	m.players[playerID] = p
	return nil
}

func (m *memoryAuthRepo) GetPlayerByUsername(_ context.Context, username string) (Player, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.players {
		if p.Username != nil && *p.Username == username {
			return p, nil
		}
	}
	return Player{}, ErrNotFound
}

func (m *memoryAuthRepo) RevokeSession(_ context.Context, sessionID uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	for k, s := range m.sessions {
		if s.ID == sessionID {
			s.RevokedAt = &now
			m.sessions[k] = s
		}
	}
	return nil
}

func (m *memoryAuthRepo) GetPlayerByID(_ context.Context, playerID uuid.UUID) (Player, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.players[playerID]
	if !ok {
		return Player{}, ErrNotFound
	}
	return p, nil
}

func (m *memoryAuthRepo) UpdateDisplayName(_ context.Context, playerID uuid.UUID, displayName string) (Player, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.players[playerID]
	if !ok {
		return Player{}, ErrNotFound
	}
	p.DisplayName = displayName
	m.players[playerID] = p
	return p, nil
}

func (m *memoryAuthRepo) GetPlayerByEmail(_ context.Context, email string) (Player, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.players {
		if p.Email != nil && strings.EqualFold(*p.Email, email) {
			return p, nil
		}
	}
	return Player{}, ErrNotFound
}

func (m *memoryAuthRepo) RegisterEmailAccount(_ context.Context, email, passwordHash, displayName string, meta map[string]any) (Player, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.players {
		if p.Email != nil && strings.EqualFold(*p.Email, email) {
			return Player{}, ErrConflict
		}
	}
	id := uuid.New()
	em := email
	p := Player{
		ID:             id,
		DisplayName:    displayName,
		Email:          &em,
		EmailConfirmed: true,
		ProfileMeta:    meta,
		PasswordHash:   &passwordHash,
		Status:         "active",
	}
	m.players[id] = p
	return p, nil
}

func (m *memoryAuthRepo) UpgradeGuestToEmail(_ context.Context, deviceHash, email, passwordHash string, meta map[string]any) (Player, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.players {
		if p.Email != nil && strings.EqualFold(*p.Email, email) {
			return Player{}, ErrConflict
		}
	}
	id, ok := m.devices[deviceHash]
	if !ok {
		id = uuid.New()
		m.players[id] = Player{ID: id, DisplayName: "Racer-" + id.String()[:6], ProfileMeta: make(map[string]any)}
		m.devices[deviceHash] = id
	}
	p := m.players[id]
	if p.Email != nil {
		return Player{}, ErrAlreadyBound
	}
	em := email
	p.Email = &em
	p.EmailConfirmed = true
	p.PasswordHash = &passwordHash
	p.ProfileMeta = meta
	m.players[id] = p
	return p, nil
}

func (m *memoryAuthRepo) UpdateProfileMeta(_ context.Context, playerID uuid.UUID, displayName string, meta map[string]any) (Player, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.players[playerID]
	if !ok {
		return Player{}, ErrNotFound
	}
	if displayName != "" {
		p.DisplayName = displayName
	}
	if p.ProfileMeta == nil {
		p.ProfileMeta = make(map[string]any)
	}
	for k, v := range meta {
		p.ProfileMeta[k] = v
	}
	m.players[playerID] = p
	return p, nil
}

func (m *memoryAuthRepo) PruneExpiredSessions(_ context.Context, revokedRetention time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now().UTC()
	cutoff := now.Add(-revokedRetention)
	var count int64
	for k, s := range m.sessions {
		if now.After(s.ExpiresAt) || (s.RevokedAt != nil && s.RevokedAt.Before(cutoff)) {
			delete(m.sessions, k)
			count++
		}
	}
	return count, nil
}

func postForm(handler http.HandlerFunc, path string, vals url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestRovioAccountCrossDeviceFlow(t *testing.T) {
	repo := newMemoryAuthRepo()
	h := NewHandler(repo, "test-pepper-1234", 24*time.Hour)

	// 1. Validate invalid & available email
	rec := postForm(h.ValidateEmailRCS, "/identity/2.0/abid/validate/email", url.Values{"email": {"not-an-email"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"code":1`) {
		t.Fatalf("expected code 1 for invalid email, got %d %s", rec.Code, rec.Body.String())
	}

	rec = postForm(h.ValidateEmailRCS, "/identity/2.0/abid/validate/email", url.Values{"email": {"Racer@Example.COM"}})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"code":0`) {
		t.Fatalf("expected code 0 for free email, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Device A creates guest account
	rec = postForm(h.IdentityAccess, "/identity/2.0/access", url.Values{"persistentGuid": {"device-guid-A"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("IdentityAccess failed: %d %s", rec.Code, rec.Body.String())
	}
	var accessA rcsAccessResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &accessA)

	// 3. Device A upgrades guest account to Rovio Account (keeps same accountId)
	rec = postForm(h.UpgradeGuestRCS, "/identity/2.0/guest/upgrade", url.Values{
		"persistentGuid": {"device-guid-A"},
		"email":          {"racer@example.com"},
		"password":       {"secret123"},
		"gender":         {"male"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("UpgradeGuestRCS failed: %d %s", rec.Code, rec.Body.String())
	}
	var upgraded rcsAccessResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &upgraded)
	if upgraded.AccountID != accessA.AccountID {
		t.Fatalf("expected upgraded accountId %s to match guest %s", upgraded.AccountID, accessA.AccountID)
	}

	// 4. ValidateEmail now reports taken (code: 10)
	rec = postForm(h.ValidateEmailRCS, "/identity/2.0/abid/validate/email", url.Values{"email": {"racer@example.com"}})
	if !strings.Contains(rec.Body.String(), `"code":10`) {
		t.Fatalf("expected code 10 for taken email, got %s", rec.Body.String())
	}

	// 5. Device B logs in with email/password -> gets same accountId!
	rec = postForm(h.LoginABIDRCS, "/identity/2.0/abid/login", url.Values{
		"email":    {"RACER@example.com"},
		"password": {"secret123"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("LoginABIDRCS failed: %d %s", rec.Code, rec.Body.String())
	}
	var loginB rcsAccessResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &loginB)
	if loginB.AccountID != accessA.AccountID || loginB.AccessToken == "" {
		t.Fatalf("expected Device B to receive accountId %s, got %+v", accessA.AccountID, loginB)
	}

	// 6. Wrong password rejected
	rec = postForm(h.LoginABIDRCS, "/identity/2.0/abid/login", url.Values{
		"email":    {"racer@example.com"},
		"password": {"wrong"},
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong password, got %d", rec.Code)
	}

	// 7. Standalone registration works for fresh account
	rec = postForm(h.RegisterABIDRCS, "/identity/2.0/abid/register", url.Values{
		"email":    {"new@example.com"},
		"password": {"pass4567"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("RegisterABIDRCS failed: %d %s", rec.Code, rec.Body.String())
	}

	// 8. ResetPassword returns 200
	rec = postForm(h.ResetPasswordRCS, "/identity/2.0/abid/reset/password", url.Values{"email": {"racer@example.com"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("ResetPasswordRCS failed: %d", rec.Code)
	}
}
