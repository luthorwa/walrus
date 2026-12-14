# syntax=docker/dockerfile:1.7
#=============================================================================
# walrus-web - HTTP/WebSocket-интерфейс поверх того же движка, что и CLI.
#
# xterm.js вендорится на этапе сборки (npm install + copy dist): готовый
# образ не ходит в CDN и работает офлайн. Бинарник статический (CGO off,
# modernc.org/sqlite), поэтому runtime-слой - минимальный alpine.
#=============================================================================

FROM node:22-alpine AS xterm
WORKDIR /vendor
RUN npm init -y >/dev/null 2>&1 \
    && npm install --no-audit --no-fund --loglevel=error \
        @xterm/xterm@5.5.0 \
        @xterm/addon-fit@0.10.0 \
    && mkdir -p /out/xterm /out/addon-fit \
    && cp -R node_modules/@xterm/xterm/css node_modules/@xterm/xterm/lib /out/xterm/ \
    && cp -R node_modules/@xterm/addon-fit/lib /out/addon-fit/

FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY embed.go docker-compose.yml ./
COPY assets/logo/walrus-app-icon.svg assets/logo/walrus-app-icon-512.png assets/logo/walrus-app-icon-1024.png ./assets/logo/
COPY cmd ./cmd
COPY internal ./internal
COPY provisioning ./provisioning
COPY scenarios ./scenarios
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
        -o /out/walrus-web ./cmd/walrus-web \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
        -o /out/walrus ./cmd/walrus

FROM alpine:3.21
# Диагностическая вкладка — настоящая оболочка внутри контейнера. Поэтому в
# runtime-слое нужны psql, docker CLI, pgrep и обычные утилиты; без них
# «реальный shell» остался бы пустой оболочкой без доступа к стенду.
# Пользователь walrus нужен, чтобы вкладка работала не от root, а CLI walrus —
# чтобы в ней работала команда `walrus connect pg1`.
RUN apk add --no-cache ca-certificates tzdata \
        bash postgresql-client docker-cli procps less jq curl \
    && adduser -D -h /home/walrus -s /bin/bash walrus
WORKDIR /app

COPY --from=build /out/walrus-web /app/walrus-web
COPY --from=build /out/walrus /usr/local/bin/walrus
COPY cmd/walrus-web/web /app/web
COPY --from=xterm /out/xterm /app/web/vendor/xterm
COPY --from=xterm /out/addon-fit /app/web/vendor/addon-fit
COPY scenarios /app/scenarios

ENV WALRUS_WEB_ADDR=0.0.0.0:8080 \
    WALRUS_WEB_STATIC_DIR=/app/web \
    WALRUS_SCENARIOS_DIR=/app/scenarios \
    WALRUS_STATE_DB=/data/state.db \
    WALRUS_DB_HOST=host.docker.internal \
    WALRUS_READONLY=1

EXPOSE 8080
ENTRYPOINT ["/app/walrus-web"]
