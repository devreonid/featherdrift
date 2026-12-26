package auth

import (
	"errors"
	"log/slog"
	"net/http"
	"net/mail"
	"strings"

	"soapbox-server/internal/httpx"
)

const (
	abidEmailOK      = 0
	abidEmailInvalid = 1
	abidEmailTaken   = 10
)

func normalizeEmail(raw string) (string, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if len(trimmed) < 3 || len(trimmed) > 254 {
		return "", false
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil || addr.Address != trimmed {
		return "", false
	}
	at := strings.LastIndexByte(trimmed, '@')
	if at <= 0 || at == len(trimmed)-1 {
		return "", false
	}
	domain := trimmed[at+1:]
	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", false
	}
	return trimmed, true
}

func displayNameFromEmail(email string) string {
	local, _, _ := strings.Cut(email, "@")
	var b strings.Builder
	for _, r := range local {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			b.WriteRune(r)
		}
		if b.Len() >= 24 {
			break
		}
	}
	if b.Len() == 0 {
		return "Racer"
	}
	return b.String()
}

func collectProfileMetaFromForm(r *http.Request) map[string]any {
	meta := make(map[string]any)
	for _, field := range []string{"birthday", "gender", "locale"} {
		if v := strings.TrimSpace(r.FormValue(field)); v != "" {
			meta[field] = v
		}
	}
	return meta
}

// ValidateEmailRCS checks email syntax and uniqueness for Rovio Account registration (POST /identity/2.0/abid/validate/email).
func (h *Handler) ValidateEmailRCS(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_form", "invalid form payload")
		return
	}

	email, ok := normalizeEmail(r.FormValue("email"))
	if !ok {
		httpx.WriteJSON(w, http.StatusOK, map[string]int{"code": abidEmailInvalid})
		return
	}

	_, err := h.repo.GetPlayerByEmail(r.Context(), email)
	switch {
	case err == nil:
		httpx.WriteJSON(w, http.StatusOK, map[string]int{"code": abidEmailTaken})
	case errors.Is(err, ErrNotFound):
		httpx.WriteJSON(w, http.StatusOK, map[string]int{"code": abidEmailOK})
	default:
		httpx.WriteError(w, http.StatusInternalServerError, "validation_failed", "failed to validate email")
	}
}

// RegisterABIDRCS registers a new Rovio Account with email and password (POST /identity/2.0/abid/register).
func (h *Handler) RegisterABIDRCS(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_form", "invalid form payload")
		return
	}

	email, ok := normalizeEmail(r.FormValue("email"))
	if !ok {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"code": abidEmailInvalid, "error": "invalid_email", "message": "invalid email address"})
		return
	}

	password := r.FormValue("password")
	if len(password) < 6 || len(password) > 128 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_password", "password must be between 6 and 128 characters")
		return
	}

	pwHash, err := HashPassword(password)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_password", err.Error())
		return
	}

	meta := collectProfileMetaFromForm(r)
	player, err := h.repo.RegisterEmailAccount(r.Context(), email, pwHash, displayNameFromEmail(email), meta)
	switch {
	case err == nil:
		h.issueRCSAccessResponse(w, r, player)
	case errors.Is(err, ErrConflict):
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{"code": abidEmailTaken, "error": "email_taken", "message": "email already registered"})
	default:
		httpx.WriteError(w, http.StatusInternalServerError, "register_failed", "failed to register account")
	}
}

// LoginABIDRCS authenticates a Rovio Account with email and password (POST /identity/2.0/abid/login).
func (h *Handler) LoginABIDRCS(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_form", "invalid form payload")
		return
	}

	email, ok := normalizeEmail(r.FormValue("email"))
	password := r.FormValue("password")
	if !ok || password == "" {
		httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{"code": 1, "error": "invalid_credentials", "message": "invalid email or password"})
		return
	}

	player, err := h.repo.GetPlayerByEmail(r.Context(), email)
	if err != nil || player.PasswordHash == nil {
		httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{"code": 1, "error": "invalid_credentials", "message": "invalid email or password"})
		return
	}

	valid, err := VerifyPassword(password, *player.PasswordHash)
	if err != nil || !valid {
		httpx.WriteJSON(w, http.StatusUnauthorized, map[string]any{"code": 1, "error": "invalid_credentials", "message": "invalid email or password"})
		return
	}

	h.issueRCSAccessResponse(w, r, player)
}

// UpgradeGuestRCS binds an email and password to an existing guest device account (POST /identity/2.0/guest/upgrade).
func (h *Handler) UpgradeGuestRCS(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_form", "invalid form payload")
		return
	}

	email, ok := normalizeEmail(r.FormValue("email"))
	if !ok {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"code": abidEmailInvalid, "error": "invalid_email", "message": "invalid email address"})
		return
	}

	password := r.FormValue("password")
	if len(password) < 6 || len(password) > 128 {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_password", "password must be between 6 and 128 characters")
		return
	}

	pwHash, err := HashPassword(password)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_password", err.Error())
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

	deviceHash := HashDeviceID(deviceID, h.pepper)
	meta := collectProfileMetaFromForm(r)
	player, err := h.repo.UpgradeGuestToEmail(r.Context(), deviceHash, email, pwHash, meta)
	switch {
	case err == nil:
		h.issueRCSAccessResponse(w, r, player)
	case errors.Is(err, ErrConflict):
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{"code": abidEmailTaken, "error": "email_taken", "message": "email already registered"})
	case errors.Is(err, ErrAlreadyBound):
		httpx.WriteError(w, http.StatusConflict, "already_bound", "guest account is already linked to an email")
	default:
		httpx.WriteError(w, http.StatusInternalServerError, "upgrade_failed", "failed to upgrade guest account")
	}
}

// GuestLoginRCS handles Rovio Identity 2.0 guest/login and guest/register endpoints.
func (h *Handler) GuestLoginRCS(w http.ResponseWriter, r *http.Request) {
	h.IdentityAccess(w, r)
}

// ResetPasswordRCS acknowledges a password reset request (POST /identity/2.0/abid/reset/password).
func (h *Handler) ResetPasswordRCS(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	_, provided := normalizeEmail(r.FormValue("email"))
	slog.Info("rcs_password_reset_requested", slog.Bool("email_valid", provided))
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
