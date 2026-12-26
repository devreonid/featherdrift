package profile

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"soapbox-server/internal/auth"
	"soapbox-server/internal/httpx"
)

// Handler serves player profile endpoints.
type Handler struct {
	repo auth.Repository
}

// NewHandler creates a profile Handler.
func NewHandler(repo auth.Repository) *Handler {
	return &Handler{repo: repo}
}

type profileResponse struct {
	ID          string    `json:"id"`
	DisplayName string    `json:"display_name"`
	Username    *string   `json:"username,omitempty"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
}

type updateProfileRequest struct {
	DisplayName string `json:"display_name"`
}

type rcsProfileResponse struct {
	AccountID             string         `json:"accountId"`
	PublicAccountID       string         `json:"publicAccountId"`
	NickName              string         `json:"nickName"`
	AvatarURL             string         `json:"avatarUrl"`
	Personal              map[string]any `json:"personal"`
	ABID                  map[string]any `json:"abid,omitempty"`
	SocialNetworkProfiles []any          `json:"socialNetworkProfiles"`
}

// GetMe returns the authenticated player's profile.
func (h *Handler) GetMe(w http.ResponseWriter, r *http.Request) {
	playerID, ok := auth.PlayerIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	player, err := h.repo.GetPlayerByID(r.Context(), playerID)
	if errors.Is(err, auth.ErrNotFound) {
		httpx.WriteError(w, http.StatusNotFound, "player_not_found", "player not found")
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "profile_error", "failed to load profile")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, toResponse(player))
}

// GetOwnRCS returns the authenticated player's profile in Rovio Identity 2.0 format.
func (h *Handler) GetOwnRCS(w http.ResponseWriter, r *http.Request) {
	playerID, ok := auth.PlayerIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	player, err := h.repo.GetPlayerByID(r.Context(), playerID)
	if errors.Is(err, auth.ErrNotFound) {
		httpx.WriteError(w, http.StatusNotFound, "player_not_found", "player not found")
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "profile_error", "failed to load profile")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, toRCSProfileResponse(player))
}

func toRCSProfileResponse(player auth.Player) rcsProfileResponse {
	personal := make(map[string]any, len(player.ProfileMeta)+1)
	for k, v := range player.ProfileMeta {
		personal[k] = v
	}
	personal["nickName"] = player.DisplayName

	resp := rcsProfileResponse{
		AccountID:             player.ID.String(),
		PublicAccountID:       player.ID.String(),
		NickName:              player.DisplayName,
		AvatarURL:             "",
		Personal:              personal,
		SocialNetworkProfiles: []any{},
	}
	if player.Email != nil && *player.Email != "" {
		resp.ABID = map[string]any{
			"email":       *player.Email,
			"isConfirmed": player.EmailConfirmed,
		}
	}
	return resp
}

// UpdateOwnRCS updates the authenticated player's RCS profile (POST /identity/2.0/profile/own).
func (h *Handler) UpdateOwnRCS(w http.ResponseWriter, r *http.Request) {
	playerID, ok := auth.PlayerIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	var raw map[string]any
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		if err := r.ParseForm(); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, "invalid_form", "invalid form payload")
			return
		}
		if modelStr := strings.TrimSpace(r.FormValue("model")); modelStr != "" {
			if err := json.Unmarshal([]byte(modelStr), &raw); err != nil {
				httpx.WriteError(w, http.StatusBadRequest, "invalid_json", "invalid profile model JSON")
				return
			}
		}
	} else if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &raw)
	}

	var displayName string
	meta := make(map[string]any)
	if n, ok := raw["nickName"].(string); ok {
		displayName = strings.TrimSpace(n)
	}
	if personal, ok := raw["personal"].(map[string]any); ok {
		for k, v := range personal {
			if k == "nickName" {
				if n, ok := v.(string); ok && displayName == "" {
					displayName = strings.TrimSpace(n)
				}
				continue
			}
			meta[k] = v
		}
	}
	if len(displayName) > 32 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_display_name", "nickName must be at most 32 characters")
		return
	}

	player, err := h.repo.UpdateProfileMeta(r.Context(), playerID, displayName, meta)
	if errors.Is(err, auth.ErrNotFound) {
		httpx.WriteError(w, http.StatusNotFound, "player_not_found", "player not found")
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "profile_error", "failed to update profile")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, toRCSProfileResponse(player))
}

// ValidateNicknameRCS validates a nickname for Rovio Identity 2.0 (POST /identity/2.0/profile/nickname/validate).
func (h *Handler) ValidateNicknameRCS(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	nickname := strings.TrimSpace(r.FormValue("nickname"))
	if len(nickname) < 1 || len(nickname) > 32 {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"isValid":       false,
			"validationMsg": "invalid nickname",
		})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"isValid":       true,
		"validationMsg": "",
	})
}

// UpdateMe updates the authenticated player's display name.
func (h *Handler) UpdateMe(w http.ResponseWriter, r *http.Request) {
	playerID, ok := auth.PlayerIDFromContext(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}

	var req updateProfileRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_json", "invalid request payload")
		return
	}

	name := strings.TrimSpace(req.DisplayName)
	if len(name) < 1 || len(name) > 32 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_display_name", "display_name must be 1 to 32 characters")
		return
	}

	player, err := h.repo.UpdateDisplayName(r.Context(), playerID, name)
	if errors.Is(err, auth.ErrNotFound) {
		httpx.WriteError(w, http.StatusNotFound, "player_not_found", "player not found")
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "profile_error", "failed to update profile")
		return
	}

	httpx.WriteJSON(w, http.StatusOK, toResponse(player))
}

func toResponse(p auth.Player) profileResponse {
	return profileResponse{
		ID:          p.ID.String(),
		DisplayName: p.DisplayName,
		Username:    p.Username,
		Status:      p.Status,
		CreatedAt:   p.CreatedAt,
	}
}
