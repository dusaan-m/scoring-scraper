package config

import (
	"bytes"
	"encoding/hex"
	"log/slog"
	"strings"
	"testing"
)

var configEnvironment = []string{
	"APP_ENV", "PORT", "BASE_URL", "TRUST_PROXY", "SESSION_SECRET", "LOG_LEVEL",
	"LOG_FORMAT", "DATA_DIR", "DB_PATH", "SCORING_BASE_URL", "SCORING_INSECURE_TLS",
	"SCRAPER_WORKERS_PER_JOB", "SCRAPER_MAX_GLOBAL_WORKERS", "CACHE_FINANCIALS_TTL_HOURS",
	"CACHE_OWNERSHIP_TTL_HOURS", "RETENTION_DAYS", "SMTP_HOST", "SMTP_PORT", "SMTP_USER",
	"SMTP_PASS", "SMTP_FROM", "SMTP_TLS", "CLOUDFLARE_TUNNEL_TOKEN",
}

func isolateEnvironment(t *testing.T) {
	t.Helper()
	for _, key := range configEnvironment {
		t.Setenv(key, "")
	}
}

func TestLoadDefaults(t *testing.T) {
	isolateEnvironment(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.AppEnv != "development" || cfg.Port != 8080 {
		t.Errorf("app defaults = %q:%d, want development:8080", cfg.AppEnv, cfg.Port)
	}
	if cfg.BaseURL != "https://scoring.milivojevic.tech" || cfg.DataDir != "data" || cfg.DBPath != "data/scoring.db" {
		t.Errorf("unexpected URL/storage defaults: %+v", cfg)
	}
	if cfg.ScoringBaseURL != "http://www.scoring.rs" || cfg.ScraperWorkersPerJob != 3 || cfg.ScraperMaxGlobalWorkers != 12 {
		t.Errorf("unexpected scraper defaults: %+v", cfg)
	}
	if cfg.CacheFinancialsTTLHours != 168 || cfg.CacheOwnershipTTLHours != 168 || cfg.RetentionDays != 30 {
		t.Errorf("unexpected cache/retention defaults: %+v", cfg)
	}
	if cfg.LogLevel != "info" || cfg.LogFormat != "text" {
		t.Errorf("logging defaults = %s/%s, want info/text", cfg.LogLevel, cfg.LogFormat)
	}
	if !cfg.SessionSecretGenerated || len(cfg.SessionSecret) != 64 {
		t.Fatal("Load() should generate a 32-byte ephemeral development secret")
	}
	if _, err := hex.DecodeString(cfg.SessionSecret); err != nil {
		t.Fatalf("generated secret is not hex: %v", err)
	}
}

func TestLoadEnvironmentOverrides(t *testing.T) {
	isolateEnvironment(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("SESSION_SECRET", strings.Repeat("x", 32))
	t.Setenv("PORT", "9090")
	t.Setenv("BASE_URL", "https://example.test/app")
	t.Setenv("TRUST_PROXY", "true")
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("DATA_DIR", "/srv/data")
	t.Setenv("DB_PATH", "/srv/data/app.db")
	t.Setenv("SCORING_BASE_URL", "https://scoring.example.test")
	t.Setenv("SCORING_INSECURE_TLS", "true")
	t.Setenv("SCRAPER_WORKERS_PER_JOB", "5")
	t.Setenv("SCRAPER_MAX_GLOBAL_WORKERS", "20")
	t.Setenv("CACHE_FINANCIALS_TTL_HOURS", "24")
	t.Setenv("CACHE_OWNERSHIP_TTL_HOURS", "48")
	t.Setenv("RETENTION_DAYS", "14")
	t.Setenv("SMTP_HOST", "mail.example.test")
	t.Setenv("SMTP_PORT", "2525")
	t.Setenv("SMTP_USER", "mailer")
	t.Setenv("SMTP_PASS", "smtp-sensitive")
	t.Setenv("SMTP_FROM", "noreply@example.test")
	t.Setenv("SMTP_TLS", "false")
	t.Setenv("CLOUDFLARE_TUNNEL_TOKEN", "tunnel-sensitive")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Port != 9090 || !cfg.TrustProxy || cfg.LogLevel != "debug" || cfg.LogFormat != "json" {
		t.Errorf("unexpected application overrides: %+v", cfg)
	}
	if cfg.ScraperWorkersPerJob != 5 || cfg.ScraperMaxGlobalWorkers != 20 || cfg.RetentionDays != 14 {
		t.Errorf("unexpected numeric overrides: %+v", cfg)
	}
	if cfg.SMTPHost != "mail.example.test" || cfg.SMTPPort != 2525 || cfg.SMTPUser != "mailer" ||
		cfg.SMTPPass != "smtp-sensitive" || cfg.SMTPFrom != "noreply@example.test" || cfg.SMTPTLS {
		t.Errorf("unexpected SMTP overrides: %+v", cfg)
	}
	if cfg.CloudflareTunnelToken != "tunnel-sensitive" || !cfg.ScoringInsecureTLS {
		t.Errorf("unexpected security/remote overrides: %+v", cfg)
	}
	if origins := cfg.TrustedOrigins(); len(origins) != 1 || origins[0] != "https://example.test" {
		t.Errorf("TrustedOrigins() = %v, want [https://example.test]", origins)
	}
	if !cfg.IsProduction() {
		t.Error("IsProduction() = false, want true")
	}
}

func TestProductionRejectsMissingOrWeakSecret(t *testing.T) {
	for _, secret := range []string{"", strings.Repeat("x", 31)} {
		cfg := validTestConfig()
		cfg.AppEnv = "production"
		cfg.SessionSecret = secret
		if err := cfg.Validate(); err == nil {
			t.Errorf("Validate() accepted production secret of length %d", len(secret))
		}
	}
}

func TestDevelopmentGeneratesEphemeralSecret(t *testing.T) {
	cfg := validTestConfig()
	cfg.SessionSecret = ""
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if !cfg.SessionSecretGenerated || len(cfg.SessionSecret) != 64 {
		t.Fatalf("generated secret not marked or wrong size: generated=%t length=%d", cfg.SessionSecretGenerated, len(cfg.SessionSecret))
	}
}

func TestNewLoggerAndConfigSecretRedaction(t *testing.T) {
	cfg := validTestConfig()
	cfg.SessionSecret = "session-sensitive"
	cfg.SMTPPass = "smtp-sensitive"
	cfg.CloudflareTunnelToken = "tunnel-sensitive"

	if logger := NewLogger(cfg); logger == nil {
		t.Fatal("NewLogger() returned nil")
	}
	var output bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&output, nil))
	logger.Info("configuration", "config", cfg)
	for _, secret := range []string{cfg.SessionSecret, cfg.SMTPPass, cfg.CloudflareTunnelToken} {
		if strings.Contains(output.String(), secret) {
			t.Errorf("slog output exposed secret %q: %s", secret, output.String())
		}
	}
	if !strings.Contains(output.String(), "[REDACTED]") {
		t.Errorf("slog output did not include redaction markers: %s", output.String())
	}
}

func validTestConfig() Config {
	return Config{
		AppEnv:         "development",
		BaseURL:        "https://scoring.milivojevic.tech",
		LogLevel:       "info",
		LogFormat:      "text",
		ScoringBaseURL: "http://www.scoring.rs",
	}
}
