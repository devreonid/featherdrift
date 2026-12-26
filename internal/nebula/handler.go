package nebula

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"soapbox-server/internal/httpx"
)

type playerRecord struct {
	PublicID    string
	PrivateID   string
	Attributes  map[string]any
	ExternalIDs map[string]string
}

// Options configures optional Nebula handler behavior.
type Options struct {
	PublicBaseURL string
	SeedDummyData bool
	EnforceAuth   bool
}

// PruneResult reports counts of old Nebula records removed by PruneOldData.
type PruneResult struct {
	MessagesDeleted int64
	InvitesDeleted  int64
}

// Handler serves Exient Nebula playerapi, teamapi, leaderboards, and messaging endpoints.
type Handler struct {
	mu                sync.RWMutex
	store             Store
	publicBaseURL     string
	seedDummyData     bool
	enforceAuth       bool
	players           map[string]*playerRecord
	teams             map[string]*teamRecord
	playerTeams       map[string]string
	scores            map[string]int64
	cloudFiles        map[string][]byte
	messages          map[string]*messageRecord
	recipientMessages map[string][]string
	invites           map[string]*inviteRecord
}

// NewHandler creates a Nebula Handler with thread-safe in-memory state and dummy seeding enabled.
func NewHandler() *Handler {
	return newHandler(Options{SeedDummyData: true, EnforceAuth: true})
}

func newHandler(opts Options) *Handler {
	h := &Handler{
		publicBaseURL:     opts.PublicBaseURL,
		seedDummyData:     opts.SeedDummyData,
		enforceAuth:       opts.EnforceAuth,
		players:           make(map[string]*playerRecord),
		teams:             make(map[string]*teamRecord),
		playerTeams:       make(map[string]string),
		scores:            make(map[string]int64),
		cloudFiles:        make(map[string][]byte),
		messages:          make(map[string]*messageRecord),
		recipientMessages: make(map[string][]string),
		invites:           make(map[string]*inviteRecord),
	}
	if opts.SeedDummyData {
		h.seedDummyTeams()
	}
	return h
}

// NewHandlerWithStore creates a Nebula Handler backed by persistent storage with default options.
func NewHandlerWithStore(ctx context.Context, store Store) (*Handler, error) {
	return NewHandlerWithOptions(ctx, store, Options{SeedDummyData: true, EnforceAuth: true})
}

// NewHandlerWithOptions creates a Nebula Handler backed by persistent storage and explicit options.
func NewHandlerWithOptions(ctx context.Context, store Store, opts Options) (*Handler, error) {
	h := newHandler(opts)
	h.store = store
	if store == nil {
		return h, nil
	}

	snap, err := store.LoadAll(ctx)
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	for _, p := range snap.Players {
		if p.Attributes == nil {
			p.Attributes = make(map[string]any)
		}
		if p.ExternalIDs == nil {
			p.ExternalIDs = make(map[string]string)
		}
		if p.PublicID != "" {
			h.players[p.PublicID] = p
		}
		if p.PrivateID != "" {
			h.players[p.PrivateID] = p
		}
	}
	for _, t := range snap.Teams {
		if t.Attributes == nil {
			t.Attributes = make(map[string]any)
		}
		if t.Members == nil {
			t.Members = make(map[string]map[string]any)
		}
		h.teams[t.ID] = t
		for pid := range t.Members {
			h.playerTeams[pid] = t.ID
		}
	}
	for k, v := range snap.Scores {
		h.scores[k] = v
	}
	for k, v := range snap.CloudFiles {
		h.cloudFiles[k] = v
	}
	for _, m := range snap.Messages {
		if m == nil || m.UniqueMessageID == "" || m.RecipientID == "" {
			continue
		}
		if _, exists := h.messages[m.UniqueMessageID]; !exists {
			h.recipientMessages[m.RecipientID] = append(h.recipientMessages[m.RecipientID], m.UniqueMessageID)
		}
		h.messages[m.UniqueMessageID] = cloneMessageRecord(m)
	}
	now := time.Now().UTC()
	for _, inv := range snap.Invites {
		if inv == nil || inv.Token == "" || !inv.ExpiresAt.After(now) {
			continue
		}
		h.invites[inv.Token] = cloneInviteRecord(inv)
	}

	return h, nil
}

// GenerateKey provisions a new public/private player key pair.
func (h *Handler) GenerateKey(w http.ResponseWriter, r *http.Request) {
	publicID := uuid.NewString()
	privateID := uuid.NewString()

	rec := &playerRecord{
		PublicID:    publicID,
		PrivateID:   privateID,
		Attributes:  make(map[string]any),
		ExternalIDs: make(map[string]string),
	}

	h.mu.Lock()
	h.players[publicID] = rec
	h.players[privateID] = rec
	snap := clonePlayerRecord(rec)
	h.mu.Unlock()

	h.persistPlayer(r.Context(), snap)

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]string{
			"public_id":  publicID,
			"private_id": privateID,
		},
	})
}

// CreatePlayer initializes or updates a player record for the given key.
func (h *Handler) CreatePlayer(w http.ResponseWriter, r *http.Request) {
	h.mergeAttributes(r, chi.URLParam(r, "id"))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
		"status":  "ok",
	})
}

// CheckKey reports whether a player key exists, auto-provisioning missing keys after server restarts.
func (h *Handler) CheckKey(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	found := false
	if id != "" {
		var created *playerRecord
		h.mu.Lock()
		if _, ok := h.players[id]; !ok {
			rec := &playerRecord{
				PublicID:    id,
				PrivateID:   id,
				Attributes:  defaultPlayerAttributes("Racer", 0, 1),
				ExternalIDs: make(map[string]string),
			}
			h.players[id] = rec
			created = clonePlayerRecord(rec)
		}
		found = true
		h.mu.Unlock()
		if created != nil {
			h.persistPlayer(r.Context(), created)
		}
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]bool{"Found": found},
		"Found":   found,
	})
}

// UpdatePlayer merges updated attributes into an existing or new player record.
func (h *Handler) UpdatePlayer(w http.ResponseWriter, r *http.Request) {
	h.mergeAttributes(r, chi.URLParam(r, "id"))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
		"status":  "ok",
	})
}

// UpdateActive acknowledges a player activity heartbeat.
func (h *Handler) UpdateActive(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
		"status":  "ok",
	})
}

type setExternalIDRequest struct {
	ExternalIDType string `json:"ExternalIDType"`
	ExternalID     string `json:"ExternalID"`
	Action         string `json:"Action"`
}

// SetExternalID associates or removes an external network ID (e.g. Facebook) for a player.
func (h *Handler) SetExternalID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	var req setExternalIDRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	extType := strings.TrimSpace(req.ExternalIDType)
	extVal := strings.TrimSpace(req.ExternalID)
	action := strings.ToLower(strings.TrimSpace(req.Action))

	if id != "" && extType != "" {
		h.mu.Lock()
		rec, ok := h.players[id]
		if !ok {
			rec = &playerRecord{
				PublicID:    id,
				PrivateID:   id,
				Attributes:  make(map[string]any),
				ExternalIDs: make(map[string]string),
			}
			h.players[id] = rec
		}
		if rec.ExternalIDs == nil {
			rec.ExternalIDs = make(map[string]string)
		}
		if action == "remove" || action == "delete" {
			delete(rec.ExternalIDs, extType)
		} else if extVal != "" {
			rec.ExternalIDs[extType] = extVal
		}
		snap := clonePlayerRecord(rec)
		h.mu.Unlock()
		h.persistPlayer(r.Context(), snap)
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
		"status":  "ok",
	})
}

type getPlayersRequest struct {
	UserIDs    []string `json:"UserIDs"`
	Attributes []string `json:"Attributes"`
}

// GetPlayers returns stored attributes for the requested user IDs.
func (h *Handler) GetPlayers(w http.ResponseWriter, r *http.Request) {
	var req getPlayersRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	out := make(map[string]map[string]any, len(req.UserIDs))
	h.mu.RLock()
	for _, uid := range req.UserIDs {
		rec, ok := h.players[uid]
		if !ok {
			out[uid] = defaultPlayerAttributes("Racer", 0, 1)
			continue
		}
		attrs := make(map[string]any, len(rec.Attributes))
		for k, v := range rec.Attributes {
			attrs[k] = v
		}
		out[uid] = attrs
	}
	h.mu.RUnlock()

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    out,
	})
}

// PutCloudFile stores a Nebula cloudstorage file (persisted to PostgreSQL when a store is configured).
func (h *Handler) PutCloudFile(w http.ResponseWriter, r *http.Request) {
	file := chi.URLParam(r, "file")
	body, err := io.ReadAll(r.Body)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "invalid_body", "failed to read cloud file")
		return
	}

	if h.store != nil {
		h.persistCloudFile(r.Context(), file, body)
	} else {
		h.mu.Lock()
		h.cloudFiles[file] = body
		h.mu.Unlock()
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
	})
}

func (h *Handler) lookupCloudFile(ctx context.Context, file string) ([]byte, bool) {
	if h.store != nil {
		data, ok, err := h.store.GetCloudFile(ctx, file)
		if err != nil {
			slog.Warn("nebula_get_cloud_file_failed", "filename", file, "err", err)
			return nil, false
		}
		return data, ok
	}
	h.mu.RLock()
	data, ok := h.cloudFiles[file]
	h.mu.RUnlock()
	return data, ok
}

// HeadCloudFile checks whether a Nebula cloudstorage file exists.
func (h *Handler) HeadCloudFile(w http.ResponseWriter, r *http.Request) {
	data, ok := h.lookupCloudFile(r.Context(), chi.URLParam(r, "file"))
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
}

// GetCloudFile retrieves a Nebula cloudstorage file.
func (h *Handler) GetCloudFile(w http.ResponseWriter, r *http.Request) {
	data, ok := h.lookupCloudFile(r.Context(), chi.URLParam(r, "file"))
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (h *Handler) mergeAttributes(r *http.Request, id string) {
	if id == "" {
		return
	}
	var attrs map[string]any
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &attrs)
	}

	h.mu.Lock()
	rec, ok := h.players[id]
	if !ok {
		rec = &playerRecord{
			PublicID:    id,
			PrivateID:   id,
			Attributes:  make(map[string]any),
			ExternalIDs: make(map[string]string),
		}
		h.players[id] = rec
	}
	for k, v := range attrs {
		rec.Attributes[k] = v
	}
	snap := clonePlayerRecord(rec)
	h.mu.Unlock()

	h.persistPlayer(r.Context(), snap)
}

func clonePlayerRecord(p *playerRecord) *playerRecord {
	ext := make(map[string]string, len(p.ExternalIDs))
	for k, v := range p.ExternalIDs {
		ext[k] = v
	}
	return &playerRecord{
		PublicID:    p.PublicID,
		PrivateID:   p.PrivateID,
		Attributes:  cloneMap(p.Attributes),
		ExternalIDs: ext,
	}
}

func cloneInviteRecord(inv *inviteRecord) *inviteRecord {
	if inv == nil {
		return nil
	}
	return &inviteRecord{
		Token:      inv.Token,
		TeamID:     inv.TeamID,
		PlayerID:   inv.PlayerID,
		Kind:       inv.Kind,
		Attributes: cloneMap(inv.Attributes),
		ExpiresAt:  inv.ExpiresAt,
		CreatedAt:  inv.CreatedAt,
	}
}

func (h *Handler) resolvePublicIDLocked(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return ""
	}
	if rec, ok := h.players[trimmed]; ok && rec.PublicID != "" {
		return rec.PublicID
	}
	return trimmed
}

func (h *Handler) resolvePrivateCallerLocked(callerID string) (string, bool) {
	trimmed := strings.TrimSpace(callerID)
	if trimmed == "" {
		return "", false
	}
	rec, ok := h.players[trimmed]
	if !ok {
		return "", false
	}
	if rec.PrivateID != "" && rec.PublicID != rec.PrivateID && trimmed != rec.PrivateID {
		return "", false
	}
	return rec.PublicID, true
}

func cloneTeamRecord(t *teamRecord) *teamRecord {
	return &teamRecord{
		ID:         t.ID,
		LeaderID:   t.LeaderID,
		Attributes: cloneMap(t.Attributes),
	}
}

func (h *Handler) persistPlayer(ctx context.Context, p *playerRecord) {
	if h.store == nil || p == nil {
		return
	}
	if err := h.store.UpsertPlayer(ctx, p); err != nil {
		slog.Warn("nebula_persist_player_failed", "public_id", p.PublicID, "err", err)
	}
}

func (h *Handler) persistTeam(ctx context.Context, t *teamRecord) {
	if h.store == nil || t == nil {
		return
	}
	if err := h.store.UpsertTeam(ctx, t); err != nil {
		slog.Warn("nebula_persist_team_failed", "team_id", t.ID, "err", err)
	}
}

func (h *Handler) persistDeleteTeam(ctx context.Context, teamID string) {
	if h.store == nil || teamID == "" {
		return
	}
	if err := h.store.DeleteTeam(ctx, teamID); err != nil {
		slog.Warn("nebula_persist_delete_team_failed", "team_id", teamID, "err", err)
	}
}

func (h *Handler) persistTeamMember(ctx context.Context, teamID, playerID string, attrs map[string]any) {
	if h.store == nil || teamID == "" || playerID == "" {
		return
	}
	if err := h.store.UpsertTeamMember(ctx, teamID, playerID, attrs); err != nil {
		slog.Warn("nebula_persist_team_member_failed", "team_id", teamID, "player_id", playerID, "err", err)
	}
}

func (h *Handler) persistDeleteTeamMember(ctx context.Context, teamID, playerID string) {
	if h.store == nil || teamID == "" || playerID == "" {
		return
	}
	if err := h.store.DeleteTeamMember(ctx, teamID, playerID); err != nil {
		slog.Warn("nebula_persist_delete_team_member_failed", "team_id", teamID, "player_id", playerID, "err", err)
	}
}

func (h *Handler) persistScore(ctx context.Context, scoreKey string, score int64) {
	if h.store == nil || scoreKey == "" {
		return
	}
	if err := h.store.UpsertScore(ctx, scoreKey, score); err != nil {
		slog.Warn("nebula_persist_score_failed", "score_key", scoreKey, "err", err)
	}
}

func (h *Handler) persistCloudFile(ctx context.Context, filename string, data []byte) {
	if h.store == nil || filename == "" {
		return
	}
	if err := h.store.UpsertCloudFile(ctx, filename, data); err != nil {
		slog.Warn("nebula_persist_cloud_file_failed", "filename", filename, "err", err)
	}
}

func (h *Handler) persistMessage(ctx context.Context, m *messageRecord) {
	if h.store == nil || m == nil {
		return
	}
	if err := h.store.UpsertMessage(ctx, m); err != nil {
		slog.Warn("nebula_persist_message_failed", "message_id", m.UniqueMessageID, "err", err)
	}
}

func (h *Handler) persistMarkMessageRead(ctx context.Context, messageID, recipientID string) {
	if h.store == nil || messageID == "" {
		return
	}
	if err := h.store.MarkMessageRead(ctx, messageID, recipientID); err != nil {
		slog.Warn("nebula_persist_mark_read_failed", "message_id", messageID, "err", err)
	}
}

func (h *Handler) persistUpsertInvite(ctx context.Context, inv *inviteRecord) {
	if h.store == nil || inv == nil {
		return
	}
	if err := h.store.UpsertTeamInvite(ctx, inv); err != nil {
		slog.Warn("nebula_persist_invite_failed", "token", inv.Token, "err", err)
	}
}

func (h *Handler) persistDeleteInvite(ctx context.Context, token string) {
	if h.store == nil || token == "" {
		return
	}
	if err := h.store.DeleteTeamInvite(ctx, token); err != nil {
		slog.Warn("nebula_persist_delete_invite_failed", "token", token, "err", err)
	}
}

// PruneOldData removes expired team invites and old Nebula messages from PostgreSQL and memory.
func (h *Handler) PruneOldData(ctx context.Context, retention time.Duration) (PruneResult, error) {
	if retention <= 0 {
		retention = 30 * 24 * time.Hour
	}
	now := time.Now().UTC()
	readCutoff := now.Add(-retention)
	maxAgeCutoff := now.Add(-retention * 3)

	var res PruneResult
	var prunedMsgIDs []string
	var prunedTokens []string

	if h.store != nil {
		var err error
		prunedMsgIDs, err = h.store.PruneMessages(ctx, readCutoff, maxAgeCutoff)
		if err != nil {
			return res, err
		}
		prunedTokens, err = h.store.PruneExpiredInvites(ctx, now)
		if err != nil {
			return res, err
		}
	}

	h.mu.Lock()
	if h.store == nil {
		for id, m := range h.messages {
			if (m.IsRead && m.CreatedAt.Before(readCutoff)) || m.CreatedAt.Before(maxAgeCutoff) {
				prunedMsgIDs = append(prunedMsgIDs, id)
			}
		}
		for tok, inv := range h.invites {
			if !inv.ExpiresAt.After(now) {
				prunedTokens = append(prunedTokens, tok)
			}
		}
	}

	if len(prunedMsgIDs) > 0 {
		removeSet := make(map[string]struct{}, len(prunedMsgIDs))
		for _, id := range prunedMsgIDs {
			removeSet[id] = struct{}{}
			delete(h.messages, id)
		}
		for recipientID, list := range h.recipientMessages {
			filtered := list[:0]
			for _, id := range list {
				if _, rm := removeSet[id]; !rm {
					filtered = append(filtered, id)
				}
			}
			if len(filtered) == 0 {
				delete(h.recipientMessages, recipientID)
			} else {
				h.recipientMessages[recipientID] = filtered
			}
		}
	}
	for _, tok := range prunedTokens {
		delete(h.invites, tok)
	}
	h.mu.Unlock()

	res.MessagesDeleted = int64(len(prunedMsgIDs))
	res.InvitesDeleted = int64(len(prunedTokens))
	return res, nil
}
