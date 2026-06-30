// Package models defines the JSON-facing data types returned by the API.
package models

import "time"

// Station mirrors a row in the weather_stations table.
type Station struct {
	ID           int64  `json:"id" example:"1"`
	Provider     string `json:"provider" example:"weather.gov"`
	LocationCode string `json:"location_code" example:"KLZU"`
	City         string `json:"city" example:"Lawrenceville"`
	StateCode    string `json:"state_code" example:"GA"`
	Active       bool   `json:"active" example:"true"`
}

// Observation mirrors a row in the weather_obs table. The DB column named
// "provider" is a foreign key to weather_stations.id, so it is surfaced here as
// the clearer "station_id". Metric fields are pointers because they are nullable
// in the database and should serialize to JSON null rather than 0.
type Observation struct {
	StationID          int64     `json:"station_id" example:"1"`
	Station            string    `json:"station" example:"KLZU"`
	ObsTime            time.Time `json:"obs_time" example:"2026-06-29T20:35:00Z"`
	FetchTime          time.Time `json:"fetch_time" example:"2026-06-29T20:36:01Z"`
	TempC              *float64  `json:"temp_c" example:"31"`
	HumidityPct        *float64  `json:"humidity_pct" example:"62.5"`
	PressureStationHpa *float64  `json:"pressure_station_hpa" example:"1009.2"`
	PressureMslHpa     *float64  `json:"pressure_msl_hpa" example:"1013.4"`
	WindSpeedMs        *float64  `json:"wind_speed_ms" example:"3.1"`
	FeelsLikeC         *float64  `json:"feels_like_c" example:"33.2"`
}

// Page describes the pagination envelope returned with list responses.
type Page struct {
	Limit  int `json:"limit" example:"500"`
	Offset int `json:"offset" example:"0"`
	Count  int `json:"count" example:"42"`
}

// ObservationQueryEcho reports the effective, server-resolved time window so the
// caller can confirm how a lookback expression was interpreted.
type ObservationQueryEcho struct {
	StationID int64     `json:"station_id" example:"1"`
	Station   string    `json:"station,omitempty" example:"KLZU"`
	From      time.Time `json:"from" example:"2026-06-28T20:35:00Z"`
	To        time.Time `json:"to" example:"2026-06-29T20:35:00Z"`
	Order     string    `json:"order" example:"desc"`
}

// StationsResponse is the payload for a stations list query.
type StationsResponse struct {
	Data []Station `json:"data"`
	Page Page      `json:"page"`
}

// ObservationsResponse is the payload for an observations query.
type ObservationsResponse struct {
	Data  []Observation        `json:"data"`
	Query ObservationQueryEcho `json:"query"`
	Page  Page                 `json:"page"`
}

// ErrorResponse is the uniform error envelope used across the API.
type ErrorResponse struct {
	Error     string `json:"error" example:"invalid request"`
	Detail    string `json:"detail,omitempty" example:"from must be earlier than to"`
	RequestID string `json:"request_id,omitempty" example:"a1b2c3d4"`
}
