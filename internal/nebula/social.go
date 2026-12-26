package nebula

import (
	"context"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"soapbox-server/internal/auth"
	"soapbox-server/internal/httpx"
)

type fbRival struct {
	ID        string
	AccountID string
	FirstName string
	Name      string
	Username  string
	Color     color.RGBA
}

var fbSelf = fbRival{
	ID:        "100000000000001",
	AccountID: "rovio-self-100000000000001",
	FirstName: "Soapbox",
	Name:      "Soapbox Player",
	Username:  "soapbox.player",
	Color:     color.RGBA{R: 64, G: 140, B: 220, A: 255},
}

var fbDummyRivals = []fbRival{
	{
		ID:        "100000000000002",
		AccountID: "rovio-rival-100000000000002",
		FirstName: "Red",
		Name:      "Red Rival",
		Username:  "red.rival",
		Color:     color.RGBA{R: 220, G: 48, B: 48, A: 255},
	},
	{
		ID:        "100000000000003",
		AccountID: "rovio-rival-100000000000003",
		FirstName: "Chuck",
		Name:      "Chuck Turbo",
		Username:  "chuck.turbo",
		Color:     color.RGBA{R: 240, G: 200, B: 32, A: 255},
	},
	{
		ID:        "100000000000004",
		AccountID: "rovio-rival-100000000000004",
		FirstName: "Bomb",
		Name:      "Bomb Blast",
		Username:  "bomb.blast",
		Color:     color.RGBA{R: 56, G: 56, B: 64, A: 255},
	},
	{
		ID:        "100000000000005",
		AccountID: "rovio-rival-100000000000005",
		FirstName: "Stella",
		Name:      "Stella Drift",
		Username:  "stella.drift",
		Color:     color.RGBA{R: 235, G: 110, B: 175, A: 255},
	},
}

var realRivalPalette = []color.RGBA{
	{R: 72, G: 168, B: 96, A: 255},
	{R: 224, G: 128, B: 48, A: 255},
	{R: 152, G: 96, B: 216, A: 255},
	{R: 48, G: 176, B: 192, A: 255},
}

func realPlayerToFBRival(sp SocialPlayer) fbRival {
	h := fnv.New64a()
	_, _ = h.Write([]byte(sp.AccountID))
	sum := h.Sum64()
	fbID := fmt.Sprintf("2%014d", sum%100_000_000_000_000)

	name := strings.TrimSpace(sp.DisplayName)
	if name == "" {
		name = "Soapbox Racer"
	}
	firstName := name
	if idx := strings.IndexByte(name, ' '); idx > 0 {
		firstName = name[:idx]
	}

	return fbRival{
		ID:        fbID,
		AccountID: sp.AccountID,
		FirstName: firstName,
		Name:      name,
		Username:  strings.ToLower(strings.ReplaceAll(name, " ", ".")),
		Color:     realRivalPalette[sum%uint64(len(realRivalPalette))],
	}
}

func (h *Handler) allSocialRivals(ctx context.Context, excludeAccountID string) []fbRival {
	out := make([]fbRival, 0, len(fbDummyRivals)+8)
	if h.seedDummyData {
		out = append(out, fbDummyRivals...)
	}
	if h.store == nil {
		return out
	}
	players, err := h.store.ListSocialPlayers(ctx)
	if err != nil {
		return out
	}
	for _, sp := range players {
		if sp.AccountID == "" || sp.AccountID == excludeAccountID {
			continue
		}
		out = append(out, realPlayerToFBRival(sp))
	}
	return out
}

func (h *Handler) lookupFBRival(ctx context.Context, id string) fbRival {
	clean := strings.TrimSuffix(strings.TrimSpace(id), ".jpg")
	if clean == "" || clean == "me" || clean == fbSelf.ID {
		return fbSelf
	}
	for _, r := range h.allSocialRivals(ctx, "") {
		if r.ID == clean {
			return r
		}
	}
	return fbRival{
		ID:        clean,
		AccountID: "rovio-rival-" + clean,
		FirstName: "Racer",
		Name:      "Racer " + clean,
		Username:  "racer." + clean,
		Color:     color.RGBA{R: 64, G: 140, B: 220, A: 255},
	}
}

func writeAvatarJPEG(w http.ResponseWriter, base color.RGBA) {
	const size = 64
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		shade := uint8(y / 2)
		c := color.RGBA{
			R: uint8(max(0, int(base.R)-int(shade))),
			G: uint8(max(0, int(base.G)-int(shade))),
			B: uint8(max(0, int(base.B)-int(shade))),
			A: 255,
		}
		for x := 0; x < size; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.WriteHeader(http.StatusOK)
	_ = jpeg.Encode(w, img, &jpeg.Options{Quality: 85})
}

// FBMe serves GET /fb/v2.0/me for local Facebook Graph API emulation.
func (h *Handler) FBMe(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]string{
		"id":         fbSelf.ID,
		"name":       fbSelf.Name,
		"first_name": fbSelf.FirstName,
	})
}

// FBFriends serves GET /fb/v2.0/me/friends with built-in dummy rivals and persisted players.
func (h *Handler) FBFriends(w http.ResponseWriter, r *http.Request) {
	rivals := h.allSocialRivals(r.Context(), "")
	data := make([]map[string]string, 0, len(rivals))
	for _, rival := range rivals {
		data = append(data, map[string]string{
			"id":   rival.ID,
			"name": rival.Name,
		})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"data": data})
}

// FBUser serves GET /fb/v2.0/{id}.
func (h *Handler) FBUser(w http.ResponseWriter, r *http.Request) {
	u := h.lookupFBRival(r.Context(), chi.URLParam(r, "id"))
	httpx.WriteJSON(w, http.StatusOK, map[string]string{
		"id":         u.ID,
		"name":       u.Name,
		"first_name": u.FirstName,
		"username":   u.Username,
	})
}

func (h *Handler) resolveBaseURL(r *http.Request) string {
	if h.publicBaseURL != "" {
		return strings.TrimRight(h.publicBaseURL, "/")
	}
	scheme := "http"
	if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") || r.TLS != nil {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = "localhost:8080"
	}
	return scheme + "://" + host
}

// FBPicture serves GET /fb/v2.0/{id}/picture (redirect=false JSON or direct JPEG).
func (h *Handler) FBPicture(w http.ResponseWriter, r *http.Request) {
	u := h.lookupFBRival(r.Context(), chi.URLParam(r, "id"))
	if r.URL.Query().Get("redirect") == "false" {
		avatarURL := h.resolveBaseURL(r) + "/fb/v2.0/avatar/" + u.ID + ".jpg"
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"data": map[string]any{
				"url":           avatarURL,
				"is_silhouette": false,
			},
		})
		return
	}
	writeAvatarJPEG(w, u.Color)
}

// FBAvatar serves GET /fb/v2.0/avatar/{id} as a generated 64x64 JPEG.
func (h *Handler) FBAvatar(w http.ResponseWriter, r *http.Request) {
	u := h.lookupFBRival(r.Context(), chi.URLParam(r, "id"))
	writeAvatarJPEG(w, u.Color)
}

// RCSExternalConnect serves POST /identity/2.0/external/connect.
func (h *Handler) RCSExternalConnect(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// RCSUpgrade serves POST /identity/2.0/upgrade.
func (h *Handler) RCSUpgrade(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// RCSSendFriends serves POST /identity/2.0/friends.
func (h *Handler) RCSSendFriends(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// RCSGetFriends serves GET /identity/2.0/friends matching rcs::JsonFriendListParser::parse.
func (h *Handler) RCSGetFriends(w http.ResponseWriter, r *http.Request) {
	var selfID string
	if pid, ok := auth.PlayerIDFromContext(r.Context()); ok {
		selfID = pid.String()
	}
	rivals := h.allSocialRivals(r.Context(), selfID)
	friends := make([]map[string]any, 0, len(rivals))
	for _, rival := range rivals {
		friends = append(friends, map[string]any{
			"id": rival.AccountID,
			"socialNetworks": []map[string]string{
				{"networkId": rival.ID},
			},
		})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"socialFriends": friends})
}
