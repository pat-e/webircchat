FROM ghcr.io/linuxserver/unrar:latest AS unrar

FROM node:20-alpine AS client
WORKDIR /app
COPY package.json package-lock.json ./
COPY packages/shared/package.json packages/shared/
COPY packages/client/package.json packages/client/
RUN npm ci
COPY packages/shared/ packages/shared/
COPY packages/client/ packages/client/
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1-bookworm AS backend
WORKDIR /src
COPY packages/server-go/go.mod packages/server-go/go.sum ./
RUN go mod download
COPY packages/server-go/ ./
ARG TARGETOS TARGETARCH
# The release tag, for the default CTCP VERSION reply.
ARG APP_VERSION=1.3
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w -X webircchat/internal/models.AppVersion=${APP_VERSION}" -o /webircchat ./cmd/webircchat

FROM alpine:3.23
WORKDIR /app
RUN apk add --no-cache su-exec tini tzdata ca-certificates tar unzip 7zip xz bzip2 gzip zstd
COPY --from=unrar /usr/bin/unrar-alpine /usr/bin/unrar
COPY --from=client /app/packages/client/dist packages/client/dist
COPY --from=backend /webircchat /usr/local/bin/webircchat
COPY presets.yml presets_manual.yml request-rules.yml ./
COPY --chmod=755 docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
ENV NODE_ENV=production HOST=0.0.0.0 PORT=9000 BASE_PATH="" \
    CONFIG_DIR=/config DOWNLOAD_DIR=/irc/downloads INCOMPLETE_DIR=/irc/incomplete \
    CHATLOG_DIR=/irc/chatlogs \
    PUID=1000 PGID=1000 UMASK=002 TZ=UTC
EXPOSE 9000
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 CMD wget -qO- "http://127.0.0.1:${PORT:-9000}/healthz" || exit 1
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/docker-entrypoint.sh"]
