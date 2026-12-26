package nebula

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"soapbox-server/internal/auth"
)

type memoryStore struct {
	mu            sync.Mutex
	players       map[string]*playerRecord
	teams         map[string]*teamRecord
	scores        map[string]int64
	cloudFiles    map[string][]byte
	socialPlayers []SocialPlayer
	messages      map[string]*messageRecord
	messageOrder  []string
	invites       map[string]*inviteRecord
}

func newMemoryStore() *memoryStore {
	return &memoryStore{
		players:    make(map[string]*playerRecord),
		teams:      make(map[string]*teamRecord),
		scores:     make(map[string]int64),
		cloudFiles: make(map[string][]byte),
		messages:   make(map[string]*messageRecord),
		invites:    make(map[string]*inviteRecord),
	}
}

func (m *memoryStore) LoadAll(_ context.Context) (*Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	snap := &Snapshot{
		Scores:     make(map[string]int64, len(m.scores)),
		CloudFiles: make(map[string][]byte, len(m.cloudFiles)),
	}
	for _, p := range m.players {
		snap.Players = append(snap.Players, clonePlayerRecord(p))
	}
	for _, t := range m.teams {
		cp := cloneTeamRecord(t)
		cp.Members = make(map[string]map[string]any, len(t.Members))
		for pid, attrs := range t.Members {
			cp.Members[pid] = cloneMap(attrs)
		}
		snap.Teams = append(snap.Teams, cp)
	}
	for k, v := range m.scores {
		snap.Scores[k] = v
	}
	for k, v := range m.cloudFiles {
		snap.CloudFiles[k] = append([]byte(nil), v...)
	}
	for _, id := range m.messageOrder {
		if msg, ok := m.messages[id]; ok {
			snap.Messages = append(snap.Messages, cloneMessageRecord(msg))
		}
	}
	now := time.Now().UTC()
	for _, inv := range m.invites {
		if inv.ExpiresAt.After(now) {
			snap.Invites = append(snap.Invites, cloneInviteRecord(inv))
		}
	}
	return snap, nil
}

func (m *memoryStore) ListSocialPlayers(_ context.Context) ([]SocialPlayer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]SocialPlayer, len(m.socialPlayers))
	copy(out, m.socialPlayers)
	return out, nil
}

func (m *memoryStore) UpsertPlayer(_ context.Context, p *playerRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.players[p.PublicID] = clonePlayerRecord(p)
	return nil
}

func (m *memoryStore) UpsertTeam(_ context.Context, t *teamRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, ok := m.teams[t.ID]
	members := make(map[string]map[string]any)
	if ok {
		for pid, attrs := range existing.Members {
			members[pid] = cloneMap(attrs)
		}
	}
	cp := cloneTeamRecord(t)
	cp.Members = members
	m.teams[t.ID] = cp
	return nil
}

func (m *memoryStore) DeleteTeam(_ context.Context, teamID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.teams, teamID)
	return nil
}

func (m *memoryStore) UpsertTeamMember(_ context.Context, teamID, playerID string, attrs map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.teams[teamID]
	if !ok {
		return nil
	}
	if t.Members == nil {
		t.Members = make(map[string]map[string]any)
	}
	t.Members[playerID] = cloneMap(attrs)
	return nil
}

func (m *memoryStore) DeleteTeamMember(_ context.Context, teamID, playerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.teams[teamID]; ok {
		delete(t.Members, playerID)
	}
	return nil
}

func (m *memoryStore) UpsertScore(_ context.Context, scoreKey string, score int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scores[scoreKey] = score
	return nil
}

func (m *memoryStore) UpsertCloudFile(_ context.Context, filename string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cloudFiles[filename] = append([]byte(nil), data...)
	return nil
}

func (m *memoryStore) GetCloudFile(_ context.Context, filename string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, ok := m.cloudFiles[filename]
	if !ok {
		return nil, false, nil
	}
	return append([]byte(nil), data...), true, nil
}

func (m *memoryStore) UpsertMessage(_ context.Context, msg *messageRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.messages[msg.UniqueMessageID]; !exists {
		m.messageOrder = append(m.messageOrder, msg.UniqueMessageID)
	}
	m.messages[msg.UniqueMessageID] = cloneMessageRecord(msg)
	return nil
}

func (m *memoryStore) MarkMessageRead(_ context.Context, messageID, recipientID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if msg, ok := m.messages[messageID]; ok {
		if recipientID == "" || msg.RecipientID == recipientID {
			msg.IsRead = true
		}
	}
	return nil
}

func (m *memoryStore) UpsertTeamInvite(_ context.Context, inv *inviteRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.invites[inv.Token] = cloneInviteRecord(inv)
	return nil
}

func (m *memoryStore) DeleteTeamInvite(_ context.Context, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.invites, token)
	return nil
}

func (m *memoryStore) PruneMessages(_ context.Context, readCutoff, maxAgeCutoff time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var ids []string
	for id, msg := range m.messages {
		if (msg.IsRead && msg.CreatedAt.Before(readCutoff)) || msg.CreatedAt.Before(maxAgeCutoff) {
			ids = append(ids, id)
			delete(m.messages, id)
		}
	}
	return ids, nil
}

func (m *memoryStore) PruneExpiredInvites(_ context.Context, now time.Time) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var tokens []string
	for tok, inv := range m.invites {
		if !inv.ExpiresAt.After(now) {
			tokens = append(tokens, tok)
			delete(m.invites, tok)
		}
	}
	return tokens, nil
}

func testNebulaRouter(h *Handler) http.Handler {
	r := chi.NewRouter()
	r.Get("/playerapi/abk/1.0/generatekey", h.GenerateKey)
	r.Get("/playerapi/abk/1.0/checkkey/{id}", h.CheckKey)
	r.Post("/playerapi/abk/1.0/updateplayer/{id}", h.UpdatePlayer)
	r.Post("/playerapi/abk/1.0/setexternalid/{id}", h.SetExternalID)
	r.Post("/playerapi/abk/1.0/getplayers", h.GetPlayers)
	r.Put("/cloudstorage/abk/1.0/{file}", h.PutCloudFile)
	r.Get("/cloudstorage/abk/1.0/{file}", h.GetCloudFile)
	r.Post("/teamapi/abk/1.0/createteam", h.CreateTeam)
	r.Post("/teamapi/abk/1.0/getteam/{id}", h.GetTeam)
	r.Post("/teamapi/abk/1.0/findteamsbyexternalids", h.FindTeamsByExternalIDs)
	r.Get("/teamapi/abk/1.0/findteam/{id}", h.FindTeam)
	r.Get("/teamapi/abk/1.0/getteammembers/{id}", h.GetTeamMembers)
	r.Post("/teamapi/abk/1.0/updateteam/{id}", h.UpdateTeam)
	r.Post("/teamapi/abk/1.0/addteammember/{id}", h.AddTeamMember)
	r.Post("/teamapi/abk/1.0/deleteteammember/{id}", h.DeleteTeamMember)
	r.Post("/teamapi/abk/1.0/deleteteam/{id}", h.DeleteTeam)
	r.Post("/teamapi/abk/1.0/inviteplayer/{id}", h.InvitePlayer)
	r.Post("/teamapi/abk/1.0/inviteme/{id}", h.InviteMe)
	r.Post("/teamapi/abk/1.0/acceptinvite/{id}", h.AcceptInvite)
	r.Post("/leaderboards/abk/1.0/postscore", h.PostScore)
	r.Post("/leaderboards/abk/1.0/listglobal", h.ListGlobal)
	return r
}

func TestNebulaStorePersistenceAcrossReload(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()

	h1, err := NewHandlerWithStore(ctx, store)
	if err != nil {
		t.Fatalf("NewHandlerWithStore h1: %v", err)
	}
	r1 := testNebulaRouter(h1)

	// 1. GenerateKey + UpdatePlayer
	rec := httptest.NewRecorder()
	r1.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/playerapi/abk/1.0/generatekey", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("generatekey status = %d", rec.Code)
	}
	var keyResp struct {
		Data struct {
			PublicID  string `json:"public_id"`
			PrivateID string `json:"private_id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &keyResp); err != nil {
		t.Fatalf("decode generatekey: %v", err)
	}
	pubID := keyResp.Data.PublicID
	privID := keyResp.Data.PrivateID

	rec = httptest.NewRecorder()
	r1.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/playerapi/abk/1.0/updateplayer/"+pubID,
		strings.NewReader(`{"Name":"PERSIST_RACER","WinCount":"7"}`),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("updateplayer status = %d", rec.Code)
	}

	// 2. CreateTeam + AddTeamMember + PostScore + PutCloudFile
	rec = httptest.NewRecorder()
	r1.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/teamapi/abk/1.0/createteam",
		strings.NewReader(`{"Leader":"`+pubID+`","TeamAttributes":{"Name":"PERSIST TEAM"}}`),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("createteam status = %d", rec.Code)
	}
	var teamResp struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &teamResp); err != nil {
		t.Fatalf("decode createteam: %v", err)
	}
	teamID := teamResp.Data

	rec = httptest.NewRecorder()
	r1.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/teamapi/abk/1.0/addteammember/"+teamID,
		strings.NewReader(`{"PlayerID":"wingman-1","Attributes":{"Role":"Member"}}`),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("addteammember status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	r1.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/leaderboards/abk/1.0/postscore",
		strings.NewReader(`{"id":"`+teamID+`","leaderboard":"abkteam","score":9999}`),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("postscore status = %d", rec.Code)
	}

	ghostBytes := []byte("ghost-payload-123")
	rec = httptest.NewRecorder()
	r1.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPut,
		"/cloudstorage/abk/1.0/qmp-test.ghost10",
		bytes.NewReader(ghostBytes),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("putcloudfile status = %d", rec.Code)
	}

	// Reload into a fresh Handler backed by the same store.
	h2, err := NewHandlerWithStore(ctx, store)
	if err != nil {
		t.Fatalf("NewHandlerWithStore h2: %v", err)
	}
	r2 := testNebulaRouter(h2)

	// Verify both publicID and privateID lookups work after reload.
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/playerapi/abk/1.0/getplayers",
		strings.NewReader(`{"UserIDs":["`+pubID+`","`+privID+`"]}`),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("getplayers status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"PERSIST_RACER"`) {
		t.Fatalf("expected persisted player name after reload, got %s", rec.Body.String())
	}

	// Verify FindTeam + GetTeamMembers
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/teamapi/abk/1.0/findteam/"+pubID, nil))
	if !strings.Contains(rec.Body.String(), teamID) || !strings.Contains(rec.Body.String(), "PERSIST TEAM") {
		t.Fatalf("expected persisted team in findteam, got %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/teamapi/abk/1.0/getteammembers/"+teamID, nil))
	if !strings.Contains(rec.Body.String(), "wingman-1") {
		t.Fatalf("expected wingman-1 in team members, got %s", rec.Body.String())
	}

	// Verify Leaderboard score
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/leaderboards/abk/1.0/listglobal",
		strings.NewReader(`{"leaderboard":"abkteam","count":5}`),
	))
	if !strings.Contains(rec.Body.String(), teamID) || !strings.Contains(rec.Body.String(), `"score":9999`) {
		t.Fatalf("expected persisted score 9999 for %s, got %s", teamID, rec.Body.String())
	}

	// Verify CloudFile
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cloudstorage/abk/1.0/qmp-test.ghost10", nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), ghostBytes) {
		t.Fatalf("expected persisted cloudfile, got code=%d body=%q", rec.Code, rec.Body.String())
	}

	// 3. DeleteTeamMember and DeleteTeam persist across reload (authorized with captain privID).
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/teamapi/abk/1.0/deleteteammember/"+teamID,
		strings.NewReader(`{"AuthID":"`+privID+`","PlayerID":"wingman-1"}`),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("deleteteammember status = %d", rec.Code)
	}

	h3, err := NewHandlerWithStore(ctx, store)
	if err != nil {
		t.Fatalf("NewHandlerWithStore h3: %v", err)
	}
	r3 := testNebulaRouter(h3)
	rec = httptest.NewRecorder()
	r3.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/teamapi/abk/1.0/getteammembers/"+teamID, nil))
	if strings.Contains(rec.Body.String(), "wingman-1") {
		t.Fatalf("expected wingman-1 removed after reload, got %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r3.ServeHTTP(rec, httptest.NewRequest(
		http.MethodPost,
		"/teamapi/abk/1.0/deleteteam/"+teamID,
		strings.NewReader(`{"PrivateMemberID":"`+privID+`"}`),
	))
	if rec.Code != http.StatusOK {
		t.Fatalf("deleteteam status = %d", rec.Code)
	}

	h4, err := NewHandlerWithStore(ctx, store)
	if err != nil {
		t.Fatalf("NewHandlerWithStore h4: %v", err)
	}
	r4 := testNebulaRouter(h4)
	rec = httptest.NewRecorder()
	r4.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/teamapi/abk/1.0/findteam/"+pubID, nil))
	if strings.Contains(rec.Body.String(), teamID) {
		t.Fatalf("expected team %s deleted after reload, got %s", teamID, rec.Body.String())
	}
}

func TestSocialRivalsIncludePersistedPlayersExcludingSelf(t *testing.T) {
	ctx := context.Background()
	selfID := uuid.New()
	otherID := uuid.New()

	store := newMemoryStore()
	store.socialPlayers = []SocialPlayer{
		{AccountID: selfID.String(), DisplayName: "Self Player"},
		{AccountID: otherID.String(), DisplayName: "Friend Player"},
	}

	h, err := NewHandlerWithStore(ctx, store)
	if err != nil {
		t.Fatalf("NewHandlerWithStore: %v", err)
	}

	r := chi.NewRouter()
	r.Get("/identity/2.0/friends", h.RCSGetFriends)
	r.Get("/fb/v2.0/{id}", h.FBUser)

	req := httptest.NewRequest(http.MethodGet, "/identity/2.0/friends", nil)
	req = req.WithContext(auth.WithAuthContext(req.Context(), selfID, uuid.New()))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("RCSGetFriends status = %d", rec.Code)
	}

	var friendsResp struct {
		SocialFriends []struct {
			ID             string              `json:"id"`
			SocialNetworks []map[string]string `json:"socialNetworks"`
		} `json:"socialFriends"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &friendsResp); err != nil {
		t.Fatalf("decode friends: %v", err)
	}

	var otherFBID string
	for _, f := range friendsResp.SocialFriends {
		if f.ID == selfID.String() {
			t.Fatalf("expected self %s to be excluded from socialFriends", selfID)
		}
		if f.ID == otherID.String() && len(f.SocialNetworks) > 0 {
			otherFBID = f.SocialNetworks[0]["networkId"]
		}
	}
	if otherFBID == "" {
		t.Fatalf("expected %s in socialFriends, got %s", otherID, rec.Body.String())
	}

	fbRec := httptest.NewRecorder()
	r.ServeHTTP(fbRec, httptest.NewRequest(http.MethodGet, "/fb/v2.0/"+otherFBID, nil))
	if fbRec.Code != http.StatusOK || !strings.Contains(fbRec.Body.String(), `"Friend Player"`) {
		t.Fatalf("FBUser for real player failed: %d %s", fbRec.Code, fbRec.Body.String())
	}
}

func TestNebulaMessagingPersistenceAndFiltering(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()

	h1, err := NewHandlerWithStore(ctx, store)
	if err != nil {
		t.Fatalf("NewHandlerWithStore h1: %v", err)
	}

	r1 := chi.NewRouter()
	r1.Put("/messagingserver/abk/1.0/", h1.SendMessages)
	r1.Post("/messagingserver/abk/1.0/getusermessages", h1.GetUserMessages)
	r1.Post("/messagingserver/abk/1.0/markasread", h1.MarkAsRead)

	putBody := `{
		"Messages": [
			{
				"SenderID": "captain-1",
				"RecipientID": "player-1",
				"IsBinaryMessage": false,
				"MessageContent": "TEAM_A ",
				"Subject": "Team Invite",
				"Tags": ["TEAM_INVITED"],
				"MessageLifetime": 1798280000
			},
			{
				"SenderID": "captain-1",
				"RecipientID": "player-1",
				"IsBinaryMessage": false,
				"MessageContent": "1 ",
				"Subject": "Cupcake",
				"Tags": ["RWD_ENERGY_SEND"],
				"MessageLifetime": "1798280001"
			}
		]
	}`
	rec := httptest.NewRecorder()
	r1.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/messagingserver/abk/1.0/", strings.NewReader(putBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("SendMessages status = %d (%s)", rec.Code, rec.Body.String())
	}
	var sendResp struct {
		Success bool `json:"success"`
		Data    struct {
			UniqueMessageIDs []string `json:"UniqueMessageIDs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sendResp); err != nil || !sendResp.Success || len(sendResp.Data.UniqueMessageIDs) != 2 {
		t.Fatalf("unexpected SendMessages response: %s", rec.Body.String())
	}
	firstID := sendResp.Data.UniqueMessageIDs[0]

	// Reload into h2 and verify filtering.
	h2, err := NewHandlerWithStore(ctx, store)
	if err != nil {
		t.Fatalf("NewHandlerWithStore h2: %v", err)
	}
	r2 := chi.NewRouter()
	r2.Post("/messagingserver/abk/1.0/getusermessages", h2.GetUserMessages)
	r2.Post("/messagingserver/abk/1.0/markasread", h2.MarkAsRead)

	// UnreadMessagesOnly: true -> 2 messages
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/messagingserver/abk/1.0/getusermessages", strings.NewReader(`{"UserID":"player-1","UnreadMessagesOnly":true,"MaxResults":10,"HasTags":""}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "TEAM_INVITED") || !strings.Contains(rec.Body.String(), "RWD_ENERGY_SEND") {
		t.Fatalf("expected 2 unread messages after reload, got %d %s", rec.Code, rec.Body.String())
	}

	// HasTags with client-style quotes/spaces
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/messagingserver/abk/1.0/getusermessages", strings.NewReader(`{"UserID":"player-1","UnreadMessagesOnly":true,"MaxResults":10,"HasTags":" \"TEAM_INVITED\""}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "TEAM_INVITED") || strings.Contains(rec.Body.String(), "RWD_ENERGY_SEND") {
		t.Fatalf("expected only TEAM_INVITED, got %d %s", rec.Code, rec.Body.String())
	}

	// MaxResults: 1
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/messagingserver/abk/1.0/getusermessages", strings.NewReader(`{"UserID":"player-1","UnreadMessagesOnly":true,"MaxResults":1,"HasTags":""}`)))
	var maxResp struct {
		Data []messageRecord `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &maxResp); err != nil || len(maxResp.Data) != 1 {
		t.Fatalf("expected 1 message with MaxResults=1, got %s", rec.Body.String())
	}

	// Mark first message as read
	rec = httptest.NewRecorder()
	r2.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/messagingserver/abk/1.0/markasread", strings.NewReader(`{"Messages":[{"RecipientID":"player-1","UniqueMessageID":"`+firstID+`"}]}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("MarkAsRead status = %d", rec.Code)
	}

	// Reload into h3 and verify read state persisted.
	h3, err := NewHandlerWithStore(ctx, store)
	if err != nil {
		t.Fatalf("NewHandlerWithStore h3: %v", err)
	}
	r3 := chi.NewRouter()
	r3.Post("/messagingserver/abk/1.0/getusermessages", h3.GetUserMessages)

	rec = httptest.NewRecorder()
	r3.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/messagingserver/abk/1.0/getusermessages", strings.NewReader(`{"UserID":"player-1","UnreadMessagesOnly":true,"MaxResults":10,"HasTags":""}`)))
	if strings.Contains(rec.Body.String(), "TEAM_INVITED") || !strings.Contains(rec.Body.String(), "RWD_ENERGY_SEND") {
		t.Fatalf("expected only RWD_ENERGY_SEND unread after reload, got %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r3.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/messagingserver/abk/1.0/getusermessages", strings.NewReader(`{"UserID":"player-1","UnreadMessagesOnly":false,"MaxResults":10,"HasTags":""}`)))
	if !strings.Contains(rec.Body.String(), "TEAM_INVITED") || !strings.Contains(rec.Body.String(), `"IsRead":true`) {
		t.Fatalf("expected TEAM_INVITED with IsRead:true when UnreadMessagesOnly=false, got %s", rec.Body.String())
	}
}

func TestNebulaOptionsAndOnDemandCloudFile(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()

	h, err := NewHandlerWithOptions(ctx, store, Options{
		PublicBaseURL: "https://abgo.example.com",
		SeedDummyData: false,
	})
	if err != nil {
		t.Fatalf("NewHandlerWithOptions: %v", err)
	}

	r := chi.NewRouter()
	r.Post("/teamapi/abk/1.0/textsearch", h.TextSearch)
	r.Get("/identity/2.0/friends", h.RCSGetFriends)
	r.Get("/fb/v2.0/{id}/picture", h.FBPicture)
	r.Put("/cloudstorage/abk/1.0/{file}", h.PutCloudFile)
	r.Head("/cloudstorage/abk/1.0/{file}", h.HeadCloudFile)
	r.Get("/cloudstorage/abk/1.0/{file}", h.GetCloudFile)

	// SeedDummyData=false -> no dummy teams or dummy FB rivals
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/textsearch", strings.NewReader(`{}`)))
	if !strings.Contains(rec.Body.String(), `"TotalCount":0`) {
		t.Fatalf("expected 0 teams when SeedDummyData=false, got %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/identity/2.0/friends", nil))
	if !strings.Contains(rec.Body.String(), `"socialFriends":[]`) {
		t.Fatalf("expected empty socialFriends when SeedDummyData=false, got %s", rec.Body.String())
	}

	// PublicBaseURL used for avatar URL
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/fb/v2.0/100000000000002/picture?redirect=false", nil))
	if !strings.Contains(rec.Body.String(), `"https://abgo.example.com/fb/v2.0/avatar/100000000000002.jpg"`) {
		t.Fatalf("expected PublicBaseURL avatar URL, got %s", rec.Body.String())
	}

	// X-Forwarded-Proto fallback when PublicBaseURL is empty
	hProxy, _ := NewHandlerWithOptions(ctx, store, Options{SeedDummyData: false})
	rProxy := chi.NewRouter()
	rProxy.Get("/fb/v2.0/{id}/picture", hProxy.FBPicture)
	reqProxy := httptest.NewRequest(http.MethodGet, "/fb/v2.0/100000000000002/picture?redirect=false", nil)
	reqProxy.Host = "proxy.example.com"
	reqProxy.Header.Set("X-Forwarded-Proto", "https")
	recProxy := httptest.NewRecorder()
	rProxy.ServeHTTP(recProxy, reqProxy)
	if !strings.Contains(recProxy.Body.String(), `"https://proxy.example.com/fb/v2.0/avatar/100000000000002.jpg"`) {
		t.Fatalf("expected X-Forwarded-Proto https URL, got %s", recProxy.Body.String())
	}

	// On-demand cloud file storage (Put -> Head -> Get)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/cloudstorage/abk/1.0/ghost-1.bin", strings.NewReader("ghost-bytes")))
	if rec.Code != http.StatusOK {
		t.Fatalf("PutCloudFile status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/cloudstorage/abk/1.0/ghost-1.bin", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Length") != "11" {
		t.Fatalf("HeadCloudFile failed: %d len=%q", rec.Code, rec.Header().Get("Content-Length"))
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cloudstorage/abk/1.0/ghost-1.bin", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "ghost-bytes" {
		t.Fatalf("GetCloudFile failed: %d %q", rec.Code, rec.Body.String())
	}
}

func TestNebulaTeamAuthorizationInvitesAndPruning(t *testing.T) {
	ctx := context.Background()
	store := newMemoryStore()
	h, err := NewHandlerWithOptions(ctx, store, Options{SeedDummyData: false, EnforceAuth: true})
	if err != nil {
		t.Fatalf("NewHandlerWithOptions: %v", err)
	}
	r := testNebulaRouter(h)

	genKey := func() (string, string) {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/playerapi/abk/1.0/generatekey", nil))
		var resp struct {
			Data struct {
				PublicID  string `json:"public_id"`
				PrivateID string `json:"private_id"`
			} `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		return resp.Data.PublicID, resp.Data.PrivateID
	}

	capPub, capPriv := genKey()
	p2Pub, p2Priv := genKey()
	p3Pub, p3Priv := genKey()

	// Create private team
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/createteam", strings.NewReader(`{"Leader":"`+capPub+`","TeamAttributes":{"Name":"PRIV_TEAM","OpenStatus":"false"}}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("createteam failed: %d %s", rec.Code, rec.Body.String())
	}
	var teamResp struct {
		Data string `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &teamResp)
	teamID := teamResp.Data

	// Spoofing with capPub instead of capPriv is rejected
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/updateteam/"+teamID, strings.NewReader(`{"PrivateMemberID":"`+capPub+`","Attributes":{"EggScore":500}}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when updating team with public_id, got %d", rec.Code)
	}

	// Captain with capPriv succeeds and strips PrivateMemberID
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/updateteam/"+teamID, strings.NewReader(`{"PrivateMemberID":"`+capPriv+`","Attributes":{"EggScore":500}}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on captain updateteam, got %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/getteam/"+teamID, nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "PrivateMemberID") || !strings.Contains(rec.Body.String(), `"EggScore":500`) {
		t.Fatalf("unexpected getteam response: %d %s", rec.Code, rec.Body.String())
	}

	// Non-captain deleteteam rejected
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/deleteteam/"+teamID, strings.NewReader(`{"PrivateMemberID":"`+p2Priv+`"}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on non-captain deleteteam, got %d", rec.Code)
	}

	// Direct addteammember to private team by non-captain rejected
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/addteammember/"+teamID, strings.NewReader(`{"AuthID":"`+p2Priv+`","MemberID":"`+p2Pub+`"}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on direct addteammember to private team, got %d", rec.Code)
	}

	// InvitePlayer -> AcceptInvite flow
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/inviteplayer/"+teamID, strings.NewReader(`{"AuthID":"`+capPriv+`","MemberID":"`+p2Pub+`","Expiry":3600,"Attributes":{"Role":"Member"}}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("inviteplayer failed: %d %s", rec.Code, rec.Body.String())
	}
	var invResp struct {
		Data string `json:"data"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &invResp)
	token := invResp.Data

	// Wrong player cannot accept p2's invite
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/acceptinvite/"+teamID, strings.NewReader(`{"AuthID":"`+p3Priv+`","MemberID":"`+p3Pub+`","Token":"`+token+`"}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when p3 accepts p2's invite, got %d", rec.Code)
	}

	// p2 accepts invite
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/acceptinvite/"+teamID, strings.NewReader(`{"AuthID":"`+p2Priv+`","MemberID":"`+p2Pub+`","Token":"`+token+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("p2 acceptinvite failed: %d %s", rec.Code, rec.Body.String())
	}

	// Token cannot be reused
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/acceptinvite/"+teamID, strings.NewReader(`{"AuthID":"`+p2Priv+`","MemberID":"`+p2Pub+`","Token":"`+token+`"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on reused token, got %d", rec.Code)
	}

	// InviteMe -> Captain AcceptInvite flow for p3
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/inviteme/"+teamID, strings.NewReader(`{"PrivateMemberID":"`+p3Priv+`","Expiry":3600}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("inviteme failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &invResp)
	reqToken := invResp.Data

	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/acceptinvite/"+teamID, strings.NewReader(`{"AuthID":"`+capPriv+`","MemberID":"`+p3Pub+`","Token":"`+reqToken+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("captain acceptinvite for request failed: %d %s", rec.Code, rec.Body.String())
	}

	// SetExternalID + FindTeamsByExternalIDs
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/playerapi/abk/1.0/setexternalid/"+p2Pub, strings.NewReader(`{"ExternalIDType":"Facebook","ExternalID":"fb-12345","Action":"Add"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("setexternalid failed: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/findteamsbyexternalids", strings.NewReader(`{"RequesterID":"`+capPub+`","ExternalIDs":[{"Type":"Facebook","Value":"fb-12345"}]}`)))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), teamID) {
		t.Fatalf("findteamsbyexternalids failed: %d %s", rec.Code, rec.Body.String())
	}

	// Third-party kick rejected; self-leave allowed; captain leave promotes p2
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/deleteteammember/"+teamID, strings.NewReader(`{"AuthID":"`+p2Priv+`","MemberID":"`+p3Pub+`"}`)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on non-captain kick, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/deleteteammember/"+teamID, strings.NewReader(`{"AuthID":"`+p3Priv+`","MemberID":"`+p3Pub+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on self-leave, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/deleteteammember/"+teamID, strings.NewReader(`{"AuthID":"`+capPriv+`","MemberID":"`+capPub+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on captain leave, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/getteam/"+teamID, nil))
	if !strings.Contains(rec.Body.String(), `"Leader":"`+p2Pub+`"`) {
		t.Fatalf("expected p2 promoted to Leader, got %s", rec.Body.String())
	}

	// PruneOldData removes old read messages and expired invites
	oldMsg := &messageRecord{UniqueMessageID: "old-read", RecipientID: p2Pub, IsRead: true, CreatedAt: time.Now().UTC().Add(-40 * 24 * time.Hour)}
	expiredInv := &inviteRecord{Token: "expired-tok", TeamID: teamID, PlayerID: p3Pub, Kind: "invite", ExpiresAt: time.Now().UTC().Add(-1 * time.Hour)}
	_ = store.UpsertMessage(ctx, oldMsg)
	_ = store.UpsertTeamInvite(ctx, expiredInv)
	h.mu.Lock()
	h.messages["old-read"] = oldMsg
	h.recipientMessages[p2Pub] = []string{"old-read"}
	h.invites["expired-tok"] = expiredInv
	h.mu.Unlock()

	pruneRes, err := h.PruneOldData(ctx, 30*24*time.Hour)
	if err != nil || pruneRes.MessagesDeleted != 1 || pruneRes.InvitesDeleted != 1 {
		t.Fatalf("unexpected PruneOldData result: %+v err=%v", pruneRes, err)
	}
}
