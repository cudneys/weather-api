package handlers

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/cudneys/weather-api/internal/models"
	"github.com/gin-gonic/gin"
)

// ListObservations godoc
//
//	@Summary		Query weather observations
//	@Description	Returns observations for one station within a time window. Provide the station via the required `station_id`. Choose a window with either `from`+`to`, or `to`+`lookback`, or `from`+`lookback`, or `lookback` alone (relative to now). Timestamps are RFC3339 (a bare YYYY-MM-DD date is accepted as midnight UTC); `lookback` is a Go duration such as `24h` or `90m`.
//	@Tags			observations
//	@Produce		json
//	@Param			station_id	query		int		true	"Station id (weather_stations.id)"
//	@Param			station		query		string	false	"Optional station code filter, e.g. KLZU"
//	@Param			from		query		string	false	"Window start (RFC3339 or YYYY-MM-DD)"
//	@Param			to			query		string	false	"Window end (RFC3339 or YYYY-MM-DD)"
//	@Param			lookback	query		string	false	"Lookback duration, e.g. 24h, 90m, 1h30m"
//	@Param			order		query		string	false	"Sort by obs_time: asc or desc (default desc)"	Enums(asc, desc)
//	@Param			limit		query		int		false	"Page size (default 500)"
//	@Param			offset		query		int		false	"Row offset (default 0)"
//	@Success		200			{object}	models.ObservationsResponse
//	@Failure		400			{object}	models.ErrorResponse
//	@Failure		500			{object}	models.ErrorResponse
//	@Security		ApiKeyAuth
//	@Router			/api/v1/observations [get]
func (h *Handler) ListObservations(c *gin.Context) {
	stationID, ok := parsePositiveInt64(c.Query("station_id"))
	if !ok {
		fail(c, http.StatusBadRequest, "invalid request", "station_id is required and must be a positive integer")
		return
	}
	h.queryObservations(c, stationID)
}

// ListStationObservations godoc
//
//	@Summary		Query observations for a station (nested route)
//	@Description	Same as /observations but the station id is taken from the path. Provide a window with `from`+`to`, `to`+`lookback`, `from`+`lookback`, or `lookback` alone.
//	@Tags			observations
//	@Produce		json
//	@Param			id			path		int		true	"Station id"
//	@Param			station		query		string	false	"Optional station code filter, e.g. KLZU"
//	@Param			from		query		string	false	"Window start (RFC3339 or YYYY-MM-DD)"
//	@Param			to			query		string	false	"Window end (RFC3339 or YYYY-MM-DD)"
//	@Param			lookback	query		string	false	"Lookback duration, e.g. 24h, 90m, 1h30m"
//	@Param			order		query		string	false	"Sort by obs_time: asc or desc (default desc)"	Enums(asc, desc)
//	@Param			limit		query		int		false	"Page size (default 500)"
//	@Param			offset		query		int		false	"Row offset (default 0)"
//	@Success		200			{object}	models.ObservationsResponse
//	@Failure		400			{object}	models.ErrorResponse
//	@Failure		500			{object}	models.ErrorResponse
//	@Security		ApiKeyAuth
//	@Router			/api/v1/stations/{id}/observations [get]
func (h *Handler) ListStationObservations(c *gin.Context) {
	stationID, ok := parsePositiveInt64(c.Param("id"))
	if !ok {
		fail(c, http.StatusBadRequest, "invalid request", "id must be a positive integer")
		return
	}
	h.queryObservations(c, stationID)
}

// queryObservations holds the shared validation + query logic for both the flat
// and nested observation endpoints.
func (h *Handler) queryObservations(c *gin.Context, stationID int64) {
	window, ok := h.resolveTimeWindow(c)
	if !ok {
		return
	}
	order, ok := parseOrder(c)
	if !ok {
		return
	}
	limit, offset, ok := h.parseLimitOffset(c)
	if !ok {
		return
	}

	// Bound parameters in fixed positions. The DB column "provider" is the FK to
	// weather_stations.id.
	args := []any{stationID, window.From, window.To}
	conds := []string{"provider = $1", "obs_time >= $2", "obs_time <= $3"}

	stationCode := strings.TrimSpace(c.Query("station"))
	if stationCode != "" {
		if len(stationCode) > 64 || !isStationCode(stationCode) {
			fail(c, http.StatusBadRequest, "invalid request", "station code may contain only letters, digits, '-', '_', and '.'")
			return
		}
		args = append(args, stationCode)
		conds = append(conds, "station = $"+strconv.Itoa(len(args)))
	}

	// order is from a fixed allow list ("ASC"/"DESC"); never user text.
	sql := "SELECT provider, station, obs_time, fetch_time, temp_c, humidity_pct, " +
		"pressure_station_hpa, pressure_msl_hpa, wind_speed_ms, feels_like_c " +
		"FROM weather_obs WHERE " + strings.Join(conds, " AND ") +
		" ORDER BY obs_time " + order +
		" LIMIT $" + strconv.Itoa(len(args)+1) + " OFFSET $" + strconv.Itoa(len(args)+2)
	args = append(args, limit, offset)

	rows, err := h.pool.Query(c.Request.Context(), sql, args...)
	if err != nil {
		fail(c, http.StatusInternalServerError, "internal error", "failed to query observations")
		return
	}
	defer rows.Close()

	obs := make([]models.Observation, 0, limit)
	for rows.Next() {
		var o models.Observation
		if err := rows.Scan(
			&o.StationID, &o.Station, &o.ObsTime, &o.FetchTime,
			&o.TempC, &o.HumidityPct, &o.PressureStationHpa,
			&o.PressureMslHpa, &o.WindSpeedMs, &o.FeelsLikeC,
		); err != nil {
			fail(c, http.StatusInternalServerError, "internal error", "failed to read observation row")
			return
		}
		obs = append(obs, o)
	}
	if rows.Err() != nil {
		fail(c, http.StatusInternalServerError, "internal error", "failed while reading observations")
		return
	}

	c.JSON(http.StatusOK, models.ObservationsResponse{
		Data: obs,
		Query: models.ObservationQueryEcho{
			StationID: stationID,
			Station:   stationCode,
			From:      window.From,
			To:        window.To,
			Order:     strings.ToLower(order),
		},
		Page: models.Page{Limit: limit, Offset: offset, Count: len(obs)},
	})
}

// isStationCode reports whether s is a safe station identifier. Even though the
// value is always bound as a parameter, restricting the charset rejects obvious
// garbage early.
func isStationCode(s string) bool {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z',
			r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9',
			r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}
