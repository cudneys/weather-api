# Weather API

A read-only REST API (Go + [Gin](https://github.com/gin-gonic/gin)) over a
PostgreSQL/TimescaleDB instance, fronting the `weather_stations` and
`weather_obs` tables. It serves an interactive **Swagger / OpenAPI** UI and
validates every input meticulously before it ever reaches the database.

## Quick start

```bash
# Provide DB credentials (test.sh exports them for this environment)
source ./test.sh        # sets DB_USER / DB_HOST / DB_PASSWORD / DB_NAME

# Run
go run .

# Open the interactive docs
open http://localhost:8080/swagger/index.html
```

The root path `/` redirects to the Swagger UI.

## Container

The [`Dockerfile`](./Dockerfile) builds a fully static, CGO-free binary and ships
it on `scratch` — an empty base image with **no OS**: no shell, no package
manager, no libc. Only the binary and a CA-certificate bundle are present, so the
attack surface is minimal. The Swagger spec and UI are compiled into the binary,
so there are no runtime files to mount.

```bash
docker build -t weather-api .

docker run --rm -p 8080:8080 \
  -e DB_USER=hoochstats -e DB_PASSWORD=secret -e DB_NAME=hoochstats \
  -e DB_HOST=db.int.scotts.house \
  -e REDIS_ADDR=redis:6379 \
  weather-api
```

- Runs as non-root (UID/GID `65532`).
- Multi-arch ready: `docker buildx build --platform linux/amd64,linux/arm64 ...`.
- No `HEALTHCHECK` (scratch has no shell) — use the HTTP probes `GET /healthz`
  (liveness) and `GET /readyz` (readiness), e.g. Kubernetes `httpGet` probes.

## Configuration

All configuration is via environment variables — see [`.env.example`](./.env.example).
Only `DB_USER`, `DB_PASSWORD`, and `DB_NAME` are required; everything else has a
safe default. Set `API_KEY` to require an `X-API-Key` header on `/api/v1` routes.

## Endpoints

| Method | Path                                    | Description                              |
| ------ | --------------------------------------- | ---------------------------------------- |
| GET    | `/healthz`                              | Liveness (no DB)                         |
| GET    | `/readyz`                               | Readiness (pings DB)                     |
| GET    | `/api/v1/stations`                      | List stations (filterable)               |
| GET    | `/api/v1/stations/{id}`                 | Get one station                          |
| GET    | `/api/v1/stations/{id}/observations`    | Observations for a station (time window) |
| GET    | `/api/v1/observations?station_id={id}`  | Observations (flat form)                 |
| GET    | `/swagger/index.html`                   | Swagger UI                               |

### Station filters

`active` (bool), `state` (2-letter code), `provider` (exact), `q` (city
substring), plus `limit` / `offset`.

### Observation time windows

Observations are always scoped to one station (`station_id`). Pick the window
with one of these combinations:

| Parameters supplied   | Resulting window         |
| --------------------- | ------------------------ |
| `from` + `to`         | exactly `[from, to]`     |
| `to` + `lookback`     | `[to - lookback, to]`    |
| `from` + `lookback`   | `[from, from + lookback]`|
| `lookback` only       | `[now - lookback, now]`  |
| _(none)_              | last 1 hour              |

- **Timestamps** are RFC3339 (e.g. `2026-06-29T00:00:00Z`); a bare `YYYY-MM-DD`
  is accepted as midnight UTC.
- **`lookback`** is a Go duration: `24h`, `90m`, `1h30m`.
- Optional `station` filters on the station code (e.g. `KLZU`).
- `order` is `asc` or `desc` (default `desc`); `limit` / `offset` paginate.
- The response echoes the server-resolved `from`/`to` so you can confirm how a
  lookback was interpreted.

Example:

```bash
curl "http://localhost:8080/api/v1/observations?station_id=1&to=2026-06-29T21:00:00Z&lookback=6h&order=asc"
```

## Security

Defense in depth against malicious or malformed input:

- **Parameterized queries only.** Every value reaching SQL is bound as a `$N`
  placeholder via pgx — user text is never concatenated into a statement, so
  `Robert'); DROP TABLE students; --` is treated as a literal value (and is
  rejected earlier by input validation anyway).
- **Strict input validation.** IDs must be positive integers; state codes are
  two letters; station codes are restricted to `[A-Za-z0-9._-]`; timestamps must
  parse as RFC3339; durations must parse and stay within configured caps;
  `order` is chosen from a fixed allow-list before touching `ORDER BY`; `LIKE`
  metacharacters in search terms are escaped.
- **Window/row caps.** `MAX_LOOKBACK`, `MAX_RANGE`, and `MAX_LIMIT` bound how
  much a single request can ask for.
- **Middleware:** request IDs, structured (slog) request logging, panic
  recovery, security headers (`nosniff`, `DENY`, CSP, `Referrer-Policy`),
  allow-list CORS, request-body size limit, per-request timeout,
  distributed rate limiting (see below), and optional constant-time `X-API-Key`
  auth.
- **Graceful shutdown** on SIGINT/SIGTERM.

### Distributed rate limiting (Redis)

Rate limiting state lives in **Redis**, not in process memory, so the limit is
enforced *per client across the whole fleet* — every replica reads and updates
the same GCRA token bucket via an atomic Lua script ([`go-redis/redis_rate`](https://github.com/go-redis/redis_rate)).
Scaling out to N replicas does **not** multiply a client's effective limit by N.

- `RATE_LIMIT_RPS` — sustained requests/second per client IP.
- `RATE_LIMIT_BURST` — how many may arrive at once.
- `RATE_LIMIT_KEY_PREFIX` — namespaces keys within a shared Redis.
- `RATE_LIMIT_FAIL_OPEN` — when Redis is unreachable, allow requests through
  (`true`, default) or reject them with `503` (`false`). Startup does not hard-fail
  on an unreachable Redis, so a cache outage degrades gracefully instead of
  crash-looping the deployment.

Responses carry the IETF draft `RateLimit-Limit` / `RateLimit-Remaining` /
`RateLimit-Reset` headers; throttled requests return `429` with `Retry-After`.

## Project layout

```
main.go                     # wiring, router, middleware chain, graceful shutdown
internal/config             # env-driven configuration + DSN building
internal/db                 # pgx connection pool
internal/redisclient        # shared Redis client for distributed rate limiting
internal/models             # JSON response types
internal/middleware         # request id, logging, headers, CORS, rate limit, auth, ...
internal/handlers           # stations, observations, health; all input validation
docs/                       # generated Swagger spec (swag)
```

## Regenerating the Swagger docs

The `docs/` package is generated from the annotations in `main.go` and the
handlers:

```bash
go run github.com/swaggo/swag/cmd/swag@latest init --parseDependency --parseInternal -g main.go -o docs
```
