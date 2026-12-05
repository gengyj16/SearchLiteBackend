# syntax=docker/dockerfile:1

FROM golang:1.25-alpine AS builder
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/searchlite-backend ./cmd/server

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata && \
    adduser -D -u 10001 appuser && \
    mkdir -p /data && chown appuser:appuser /data

ENV TZ=Asia/Shanghai \
    ADDR=:8080 \
    DB_PATH=/data/searchlite.db \
    AUTO_APPROVE=true

USER appuser
WORKDIR /app
COPY --from=builder /out/searchlite-backend /app/searchlite-backend

EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD if [ -n "$SERVER_PASSWORD" ]; then wget -qO- --header="X-Server-Password: $SERVER_PASSWORD" http://127.0.0.1:8080/healthz >/dev/null; else wget -qO- http://127.0.0.1:8080/healthz >/dev/null; fi

ENTRYPOINT ["/app/searchlite-backend"]
