# syntax=docker/dockerfile:1

# Multi-arch notes: the two build stages run on the BUILD platform and
# cross-compile for the TARGET platform. Only the small runtime stage runs
# under emulation. Compiling Go + cgo (go-sqlite3) under QEMU is what made
# arm64 builds take hours.

# --- Stage 1: build the web frontend (platform-independent output) ---
FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# --- Stage 2: cross-compile the Go backend (cgo for go-sqlite3) ---
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm AS backend
ARG TARGETOS
ARG TARGETARCH
# Install a C cross-compiler only when the target differs from the build host.
RUN set -eux; \
    if [ "$TARGETARCH" = "arm64" ] && [ "$(dpkg --print-architecture)" != "arm64" ]; then \
        apt-get update; \
        apt-get install -y --no-install-recommends gcc-aarch64-linux-gnu libc6-dev-arm64-cross; \
        rm -rf /var/lib/apt/lists/*; \
    elif [ "$TARGETARCH" = "amd64" ] && [ "$(dpkg --print-architecture)" != "amd64" ]; then \
        apt-get update; \
        apt-get install -y --no-install-recommends gcc-x86-64-linux-gnu libc6-dev-amd64-cross; \
        rm -rf /var/lib/apt/lists/*; \
    fi
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
# Shown in the app and by `unidisk --version`. Releases pass theirs.
ARG VERSION=dev
# Falls back to the native gcc when not actually cross-compiling.
RUN set -eux; \
    case "$TARGETARCH" in \
        arm64) cc=aarch64-linux-gnu-gcc ;; \
        amd64) cc=x86_64-linux-gnu-gcc ;; \
        *) echo "unsupported TARGETARCH: $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    if ! command -v "$cc" >/dev/null 2>&1; then cc=gcc; fi; \
    CGO_ENABLED=1 CC="$cc" GOOS="${TARGETOS:-linux}" GOARCH="$TARGETARCH" \
        go build -trimpath -ldflags="-s -w -X main.version=$VERSION" -o /out/unidisk ./cmd/unidisk

# --- Stage 3: minimal runtime ---
FROM debian:bookworm-slim
LABEL org.opencontainers.image.title="UniDisk" \
      org.opencontainers.image.description="Self-hosted storage aggregation — combine multiple cloud accounts into one pool." \
      org.opencontainers.image.source="https://github.com/Kayamii/UniDisk" \
      org.opencontainers.image.licenses="MIT"

RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=backend /out/unidisk /app/unidisk
COPY --from=web /web/dist /app/web/dist
ENV UNIDISK_DATA_DIR=/data \
    UNIDISK_WEB_DIR=/app/web/dist
VOLUME /data
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
    CMD curl -fsS http://localhost:8080/api/health || exit 1
ENTRYPOINT ["/app/unidisk"]
