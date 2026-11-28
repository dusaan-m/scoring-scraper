package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Config contains application settings loaded from the process environment.
type Config struct {
	AppEnv                  string
	Port                    int
	BaseURL                 string
	TrustProxy              bool
	SessionSecret           string
	SessionSecretGenerated  bool
	LogLevel                string
	LogFormat               string
	DataDir                 string
	DBPath                  string
	ScoringBaseURL          string
	ScoringInsecureTLS      bool
	ScraperWorkersPerJob    int
	ScraperMaxGlobalWorkers int
	CacheFinancialsTTLHours int
	CacheOwnershipTTLHours  int
	RetentionDays           int
	SMTPHost                string
	SMTPPort                int
	SMTPUser                string
	SMTPPass                string
	SMTPFrom                string
	SMTPTLS                 bool
	CloudflareTunnelToken   string
}

// Load reads configuration from environment variables and validates it.
func Load() (Config, error) {
	appEnv := envDefault("APP_ENV", "development")
	logFormatDefault := "text"
	if strings.EqualFold(appEnv, "production") {
		logFormatDefault = "json"
	}

	cfg := Config{
		AppEnv:                  appEnv,
		BaseURL:                 envDefault("BASE_URL", "https://scoring.milivojevic.tech"),
		SessionSecret:           os.Getenv("SESSION_SECRET"),
		LogLevel:                strings.ToLower(envDefault("LOG_LEVEL", "info")),
		LogFormat:               strings.ToLower(envDefault("LOG_FORMAT", logFormatDefault)),
		DataDir:                 envDefault("DATA_DIR", "data"),
		DBPath:                  envDefault("DB_PATH", "data/scoring.db"),
		ScoringBaseURL:          envDefault("SCORING_BASE_URL", "http://www.scoring.rs"),
		ScraperWorkersPerJob:    3,
		ScraperMaxGlobalWorkers: 12,
		CacheFinancialsTTLHours: 168,
		CacheOwnershipTTLHours:  168,
		RetentionDays:           30,
		SMTPPort:                587,
	}

	var err error
	if cfg.Port, err = envInt("PORT", 8080); err != nil {
		return Config{}, err
	}
	if cfg.TrustProxy, err = envBool("TRUST_PROXY", false); err != nil {
		return Config{}, err
	}
	if cfg.ScoringInsecureTLS, err = envBool("SCORING_INSECURE_TLS", false); err != nil {
		return Config{}, err
	}
	if cfg.ScraperWorkersPerJob, err = envInt("SCRAPER_WORKERS_PER_JOB", 3); err != nil {
		return Config{}, err
	}
	if cfg.ScraperMaxGlobalWorkers, err = envInt("SCRAPER_MAX_GLOBAL_WORKERS", 12); err != nil {
		return Config{}, err
	}
	if cfg.CacheFinancialsTTLHours, err = envInt("CACHE_FINANCIALS_TTL_HOURS", 168); err != nil {
		return Config{}, err
	}
	if cfg.CacheOwnershipTTLHours, err = envInt("CACHE_OWNERSHIP_TTL_HOURS", 168); err != nil {
		return Config{}, err
	}
	if cfg.RetentionDays, err = envInt("RETENTION_DAYS", 30); err != nil {
		return Config{}, err
	}
	if cfg.SMTPPort, err = envInt("SMTP_PORT", 587); err != nil {
		return Config{}, err
	}
	if cfg.SMTPTLS, err = envBool("SMTP_TLS", true); err != nil {
		return Config{}, err
	}

	cfg.SMTPHost = os.Getenv("SMTP_HOST")
	cfg.SMTPUser = os.Getenv("SMTP_USER")
	cfg.SMTPPass = os.Getenv("SMTP_PASS")
	cfg.SMTPFrom = os.Getenv("SMTP_FROM")
	cfg.CloudflareTunnelToken = os.Getenv("CLOUDFLARE_TUNNEL_TOKEN")

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate checks required settings. In development, it creates an ephemeral
// secret when none was configured; callers can log SessionSecretGenerated.
func (cfg *Config) Validate() error {
	if cfg == nil {
		return errors.New("config is nil")
	}

	cfg.AppEnv = strings.ToLower(strings.TrimSpace(cfg.AppEnv))
	if cfg.AppEnv == "" {
		cfg.AppEnv = "development"
	}
	cfg.LogLevel = strings.ToLower(strings.TrimSpace(cfg.LogLevel))
	if cfg.LogLevel == "" {
		cfg.LogLevel = "info"
	}
	cfg.LogFormat = strings.ToLower(strings.TrimSpace(cfg.LogFormat))
	if cfg.LogFormat == "" {
		if cfg.IsProduction() {
			cfg.LogFormat = "json"
		} else {
			cfg.LogFormat = "text"
		}
	}

	if cfg.AppEnv == "production" {
		if len(cfg.SessionSecret) < 32 {
			return errors.New("SESSION_SECRET must be at least 32 bytes in production")
		}
		cfg.SessionSecretGenerated = false
	} else if cfg.AppEnv == "development" && cfg.SessionSecret == "" {
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return fmt.Errorf("generate ephemeral SESSION_SECRET: %w", err)
		}
		cfg.SessionSecret = hex.EncodeToString(secret)
		cfg.SessionSecretGenerated = true
	}

	if _, err := parseLevel(cfg.LogLevel); err != nil {
		return err
	}
	if cfg.LogFormat != "text" && cfg.LogFormat != "json" {
		return fmt.Errorf("LOG_FORMAT must be text or json, got %q", cfg.LogFormat)
	}
	if err := validateURL("BASE_URL", cfg.BaseURL); err != nil {
		return err
	}
	if err := validateURL("SCORING_BASE_URL", cfg.ScoringBaseURL); err != nil {
		return err
	}
	return nil
}

// IsProduction reports whether the production environment is active.
func (cfg Config) IsProduction() bool {
	return strings.EqualFold(cfg.AppEnv, "production")
}

// TrustedOrigins returns the origin portion of BASE_URL for CSRF checks.
func (cfg Config) TrustedOrigins() []string {
	parsed, err := url.Parse(cfg.BaseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil
	}
	return []string{parsed.Scheme + "://" + parsed.Host}
}

// LogValue redacts credentials when a Config is passed to slog.
func (cfg Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("app_env", cfg.AppEnv),
		slog.Int("port", cfg.Port),
		slog.String("base_url", cfg.BaseURL),
		slog.Bool("trust_proxy", cfg.TrustProxy),
		slog.String("session_secret", "[REDACTED]"),
		slog.Bool("session_secret_generated", cfg.SessionSecretGenerated),
		slog.String("log_level", cfg.LogLevel),
		slog.String("log_format", cfg.LogFormat),
		slog.String("data_dir", cfg.DataDir),
		slog.String("db_path", cfg.DBPath),
		slog.String("scoring_base_url", cfg.ScoringBaseURL),
		slog.Bool("scoring_insecure_tls", cfg.ScoringInsecureTLS),
		slog.Int("scraper_workers_per_job", cfg.ScraperWorkersPerJob),
		slog.Int("scraper_max_global_workers", cfg.ScraperMaxGlobalWorkers),
		slog.Int("cache_financials_ttl_hours", cfg.CacheFinancialsTTLHours),
		slog.Int("cache_ownership_ttl_hours", cfg.CacheOwnershipTTLHours),
		slog.Int("retention_days", cfg.RetentionDays),
		slog.String("smtp_host", cfg.SMTPHost),
		slog.Int("smtp_port", cfg.SMTPPort),
		slog.String("smtp_user", cfg.SMTPUser),
		slog.String("smtp_pass", "[REDACTED]"),
		slog.String("smtp_from", cfg.SMTPFrom),
		slog.Bool("smtp_tls", cfg.SMTPTLS),
		slog.String("cloudflare_tunnel_token", "[REDACTED]"),
	)
}

// NewLogger creates a slog logger using the configured level and format.
func NewLogger(cfg Config) *slog.Logger {
	level, err := parseLevel(cfg.LogLevel)
	if err != nil {
		level = slog.LevelInfo
	}
	options := &slog.HandlerOptions{Level: level}
	var handler slog.Handler
	if strings.EqualFold(cfg.LogFormat, "json") {
		handler = slog.NewJSONHandler(os.Stderr, options)
	} else {
		handler = slog.NewTextHandler(os.Stderr, options)
	}
	return slog.New(handler)
}

func envDefault(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok && value != "" {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) (int, error) {
	value, ok := os.LookupEnv(key)
	if !ok || value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return parsed, nil
}

func envBool(key string, fallback bool) (bool, error) {
	value, ok := os.LookupEnv(key)
	if !ok || value == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean: %w", key, err)
	}
	return parsed, nil
}

func parseLevel(value string) (slog.Level, error) {
	switch strings.ToLower(value) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("LOG_LEVEL must be debug, info, warn, or error, got %q", value)
	}
}

func validateURL(name, value string) error {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return fmt.Errorf("%s must be an absolute URL", name)
	}
	return nil
}
