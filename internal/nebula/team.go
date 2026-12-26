package nebula

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"soapbox-server/internal/httpx"
)

const maxTeamMembers = 15

type teamRecord struct {
	ID         string
	LeaderID   string
	Attributes map[string]any
	Members    map[string]map[string]any
}

type createTeamRequest struct {
	Leader           string         `json:"Leader"`
	TeamAttributes   map[string]any `json:"TeamAttributes"`
	LeaderAttributes map[string]any `json:"LeaderAttributes"`
}

// CreateTeam creates a new Nebula team and assigns the leader as Captain.
func (h *Handler) CreateTeam(w http.ResponseWriter, r *http.Request) {
	var req createTeamRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	teamID := uuid.NewString()
	attrs := cloneMap(req.TeamAttributes)
	leaderAttrs := cloneMap(req.LeaderAttributes)
	if len(leaderAttrs) == 0 {
		leaderAttrs = map[string]any{"Role": "Captain"}
	}

	teamName, _ := attrs["Name"].(string)
	teamNameLower := strings.ToLower(strings.TrimSpace(teamName))

	h.mu.Lock()
	if teamNameLower != "" {
		for _, existing := range h.teams {
			if existingName, ok := existing.Attributes["Name"].(string); ok {
				if strings.ToLower(strings.TrimSpace(existingName)) == teamNameLower {
					h.mu.Unlock()
					httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{
						"success": false,
						"message": "search_key_not_unique",
					})
					return
				}
			}
		}
	}

	leaderID := h.resolvePublicIDLocked(req.Leader)
	rec := &teamRecord{
		ID:         teamID,
		LeaderID:   leaderID,
		Attributes: attrs,
		Members:    make(map[string]map[string]any),
	}
	if leaderID != "" {
		rec.Members[leaderID] = leaderAttrs
		h.playerTeams[leaderID] = teamID
	}
	h.teams[teamID] = rec
	teamSnap := cloneTeamRecord(rec)
	h.mu.Unlock()

	h.persistTeam(r.Context(), teamSnap)
	if leaderID != "" {
		h.persistTeamMember(r.Context(), teamID, leaderID, cloneMap(leaderAttrs))
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    teamID,
	})
}

// GetTeam returns a single team's summary by ID (POST /teamapi/abk/1.0/getteam/{id}).
func (h *Handler) GetTeam(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "id")

	h.mu.RLock()
	team, ok := h.teams[teamID]
	var summary map[string]any
	if ok {
		summary = teamSummary(team)
	}
	h.mu.RUnlock()

	if !ok {
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{
			"success": false,
			"message": "team_not_found",
		})
		return
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    summary,
	})
}

type externalIDFilter struct {
	Type  string `json:"Type"`
	Value string `json:"Value"`
}

type findTeamsByExternalIDsRequest struct {
	RequesterID string             `json:"RequesterID"`
	ExternalIDs []externalIDFilter `json:"ExternalIDs"`
}

// FindTeamsByExternalIDs returns teams whose members match any of the supplied external IDs.
func (h *Handler) FindTeamsByExternalIDs(w http.ResponseWriter, r *http.Request) {
	var req findTeamsByExternalIDsRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	h.mu.RLock()
	seenTeams := make(map[string]struct{})
	matches := make([]map[string]any, 0)
	for _, ext := range req.ExternalIDs {
		extType := strings.TrimSpace(ext.Type)
		extVal := strings.TrimSpace(ext.Value)
		if extType == "" || extVal == "" {
			continue
		}
		for _, p := range h.players {
			if p.PublicID == "" || len(p.ExternalIDs) == 0 {
				continue
			}
			matched := false
			for k, v := range p.ExternalIDs {
				if strings.EqualFold(k, extType) && v == extVal {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			teamID, hasTeam := h.playerTeams[p.PublicID]
			if !hasTeam {
				continue
			}
			if _, dup := seenTeams[teamID]; dup {
				continue
			}
			if team, ok := h.teams[teamID]; ok {
				seenTeams[teamID] = struct{}{}
				matches = append(matches, teamSummary(team))
			}
		}
	}
	h.mu.RUnlock()

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"Teams":      matches,
			"TotalCount": len(matches),
		},
	})
}

// FindTeam returns the team(s) a player belongs to.
func (h *Handler) FindTeam(w http.ResponseWriter, r *http.Request) {
	playerID := chi.URLParam(r, "id")

	h.mu.RLock()
	teamID, ok := h.playerTeams[playerID]
	var data map[string]any
	if ok {
		if team, exists := h.teams[teamID]; exists {
			data = map[string]any{teamID: cloneMap(team.Attributes)}
		}
	}
	h.mu.RUnlock()

	if data == nil {
		data = map[string]any{}
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    data,
	})
}

type textSearchRequest struct {
	Name string `json:"Name"`
}

// TextSearch searches teams by case-insensitive Name substring.
func (h *Handler) TextSearch(w http.ResponseWriter, r *http.Request) {
	var req textSearchRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	query := strings.ToLower(strings.TrimSpace(req.Name))

	h.mu.RLock()
	matches := make([]map[string]any, 0)
	for _, team := range h.teams {
		name, _ := team.Attributes["Name"].(string)
		if query == "" || strings.Contains(strings.ToLower(name), query) {
			matches = append(matches, teamSummary(team))
		}
	}
	h.mu.RUnlock()

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"Teams":      matches,
			"TotalCount": len(matches),
		},
	})
}

type getTeamsRequest struct {
	TeamIDs       []string `json:"TeamIDs"`
	ReturnAsArray bool     `json:"ReturnAsArray"`
}

// GetTeams returns details for the requested team IDs.
func (h *Handler) GetTeams(w http.ResponseWriter, r *http.Request) {
	var req getTeamsRequest
	body, err := io.ReadAll(r.Body)
	if err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	h.mu.RLock()
	if req.ReturnAsArray {
		list := make([]map[string]any, 0, len(req.TeamIDs))
		for _, id := range req.TeamIDs {
			if team, ok := h.teams[id]; ok {
				list = append(list, teamSummary(team))
			}
		}
		h.mu.RUnlock()
		slog.Info("nebula_debug", "path", r.URL.Path, "req", string(body), "resp_count", len(list))
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"data":    list,
		})
		return
	}

	byID := make(map[string]any, len(req.TeamIDs))
	for _, id := range req.TeamIDs {
		if team, ok := h.teams[id]; ok {
			byID[id] = teamSummary(team)
		}
	}
	h.mu.RUnlock()

	slog.Info("nebula_debug", "path", r.URL.Path, "req", string(body), "resp_count", len(byID))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    byID,
	})
}

// GetTeamMembers returns the member map for a team.
func (h *Handler) GetTeamMembers(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "id")

	h.mu.RLock()
	team, ok := h.teams[teamID]
	members := make(map[string]map[string]any)
	if ok {
		for pid, attrs := range team.Members {
			members[pid] = cloneMap(attrs)
		}
	}
	h.mu.RUnlock()

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    members,
	})
}

func extractCallerID(m map[string]any) string {
	for _, key := range []string{"PrivateMemberID", "AuthID"} {
		if v, ok := m[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func isTeamPrivate(attrs map[string]any) bool {
	v, ok := attrs["OpenStatus"]
	if !ok {
		return false
	}
	switch val := v.(type) {
	case bool:
		return !val
	case string:
		return strings.EqualFold(strings.TrimSpace(val), "false")
	default:
		return false
	}
}

// UpdateTeam merges attributes into an existing team (Captain-authorized when EnforceAuth is enabled).
func (h *Handler) UpdateTeam(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "id")
	var raw map[string]any
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &raw)
	}
	callerID := extractCallerID(raw)
	delete(raw, "PrivateMemberID")
	delete(raw, "AuthID")

	attrs := raw
	if nested, ok := raw["Attributes"].(map[string]any); ok {
		attrs = nested
	}

	var teamSnap *teamRecord
	h.mu.Lock()
	team, ok := h.teams[teamID]
	if !ok {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{
			"success": false,
			"message": "team_not_found",
		})
		return
	}
	if h.enforceAuth {
		callerPub, valid := h.resolvePrivateCallerLocked(callerID)
		if !valid || callerPub != team.LeaderID {
			h.mu.Unlock()
			httpx.WriteJSON(w, http.StatusForbidden, map[string]any{
				"success": false,
				"message": "unauthorized",
			})
			return
		}
	}
	for k, v := range attrs {
		team.Attributes[k] = v
	}
	teamSnap = cloneTeamRecord(team)
	h.mu.Unlock()

	h.persistTeam(r.Context(), teamSnap)

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
	})
}

type teamAuthRequest struct {
	PrivateMemberID string `json:"PrivateMemberID"`
	AuthID          string `json:"AuthID"`
}

func (req teamAuthRequest) callerID() string {
	if strings.TrimSpace(req.PrivateMemberID) != "" {
		return strings.TrimSpace(req.PrivateMemberID)
	}
	return strings.TrimSpace(req.AuthID)
}

// DeleteTeam deletes a team and clears member mappings (Captain-authorized when EnforceAuth is enabled).
func (h *Handler) DeleteTeam(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "id")
	var req teamAuthRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	h.mu.Lock()
	team, ok := h.teams[teamID]
	if !ok {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{
			"success": false,
			"message": "team_not_found",
		})
		return
	}
	if h.enforceAuth {
		callerPub, valid := h.resolvePrivateCallerLocked(req.callerID())
		if !valid || callerPub != team.LeaderID {
			h.mu.Unlock()
			httpx.WriteJSON(w, http.StatusForbidden, map[string]any{
				"success": false,
				"message": "unauthorized",
			})
			return
		}
	}
	for pid := range team.Members {
		if h.playerTeams[pid] == teamID {
			delete(h.playerTeams, pid)
		}
	}
	delete(h.teams, teamID)
	for tok, inv := range h.invites {
		if inv.TeamID == teamID {
			delete(h.invites, tok)
		}
	}
	h.mu.Unlock()

	h.persistDeleteTeam(r.Context(), teamID)

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
	})
}

type memberUpdateRequest struct {
	AuthID          string         `json:"AuthID"`
	PrivateMemberID string         `json:"PrivateMemberID"`
	PlayerID        string         `json:"PlayerID"`
	UserID          string         `json:"UserID"`
	MemberID        string         `json:"MemberID"`
	Attributes      map[string]any `json:"Attributes"`
}

func (req memberUpdateRequest) callerID() string {
	if strings.TrimSpace(req.AuthID) != "" {
		return strings.TrimSpace(req.AuthID)
	}
	return strings.TrimSpace(req.PrivateMemberID)
}

func (req memberUpdateRequest) targetID() string {
	if req.PlayerID != "" {
		return req.PlayerID
	}
	if req.UserID != "" {
		return req.UserID
	}
	return req.MemberID
}

// AddTeamMember adds a member to an open team, or to a private team when authorized by the Captain.
func (h *Handler) AddTeamMember(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "id")
	var req memberUpdateRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	rawTarget := req.targetID()
	attrs := cloneMap(req.Attributes)
	if len(attrs) == 0 {
		attrs = map[string]any{"Role": "Member"}
	}

	h.mu.Lock()
	team, ok := h.teams[teamID]
	if !ok {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{
			"success": false,
			"message": "team_not_found",
		})
		return
	}
	if h.enforceAuth && isTeamPrivate(team.Attributes) {
		callerPub, valid := h.resolvePrivateCallerLocked(req.callerID())
		if !valid || callerPub != team.LeaderID {
			h.mu.Unlock()
			httpx.WriteJSON(w, http.StatusForbidden, map[string]any{
				"success": false,
				"message": "team_private",
			})
			return
		}
	}

	pid := h.resolvePublicIDLocked(rawTarget)
	if pid == "" {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"success": true,
			"data":    map[string]any{},
		})
		return
	}
	if _, already := team.Members[pid]; !already && len(team.Members) >= maxTeamMembers {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{
			"success": false,
			"message": "team_full",
		})
		return
	}
	team.Members[pid] = attrs
	h.playerTeams[pid] = teamID
	h.mu.Unlock()

	h.persistTeamMember(r.Context(), teamID, pid, cloneMap(attrs))

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
	})
}

// DeleteTeamMember removes a member from a team (authorized for Captain or self-leave).
func (h *Handler) DeleteTeamMember(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "id")
	var req memberUpdateRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	rawTarget := req.targetID()

	var (
		teamDeleted      bool
		promotedMemberID string
		promotedAttrs    map[string]any
		teamSnap         *teamRecord
	)

	h.mu.Lock()
	team, ok := h.teams[teamID]
	if !ok {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{
			"success": false,
			"message": "team_not_found",
		})
		return
	}
	pid := h.resolvePublicIDLocked(rawTarget)
	if h.enforceAuth {
		callerPub, valid := h.resolvePrivateCallerLocked(req.callerID())
		if !valid || (callerPub != team.LeaderID && callerPub != pid) {
			h.mu.Unlock()
			httpx.WriteJSON(w, http.StatusForbidden, map[string]any{
				"success": false,
				"message": "unauthorized",
			})
			return
		}
	}

	if pid != "" {
		delete(team.Members, pid)
		if h.playerTeams[pid] == teamID {
			delete(h.playerTeams, pid)
		}
		if pid == team.LeaderID {
			if len(team.Members) == 0 {
				delete(h.teams, teamID)
				teamDeleted = true
			} else {
				candidates := make([]string, 0, len(team.Members))
				for mid := range team.Members {
					candidates = append(candidates, mid)
				}
				sort.Strings(candidates)
				promotedMemberID = candidates[0]
				team.LeaderID = promotedMemberID
				if team.Members[promotedMemberID] == nil {
					team.Members[promotedMemberID] = make(map[string]any)
				}
				team.Members[promotedMemberID]["Role"] = "Captain"
				promotedAttrs = cloneMap(team.Members[promotedMemberID])
				teamSnap = cloneTeamRecord(team)
			}
		}
	}
	h.mu.Unlock()

	if teamDeleted {
		h.persistDeleteTeam(r.Context(), teamID)
	} else {
		if pid != "" {
			h.persistDeleteTeamMember(r.Context(), teamID, pid)
		}
		if teamSnap != nil {
			h.persistTeam(r.Context(), teamSnap)
			h.persistTeamMember(r.Context(), teamID, promotedMemberID, promotedAttrs)
		}
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
	})
}

type inviteRequest struct {
	AuthID          string         `json:"AuthID"`
	PrivateMemberID string         `json:"PrivateMemberID"`
	MemberID        string         `json:"MemberID"`
	Expiry          int64          `json:"Expiry"`
	Token           string         `json:"Token"`
	Attributes      map[string]any `json:"Attributes"`
}

func (req inviteRequest) callerID() string {
	if strings.TrimSpace(req.AuthID) != "" {
		return strings.TrimSpace(req.AuthID)
	}
	return strings.TrimSpace(req.PrivateMemberID)
}

func normalizeInviteExpiry(secs int64) time.Duration {
	if secs <= 0 {
		return 24 * time.Hour
	}
	const maxSecs = 30 * 24 * 3600
	if secs > maxSecs {
		secs = maxSecs
	}
	return time.Duration(secs) * time.Second
}

// InvitePlayer creates an invitation token for a player to join a team (POST /teamapi/abk/1.0/inviteplayer/{id}).
func (h *Handler) InvitePlayer(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "id")
	var req inviteRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	now := time.Now().UTC()
	attrs := cloneMap(req.Attributes)
	if len(attrs) == 0 {
		attrs = map[string]any{"Role": "Member"}
	}

	h.mu.Lock()
	team, ok := h.teams[teamID]
	if !ok {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"success": false, "message": "team_not_found"})
		return
	}
	if len(team.Members) >= maxTeamMembers {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"success": false, "message": "team_full"})
		return
	}
	if h.enforceAuth {
		callerPub, valid := h.resolvePrivateCallerLocked(req.callerID())
		if !valid || callerPub != team.LeaderID {
			h.mu.Unlock()
			httpx.WriteJSON(w, http.StatusForbidden, map[string]any{"success": false, "message": "unauthorized"})
			return
		}
	}
	targetID := h.resolvePublicIDLocked(req.MemberID)
	token := uuid.NewString()
	inv := &inviteRecord{
		Token:      token,
		TeamID:     teamID,
		PlayerID:   targetID,
		Kind:       "invite",
		Attributes: attrs,
		ExpiresAt:  now.Add(normalizeInviteExpiry(req.Expiry)),
		CreatedAt:  now,
	}
	h.invites[token] = inv
	snap := cloneInviteRecord(inv)
	h.mu.Unlock()

	h.persistUpsertInvite(r.Context(), snap)

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    token,
	})
}

// InviteMe creates a join-request token for the calling player (POST /teamapi/abk/1.0/inviteme/{id}).
func (h *Handler) InviteMe(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "id")
	var req inviteRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	now := time.Now().UTC()

	h.mu.Lock()
	team, ok := h.teams[teamID]
	if !ok {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"success": false, "message": "team_not_found"})
		return
	}
	if len(team.Members) >= maxTeamMembers {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"success": false, "message": "team_full"})
		return
	}

	playerID := h.resolvePublicIDLocked(req.MemberID)
	if h.enforceAuth {
		callerPub, valid := h.resolvePrivateCallerLocked(req.callerID())
		if !valid {
			h.mu.Unlock()
			httpx.WriteJSON(w, http.StatusForbidden, map[string]any{"success": false, "message": "unauthorized"})
			return
		}
		playerID = callerPub
	} else if playerID == "" {
		playerID = h.resolvePublicIDLocked(req.callerID())
	}

	token := uuid.NewString()
	inv := &inviteRecord{
		Token:      token,
		TeamID:     teamID,
		PlayerID:   playerID,
		Kind:       "request",
		Attributes: map[string]any{"Role": "Member"},
		ExpiresAt:  now.Add(normalizeInviteExpiry(req.Expiry)),
		CreatedAt:  now,
	}
	h.invites[token] = inv
	snap := cloneInviteRecord(inv)
	h.mu.Unlock()

	h.persistUpsertInvite(r.Context(), snap)

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    token,
	})
}

// AcceptInvite consumes a team invite or join-request token and adds the player to the team.
func (h *Handler) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	teamID := chi.URLParam(r, "id")
	var req inviteRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	token := strings.TrimSpace(req.Token)
	now := time.Now().UTC()

	h.mu.Lock()
	team, ok := h.teams[teamID]
	if !ok {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"success": false, "message": "team_not_found"})
		return
	}

	inv, hasInv := h.invites[token]
	if !hasInv || inv.TeamID != teamID || !inv.ExpiresAt.After(now) {
		if hasInv && !inv.ExpiresAt.After(now) {
			delete(h.invites, token)
		}
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"success": false, "message": "invalid_invite"})
		return
	}

	if h.enforceAuth {
		callerPub, valid := h.resolvePrivateCallerLocked(req.callerID())
		authorized := false
		if valid {
			if inv.Kind == "request" {
				authorized = callerPub == team.LeaderID
			} else {
				authorized = callerPub == inv.PlayerID || callerPub == team.LeaderID
			}
		}
		if !authorized {
			h.mu.Unlock()
			httpx.WriteJSON(w, http.StatusForbidden, map[string]any{"success": false, "message": "unauthorized"})
			return
		}
	}

	memberID := inv.PlayerID
	if memberID == "" {
		memberID = h.resolvePublicIDLocked(req.MemberID)
	}
	if _, already := team.Members[memberID]; !already && len(team.Members) >= maxTeamMembers {
		h.mu.Unlock()
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"success": false, "message": "team_full"})
		return
	}

	attrs := cloneMap(inv.Attributes)
	for k, v := range req.Attributes {
		attrs[k] = v
	}
	if len(attrs) == 0 {
		attrs = map[string]any{"Role": "Member"}
	}
	if memberID != "" {
		team.Members[memberID] = attrs
		h.playerTeams[memberID] = teamID
	}
	delete(h.invites, token)
	h.mu.Unlock()

	h.persistDeleteInvite(r.Context(), token)
	if memberID != "" {
		h.persistTeamMember(r.Context(), teamID, memberID, cloneMap(attrs))
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
	})
}

type scoreRequest struct {
	ID          string `json:"id"`
	Leaderboard string `json:"leaderboard"`
	Score       int64  `json:"score"`
}

// PostScore stores a leaderboard score for an ID.
func (h *Handler) PostScore(w http.ResponseWriter, r *http.Request) {
	var req scoreRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	if req.ID != "" {
		key := req.Leaderboard + ":" + req.ID
		h.mu.Lock()
		h.scores[key] = req.Score
		h.mu.Unlock()
		h.persistScore(r.Context(), key, req.Score)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
	})
}

// IncrementScore increments a leaderboard score for an ID.
func (h *Handler) IncrementScore(w http.ResponseWriter, r *http.Request) {
	var req scoreRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	if req.ID != "" {
		key := req.Leaderboard + ":" + req.ID
		h.mu.Lock()
		h.scores[key] += req.Score
		newScore := h.scores[key]
		h.mu.Unlock()
		h.persistScore(r.Context(), key, newScore)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    map[string]any{},
	})
}

type leaderboardEntry struct {
	ID         string  `json:"id"`
	Locale     string  `json:"locale"`
	Score      int64   `json:"score"`
	Rank       int     `json:"rank"`
	RankDiff   int     `json:"rankDiff"`
	Percentage float64 `json:"percentage"`
}

type leaderboardQueryRequest struct {
	Leaderboard string `json:"leaderboard"`
	Count       int    `json:"count"`
	Delta       int    `json:"delta"`
	ID          string `json:"id"`
	IDs         string `json:"ids"`
}

func (h *Handler) rankedEntriesLocked(leaderboard string) []leaderboardEntry {
	if leaderboard == "" {
		leaderboard = "abk"
	}

	scoreByID := make(map[string]int64)
	prefix := leaderboard + ":"
	for k, v := range h.scores {
		if strings.HasPrefix(k, prefix) {
			scoreByID[strings.TrimPrefix(k, prefix)] = v
		}
	}

	if leaderboard == "abkteam" {
		for id := range h.teams {
			if _, ok := scoreByID[id]; !ok {
				scoreByID[id] = 0
			}
		}
	} else {
		for _, rec := range h.players {
			if rec.PublicID != "" {
				if _, ok := scoreByID[rec.PublicID]; !ok {
					scoreByID[rec.PublicID] = 0
				}
			}
		}
	}

	type pair struct {
		id    string
		score int64
	}
	pairs := make([]pair, 0, len(scoreByID))
	for id, sc := range scoreByID {
		pairs = append(pairs, pair{id: id, score: sc})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].score != pairs[j].score {
			return pairs[i].score > pairs[j].score
		}
		return pairs[i].id < pairs[j].id
	})

	total := len(pairs)
	entries := make([]leaderboardEntry, total)
	for i, p := range pairs {
		pct := 100.0
		if total > 1 {
			pct = float64(i+1) / float64(total) * 100.0
		}
		entries[i] = leaderboardEntry{
			ID:         p.id,
			Locale:     "en_US",
			Score:      p.score,
			Rank:       i + 1,
			RankDiff:   0,
			Percentage: pct,
		}
	}
	return entries
}

func (h *Handler) handleLeaderboardList(w http.ResponseWriter, r *http.Request) {
	var req leaderboardQueryRequest
	body, err := io.ReadAll(r.Body)
	if err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	h.mu.RLock()
	entries := h.rankedEntriesLocked(req.Leaderboard)
	h.mu.RUnlock()

	var start int
	if req.ID != "" {
		idx := -1
		for i := range entries {
			if entries[i].ID == req.ID {
				idx = i
				break
			}
		}
		if idx == -1 {
			entries = append(entries, leaderboardEntry{
				ID:         req.ID,
				Locale:     "en_US",
				Score:      0,
				Rank:       len(entries) + 1,
				RankDiff:   0,
				Percentage: 100.0,
			})
			idx = len(entries) - 1
		}
		start = idx + req.Delta
	} else {
		start = req.Delta
	}
	if start < 0 {
		start = 0
	}
	if start > len(entries) {
		start = len(entries)
	}
	entries = entries[start:]
	if req.Count > 0 && req.Count < len(entries) {
		entries = entries[:req.Count]
	}

	slog.Info("nebula_debug", "path", r.URL.Path, "req", string(body), "resp_count", len(entries))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    entries,
	})
}

// ListGlobalById returns leaderboard entries around an ID.
func (h *Handler) ListGlobalById(w http.ResponseWriter, r *http.Request) {
	h.handleLeaderboardList(w, r)
}

// ListGlobal returns global leaderboard entries.
func (h *Handler) ListGlobal(w http.ResponseWriter, r *http.Request) {
	h.handleLeaderboardList(w, r)
}

// FindPlayerAtScore returns leaderboard entries near a score.
func (h *Handler) FindPlayerAtScore(w http.ResponseWriter, r *http.Request) {
	h.handleLeaderboardList(w, r)
}

// FindPlayerAtPercent returns leaderboard entries near a percentile.
func (h *Handler) FindPlayerAtPercent(w http.ResponseWriter, r *http.Request) {
	h.handleLeaderboardList(w, r)
}

// MultiFindPlayer returns ranked leaderboard entries for a comma-separated list of IDs.
func (h *Handler) MultiFindPlayer(w http.ResponseWriter, r *http.Request) {
	var req leaderboardQueryRequest
	if body, err := io.ReadAll(r.Body); err == nil && len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	h.mu.RLock()
	entries := h.rankedEntriesLocked(req.Leaderboard)
	h.mu.RUnlock()

	byID := make(map[string]leaderboardEntry, len(entries))
	for _, e := range entries {
		byID[e.ID] = e
	}

	matched := make([]leaderboardEntry, 0)
	for _, rawID := range strings.Split(req.IDs, ",") {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if e, ok := byID[id]; ok {
			matched = append(matched, e)
		} else {
			matched = append(matched, leaderboardEntry{
				ID:         id,
				Locale:     "en_US",
				Score:      0,
				Rank:       len(entries) + 1,
				RankDiff:   0,
				Percentage: 100.0,
			})
		}
	}

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data":    matched,
	})
}

// AvgScoreSearch returns teams matching average score search criteria.
func (h *Handler) AvgScoreSearch(w http.ResponseWriter, r *http.Request) {
	h.listTeamsSearch(w)
}

// MemberCountSearch returns teams matching member count search criteria.
func (h *Handler) MemberCountSearch(w http.ResponseWriter, r *http.Request) {
	h.listTeamsSearch(w)
}

func (h *Handler) listTeamsSearch(w http.ResponseWriter) {
	h.mu.RLock()
	matches := make([]map[string]any, 0, len(h.teams))
	for _, team := range h.teams {
		matches = append(matches, teamSummary(team))
	}
	h.mu.RUnlock()

	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"Teams":      matches,
			"TotalCount": len(matches),
		},
	})
}

func (h *Handler) seedDummyTeams() {
	names := []string{
		"RED RACERS", "CHUCK TURBO", "BOMB SQUAD", "PIGGY DRIFT", "MATILDA PRO",
		"BLUES NITRO", "STELLA APEX", "TERENCE MAX", "HAL VORTEX", "BUBBLES JET",
		"KING PIGGY", "CORPORAL GT", "FOREMAN X", "MINION RUSH", "SEEDWAY PRO",
		"ROCKY ROAD", "AIR STREAM", "STUNT CREW", "SUB ZERO", "SOAPBOX DEV",
	}

	for i, name := range names {
		id := "dummy-team-" + strconv.Itoa(i+1)
		score := int64((len(names) - i) * 100)
		leaderID := id + "-leader"
		h.players[leaderID] = &playerRecord{
			PublicID:   leaderID,
			PrivateID:  leaderID,
			Attributes: defaultPlayerAttributes(name+" CAP", score, (i%12)+1),
		}
		h.scores["abk:"+leaderID] = score
		h.teams[id] = &teamRecord{
			ID:       id,
			LeaderID: leaderID,
			Attributes: map[string]any{
				"Name":           name,
				"OpenStatus":     "true",
				"Exclusive":      "false",
				"Blacklisted":    "false",
				"TrackGhostHash": "0",
				"EggScore":       score,
				"TeamImage": map[string]any{
					"TeamIcon":      (i % 6) + 1,
					"TeamBGColor":   i % 6,
					"TeamMask":      (i % 3) + 1,
					"TeamMaskColor": (i + 2) % 6,
				},
			},
			Members: map[string]map[string]any{
				leaderID: {"Role": "Captain"},
			},
		}
		h.playerTeams[leaderID] = id
		h.scores["abkteam:"+id] = score
	}
}

var emptyGhostHash = base64.StdEncoding.EncodeToString(make([]byte, 336))

func defaultPlayerAttributes(name string, score int64, imageID int) map[string]any {
	sc := strconv.FormatInt(score, 10)
	return map[string]any{
		"Name":                name,
		"Image":               nil,
		"DateCreated":         "1798144336",
		"WinCount":            "0",
		"Rank":                "0",
		"Header":              "XXLICENSEXX",
		"Version":             "2",
		"TotalScore":          sc,
		"TotalPlayTime":       "0",
		"CoinsCollected":      "0",
		"GemsCollected":       "0",
		"CupcakesSent":        "0",
		"CupcakesRecieved":    "0",
		"ImageHash":           nil,
		"WinsInTeam":          "0",
		"RacesPlayed":         "0",
		"ChallengesCompleted": "0",
		"HighestCC":           "271",
		"TotalCC":             "1182",
		"KartsOwned":          "6",
		"GhostHash":           emptyGhostHash,
		"ImageID":             strconv.Itoa(imageID),
	}
}

func teamSummary(team *teamRecord) map[string]any {
	return map[string]any{
		"TeamID":      team.ID,
		"Leader":      team.LeaderID,
		"MemberCount": len(team.Members),
		"Attributes":  cloneMap(team.Attributes),
	}
}

func cloneMap(src map[string]any) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}
