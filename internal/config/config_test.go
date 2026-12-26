package config

import (
	"testing"
	"time"
)

func TestLoadDefaultsAndValidation(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://soapbox:secret@127.0.0.1:5432/soapbox?sslmode=disable")
	t.Setenv("APP_ENV", "development")
	t.Setenv("DEVICE_HASH_PEPPER", "")
	t.Setenv("PUBLIC_BASE_URL", "https://abgo.example.com/")
	t.Setenv("SAVE_BLOCK_XXTEA_KEY", "")
	t.Setenv("SEED_DUMMY_DATA", "")
	t.Setenv("RATE_LIMIT_RPS", "")
	t.Setenv("RATE_LIMIT_BURST", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load development defaults failed: %v", err)
	}
	if !cfg.UsedDevPepper || !cfg.SeedDummyData {
		t.Fatalf("expected UsedDevPepper=true and SeedDummyData=true, got %+v", cfg)
	}
	if cfg.PublicBaseURL != "https://abgo.example.com" {
		t.Fatalf("expected trimmed PublicBaseURL, got %q", cfg.PublicBaseURL)
	}
	if cfg.RateLimitRPS != 60 || cfg.RateLimitBurst != 120 {
		t.Fatalf("unexpected rate limit defaults: rps=%v burst=%d", cfg.RateLimitRPS, cfg.RateLimitBurst)
	}
	if !cfg.NebulaEnforceAuth || cfg.CleanupInterval != 60*time.Minute || cfg.MessageRetention != 30*24*time.Hour {
		t.Fatalf("unexpected advanced defaults: enforce=%v cleanup=%v retention=%v", cfg.NebulaEnforceAuth, cfg.CleanupInterval, cfg.MessageRetention)
	}

	t.Setenv("CLEANUP_INTERVAL_MINUTES", "0")
	t.Setenv("NEBULA_SIGNING_KEY", "test-key")
	t.Setenv("NEBULA_SIGNING_SECRET", "")
	if _, err := Load(); err == nil {
		t.Fatalf("expected mismatched NEBULA_SIGNING_KEY/SECRET to fail")
	}

	t.Setenv("NEBULA_SIGNING_SECRET", "test-secret")
	cfg2, err := Load()
	if err != nil {
		t.Fatalf("expected valid signing config to pass, got %v", err)
	}
	if cfg2.CleanupInterval != 0 || cfg2.NebulaSigningKey != "test-key" || cfg2.NebulaSigningSecret != "test-secret" {
		t.Fatalf("unexpected config2 values: %+v", cfg2)
	}
}

func TestLoadProductionRejectsPlaceholders(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("DATABASE_URL", "postgres://soapbox:strongpass@db:5432/soapbox?sslmode=disable")
	t.Setenv("DEVICE_HASH_PEPPER", placeholderPepper)
	if _, err := Load(); err == nil {
		t.Fatalf("expected placeholder pepper to fail in production")
	}

	t.Setenv("DEVICE_HASH_PEPPER", "a-strong-random-production-pepper-32bytes")
	t.Setenv("DATABASE_URL", "postgres://soapbox:changeme@db:5432/soapbox?sslmode=disable")
	if _, err := Load(); err == nil {
		t.Fatalf("expected default :changeme@ DB password to fail in production")
	}

	t.Setenv("DATABASE_URL", "postgres://soapbox:strongpass@db:5432/soapbox?sslmode=disable")
	t.Setenv("SAVE_BLOCK_XXTEA_KEY", "not-hex")
	if _, err := Load(); err == nil {
		t.Fatalf("expected invalid SAVE_BLOCK_XXTEA_KEY to fail")
	}

	t.Setenv("SAVE_BLOCK_XXTEA_KEY", "0102030405060708090a0b0c0d0e0f10")
	if _, err := Load(); err != nil {
		t.Fatalf("expected valid production config to pass, got %v", err)
	}
}
