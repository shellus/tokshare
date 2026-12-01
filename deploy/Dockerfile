# syntax=docker/dockerfile:1

# Stage 1: 构建内嵌网页静态产物（web/dist）
FROM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/ ./
RUN if [ -f package.json ]; then \
      if [ -f package-lock.json ]; then npm ci; else npm install; fi && \
      npm run build; \
    else \
      mkdir -p dist && touch dist/.gitkeep; \
    fi

# Stage 2: 构建纯 Go 服务端二进制（内嵌 web/dist 与安装脚本）
FROM golang:1.26-alpine AS go-builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY scripts/ ./scripts/
COPY web/embed.go ./web/embed.go
COPY --from=web-builder /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/tokshare ./cmd/tokshare

# Stage 3: 非 root 最小运行镜像
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S -g 10001 tokshare \
 && adduser -S -D -H -u 10001 -G tokshare tokshare \
 && mkdir -p /data /etc/tokshare /backups \
 && chown -R tokshare:tokshare /data /etc/tokshare /backups

COPY --from=go-builder /out/tokshare /usr/local/bin/tokshare

USER tokshare
WORKDIR /data
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/api/v1/health >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/tokshare"]
CMD ["server", "--config", "/etc/tokshare/config.yaml"]
