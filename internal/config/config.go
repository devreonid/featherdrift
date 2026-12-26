package config

import (
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

const (
	defaultDevPepper  = "dev-only-insecure-pepper-change-me"
	placeholderPepper = "replace-with-random-32-byte-hex-secret"
)

// Config holds runtime configuration loaded from environment variables.
type Config struct {
	ServerHost          string
	ServerPort          int
	AppEnv              string
	LogLevel            slog.Level
	MaxBodyBytes        int64
	DatabaseURL         string
	SessionTTL          time.Duration
	DeviceHashPepper    string
	ConfigDir           string
	AssetsDir           string
	CaptureMode         bool
	CaptureDir          string
	UsedDevPepper       bool
	PublicBaseURL       string
	SeedDummyData       bool
	SaveBlockXXTEAKey   string
	RateLimitRPS        float64
	RateLimitBurst      int
	NebulaEnforceAuth   bool
	NebulaSigningKey    string
	NebulaSigningSecret string
	CleanupInterval     time.Duration
	MessageRetention    time.Duration
}

// Load reads .env if present (ignoring missing file) and validates environment settings.
func Load() (Config, error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("load .env: %w", err)
	}

	appEnv := strings.ToLower(getEnvOrDefault("APP_ENV", "development"))

	port, err := parsePositiveInt("SERVER_PORT", 8080)
	if err != nil {
		return Config{}, err
	}

	maxBodyBytes, err := parsePositiveInt64("MAX_BODY_BYTES", 1048576)
	if err != nil {
		return Config{}, err
	}

	sessionTTLHours, err := parsePositiveInt("SESSION_TTL_HOURS", 168)
	if err != nil {
		return Config{}, err
	}

	captureMode, err := parseBool("CAPTURE_MODE", false)
	if err != nil {
		return Config{}, err
	}

	seedDummyData, err := parseBool("SEED_DUMMY_DATA", true)
	if err != nil {
		return Config{}, err
	}

	rateLimitRPS, err := parseNonNegativeFloat("RATE_LIMIT_RPS", 60)
	if err != nil {
		return Config{}, err
	}

	rateLimitBurst, err := parsePositiveInt("RATE_LIMIT_BURST", 120)
	if err != nil {
		return Config{}, err
	}

	nebulaEnforceAuth, err := parseBool("NEBULA_ENFORCE_AUTH", true)
	if err != nil {
		return Config{}, err
	}

	cleanupMinutes, err := parseNonNegativeInt("CLEANUP_INTERVAL_MINUTES", 60)
	if err != nil {
		return Config{}, err
	}

	messageRetentionDays, err := parsePositiveInt("MESSAGE_RETENTION_DAYS", 30)
	if err != nil {
		return Config{}, err
	}

	logLevel, err := parseLogLevel(getEnvOrDefault("LOG_LEVEL", "info"))
	if err != nil {
		return Config{}, err
	}

	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		return Config{}, errors.New("DATABASE_URL is required")
	}

	pepper := strings.TrimSpace(os.Getenv("DEVICE_HASH_PEPPER"))
	usedDevPepper := false
	if pepper == "" {
		if appEnv == "development" {
			pepper = defaultDevPepper
			usedDevPepper = true
		} else {
			return Config{}, errors.New("DEVICE_HASH_PEPPER is required outside development")
		}
	}

	if appEnv == "production" {
		if pepper == defaultDevPepper || pepper == placeholderPepper || len(pepper) < 16 {
			return Config{}, errors.New("DEVICE_HASH_PEPPER must be a strong non-default secret in production")
		}
		if strings.Contains(databaseURL, ":changeme@") {
			return Config{}, errors.New("DATABASE_URL must not use default password 'changeme' in production")
		}
	}

	xxteaKey := strings.TrimSpace(os.Getenv("SAVE_BLOCK_XXTEA_KEY"))
	if xxteaKey != "" {
		decoded, err := hex.DecodeString(xxteaKey)
		if err != nil || len(decoded) != 16 {
			return Config{}, errors.New("SAVE_BLOCK_XXTEA_KEY must be 32 valid hex characters")
		}
	}

	nebulaSigningKey := strings.TrimSpace(os.Getenv("NEBULA_SIGNING_KEY"))
	nebulaSigningSecret := strings.TrimSpace(os.Getenv("NEBULA_SIGNING_SECRET"))
	if (nebulaSigningKey == "") != (nebulaSigningSecret == "") {
		return Config{}, errors.New("NEBULA_SIGNING_KEY and NEBULA_SIGNING_SECRET must both be set or both empty")
	}

	publicBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")), "/")

	return Config{
		ServerHost:          getEnvOrDefault("SERVER_HOST", "127.0.0.1"),
		ServerPort:          port,
		AppEnv:              appEnv,
		LogLevel:            logLevel,
		MaxBodyBytes:        maxBodyBytes,
		DatabaseURL:         databaseURL,
		SessionTTL:          time.Duration(sessionTTLHours) * time.Hour,
		DeviceHashPepper:    pepper,
		ConfigDir:           getEnvOrDefault("CONFIG_DIR", "./configs/examples"),
		AssetsDir:           getEnvOrDefault("ASSETS_DIR", "./configs/assets"),
		CaptureMode:         captureMode,
		CaptureDir:          getEnvOrDefault("CAPTURE_DIR", "./logs/captures"),
		UsedDevPepper:       usedDevPepper,
		PublicBaseURL:       publicBaseURL,
		SeedDummyData:       seedDummyData,
		SaveBlockXXTEAKey:   xxteaKey,
		RateLimitRPS:        rateLimitRPS,
		RateLimitBurst:      rateLimitBurst,
		NebulaEnforceAuth:   nebulaEnforceAuth,
		NebulaSigningKey:    nebulaSigningKey,
		NebulaSigningSecret: nebulaSigningSecret,
		CleanupInterval:     time.Duration(cleanupMinutes) * time.Minute,
		MessageRetention:    time.Duration(messageRetentionDays) * 24 * time.Hour,
	}, nil
}

// Address returns the host:port listen address.
func (c Config) Address() string {
	return fmt.Sprintf("%s:%d", c.ServerHost, c.ServerPort)
}

func getEnvOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func parsePositiveInt(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return v, nil
}

func parseNonNegativeInt(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer", key)
	}
	return v, nil
}

func parsePositiveInt64(key string, fallback int64) (int64, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return v, nil
}

func parseNonNegativeFloat(key string, fallback float64) (float64, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("%s must be a non-negative number", key)
	}
	return v, nil
}

func parseBool(key string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean", key)
	}
	return v, nil
}

func parseLogLevel(raw string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info", "":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid LOG_LEVEL %q", raw)
	}
}
