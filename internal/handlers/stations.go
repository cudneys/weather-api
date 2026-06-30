package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/cudneys/weather-api/internal/models"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"
)

// ListStations godoc
//
//	@Summary		List weather stations
//	@Description	Returns weather stations, optionally filtered. All filters are bound as SQL parameters.
//	@Tags			stations
//	@Produce		json
//	@Param			active		query		bool	false	"Filter by active flag"
//	@Param			state		query		string	false	"Two-letter state code, e.g. GA"
//	@Param			provider	query		string	false	"Exact provider match, e.g. weather.gov"
//	@Param			q			query		string	false	"Case-insensitive substring match on city"
//	@Param			limit		query		int		false	"Page size (default 500)"
//	@Param			offset		query		int		false	"Row offset (default 0)"
//	@Success		200			{object}	models.StationsResponse
//	@Failure		400			{object}	models.ErrorResponse
//	@Failure		500			{object}	models.ErrorResponse
//	@Security		ApiKeyAuth
//	@Router			/api/v1/stations [get]
func (h *Handler) ListStations(c *gin.Context) {
	limit, offset, ok := h.parseLimitOffset(c)
	if !ok {
		return
	}

	var (
		conds []string
		args  []any
	)
	add := func(cond string, val any) {
		args = append(args, val)
		conds = append(conds, strings.Replace(cond, "?", "$"+strconv.Itoa(len(args)), 1))
	}

	if v := strings.TrimSpace(c.Query("active")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			fail(c, http.StatusBadRequest, "invalid request", "active must be true or false")
			return
		}
		add("active = ?", b)
	}
	if v := strings.TrimSpace(c.Query("state")); v != "" {
		if len(v) != 2 || !isAlpha(v) {
			fail(c, http.StatusBadRequest, "invalid request", "state must be a two-letter code")
			return
		}
		add("upper(state_code) = ?", strings.ToUpper(v))
	}
	if v := strings.TrimSpace(c.Query("provider")); v != "" {
		if len(v) > 128 {
			fail(c, http.StatusBadRequest, "invalid request", "provider is too long")
			return
		}
		add("provider = ?", v)
	}
	if v := strings.TrimSpace(c.Query("q")); v != "" {
		if len(v) > 128 {
			fail(c, http.StatusBadRequest, "invalid request", "q is too long")
			return
		}
		// LIKE wildcards in the user's input are neutralized; the value is still
		// passed as a bound parameter regardless.
		add("city ILIKE ?", "%"+escapeLike(v)+"%")
	}

	sql := "SELECT id, provider, location_code, city, state_code, active FROM weather_stations"
	if len(conds) > 0 {
		sql += " WHERE " + strings.Join(conds, " AND ")
	}
	sql += " ORDER BY id ASC LIMIT $" + strconv.Itoa(len(args)+1) + " OFFSET $" + strconv.Itoa(len(args)+2)
	args = append(args, limit, offset)

	rows, err := h.pool.Query(c.Request.Context(), sql, args...)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal error", "failed to query stations")
		return
	}
	defer rows.Close()

	stations := make([]models.Station, 0, limit)
	for rows.Next() {
		var s models.Station
		if err := rows.Scan(&s.ID, &s.Provider, &s.LocationCode, &s.City, &s.StateCode, &s.Active); err != nil {
			fail(c, http.StatusInternalServerError, "internal error", "failed to read station row")
			return
		}
		stations = append(stations, s)
	}
	if rows.Err() != nil {
		fail(c, http.StatusInternalServerError, "internal error", "failed while reading stations")
		return
	}

	c.JSON(http.StatusOK, models.StationsResponse{
		Data: stations,
		Page: models.Page{Limit: limit, Offset: offset, Count: len(stations)},
	})
}

// GetStation godoc
//
//	@Summary		Get a single weather station
//	@Description	Returns one weather station by its numeric id.
//	@Tags			stations
//	@Produce		json
//	@Param			id	path		int	true	"Station id"
//	@Success		200	{object}	models.Station
//	@Failure		400	{object}	models.ErrorResponse
//	@Failure		404	{object}	models.ErrorResponse
//	@Failure		500	{object}	models.ErrorResponse
//	@Security		ApiKeyAuth
//	@Router			/api/v1/stations/{id} [get]
func (h *Handler) GetStation(c *gin.Context) {
	id, ok := parsePositiveInt64(c.Param("id"))
	if !ok {
		fail(c, http.StatusBadRequest, "invalid request", "id must be a positive integer")
		return
	}

	var s models.Station
	err := h.pool.QueryRow(c.Request.Context(),
		"SELECT id, provider, location_code, city, state_code, active FROM weather_stations WHERE id = $1",
		id,
	).Scan(&s.ID, &s.Provider, &s.LocationCode, &s.City, &s.StateCode, &s.Active)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(c, http.StatusNotFound, "not found", "no station with that id")
		return
	}
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal error", "failed to query station")
		return
	}

	c.JSON(http.StatusOK, s)
}

func isAlpha(s string) bool {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

// escapeLike neutralizes LIKE/ILIKE metacharacters in user input so a search
// term cannot turn into an unbounded wildcard scan. Pairs with ESCAPE '\'.
func escapeLike(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
