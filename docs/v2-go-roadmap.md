# WebIRCChat Go v2 roadmap

Node v1 on `main` remains the release and the reference implementation. The
`v2-go` branch develops a separate backend in `packages/server-go`. Both
backends use the same React client, JSON contracts and configuration layout.
The Go CI job runs independently. The existing publish job still builds the
Node Dockerfile on main and version tags, with `latest` reserved for main.

## Architecture

- `cmd/webircchat` owns startup, signal handling, HTTP shutdown and database
  lifetime. The runtime contains a static Go binary and the Vite bundle.
- `internal/config` reads environment variables and validates settings and
  network patches. `internal/models` separates public snapshots from private
  records. Passwords and perform commands stay out of public network objects.
- `internal/parser` parses IRC URLs, XDCC requests, announcements and wait
  messages. History masks NickServ credentials when reading old messages.
- `internal/db` uses one SQLite connection through `database/sql` and
  `modernc.org/sqlite`. Message insertion, history pruning and pack updates
  commit together. Queries read v1's untyped numeric columns as integers where
  needed. `internal/yamlstore` loads editable files and saves UI changes by
  atomic rename.
- `internal/httpapi` serves the client through `net/http`, authenticates API
  and WebSocket requests, and publishes typed snapshots and updates. Each
  WebSocket has one writer and a bounded queue. A slow client can reconnect
  to obtain a fresh snapshot.

## Milestones

1. **Foundation (M1).** Build the Go module, config, models, parser, SQLite
   migrations, YAML stores, static client, authentication, REST subset,
   WebSocket initialization and separate Docker image. Check that Node can
   reopen a v1 fixture after Go writes to it.
2. **API parity (M2).** Complete alerts, history, network and channel actions,
   settings, extraction passwords, reset, queue and offer routes. Cover the
   client action and event contracts with fixture tests before attaching the
   live engines.
3. **IRC engine (M3).** Give each network a goroutine that owns its connection,
   channel and user state. Implement TLS, SASL, NickServ, CTCP, reconnect and
   flood protection, session restore, live pack indexing, bot presence, and
   separate unread, announceUnread and mention counters.
4. **DCC and XDCC (M4).** Implement the queue manager, persistence, limits,
   retries, passive DCC, DCC RESUME and safe archive extraction. For plain TCP
   on Linux, test the `os.File.ReadFrom(*net.TCPConn)` fast path and verify
   actual `splice(2)` use with syscall tracing. Preserve ACKs, size bounds,
   throttling and cancellation. Use buffered transfers for TLS SSEND and
   where a fast path is unavailable.
5. **Cutover (M5).** Compare both servers against shared API, WebSocket, IRC,
   DCC and migration fixtures. Benchmark CPU, memory, throughput and latency
   under identical workloads. Verify restore and rollback on a copied config,
   test amd64 and arm64 images, then switch Docker and GHCR publishing after
   parity passes.

## Running M1

Build from the repository root. This example uses a fresh volume and binds
only to localhost.

```sh
docker build -f Dockerfile.go -t webircchat:go-m1 .
docker run --rm -p 127.0.0.1:9000:9000 -v webircchat-m1:/config webircchat:go-m1
```

Open `http://127.0.0.1:9000/`. Both `/healthz` and the health endpoint
under `BASE_PATH` are public. The static client can load before login.
`AUTH_USERNAME` and `AUTH_PASSWORD` retain their v1 behavior. The Go backend
also accepts `WEBIRC_USERNAME` and `WEBIRC_PASSWORD` as fallbacks.

M1 exposes state, config, presets, request rules, settings, UI preferences,
network CRUD, indexed search and history. The client uses `/api/xdcc/search`
and `/api/networks/{id}/messages`. The aliases `/api/search?q=...` and
`/api/history?networkId=...&target=...` return the same responses.
`/ws` sends `init_state` and broadcasts network, settings and preference
changes. Networks appear disconnected. Search includes saved packs without
live presence filtering. IRC actions, active downloads and extraction are
pending later milestones.

For migration testing, stop v1 and copy the complete config directory,
including any SQLite sidecar files. Mount the copy at `/config`. Run only one
backend against a given directory at a time. Startup can upgrade database
columns, reset debug password display and migrate legacy preset files. UI
preferences use v1's `ui.yml` and remain uninitialized until the first save.
Fresh saves also link `ui-prefs.yml` to that file where supported. Existing
`ui-prefs.yml` is read if `ui.yml` is absent. M1 leaves session and queue
snapshots untouched. Keep the original directory for rollback.

## Verification

Run the following from the repository root with Docker and Node installed.

```sh
docker run --rm -v "$PWD:/src" -w /src/packages/server-go \
  -e CGO_ENABLED=0 golang:1-bookworm \
  sh -ec 'go vet ./... && go test -v ./... && go build ./... && go build -o /tmp/webircchat ./cmd/webircchat'
npm ci
npm run build && npm test
```
