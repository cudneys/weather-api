# syntax=docker/dockerfile:1

# ---- build stage ---------------------------------------------------------
# Compiles a fully static (CGO-free) Linux binary. All dependencies — including
# the Swagger spec and UI assets — are embedded into the binary, so the final
# image needs no application files at runtime.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build

WORKDIR /src

# ca-certificates is copied into the final image so the service can verify TLS
# when reaching PostgreSQL (sslmode) and Redis (REDIS_TLS).
RUN apk add --no-cache ca-certificates

# TARGETARCH is provided by BuildKit (e.g. via `docker buildx --platform`) and
# defaults to the build host's arch for a plain `docker build`.
ARG TARGETARCH
ENV CGO_ENABLED=0 GOOS=linux GOARCH=$TARGETARCH

# Download modules first so this layer is cached unless go.mod/go.sum change.
COPY go.mod go.sum ./
RUN go mod download

# Build.
COPY . .
RUN go build -trimpath -ldflags="-s -w" -o /out/weather-api .

# ---- runtime stage -------------------------------------------------------
# "scratch" is an empty image: no shell, no package manager, no libc — just the
# static binary and the CA bundle. This is the smallest possible attack surface.
FROM scratch

# Root CA certificates for outbound TLS verification.
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

# The application binary.
COPY --from=build /out/weather-api /weather-api

# Run as a non-root UID/GID. No /etc/passwd entry is required for a static binary.
USER 65532:65532

# Matches the default LISTEN_ADDR (:8080).
EXPOSE 8080

# Required env vars (DB_USER, DB_PASSWORD, DB_NAME) and optional ones
# (REDIS_ADDR, API_KEY, ...) are supplied at runtime. See .env.example.
#
# Note: scratch has no shell, so there is no Docker HEALTHCHECK here — use the
# built-in HTTP probes instead (GET /healthz for liveness, GET /readyz for
# readiness), e.g. via Kubernetes httpGet probes.
ENTRYPOINT ["/weather-api"]
