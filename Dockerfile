# Stage 1: Build React + Vite frontend
FROM node:22-alpine AS frontend-builder
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

# Stage 2: Build static Go backend binary (with embedded Goose migrations)
FROM golang:1.26-alpine AS backend-builder
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/raft-server .

# Stage 3: Minimal runtime image preserving relative layout (/app/backend -> ../config, ../frontend/dist, ../data)
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata

# Bitwarden Secrets Manager CLI, pinned and checked against its release SHA-256.
# The entrypoint uses it only when BWS_ACCESS_TOKEN is set; without it the server starts as before.
ARG BWS_VERSION=2.1.0
# apk reports the image architecture with or without BuildKit; TARGETARCH needs BuildKit.
RUN set -eux; \
    BWS_ARCH="$(apk --print-arch)"; \
    case "$BWS_ARCH" in \
      x86_64)  BWS_SHA256=f59ee150e42b82128d437087e9bac920053c6bfddcb960d20ce9386e5ac9bba6 ;; \
      aarch64) BWS_SHA256=eb0f1ae61d1c3b74244d2841233276e05c77e8be4da197ed90fc6248387005e1 ;; \
      *) echo "unsupported architecture: $BWS_ARCH" >&2; exit 1 ;; \
    esac; \
    apk add --no-cache --virtual .bws-fetch unzip; \
    wget -qO /tmp/bws.zip "https://github.com/bitwarden/sdk-sm/releases/download/bws-v${BWS_VERSION}/bws-${BWS_ARCH}-unknown-linux-musl-${BWS_VERSION}.zip"; \
    echo "${BWS_SHA256}  /tmp/bws.zip" | sha256sum -c -; \
    unzip -q /tmp/bws.zip bws -d /usr/local/bin; \
    chmod 0755 /usr/local/bin/bws; \
    rm -f /tmp/bws.zip; \
    apk del .bws-fetch

WORKDIR /app/backend
COPY --from=backend-builder /out/raft-server ./raft-server
COPY --from=frontend-builder /src/frontend/dist ../frontend/dist
COPY config/ ../config/
COPY data/seed_deals.json ../data/seed_deals.json
COPY scripts/entrypoint.sh ./entrypoint.sh
RUN chmod 0755 ./entrypoint.sh

# The home directory gives bws a writable place for its state file.
RUN adduser -D app
USER app
EXPOSE 8080
ENTRYPOINT ["./entrypoint.sh"]
