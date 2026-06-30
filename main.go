// Command weather-api is a read-only REST API over the weather_stations and
// weather_obs tables, fronted by Gin and documented with Swagger/OpenAPI.
//
//	@title			Weather API
//	@version		1.0
//	@description	Read-only REST API for weather stations and their observations. Query observations by station and either an explicit from/to window or a from/to anchor plus a lookback duration. All inputs are strictly validated and every value is sent to PostgreSQL as a bound parameter.
//	@contact.name	Weather API
//	@BasePath		/
//	@schemes		http https
//
//	@securityDefinitions.apikey	ApiKeyAuth
//	@in							header
//	@name						X-API-Key
//	@description				Optional. Required only when the server is started with API_KEY set.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/cudneys/weather-api/internal/config"
	"github.com/cudneys/weather-api/internal/db"
	"github.com/cudneys/weather-api/internal/handlers"
	"github.com/cudneys/weather-api/internal/middleware"
	"github.com/cudneys/weather-api/internal/redisclient"

	docs "github.com/cudneys/weather-api/docs"
	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	swaggerfiles "github.com/swaggo/files"
	ginswagger "github.com/swaggo/gin-swagger"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)

	cfg, err := config.FromEnv()
	if err != nil {
		log.Error("configuration error", "err", err)
		os.Exit(1)
	}

	ctx := context.Background()
	pool, err := db.New(ctx, cfg)
	if err != nil {
		log.Error("database connection failed", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	log.Info("connected to database", "host", cfg.DBHost, "db", cfg.DBName)

	rdb := redisclient.New(cfg)
	defer rdb.Close()
	if err := redisclient.Ping(ctx, rdb); err != nil {
		// Don't hard-fail: with RATE_LIMIT_FAIL_OPEN the API still serves data
		// while Redis recovers, avoiding deploy-ordering crash loops.
		log.Warn("redis not reachable at startup", "addr", cfg.RedisAddr, "err", err, "fail_open", cfg.RateLimitFailOpen)
	} else {
		log.Info("connected to redis", "addr", cfg.RedisAddr)
	}

	router := buildRouter(cfg, pool, rdb, log)

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Info("listening", "addr", cfg.ListenAddr, "swagger", "/swagger/index.html")
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", "err", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	log.Info("shutdown signal received")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown failed", "err", err)
	}
	log.Info("server stopped")
}

func buildRouter(cfg *config.Config, pool *pgxpool.Pool, rdb *redis.Client, log *slog.Logger) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.RedirectTrailingSlash = false

	// Global middleware chain (order matters): request id, logging, panic
	// recovery, security headers, CORS, body-size cap, request timeout, and
	// per-client rate limiting.
	router.Use(middleware.RequestID())
	router.Use(middleware.Logger(log))
	router.Use(gin.Recovery())
	router.Use(middleware.SecurityHeaders())
	router.Use(middleware.CORS(cfg.AllowedOrigins))
	router.Use(middleware.MaxBodyBytes(cfg.MaxBodyBytes))
	router.Use(middleware.Timeout(cfg.RequestTimeout))
	router.Use(middleware.RateLimiter(rdb, middleware.RateLimitOptions{
		RPS:       cfg.RateLimitRPS,
		Burst:     cfg.RateLimitBurst,
		KeyPrefix: cfg.RateLimitKeyPrefix,
		FailOpen:  cfg.RateLimitFailOpen,
	}, log))

	h := handlers.New(pool, cfg)

	// Health/readiness probes (no auth).
	router.GET("/healthz", h.Healthz)
	router.GET("/readyz", h.Readyz)

	// Swagger UI. BasePath is derived at runtime.
	docs.SwaggerInfo.BasePath = "/"
	router.GET("/swagger/*any", ginswagger.WrapHandler(swaggerfiles.Handler))
	router.GET("/", func(c *gin.Context) {
		c.Redirect(http.StatusFound, "/swagger/index.html")
	})

	// Versioned API, optionally protected by an API key.
	api := router.Group("/api/v1")
	api.Use(middleware.APIKey(cfg.APIKey))
	{
		api.GET("/stations", h.ListStations)
		api.GET("/stations/:id", h.GetStation)
		api.GET("/stations/:id/observations", h.ListStationObservations)
		api.GET("/observations", h.ListObservations)
	}

	return router
}
