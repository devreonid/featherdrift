package auth

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"soapbox-server/internal/httpx"
)

type ctxKey string

const (
	playerIDCtxKey  ctxKey = "player_id"
	sessionIDCtxKey ctxKey = "session_id"
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]{3,32}$`)

// Handler serves authentication endpoints and provides auth middleware.
type Handler struct {
	repo       Repository
	pepper     string
	sessionTTL time.Duration
}

// NewHandler creates an auth Handler.
func NewHandler(repo Repository, pepper string, sessionTTL time.Duration) *Handler {
	return &Handler{
		repo:       repo,
		pepper:     pepper,
		sessionTTL: sessionTTL,
	}
}

type guestRequest struct {
	DeviceID      string `json:"device_id"`
	Platform      string `json:"platform"`
	ClientVersion string `json:"client_version"`
}

type authResponse struct {
	PlayerID     string    `json:"player_id"`
	DisplayName  string    `json:"display_name"`
	SessionToken string    `json:"session_token"`
	ExpiresAt    time.Time `json:"expires_at"`
}

type bindRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type rcsAccessResponse struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresIn    int64  `json:"expiresIn"`
	AccountID    string `json:"accountId"`
	NickName     string `json:"nickName"`
}

// Guest provisions or reuses a guest player for the given device_id and issues a session token.
func (h *Handler) Guest(w http.ResponseWriter, r *http.Request) {
	var req guestRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_json", "invalid request payload")
		return
	}

	deviceID := strings.TrimSpace(req.DeviceID)
	if len(deviceID) < 4 || len(deviceID) > 256 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_device_id", "device_id must be between 4 and 256 characters")
		return
	}

	platform := strings.TrimSpace(req.Platform)
	if len(platform) > 32 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_platform", "platform is too long")
		return
	}

	clientVersion := strings.TrimSpace(req.ClientVersion)
	if len(clientVersion) > 32 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_client_version", "client_version is too long")
		return
	}

	deviceHash := HashDeviceID(deviceID, h.pepper)
	player, err := h.repo.FindOrCreateGuest(r.Context(), deviceHash, platform, clientVersion)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "auth_failed", "failed to provision guest account")
		return
	}

	h.issueSessionResponse(w, r, http.StatusOK, player)
}

// Bind attaches a username and password to an authenticated guest account.
func (h *Handler) Bind(w http.ResponseWriter, r *http.Request) {
	playerID, ok := PlayerIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	var req bindRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_json", "invalid request payload")
		return
	}

	username := strings.TrimSpace(req.Username)
	if !usernamePattern.MatchString(username) {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_username", "username must be 3-32 characters of [a-zA-Z0-9_.-]")
		return
	}

	if len(req.Password) < 8 || len(req.Password) > 128 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_password", "password must be between 8 and 128 characters")
		return
	}

	pwHash, err := HashPassword(req.Password)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_password", err.Error())
		return
	}

	err = h.repo.BindCredentials(r.Context(), playerID, username, pwHash)
	switch {
	case err == nil:
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "bound", "username": username})
	case errors.Is(err, ErrConflict):
		httpx.WriteError(w, http.StatusConflict, "username_taken", "username is already in use")
	case errors.Is(err, ErrAlreadyBound):
		httpx.WriteError(w, http.StatusConflict, "already_bound", "account already has bound credentials")
	case errors.Is(err, ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, "player_not_found", "player account not found")
	default:
		httpx.WriteError(w, http.StatusInternalServerError, "bind_failed", "failed to bind credentials")
	}
}

// Login authenticates an existing bound account with username and password.
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_json", "invalid request payload")
		return
	}

	username := strings.TrimSpace(req.Username)
	if !usernamePattern.MatchString(username) || req.Password == "" {
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}

	player, err := h.repo.GetPlayerByUsername(r.Context(), username)
	if err != nil || player.PasswordHash == nil {
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}

	ok, err := VerifyPassword(req.Password, *player.PasswordHash)
	if err != nil || !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}

	h.issueSessionResponse(w, r, http.StatusOK, player)
}

// Logout revokes the current session token.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	sessionID, ok := SessionIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	if err := h.repo.RevokeSession(r.Context(), sessionID); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "logout_failed", "failed to revoke session")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

// IdentityAccess handles Rovio Identity 2.0 guest/device bootstrap (POST /identity/2.0/access).
func (h *Handler) IdentityAccess(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_form", "invalid form payload")
		return
	}

	deviceID := strings.TrimSpace(r.FormValue("persistentGuid"))
	if deviceID == "" {
		deviceID = strings.TrimSpace(r.FormValue("installationId"))
	}
	if len(deviceID) < 4 || len(deviceID) > 256 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_device_id", "persistentGuid or installationId must be between 4 and 256 characters")
		return
	}

	platform := strings.TrimSpace(r.FormValue("os"))
	if len(platform) > 32 {
		platform = platform[:32]
	}

	clientVersion := strings.TrimSpace(r.FormValue("clientVersion"))
	if len(clientVersion) > 32 {
		clientVersion = clientVersion[:32]
	}

	deviceHash := HashDeviceID(deviceID, h.pepper)
	player, err := h.repo.FindOrCreateGuest(r.Context(), deviceHash, platform, clientVersion)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "auth_failed", "failed to provision guest account")
		return
	}

	h.issueRCSAccessResponse(w, r, player)
}

// IdentityRefresh handles Rovio Identity 2.0 token refresh (POST /identity/2.0/refresh).
func (h *Handler) IdentityRefresh(w http.ResponseWriter, r *http.Request) {
	playerID, ok := PlayerIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	_ = r.ParseForm()

	player, err := h.repo.GetPlayerByID(r.Context(), playerID)
	if err != nil {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired session")
		return
	}

	h.issueRCSAccessResponse(w, r, player)
}

func (h *Handler) issueRCSAccessResponse(w http.ResponseWriter, r *http.Request, player Player) {
	accessToken, err := GenerateSessionToken()
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "session_failed", "failed to create access token")
		return
	}

	refreshToken, err := GenerateSessionToken()
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "session_failed", "failed to create refresh token")
		return
	}

	expiresAt := time.Now().UTC().Add(h.sessionTTL)
	if _, err := h.repo.CreateSession(r.Context(), player.ID, HashToken(accessToken), expiresAt); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "session_failed", "failed to persist session")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, rcsAccessResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		ExpiresIn:    int64(h.sessionTTL.Seconds()),
		AccountID:    player.ID.String(),
		NickName:     player.DisplayName,
	})
}

// IdentityTime returns the current server UTC epoch seconds (GET /identity/2.0/time).
func (h *Handler) IdentityTime(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]int64{
		"time": time.Now().UTC().Unix(),
	})
}

// RequireAuth validates the Bearer session token and attaches player/session IDs to context.
func (h *Handler) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var token string
		authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(authHeader, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		} else {
			token = strings.TrimSpace(r.Header.Get("X-Access-Token"))
		}
		if token == "" {
			httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "missing bearer token")
			return
		}

		session, err := h.repo.GetSessionByTokenHash(r.Context(), HashToken(token))
		if err != nil {
			httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "invalid or expired session")
			return
		}

		ctx := context.WithValue(r.Context(), playerIDCtxKey, session.PlayerID)
		ctx = context.WithValue(ctx, sessionIDCtxKey, session.ID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// OptionalAuth attaches player/session IDs to context when a valid Bearer token is present,
// but allows unauthenticated requests to proceed without error.
func (h *Handler) OptionalAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var token string
		authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(authHeader, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		} else {
			token = strings.TrimSpace(r.Header.Get("X-Access-Token"))
		}
		if token != "" {
			if session, err := h.repo.GetSessionByTokenHash(r.Context(), HashToken(token)); err == nil {
				ctx := context.WithValue(r.Context(), playerIDCtxKey, session.PlayerID)
				ctx = context.WithValue(ctx, sessionIDCtxKey, session.ID)
				r = r.WithContext(ctx)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (h *Handler) issueSessionResponse(w http.ResponseWriter, r *http.Request, status int, player Player) {
	rawToken, err := GenerateSessionToken()
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "session_failed", "failed to create session")
		return
	}

	expiresAt := time.Now().UTC().Add(h.sessionTTL)
	if _, err := h.repo.CreateSession(r.Context(), player.ID, HashToken(rawToken), expiresAt); err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "session_failed", "failed to persist session")
		return
	}

	httpx.WriteJSON(w, status, authResponse{
		PlayerID:     player.ID.String(),
		DisplayName:  player.DisplayName,
		SessionToken: rawToken,
		ExpiresAt:    expiresAt,
	})
}

// PlayerIDFromContext extracts the authenticated player UUID from context.
func PlayerIDFromContext(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(playerIDCtxKey).(uuid.UUID)
	return id, ok
}

// SessionIDFromContext extracts the authenticated session UUID from context.
func SessionIDFromContext(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(sessionIDCtxKey).(uuid.UUID)
	return id, ok
}

// WithAuthContext returns a child context carrying player and session IDs (useful for testing).
func WithAuthContext(ctx context.Context, playerID, sessionID uuid.UUID) context.Context {
	ctx = context.WithValue(ctx, playerIDCtxKey, playerID)
	return context.WithValue(ctx, sessionIDCtxKey, sessionID)
}
