// Package handlers implements the HTTP endpoints for the weather API. Every
// value that reaches a SQL statement is bound as a query parameter ($1, $2, ...)
// and is additionally range/format checked here, so untrusted text can never be
// interpreted as SQL.
package handlers

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cudneys/weather-api/internal/config"
	"github.com/cudneys/weather-api/internal/middleware"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Handler bundles the dependencies shared by all endpoints.
type Handler struct {
	pool *pgxpool.Pool
	cfg  *config.Config
}

// New creates a Handler.
func New(pool *pgxpool.Pool, cfg *config.Config) *Handler {
	return &Handler{pool: pool, cfg: cfg}
}

// fail writes a uniform JSON error envelope.
func fail(c *gin.Context, status int, msg, detail string) {
	middleware.AbortError(c, status, msg, detail)
}

// parsePositiveInt64 validates that a string is a base-10 positive integer and
// returns it. Used for path/query identifiers such as station_id.
func parsePositiveInt64(s string) (int64, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// parseLimitOffset reads and clamps pagination parameters.
func (h *Handler) parseLimitOffset(c *gin.Context) (limit, offset int, ok bool) {
	limit = h.cfg.DefaultLimit
	offset = 0

	if v := strings.TrimSpace(c.Query("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			fail(c, http.StatusBadRequest, "invalid request", "limit must be a positive integer")
			return 0, 0, false
		}
		if n > h.cfg.MaxLimit {
			n = h.cfg.MaxLimit
		}
		limit = n
	}

	if v := strings.TrimSpace(c.Query("offset")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			fail(c, http.StatusBadRequest, "invalid request", "offset must be a non-negative integer")
			return 0, 0, false
		}
		offset = n
	}

	return limit, offset, true
}

// parseOrder validates the sort direction against a fixed allow list, so the
// value can be safely concatenated into the ORDER BY clause.
func parseOrder(c *gin.Context) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(c.DefaultQuery("order", "desc"))) {
	case "", "desc":
		return "DESC", true
	case "asc":
		return "ASC", true
	default:
		fail(c, http.StatusBadRequest, "invalid request", "order must be 'asc' or 'desc'")
		return "", false
	}
}

// timeWindow is the resolved [From, To] interval for an observation query.
type timeWindow struct {
	From time.Time
	To   time.Time
}

// resolveTimeWindow interprets the from/to/lookback query parameters into a
// concrete, validated time window. Supported combinations:
//
//	from + to        -> explicit interval
//	to + lookback    -> [to-lookback, to]
//	from + lookback  -> [from, from+lookback]
//	lookback only    -> [now-lookback, now]
//	(none)           -> [now-1h, now] default
//
// Timestamps must be RFC3339. lookback must be a Go duration (e.g. "24h",
// "90m", "7d" is not native—use hours). The window is rejected if inverted or
// wider than the configured maximum.
func (h *Handler) resolveTimeWindow(c *gin.Context) (timeWindow, bool) {
	now := time.Now().UTC()

	fromStr := strings.TrimSpace(c.Query("from"))
	toStr := strings.TrimSpace(c.Query("to"))
	lookbackStr := strings.TrimSpace(c.Query("lookback"))

	var from, to time.Time
	var haveFrom, haveTo bool

	if fromStr != "" {
		t, err := parseRFC3339(fromStr)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid request", "from must be an RFC3339 timestamp (e.g. 2026-06-29T00:00:00Z)")
			return timeWindow{}, false
		}
		from, haveFrom = t, true
	}
	if toStr != "" {
		t, err := parseRFC3339(toStr)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid request", "to must be an RFC3339 timestamp (e.g. 2026-06-29T00:00:00Z)")
			return timeWindow{}, false
		}
		to, haveTo = t, true
	}

	var lookback time.Duration
	var haveLookback bool
	if lookbackStr != "" {
		d, err := time.ParseDuration(lookbackStr)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid request", "lookback must be a duration such as 24h, 90m, or 1h30m")
			return timeWindow{}, false
		}
		if d <= 0 {
			fail(c, http.StatusBadRequest, "invalid request", "lookback must be positive")
			return timeWindow{}, false
		}
		if d > h.cfg.MaxLookback {
			fail(c, http.StatusBadRequest, "invalid request", "lookback exceeds the maximum of "+h.cfg.MaxLookback.String())
			return timeWindow{}, false
		}
		lookback, haveLookback = d, true
	}

	switch {
	case haveFrom && haveTo:
		// explicit interval; lookback (if any) is ignored intentionally.
	case haveTo && haveLookback:
		from = to.Add(-lookback)
		haveFrom = true
	case haveFrom && haveLookback:
		to = from.Add(lookback)
		haveTo = true
	case haveLookback:
		to = now
		from = now.Add(-lookback)
		haveFrom, haveTo = true, true
	case haveFrom && !haveTo:
		to = now
		haveTo = true
	case !haveFrom && haveTo:
		fail(c, http.StatusBadRequest, "invalid request", "specify 'from' or 'lookback' alongside 'to'")
		return timeWindow{}, false
	default:
		// Nothing supplied: default to the last hour.
		to = now
		from = now.Add(-time.Hour)
	}

	from = from.UTC()
	to = to.UTC()

	if !from.Before(to) {
		fail(c, http.StatusBadRequest, "invalid request", "from must be strictly earlier than to")
		return timeWindow{}, false
	}
	if to.Sub(from) > h.cfg.MaxRange {
		fail(c, http.StatusBadRequest, "invalid request", "requested window exceeds the maximum of "+h.cfg.MaxRange.String())
		return timeWindow{}, false
	}

	return timeWindow{From: from, To: to}, true
}

// parseRFC3339 accepts both full RFC3339 and the date-only convenience form.
func parseRFC3339(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	// Convenience: bare date is treated as midnight UTC.
	return time.Parse("2006-01-02", s)
}
