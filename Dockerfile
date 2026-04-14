# ── Stage 1: build ────────────────────────────────────────────────────────────
FROM golang:1.25-alpine AS builder

WORKDIR /app

# Copy module files and download dependencies before copying source.
# This layer is cached as long as go.mod / go.sum don't change.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /ledger ./cmd/server

# ── Stage 2: runtime ──────────────────────────────────────────────────────────
# distroless/static has no shell, no package manager — minimal attack surface.
FROM gcr.io/distroless/static-debian12 AS runtime

WORKDIR /app

COPY --from=builder /ledger ./ledger
COPY --from=builder /app/migrations ./migrations

EXPOSE 3000

ENTRYPOINT ["./ledger"]
