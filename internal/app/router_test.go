package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"soapbox-server/internal/capture"
	"soapbox-server/internal/nebula"
	"soapbox-server/internal/remoteconfig"
	"soapbox-server/internal/skynestmsg"
	"soapbox-server/internal/telemetry"
)

func TestRouterHealthTelemetryAndNotFound(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := NewRouter(Dependencies{
		Logger:       logger,
		MaxBodyBytes: 1024 * 1024,
		DBHealth: func(context.Context) error {
			return nil
		},
		RemoteConfig:     remoteconfig.NewHandler(t.TempDir()),
		SkynestMessaging: skynestmsg.NewHandler(nil, t.TempDir()),
		Telemetry:        telemetry.NewHandler(),
		Nebula:       nebula.NewHandler(),
		Capture:      capture.NewHandler(false, t.TempDir(), logger),
	})

	t.Run("healthz", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("readyz", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	})

	t.Run("telemetry", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/telemetry", bytes.NewBufferString(`{"event":"boot"}`))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("expected 202, got %d", rec.Code)
		}
	})

	t.Run("analytics abk", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut} {
			req := httptest.NewRequest(method, "/analytics/abk/", nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s expected 200, got %d", method, rec.Code)
			}
		}
	})

	t.Run("crashes abk", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut} {
			req := httptest.NewRequest(method, "/crashes/abk/", nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s expected 200, got %d", method, rec.Code)
			}
		}
	})

	t.Run("session config", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/configuration/1.0/sessions/my", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		if rec.Body.String() != "{}" {
			t.Fatalf("expected {}, got %q", rec.Body.String())
		}
	})

	t.Run("rcs stubs and collector", func(t *testing.T) {
		cases := []struct {
			method string
			path   string
			want   int
		}{
			{http.MethodGet, "/assets/2.0/asset?assetNames=foo", http.StatusNotFound},
			{http.MethodGet, "/catalog/3.0/products?clientBundleId=com.rovio.angrybirdsgo&provider=googleplay", http.StatusOK},
			{http.MethodGet, "/messaging/1.0/actor/u/message?amount=10", http.StatusOK},
			{http.MethodPost, "/push/1.0/register", http.StatusOK},
			{http.MethodPost, "/ads/1.0/ad", http.StatusNoContent},
			{http.MethodPost, "/collector/1.0/events", http.StatusAccepted},
			{http.MethodGet, "/channel/1.2/content/videos", http.StatusOK},
			{http.MethodGet, "/wallet/3.0/paymentBroker/availableLimit", http.StatusOK},
			{http.MethodGet, "/wallet/3.0/state?provider=googleplay", http.StatusOK},
			{http.MethodPost, "/wallet/3.0/move", http.StatusOK},
		}
		for _, tc := range cases {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s %s: expected %d, got %d", tc.method, tc.path, tc.want, rec.Code)
			}
		}
	})

	t.Run("nebula playerapi flow", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/playerapi/abk/1.0/generatekey/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("generatekey expected 200, got %d", rec.Code)
		}
		var resp struct {
			Data map[string]string `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("invalid generatekey json: %v", err)
		}
		pub := resp.Data["public_id"]
		if pub == "" || resp.Data["private_id"] == "" {
			t.Fatalf("expected non-empty public_id and private_id in data, got %+v", resp)
		}

		createReq := httptest.NewRequest(http.MethodPost, "/playerapi/abk/1.0/createplayer/"+pub, bytes.NewBufferString(`{"Name":"susw"}`))
		createRec := httptest.NewRecorder()
		router.ServeHTTP(createRec, createReq)
		if createRec.Code != http.StatusOK {
			t.Fatalf("createplayer expected 200, got %d", createRec.Code)
		}

		checkReq := httptest.NewRequest(http.MethodGet, "/playerapi/abk/1.0/checkkey/"+pub, nil)
		checkRec := httptest.NewRecorder()
		router.ServeHTTP(checkRec, checkReq)
		if checkRec.Code != http.StatusOK {
			t.Fatalf("checkkey expected 200, got %d", checkRec.Code)
		}
		var found struct {
			Found bool            `json:"Found"`
			Data  map[string]bool `json:"data"`
		}
		if err := json.Unmarshal(checkRec.Body.Bytes(), &found); err != nil || !found.Found || !found.Data["Found"] {
			t.Fatalf("expected Found:true, got %s", checkRec.Body.String())
		}
	})

	t.Run("nebula teamapi leaderboards and messaging flow", func(t *testing.T) {
		leader := "leader-1"
		createReq := httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/createteam", bytes.NewBufferString(`{"Leader":"`+leader+`","TeamAttributes":{"Name":"testt"},"LeaderAttributes":{"Role":"Captain"}}`))
		createRec := httptest.NewRecorder()
		router.ServeHTTP(createRec, createReq)
		if createRec.Code != http.StatusOK {
			t.Fatalf("createteam expected 200, got %d", createRec.Code)
		}
		var createResp struct {
			Success bool   `json:"success"`
			Data    string `json:"data"`
		}
		if err := json.Unmarshal(createRec.Body.Bytes(), &createResp); err != nil || !createResp.Success || createResp.Data == "" {
			t.Fatalf("unexpected createteam response: %s", createRec.Body.String())
		}

		findReq := httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/findteam/"+leader, bytes.NewBufferString(`[]`))
		findRec := httptest.NewRecorder()
		router.ServeHTTP(findRec, findReq)
		if findRec.Code != http.StatusOK {
			t.Fatalf("findteam expected 200, got %d", findRec.Code)
		}
		var findResp struct {
			Success bool                      `json:"success"`
			Data    map[string]map[string]any `json:"data"`
		}
		if err := json.Unmarshal(findRec.Body.Bytes(), &findResp); err != nil || !findResp.Success || findResp.Data[createResp.Data]["Name"] != "testt" {
			t.Fatalf("unexpected findteam response: %s", findRec.Body.String())
		}

		membersReq := httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/getteammembers/"+createResp.Data, bytes.NewBufferString(`{}`))
		membersRec := httptest.NewRecorder()
		router.ServeHTTP(membersRec, membersReq)
		if membersRec.Code != http.StatusOK {
			t.Fatalf("getteammembers expected 200, got %d", membersRec.Code)
		}

		for _, tc := range []struct {
			path string
			body string
		}{
			{"/leaderboards/abk/1.0/PostScore", `{"id":"` + leader + `","leaderboard":"abk","score":10}`},
			{"/leaderboards/abk/1.0/ListGlobalById", `{"id":"` + leader + `"}`},
			{"/messagingserver/abk/1.0/getusermessages", `{"UserID":"` + leader + `"}`},
		} {
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body))
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s expected 200, got %d", tc.path, rec.Code)
			}
		}

		var lbResp struct {
			Success bool             `json:"success"`
			Data    []map[string]any `json:"data"`
		}

		listByIDReq := httptest.NewRequest(http.MethodPost, "/leaderboards/abk/1.0/ListGlobalById", bytes.NewBufferString(`{"id":"`+leader+`","leaderboard":"abk","count":1,"delta":0}`))
		listByIDRec := httptest.NewRecorder()
		router.ServeHTTP(listByIDRec, listByIDReq)
		if listByIDRec.Code != http.StatusOK {
			t.Fatalf("ListGlobalById expected 200, got %d", listByIDRec.Code)
		}
		if err := json.Unmarshal(listByIDRec.Body.Bytes(), &lbResp); err != nil || !lbResp.Success || len(lbResp.Data) != 1 || lbResp.Data[0]["id"] != leader {
			t.Fatalf("unexpected ListGlobalById (delta 0) response: %s", listByIDRec.Body.String())
		}

		listAroundReq := httptest.NewRequest(http.MethodPost, "/leaderboards/abk/1.0/ListGlobalById", bytes.NewBufferString(`{"id":"`+leader+`","leaderboard":"abk","count":3,"delta":-2}`))
		listAroundRec := httptest.NewRecorder()
		router.ServeHTTP(listAroundRec, listAroundReq)
		if listAroundRec.Code != http.StatusOK {
			t.Fatalf("ListGlobalById (delta -2) expected 200, got %d", listAroundRec.Code)
		}
		if err := json.Unmarshal(listAroundRec.Body.Bytes(), &lbResp); err != nil || !lbResp.Success || len(lbResp.Data) != 3 {
			t.Fatalf("unexpected ListGlobalById (delta -2) response: %s", listAroundRec.Body.String())
		}
		foundLeader := false
		for _, entry := range lbResp.Data {
			if entry["id"] == leader {
				foundLeader = true
				break
			}
		}
		if !foundLeader {
			t.Fatalf("expected ListGlobalById (delta -2, count 3) to include %q, got %s", leader, listAroundRec.Body.String())
		}

		multiReq := httptest.NewRequest(http.MethodPost, "/leaderboards/abk/1.0/MultiFindPlayer", bytes.NewBufferString(`{"leaderboard":"abkteam","ids":"`+createResp.Data+`"}`))
		multiRec := httptest.NewRecorder()
		router.ServeHTTP(multiRec, multiReq)
		if multiRec.Code != http.StatusOK {
			t.Fatalf("MultiFindPlayer expected 200, got %d", multiRec.Code)
		}
		if err := json.Unmarshal(multiRec.Body.Bytes(), &lbResp); err != nil || !lbResp.Success || len(lbResp.Data) != 1 || lbResp.Data[0]["id"] != createResp.Data {
			t.Fatalf("unexpected MultiFindPlayer response: %s", multiRec.Body.String())
		}

		listReq := httptest.NewRequest(http.MethodPost, "/leaderboards/abk/1.0/listglobal", bytes.NewBufferString(`{"leaderboard":"abkteam","count":10,"delta":0}`))
		listRec := httptest.NewRecorder()
		router.ServeHTTP(listRec, listReq)
		if listRec.Code != http.StatusOK {
			t.Fatalf("listglobal expected 200, got %d", listRec.Code)
		}
		if err := json.Unmarshal(listRec.Body.Bytes(), &lbResp); err != nil || !lbResp.Success || len(lbResp.Data) != 10 {
			t.Fatalf("unexpected listglobal response (want 10): %s", listRec.Body.String())
		}

		teamsReq := httptest.NewRequest(http.MethodPost, "/teamapi/abk/1.0/getteams", bytes.NewBufferString(`{"TeamIDs":["dummy-team-1"],"ReturnAsArray":true}`))
		teamsRec := httptest.NewRecorder()
		router.ServeHTTP(teamsRec, teamsReq)
		if teamsRec.Code != http.StatusOK {
			t.Fatalf("getteams expected 200, got %d", teamsRec.Code)
		}
		var teamsResp struct {
			Success bool `json:"success"`
			Data    []struct {
				TeamID     string         `json:"TeamID"`
				Attributes map[string]any `json:"Attributes"`
			} `json:"data"`
		}
		if err := json.Unmarshal(teamsRec.Body.Bytes(), &teamsResp); err != nil || !teamsResp.Success || len(teamsResp.Data) != 1 || teamsResp.Data[0].TeamID != "dummy-team-1" || teamsResp.Data[0].Attributes["Name"] != "RED RACERS" {
			t.Fatalf("unexpected getteams response: %s", teamsRec.Body.String())
		}

		playersReq := httptest.NewRequest(http.MethodPost, "/playerapi/abk/1.0/getplayers", bytes.NewBufferString(`{"UserIDs":["dummy-team-1-leader"],"Attributes":["Name"]}`))
		playersRec := httptest.NewRecorder()
		router.ServeHTTP(playersRec, playersReq)
		if playersRec.Code != http.StatusOK {
			t.Fatalf("getplayers expected 200, got %d", playersRec.Code)
		}
		var playersResp struct {
			Success bool                      `json:"success"`
			Data    map[string]map[string]any `json:"data"`
		}
		if err := json.Unmarshal(playersRec.Body.Bytes(), &playersResp); err != nil || !playersResp.Success || playersResp.Data["dummy-team-1-leader"]["Name"] == "" || playersResp.Data["dummy-team-1-leader"]["Header"] != "XXLICENSEXX" || playersResp.Data["dummy-team-1-leader"]["Version"] != "2" {
			t.Fatalf("unexpected getplayers response: %s", playersRec.Body.String())
		}

		msgReq := httptest.NewRequest(http.MethodPut, "/messagingserver/abk/1.0/", bytes.NewBufferString(`{"Messages":[]}`))
		msgRec := httptest.NewRecorder()
		router.ServeHTTP(msgRec, msgReq)
		if msgRec.Code != http.StatusOK {
			t.Fatalf("SendMessages expected 200, got %d", msgRec.Code)
		}

		putCloudReq := httptest.NewRequest(http.MethodPut, "/cloudstorage/abk/1.0/test.ghost10", bytes.NewBufferString("GHOSTDATA"))
		putCloudRec := httptest.NewRecorder()
		router.ServeHTTP(putCloudRec, putCloudReq)
		if putCloudRec.Code != http.StatusOK {
			t.Fatalf("PutCloudFile expected 200, got %d", putCloudRec.Code)
		}

		headCloudReq := httptest.NewRequest(http.MethodHead, "/cloudstorage/abk/1.0/test.ghost10", nil)
		headCloudRec := httptest.NewRecorder()
		router.ServeHTTP(headCloudRec, headCloudReq)
		if headCloudRec.Code != http.StatusOK {
			t.Fatalf("HeadCloudFile expected 200, got %d", headCloudRec.Code)
		}

		getCloudReq := httptest.NewRequest(http.MethodGet, "/cloudstorage/abk/1.0/test.ghost10", nil)
		getCloudRec := httptest.NewRecorder()
		router.ServeHTTP(getCloudRec, getCloudReq)
		if getCloudRec.Code != http.StatusOK || getCloudRec.Body.String() != "GHOSTDATA" {
			t.Fatalf("GetCloudFile expected 200 GHOSTDATA, got %d %q", getCloudRec.Code, getCloudRec.Body.String())
		}
	})

	t.Run("unknown route returns 404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/does-not-exist", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", rec.Code)
		}
	})
}

func TestSocialAndFriendsRoutes(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := NewRouter(Dependencies{
		Logger:       logger,
		MaxBodyBytes: 1024 * 1024,
		Nebula:       nebula.NewHandler(),
	})

	meReq := httptest.NewRequest(http.MethodGet, "/fb/v2.0/me?access_token=local", nil)
	meRec := httptest.NewRecorder()
	router.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK || !strings.Contains(meRec.Body.String(), `"id"`) {
		t.Fatalf("GET /fb/v2.0/me failed: %d %s", meRec.Code, meRec.Body.String())
	}

	friendsReq := httptest.NewRequest(http.MethodGet, "/fb/v2.0/me/friends?access_token=local", nil)
	friendsRec := httptest.NewRecorder()
	router.ServeHTTP(friendsRec, friendsReq)
	var friendsResp struct {
		Data []map[string]string `json:"data"`
	}
	if friendsRec.Code != http.StatusOK || json.Unmarshal(friendsRec.Body.Bytes(), &friendsResp) != nil || len(friendsResp.Data) != 4 {
		t.Fatalf("GET /fb/v2.0/me/friends failed: %d %s", friendsRec.Code, friendsRec.Body.String())
	}

	userReq := httptest.NewRequest(http.MethodGet, "/fb/v2.0/100000000000002?access_token=local", nil)
	userRec := httptest.NewRecorder()
	router.ServeHTTP(userRec, userReq)
	if userRec.Code != http.StatusOK || !strings.Contains(userRec.Body.String(), `"first_name":"Red"`) {
		t.Fatalf("GET /fb/v2.0/{id} failed: %d %s", userRec.Code, userRec.Body.String())
	}

	picReq := httptest.NewRequest(http.MethodGet, "/fb/v2.0/100000000000002/picture?redirect=false", nil)
	picRec := httptest.NewRecorder()
	router.ServeHTTP(picRec, picReq)
	if picRec.Code != http.StatusOK || !strings.Contains(picRec.Body.String(), `.jpg"`) {
		t.Fatalf("GET /fb/v2.0/{id}/picture failed: %d %s", picRec.Code, picRec.Body.String())
	}

	avReq := httptest.NewRequest(http.MethodGet, "/fb/v2.0/avatar/100000000000002.jpg", nil)
	avRec := httptest.NewRecorder()
	router.ServeHTTP(avRec, avReq)
	avBytes := avRec.Body.Bytes()
	if avRec.Code != http.StatusOK || avRec.Header().Get("Content-Type") != "image/jpeg" || len(avBytes) < 2 || avBytes[0] != 0xff || avBytes[1] != 0xd8 {
		t.Fatalf("GET /fb/v2.0/avatar/{id} failed: %d ct=%q len=%d", avRec.Code, avRec.Header().Get("Content-Type"), len(avBytes))
	}

	for _, ep := range []string{"/identity/2.0/external/connect", "/identity/2.0/upgrade", "/identity/2.0/facebook/upgrade", "/identity/2.0/friends", "/messagingserver/abk/1.0/pushskynest"} {
		req := httptest.NewRequest(http.MethodPost, ep, bytes.NewBufferString(`{}`))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s failed: %d", ep, rec.Code)
		}
	}

	rcsFriendsReq := httptest.NewRequest(http.MethodGet, "/identity/2.0/friends", nil)
	rcsFriendsRec := httptest.NewRecorder()
	router.ServeHTTP(rcsFriendsRec, rcsFriendsReq)
	var rcsResp struct {
		SocialFriends []struct {
			ID             string              `json:"id"`
			SocialNetworks []map[string]string `json:"socialNetworks"`
		} `json:"socialFriends"`
	}
	if rcsFriendsRec.Code != http.StatusOK || json.Unmarshal(rcsFriendsRec.Body.Bytes(), &rcsResp) != nil || len(rcsResp.SocialFriends) != 4 || rcsResp.SocialFriends[0].SocialNetworks[0]["networkId"] == "" {
		t.Fatalf("GET /identity/2.0/friends failed: %d %s", rcsFriendsRec.Code, rcsFriendsRec.Body.String())
	}
}
