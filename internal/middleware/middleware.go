// Package middleware provides reusable Gin middleware focused on security and
// observability: request IDs, structured logging, security headers, body-size
// limits, per-request timeouts, per-client rate limiting, and optional API-key
// auth.
package middleware

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/cudneys/weather-api/internal/models"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis_rate/v10"
	"github.com/redis/go-redis/v9"
)

// RequestIDHeader is the header used to surface/propagate a request identifier.
const RequestIDHeader = "X-Request-ID"

const requestIDKey = "request_id"

// RequestID assigns a unique ID to every request (honoring an inbound
// X-Request-ID if the client supplies a short, sane one) and echoes it back.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(RequestIDHeader)
		if id == "" || len(id) > 64 || !isPrintableASCII(id) {
			id = newID()
		}
		c.Set(requestIDKey, id)
		c.Writer.Header().Set(RequestIDHeader, id)
		c.Next()
	}
}

// GetRequestID returns the request ID stored by the RequestID middleware.
func GetRequestID(c *gin.Context) string {
	if v, ok := c.Get(requestIDKey); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func newID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "0000000000000000"
	}
	return hex.EncodeToString(b)
}

func isPrintableASCII(s string) bool {
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	return true
}

// Logger emits one structured log line per request via slog.
func Logger(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		path := c.Request.URL.Path
		raw := c.Request.URL.RawQuery

		c.Next()

		attrs := []any{
			"request_id", GetRequestID(c),
			"method", c.Request.Method,
			"path", path,
			"status", c.Writer.Status(),
			"bytes", c.Writer.Size(),
			"duration_ms", time.Since(start).Milliseconds(),
			"client_ip", c.ClientIP(),
		}
		if raw != "" {
			attrs = append(attrs, "query", raw)
		}
		if len(c.Errors) > 0 {
			attrs = append(attrs, "errors", c.Errors.String())
		}

		switch {
		case c.Writer.Status() >= 500:
			log.Error("request", attrs...)
		case c.Writer.Status() >= 400:
			log.Warn("request", attrs...)
		default:
			log.Info("request", attrs...)
		}
	}
}

// SecurityHeaders sets conservative response headers to harden the API surface.
func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		// A strict CSP is safe for a JSON API; the Swagger UI route relaxes it.
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		c.Next()
	}
}

// MaxBodyBytes rejects oversized request bodies before they are read.
func MaxBodyBytes(limit int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		c.Next()
	}
}

// Timeout bounds the lifetime of each request's context so a slow query cannot
// pin a connection indefinitely.
func Timeout(d time.Duration) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), d)
		defer cancel()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// CORS applies a minimal, allow-list-based CORS policy for browser callers
// (e.g. the Swagger UI hitting the API from another origin).
func CORS(allowed []string) gin.HandlerFunc {
	allowAll := false
	set := make(map[string]struct{}, len(allowed))
	for _, o := range allowed {
		if o == "*" {
			allowAll = true
		}
		set[o] = struct{}{}
	}
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" {
			if allowAll {
				c.Writer.Header().Set("Access-Control-Allow-Origin", "*")
			} else if _, ok := set[origin]; ok {
				c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
				c.Writer.Header().Add("Vary", "Origin")
			}
		}
		c.Writer.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
		c.Writer.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-API-Key, X-Request-ID")
		c.Writer.Header().Set("Access-Control-Max-Age", "600")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

// APIKey enforces a shared-secret header when a key is configured. Comparison is
// constant-time to avoid leaking the key via timing. An empty configured key
// disables the check entirely.
func APIKey(expected string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if expected == "" {
			c.Next()
			return
		}
		provided := c.GetHeader("X-API-Key")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			AbortError(c, http.StatusUnauthorized, "unauthorized", "valid X-API-Key header required")
			return
		}
		c.Next()
	}
}

// RateLimitOptions configures the distributed rate limiter.
type RateLimitOptions struct {
	// RPS is the sustained number of requests permitted per second per client.
	RPS int
	// Burst is the maximum number of requests allowed to arrive at once.
	Burst int
	// KeyPrefix namespaces this service's keys within the shared Redis instance.
	KeyPrefix string
	// FailOpen allows requests through when Redis is unreachable (true) instead
	// of rejecting them with 503 (false).
	FailOpen bool
}

// RateLimiter builds per-client rate-limiting middleware backed by Redis. State
// lives entirely in Redis (a GCRA token bucket evaluated by an atomic Lua
// script), so every replica in a horizontally-scaled deployment enforces one
// shared limit per client IP rather than a separate per-instance limit.
func RateLimiter(rdb *redis.Client, opts RateLimitOptions, log *slog.Logger) gin.HandlerFunc {
	limiter := redis_rate.NewLimiter(rdb)
	limit := redis_rate.Limit{
		Rate:   opts.RPS,
		Burst:  opts.Burst,
		Period: time.Second,
	}
	prefix := opts.KeyPrefix
	if prefix == "" {
		prefix = "rl"
	}

	return func(c *gin.Context) {
		key := prefix + ":" + clientKey(c)

		res, err := limiter.Allow(c.Request.Context(), key, limit)
		if err != nil {
			// Redis is unavailable. Fail open or closed per configuration so a
			// cache outage degrades gracefully instead of taking down the API.
			if opts.FailOpen {
				log.Warn("rate limiter unavailable; failing open", "err", err, "request_id", GetRequestID(c))
				c.Next()
				return
			}
			log.Error("rate limiter unavailable; failing closed", "err", err, "request_id", GetRequestID(c))
			AbortError(c, http.StatusServiceUnavailable, "rate limiter unavailable", "could not evaluate rate limit")
			return
		}

		// Advertise limit state via the IETF draft RateLimit-* headers.
		h := c.Writer.Header()
		h.Set("RateLimit-Limit", strconv.Itoa(opts.Burst))
		h.Set("RateLimit-Remaining", strconv.Itoa(res.Remaining))
		h.Set("RateLimit-Reset", strconv.Itoa(int(math.Ceil(res.ResetAfter.Seconds()))))

		if res.Allowed <= 0 {
			retry := int(math.Ceil(res.RetryAfter.Seconds()))
			if retry < 1 {
				retry = 1
			}
			h.Set("Retry-After", strconv.Itoa(retry))
			AbortError(c, http.StatusTooManyRequests, "rate limited", "too many requests; slow down")
			return
		}

		c.Next()
	}
}

func clientKey(c *gin.Context) string {
	ip := c.ClientIP()
	if host, _, err := net.SplitHostPort(ip); err == nil {
		return host
	}
	return ip
}

// AbortError writes a uniform JSON error envelope and stops the handler chain.
func AbortError(c *gin.Context, status int, msg, detail string) {
	c.AbortWithStatusJSON(status, models.ErrorResponse{
		Error:     msg,
		Detail:    detail,
		RequestID: GetRequestID(c),
	})
}
