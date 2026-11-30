# Stage 1: Build React + Vite frontend
FROM node:22-alpine AS frontend-builder
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

# Stage 2: Build static Go backend binary (with embedded Goose migrations)
FROM golang:1.23-alpine AS backend-builder
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/raft-server .

# Stage 3: Minimal runtime image preserving relative layout (/app/backend -> ../config, ../frontend/dist, ../data)
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app/backend
COPY --from=backend-builder /out/raft-server ./raft-server
COPY --from=frontend-builder /src/frontend/dist ../frontend/dist
COPY config/ ../config/
COPY data/seed_deals.json ../data/seed_deals.json

RUN adduser -D -H app
USER app
EXPOSE 8080
ENTRYPOINT ["./raft-server"]
