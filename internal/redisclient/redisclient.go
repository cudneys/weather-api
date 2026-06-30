// Package redisclient builds the shared Redis client used as the backing store
// for distributed rate limiting.
package redisclient

import (
	"context"
	"crypto/tls"
	"fmt"
	"time"

	"github.com/cudneys/weather-api/internal/config"
	"github.com/redis/go-redis/v9"
)

// New constructs a Redis client from config. It does not block on connectivity;
// call Ping (or rely on the rate limiter's fail-open behavior) to verify the
// server is reachable. Because the client is a connection pool shared by every
// replica's rate-limiter, this is what makes limiting consistent across a
// horizontally-scaled deployment.
func New(cfg *config.Config) *redis.Client {
	opts := &redis.Options{
		Addr:         cfg.RedisAddr,
		Username:     cfg.RedisUsername,
		Password:     cfg.RedisPassword,
		DB:           cfg.RedisDB,
		DialTimeout:  3 * time.Second,
		ReadTimeout:  500 * time.Millisecond,
		WriteTimeout: 500 * time.Millisecond,
		PoolSize:     10,
		MinIdleConns: 1,
	}
	if cfg.RedisTLS {
		opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return redis.NewClient(opts)
}

// Ping verifies connectivity within a short timeout.
func Ping(ctx context.Context, rdb *redis.Client) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		return fmt.Errorf("ping redis: %w", err)
	}
	return nil
}
