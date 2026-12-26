package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"soapbox-server/internal/app"
	"soapbox-server/internal/auth"
	"soapbox-server/internal/capture"
	"soapbox-server/internal/cleanup"
	"soapbox-server/internal/config"
	"soapbox-server/internal/db"
	"soapbox-server/internal/nebula"
	"soapbox-server/internal/profile"
	"soapbox-server/internal/remoteconfig"
	"soapbox-server/internal/save"
	"soapbox-server/internal/skynestmsg"
	"soapbox-server/internal/telemetry"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: cfg.LogLevel,
	}))
	slog.SetDefault(logger)

	if cfg.UsedDevPepper {
		logger.Warn("using default development DEVICE_HASH_PEPPER; set a random secret in .env")
	}
	if cfg.AppEnv == "production" && cfg.CaptureMode {
		logger.Warn("CAPTURE_MODE is enabled in production; disable CAPTURE_MODE=false for public hosting")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := db.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("failed to connect to PostgreSQL", slog.String("error", err.Error()))
		os.Exit(1)
	}
	defer pool.Close()

	xxteaKey, hasXXTEAKey, err := save.ParseSaveBlockXXTEAKey(cfg.SaveBlockXXTEAKey)
	if err != nil {
		logger.Error("invalid SAVE_BLOCK_XXTEA_KEY", slog.String("error", err.Error()))
		os.Exit(1)
	}

	authRepo := auth.NewPostgresRepository(pool)
	saveRepo := save.NewPostgresRepository(pool)
	nebulaHandler, err := nebula.NewHandlerWithOptions(ctx, nebula.NewPostgresStore(pool), nebula.Options{
		PublicBaseURL: cfg.PublicBaseURL,
		SeedDummyData: cfg.SeedDummyData,
		EnforceAuth:   cfg.NebulaEnforceAuth,
	})
	if err != nil {
		logger.Error("failed to initialize nebula store", slog.String("error", err.Error()))
		os.Exit(1)
	}

	skynestMsgHandler := skynestmsg.NewHandler(skynestmsg.NewPostgresStore(pool), cfg.ConfigDir)
	remoteCfgHandler := remoteconfig.NewHandlerWithOptions(cfg.ConfigDir, remoteconfig.Options{
		AssetsDir:     cfg.AssetsDir,
		PublicBaseURL: cfg.PublicBaseURL,
	})

	if cfg.CleanupInterval > 0 {
		cleanupRunner := &cleanup.Runner{
			Interval:                cfg.CleanupInterval,
			MessageRetention:        cfg.MessageRetention,
			RevokedSessionRetention: 7 * 24 * time.Hour,
			Logger:                  logger,
			PruneSessions:           authRepo.PruneExpiredSessions,
			PruneNebula: func(c context.Context, retention time.Duration) (int64, int64, error) {
				res, err := nebulaHandler.PruneOldData(c, retention)
				return res.MessagesDeleted, res.InvitesDeleted, err
			},
			PruneSkynestMessages: skynestMsgHandler.PruneExpired,
		}
		cleanupRunner.Start(ctx)
	}

	router := app.NewRouter(app.Dependencies{
		Logger:              logger,
		MaxBodyBytes:        cfg.MaxBodyBytes,
		RateLimitRPS:        cfg.RateLimitRPS,
		RateLimitBurst:      cfg.RateLimitBurst,
		NebulaSigningKey:    cfg.NebulaSigningKey,
		NebulaSigningSecret: cfg.NebulaSigningSecret,
		DBHealth: func(c context.Context) error {
			return db.HealthCheck(c, pool)
		},
		Auth:    auth.NewHandler(authRepo, cfg.DeviceHashPepper, cfg.SessionTTL),
		Profile: profile.NewHandler(authRepo),
		Save: save.NewHandlerWithOptions(saveRepo, save.Options{
			SeedDummyRivals:   cfg.SeedDummyData,
			SaveBlockXXTEAKey: xxteaKey,
			HasXXTEAKey:       hasXXTEAKey,
		}),
		RemoteConfig:     remoteCfgHandler,
		SkynestMessaging: skynestMsgHandler,
		Telemetry:        telemetry.NewHandler(),
		Nebula:           nebulaHandler,
		Capture:          capture.NewHandler(cfg.CaptureMode, cfg.CaptureDir, logger),
	})

	srv := &http.Server{
		Addr:              cfg.Address(),
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("server_starting",
			slog.String("addr", cfg.Address()),
			slog.String("env", cfg.AppEnv),
			slog.Bool("capture_mode", cfg.CaptureMode),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("server_error", slog.String("error", err.Error()))
			os.Exit(1)
		}
	case <-ctx.Done():
		logger.Info("shutdown_signal_received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful_shutdown_failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
	logger.Info("server_stopped")
}
