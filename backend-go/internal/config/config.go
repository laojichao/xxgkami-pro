package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config holds all runtime configuration, loaded from environment variables.
// Database DSN and the JWT secret intentionally have no defaults and must be
// supplied by the operator (or by the install wizard).
type Config struct {
	Port               string
	ContextPath        string
	DBDriver           string // mysql | sqlite
	DBDSN              string
	JWTSecret          string
	LegacyCardSalt     string
	JWTIssuer          string
	AccessTTLMin       int
	RefreshTTLMin      int
	UploadDir          string
	BackupDir          string
	LogDir             string
	KeyDir             string
	SiteURL            string
	CORSOrigins        []string
	RedisAddr          string
	RedisPassword      string
	RedisDB            int
	RunMigrations      bool
	Seed               bool
	SeedAdminPassword  string
	SeedAdminUsername  string
	GinMode            string
	TrustedProxies     []string
	ReadTimeoutSec     int
	WriteTimeoutSec    int
	IdleTimeoutSec     int
	MaxHeaderBytes     int
	MaxBodyBytes       int64
	UploadMaxBodyBytes int64
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return v
	}
	return def
}

func envInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func envInt64(key string, def int64) int64 {
	if v, ok := os.LookupEnv(key); ok {
		if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			return n
		}
	}
	return def
}

func splitCSV(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func envBool(key string, def bool) bool {
	if v, ok := os.LookupEnv(key); ok {
		b, err := strconv.ParseBool(strings.TrimSpace(v))
		if err == nil {
			return b
		}
	}
	return def
}

func Load() *Config {
	loadDotEnv()
	return &Config{
		Port:               env("PORT", "8080"),
		ContextPath:        env("CONTEXT_PATH", "/api"),
		DBDriver:           env("DB_DRIVER", "mysql"),
		DBDSN:              env("DB_DSN", ""),
		JWTSecret:          env("JWT_SECRET", ""),
		LegacyCardSalt:     env("LEGACY_CARD_SALT", "xiaoxiaoguai_card_system_2024"),
		JWTIssuer:          env("JWT_ISSUER", "xxgkami"),
		AccessTTLMin:       envInt("ACCESS_TTL_MIN", 60),
		RefreshTTLMin:      envInt("REFRESH_TTL_MIN", 7*24*60),
		UploadDir:          env("UPLOAD_DIR", "uploads"),
		BackupDir:          env("BACKUP_DIR", "backups"),
		LogDir:             env("LOG_DIR", "logs"),
		KeyDir:             env("KEY_DIR", "keys"),
		SiteURL:            env("SITE_URL", "http://localhost:5173"),
		CORSOrigins:        strings.Split(env("CORS_ORIGINS", "http://localhost:5173,http://127.0.0.1:5173"), ","),
		RedisAddr:          env("REDIS_ADDR", ""),
		RedisPassword:      env("REDIS_PASSWORD", ""),
		RedisDB:            envInt("REDIS_DB", 0),
		RunMigrations:      envBool("RUN_MIGRATIONS", true),
		Seed:               envBool("SEED", false),
		SeedAdminPassword:  env("SEED_ADMIN_PASSWORD", ""),
		SeedAdminUsername:  env("SEED_ADMIN_USERNAME", "admin"),
		GinMode:            env("GIN_MODE", "release"),
		TrustedProxies:     splitCSV(env("TRUSTED_PROXIES", "")),
		ReadTimeoutSec:     envInt("HTTP_READ_TIMEOUT_SEC", 60),
		WriteTimeoutSec:    envInt("HTTP_WRITE_TIMEOUT_SEC", 120),
		IdleTimeoutSec:     envInt("HTTP_IDLE_TIMEOUT_SEC", 60),
		MaxHeaderBytes:     envInt("HTTP_MAX_HEADER_BYTES", 1<<20),
		MaxBodyBytes:       envInt64("HTTP_MAX_BODY_BYTES", 2<<20),
		UploadMaxBodyBytes: envInt64("UPLOAD_MAX_BODY_BYTES", 32<<20),
	}
}

// MinJWTSecretLength is the minimum accepted HS256 key length. Secrets shorter
// than this are rejected at server startup; there is deliberately no default.
const MinJWTSecretLength = 32

// ValidateJWTSecret fails closed when the operator has not supplied a strong
// JWT signing key. Known placeholders from older releases are rejected too so
// an upgrade cannot silently keep a publicly known secret.
func ValidateJWTSecret(secret string) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return fmt.Errorf("JWT_SECRET is required")
	}
	if len(secret) < MinJWTSecretLength {
		return fmt.Errorf("JWT_SECRET must be at least %d characters", MinJWTSecretLength)
	}
	switch secret {
	case "xxg_kami_secure_access_token_secret_key_2025_must_be_long_enough",
		"change_me_to_a_long_random_secret",
		"REPLACE_WITH_A_LONG_RANDOM_SECRET_AT_LEAST_32_CHARS":
		return fmt.Errorf("JWT_SECRET still uses a publicly known default secret")
	}
	return nil
}

// loadDotEnv reads a local .env file written by `cmd/install` (or Docker
// users) without requiring any third-party dependency. Existing environment
// variables always take precedence over file values.
func loadDotEnv() {
	for _, path := range []string{".env", "../.env"} {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line = strings.TrimPrefix(line, "export ")
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			key = strings.TrimSpace(key)
			value = strings.TrimSpace(value)
			value = strings.Trim(value, `"'`)
			if key == "" {
				continue
			}
			if _, exists := os.LookupEnv(key); !exists {
				_ = os.Setenv(key, value)
			}
		}
		_ = f.Close()
		return
	}
}
