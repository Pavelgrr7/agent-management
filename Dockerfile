# syntax=docker/dockerfile:1

# ============ Stage 1: сборка ============
FROM golang:1.27-alpine3.24 AS build
WORKDIR /src

# Сначала только go.mod/go.sum: слой с зависимостями кешируется
# и не скачивается заново, пока зависимости не изменятся.
COPY go.mod go.sum ./
RUN go mod download

# swag той же версии, что и библиотека в go.mod.
RUN go install github.com/swaggo/swag/cmd/swag@v1.16.6

COPY . .
# Swagger генерируется заново из аннотаций, поэтому в образе он всегда актуален.
# CGO_ENABLED=0 даёт статический бинарник; -s -w вырезают отладочную информацию (минус ~30% размера);
# -tags nomsgpack — официальный тег gin: без неиспользуемого msgpack-кодека (минус ~3 МБ).
RUN swag init -g cmd/server/main.go -o docs --parseInternal --outputTypes go,json,yaml \
 && CGO_ENABLED=0 go build -tags nomsgpack -trimpath -ldflags="-s -w" -o /out/agent-bridge ./cmd/server

# ============ Stage 2: runtime ============
FROM alpine:3.24

# tmux — только клиент: он подключается к tmux-серверу ХОСТА через смонтированный сокет.
# git — для /api/files/changes. Компилятора, исходников и shell-скриптов в образе нет.
RUN apk add --no-cache tmux git \
 && addgroup -g 1000 claude-agent \
 && adduser -D -u 1000 -G claude-agent -s /sbin/nologin claude-agent \
 && mkdir -p /workspace

COPY --from=build /out/agent-bridge /usr/local/bin/agent-bridge

ENV HTTP_ADDR=:8080 \
    WORKSPACE_DIR=/workspace \
    LANG=C.UTF-8

# Не root: UID/GID 1000 должны совпадать с владельцем tmux-сокета на хосте.
USER 1000:1000
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/agent-bridge"]
