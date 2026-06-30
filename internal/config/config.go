// Package config loads and validates runtime configuration from the environment.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds all tunable settings for the service. Everything is sourced from
// environment variables so that no secrets are ever baked into the binary.
type Config struct {
	// Database connection.
	DBUser     string
	DBPassword string
	DBHost     string
	DBPort     string
	DBName     string
	DBSSLMode  string

	// HTTP server.
	ListenAddr     string
	RequestTimeout time.Duration

	// Optional shared-secret auth. When non-empty, every /api request must
	// present a matching X-API-Key header.
	APIKey string

	// Query guard rails.
	MaxLookback  time.Duration // largest lookback window a caller may request
	MaxRange     time.Duration // largest from/to window a caller may request
	DefaultLimit int           // page size when the caller omits ?limit
	MaxLimit     int           // hard ceiling on page size

	// Redis — shared backing store for distributed rate limiting across
	// horizontally-scaled replicas.
	RedisAddr     string
	RedisUsername string
	RedisPassword string
	RedisDB       int
	RedisTLS      bool

	// Per-client rate limiting (token bucket, enforced in Redis).
	RateLimitRPS       int
	RateLimitBurst     int
	RateLimitKeyPrefix string
	// RateLimitFailOpen decides what happens when Redis is unreachable: when
	// true (default) requests are allowed through; when false they are rejected
	// with 503.
	RateLimitFailOpen bool

	// Maximum accepted request body size in bytes (defense against abuse).
	MaxBodyBytes int64

	// Comma-separated list of allowed CORS origins. "*" allows any origin.
	AllowedOrigins []string
}

// FromEnv builds a Config from environment variables, applying sensible
// defaults and failing fast if a required secret is missing.
func FromEnv() (*Config, error) {
	c := &Config{
		DBUser:     os.Getenv("DB_USER"),
		DBPassword: os.Getenv("DB_PASSWORD"),
		DBHost:     getEnv("DB_HOST", "localhost"),
		DBPort:     getEnv("DB_PORT", "5432"),
		DBName:     os.Getenv("DB_NAME"),
		DBSSLMode:  getEnv("DB_SSLMODE", "prefer"),

		ListenAddr:     getEnv("LISTEN_ADDR", ":8080"),
		RequestTimeout: getEnvDuration("REQUEST_TIMEOUT", 15*time.Second),

		APIKey: os.Getenv("API_KEY"),

		MaxLookback:  getEnvDuration("MAX_LOOKBACK", 366*24*time.Hour),
		MaxRange:     getEnvDuration("MAX_RANGE", 366*24*time.Hour),
		DefaultLimit: getEnvInt("DEFAULT_LIMIT", 500),
		MaxLimit:     getEnvInt("MAX_LIMIT", 5000),

		RedisAddr:     getEnv("REDIS_ADDR", "localhost:6379"),
		RedisUsername: os.Getenv("REDIS_USERNAME"),
		RedisPassword: os.Getenv("REDIS_PASSWORD"),
		RedisDB:       getEnvInt("REDIS_DB", 0),
		RedisTLS:      getEnvBool("REDIS_TLS", false),

		RateLimitRPS:       getEnvInt("RATE_LIMIT_RPS", 10),
		RateLimitBurst:     getEnvInt("RATE_LIMIT_BURST", 20),
		RateLimitKeyPrefix: getEnv("RATE_LIMIT_KEY_PREFIX", "weather-api:rl"),
		RateLimitFailOpen:  getEnvBool("RATE_LIMIT_FAIL_OPEN", true),

		MaxBodyBytes: int64(getEnvInt("MAX_BODY_BYTES", 1<<20)), // 1 MiB

		AllowedOrigins: splitAndTrim(getEnv("ALLOWED_ORIGINS", "*")),
	}

	var missing []string
	if c.DBUser == "" {
		missing = append(missing, "DB_USER")
	}
	if c.DBPassword == "" {
		missing = append(missing, "DB_PASSWORD")
	}
	if c.DBName == "" {
		missing = append(missing, "DB_NAME")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required environment variables: %s", strings.Join(missing, ", "))
	}

	if c.DefaultLimit > c.MaxLimit {
		c.DefaultLimit = c.MaxLimit
	}
	if c.RateLimitRPS < 1 {
		c.RateLimitRPS = 1
	}
	if c.RateLimitBurst < 1 {
		c.RateLimitBurst = c.RateLimitRPS
	}

	return c, nil
}

// DSN renders a libpq keyword/value connection string. Values are quoted and
// escaped so that exotic passwords (spaces, %, etc.) cannot corrupt the string.
func (c *Config) DSN() string {
	parts := []string{
		"host=" + quote(c.DBHost),
		"port=" + quote(c.DBPort),
		"user=" + quote(c.DBUser),
		"password=" + quote(c.DBPassword),
		"dbname=" + quote(c.DBName),
		"sslmode=" + quote(c.DBSSLMode),
	}
	return strings.Join(parts, " ")
}

// quote wraps a libpq DSN value in single quotes, escaping embedded quotes and
// backslashes per the keyword/value connection-string grammar.
func quote(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `'`, `\'`)
	return "'" + v + "'"
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getEnvInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func getEnvBool(key string, def bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return def
}

func getEnvDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

func splitAndTrim(v string) []string {
	raw := strings.Split(v, ",")
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
