package app

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"

	"soapbox-server/internal/auth"
	"soapbox-server/internal/capture"
	"soapbox-server/internal/httpx"
	"soapbox-server/internal/middleware"
	"soapbox-server/internal/nebula"
	"soapbox-server/internal/profile"
	"soapbox-server/internal/remoteconfig"
	"soapbox-server/internal/save"
	"soapbox-server/internal/skynestmsg"
	"soapbox-server/internal/telemetry"
)

// Dependencies bundles handlers and infrastructure hooks for the HTTP router.
type Dependencies struct {
	Logger              *slog.Logger
	MaxBodyBytes        int64
	RateLimitRPS        float64
	RateLimitBurst      int
	NebulaSigningKey    string
	NebulaSigningSecret string
	DBHealth            func(context.Context) error
	Auth                *auth.Handler
	Profile             *profile.Handler
	Save                *save.Handler
	RemoteConfig        *remoteconfig.Handler
	SkynestMessaging    *skynestmsg.Handler
	Telemetry           *telemetry.Handler
	Nebula              *nebula.Handler
	Capture             *capture.Handler
}

// NewRouter constructs the chi router with all middleware, Phase 1 endpoints, and catch-all handler.
func NewRouter(deps Dependencies) http.Handler {
	r := chi.NewRouter()

	r.Use(chimw.RequestID)
	r.Use(middleware.Recoverer(deps.Logger))
	if deps.RateLimitRPS > 0 {
		r.Use(middleware.RateLimit(deps.RateLimitRPS, deps.RateLimitBurst))
	}
	r.Use(middleware.BodyLimit(deps.MaxBodyBytes))
	r.Use(middleware.RedactedLogger(deps.Logger))

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		if deps.DBHealth == nil {
			httpx.WriteError(w, http.StatusServiceUnavailable, "not_ready", "database health check unavailable")
			return
		}
		if err := deps.DBHealth(r.Context()); err != nil {
			httpx.WriteError(w, http.StatusServiceUnavailable, "not_ready", "database unavailable")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})

	if deps.Auth != nil {
		r.Post("/identity/2.0/access", deps.Auth.IdentityAccess)
		r.With(deps.Auth.RequireAuth).Post("/identity/2.0/refresh", deps.Auth.IdentityRefresh)
		r.Get("/identity/2.0/time", deps.Auth.IdentityTime)
		r.Post("/identity/2.0/abid/validate/email", deps.Auth.ValidateEmailRCS)
		r.Post("/identity/2.0/abid/register", deps.Auth.RegisterABIDRCS)
		r.Post("/identity/2.0/abid/login", deps.Auth.LoginABIDRCS)
		r.Post("/identity/2.0/abid/reset/password", deps.Auth.ResetPasswordRCS)
		r.Post("/identity/2.0/guest/login", deps.Auth.GuestLoginRCS)
		r.Post("/identity/2.0/guest/register", deps.Auth.GuestLoginRCS)
		r.With(deps.Auth.OptionalAuth).Post("/identity/2.0/guest/upgrade", deps.Auth.UpgradeGuestRCS)
		if deps.Profile != nil {
			r.With(deps.Auth.RequireAuth).Get("/identity/2.0/profile/own", deps.Profile.GetOwnRCS)
			r.With(deps.Auth.RequireAuth).Post("/identity/2.0/profile/own", deps.Profile.UpdateOwnRCS)
			r.With(deps.Auth.RequireAuth).Post("/identity/2.0/profile/nickname/validate", deps.Profile.ValidateNicknameRCS)
		}
		if deps.Save != nil {
			r.With(deps.Auth.RequireAuth).Get("/storage/1.0/state", deps.Save.GetRCSState)
			r.With(deps.Auth.RequireAuth).Post("/storage/1.0/state", deps.Save.PostRCSState)
			r.With(deps.Auth.RequireAuth).Get("/storage/1.0/friendState", deps.Save.GetRCSFriendState)
		}
	}
	if deps.RemoteConfig != nil {
		r.Get("/configuration/1.0/sessions/my", deps.RemoteConfig.SessionConfig)
		r.Get("/catalog/3.0/products", deps.RemoteConfig.CatalogProducts)
		r.Get("/assets/2.0/asset", deps.RemoteConfig.AssetsLookup)
		r.Get("/assets/2.0/files/{name}", deps.RemoteConfig.ServeAssetFile)
	} else {
		r.Get("/assets/2.0/asset", func(w http.ResponseWriter, r *http.Request) {
			slog.Info("rcs_asset_lookup", "assetNames", r.URL.Query().Get("assetNames"), "query", r.URL.RawQuery)
			httpx.WriteError(w, http.StatusNotFound, "not_found", "asset not available")
		})
		r.Get("/catalog/3.0/products", func(w http.ResponseWriter, r *http.Request) {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"products": []any{}})
		})
	}
	if deps.Telemetry != nil {
		r.Get("/analytics/abk/", deps.Telemetry.EligoOK)
		r.Post("/analytics/abk/", deps.Telemetry.EligoOK)
		r.Put("/analytics/abk/", deps.Telemetry.EligoOK)
		r.Get("/crashes/abk/", deps.Telemetry.EligoOK)
		r.Post("/crashes/abk/", deps.Telemetry.EligoOK)
		r.Put("/crashes/abk/", deps.Telemetry.EligoOK)
		r.Post("/collector/1.0/events", deps.Telemetry.Ingest)
	}

	if deps.SkynestMessaging != nil {
		r.Group(func(msgRouter chi.Router) {
			if deps.Auth != nil {
				msgRouter.Use(deps.Auth.OptionalAuth)
			}
			msgRouter.Get("/messaging/1.0/actor/{handle}/message", deps.SkynestMessaging.GetMessages)
			msgRouter.Post("/messaging/1.0/actor/{handle}/message", deps.SkynestMessaging.PostMessage)
			msgRouter.Delete("/messaging/1.0/actor/{handle}/message", deps.SkynestMessaging.DeleteMessage)
			msgRouter.Delete("/messaging/1.0/actor/{handle}/message/{id}", deps.SkynestMessaging.DeleteMessage)
		})
	} else {
		r.Get("/messaging/1.0/actor/u/message", func(w http.ResponseWriter, r *http.Request) {
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"messages": []any{}})
		})
	}
	r.Post("/push/1.0/register", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	r.Post("/ads/1.0/ad", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	r.Get("/channel/1.2/content/videos", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"videos": []any{}})
	})
	r.Get("/wallet/3.0/paymentBroker/availableLimit", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"availableLimit": 0})
	})
	r.Get("/wallet/3.0/state", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{})
	})
	r.Post("/wallet/3.0/move", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{})
	})

	if deps.Nebula != nil {
		r.Group(func(neb chi.Router) {
			neb.Use(nebula.VerifySignatureMiddleware(deps.NebulaSigningKey, deps.NebulaSigningSecret, 15*time.Minute))

			neb.Post("/playerapi/abk/1.0/generatekey/", deps.Nebula.GenerateKey)
			neb.Post("/playerapi/abk/1.0/generatekey", deps.Nebula.GenerateKey)
			neb.Post("/playerapi/abk/1.0/createplayer/{id}", deps.Nebula.CreatePlayer)
			neb.Get("/playerapi/abk/1.0/checkkey/{id}", deps.Nebula.CheckKey)
			neb.Post("/playerapi/abk/1.0/checkkey/{id}", deps.Nebula.CheckKey)
			neb.Post("/playerapi/abk/1.0/updateplayer/{id}", deps.Nebula.UpdatePlayer)
			neb.Post("/playerapi/abk/1.0/updateactive/{id}", deps.Nebula.UpdateActive)
			neb.Post("/playerapi/abk/1.0/setexternalid/{id}", deps.Nebula.SetExternalID)
			neb.Post("/playerapi/abk/1.0/getplayers", deps.Nebula.GetPlayers)

			neb.Post("/teamapi/abk/1.0/createteam", deps.Nebula.CreateTeam)
			neb.Post("/teamapi/abk/1.0/getteam/{id}", deps.Nebula.GetTeam)
			neb.Post("/teamapi/abk/1.0/findteam/{id}", deps.Nebula.FindTeam)
			neb.Post("/teamapi/abk/1.0/findteamsbyexternalids", deps.Nebula.FindTeamsByExternalIDs)
			neb.Post("/teamapi/abk/1.0/textsearch", deps.Nebula.TextSearch)
			neb.Post("/teamapi/abk/1.0/avgscoresearch", deps.Nebula.AvgScoreSearch)
			neb.Post("/teamapi/abk/1.0/membercountsearch", deps.Nebula.MemberCountSearch)
			neb.Post("/teamapi/abk/1.0/getteams", deps.Nebula.GetTeams)
			neb.Post("/teamapi/abk/1.0/getteammembers/{id}", deps.Nebula.GetTeamMembers)
			neb.Post("/teamapi/abk/1.0/updateteam/{id}", deps.Nebula.UpdateTeam)
			neb.Post("/teamapi/abk/1.0/deleteteam/{id}", deps.Nebula.DeleteTeam)
			neb.Post("/teamapi/abk/1.0/addteammember/{id}", deps.Nebula.AddTeamMember)
			neb.Post("/teamapi/abk/1.0/deleteteammember/{id}", deps.Nebula.DeleteTeamMember)
			neb.Post("/teamapi/abk/1.0/inviteplayer/{id}", deps.Nebula.InvitePlayer)
			neb.Post("/teamapi/abk/1.0/inviteme/{id}", deps.Nebula.InviteMe)
			neb.Post("/teamapi/abk/1.0/acceptinvite/{id}", deps.Nebula.AcceptInvite)

			neb.Post("/leaderboards/abk/1.0/PostScore", deps.Nebula.PostScore)
			neb.Post("/leaderboards/abk/1.0/IncrementScore", deps.Nebula.IncrementScore)
			neb.Post("/leaderboards/abk/1.0/ListGlobalById", deps.Nebula.ListGlobalById)
			neb.Post("/leaderboards/abk/1.0/listglobal", deps.Nebula.ListGlobal)
			neb.Post("/leaderboards/abk/1.0/MultiFindPlayer", deps.Nebula.MultiFindPlayer)
			neb.Post("/leaderboards/abk/1.0/FindPlayerAtScore", deps.Nebula.FindPlayerAtScore)
			neb.Post("/leaderboards/abk/1.0/FindPlayerAtPercent", deps.Nebula.FindPlayerAtPercent)

			neb.Post("/messagingserver/abk/1.0/getusermessages", deps.Nebula.GetUserMessages)
			neb.Post("/messagingserver/abk/1.0/markasread", deps.Nebula.MarkAsRead)
			neb.Put("/messagingserver/abk/1.0/", deps.Nebula.SendMessages)
			neb.Post("/messagingserver/abk/1.0/pushskynest", deps.Nebula.PushSkynest)

			neb.Head("/cloudstorage/abk/1.0/{file}", deps.Nebula.HeadCloudFile)
			neb.Get("/cloudstorage/abk/1.0/{file}", deps.Nebula.GetCloudFile)
			neb.Put("/cloudstorage/abk/1.0/{file}", deps.Nebula.PutCloudFile)
		})

		r.Get("/fb/v2.0/me", deps.Nebula.FBMe)
		r.Get("/fb/v2.0/me/friends", deps.Nebula.FBFriends)
		r.Get("/fb/v2.0/avatar/{id}", deps.Nebula.FBAvatar)
		r.Get("/fb/v2.0/{id}/picture", deps.Nebula.FBPicture)
		r.Get("/fb/v2.0/{id}", deps.Nebula.FBUser)

		r.Post("/identity/2.0/external/connect", deps.Nebula.RCSExternalConnect)
		r.Post("/identity/2.0/upgrade", deps.Nebula.RCSUpgrade)
		r.Post("/identity/2.0/{network}/upgrade", deps.Nebula.RCSUpgrade)
		r.Post("/identity/2.0/friends", deps.Nebula.RCSSendFriends)
		if deps.Auth != nil {
			r.With(deps.Auth.OptionalAuth).Get("/identity/2.0/friends", deps.Nebula.RCSGetFriends)
		} else {
			r.Get("/identity/2.0/friends", deps.Nebula.RCSGetFriends)
		}
	}

	r.Route("/api/v1", func(api chi.Router) {
		if deps.Auth != nil {
			api.Post("/auth/guest", deps.Auth.Guest)
			api.Post("/auth/login", deps.Auth.Login)

			api.Group(func(authed chi.Router) {
				authed.Use(deps.Auth.RequireAuth)
				authed.Post("/auth/bind", deps.Auth.Bind)
				authed.Post("/auth/logout", deps.Auth.Logout)

				if deps.Profile != nil {
					authed.Get("/profile/me", deps.Profile.GetMe)
					authed.Patch("/profile/me", deps.Profile.UpdateMe)
				}

				if deps.Save != nil {
					authed.Get("/saves", deps.Save.List)
					authed.Get("/saves/{slot}", deps.Save.Get)
					authed.Put("/saves/{slot}", deps.Save.Put)
				}
			})
		}

		if deps.RemoteConfig != nil {
			api.Get("/config/{name}", deps.RemoteConfig.Get)
		}

		if deps.Telemetry != nil {
			api.Post("/telemetry", deps.Telemetry.Ingest)
		}
	})

	if deps.Capture != nil {
		r.NotFound(deps.Capture.ServeHTTP)
		r.MethodNotAllowed(deps.Capture.ServeHTTP)
	}

	return r
}
