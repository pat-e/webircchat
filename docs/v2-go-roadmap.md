# WebIRCChat Go v2 roadmap

Node v1 on `main` remains the release and the behavioral reference until the
Go backend is complete. The `v2-go` branch develops the replacement in
`packages/server-go`. After Milestone 5 it replaces the Node server on `main`.
Both backends serve the same React client through the same JSON contracts. The
Go CI job runs independently, and the publish job still builds the Node
Dockerfile.

## Direction

- **Clean SQLite schema.** v2 is not required to keep the v1 database schema.
  Schema changes that make v2 simpler or faster are welcome. Opening a v1
  database works today and is a convenience, not a promise.
- **Editable YAML stays.** `/config` keeps `presets.yml`, `presets_manual.yml`,
  `request-rules.yml`, `ui.yml`, `downloads-queue.yml`, `session.yml` and
  `extract-passwords.txt` as files people can edit.
- **Built for busy announce channels.** Pack search uses SQLite FTS5, and
  incoming messages and packs are written in batches.
- **IRC parsing.** Use `github.com/ergochat/irc-go/ircmsg` (MIT) over Go TCP
  and TLS dialers. The network worker owns CAP, SASL PLAIN and reconnects.

## Architecture

- `cmd/webircchat` owns startup, signal handling, HTTP shutdown and database
  lifetime. The runtime contains a static Go binary and the Vite bundle.
- `internal/config` reads environment variables and validates settings and
  network patches. `internal/models` separates public snapshots from private
  records. Passwords and perform commands stay out of public network objects.
- `internal/parser` parses IRC URLs, XDCC requests, announcements and wait
  messages. History masks NickServ credentials when reading old messages.
- `internal/db` uses one SQLite connection through `database/sql` and
  `modernc.org/sqlite`, without CGO. It holds the pack search index and the
  batched message writer described below.
- `internal/yamlstore` loads the editable files and saves changes by atomic
  rename.
- `internal/alerts` raises, delays, resolves, acknowledges, purges and exports
  alerts, and caps the table at 500 rows.
- `internal/irc` holds network, buffer and unread state, parses slash commands
  and masks credentials. Its `Transport` interface opens connections and
  writes lines. Each network has a worker with a bounded send queue and a
  socket reader. Disconnect cancels the dial or retry and joins both before
  state is cleared. Flood bans and four disconnects in two minutes pause
  retries until a manual connect.
- `internal/queue` requests packs, matches DCC offers, retries, and runs
  extractions one at a time. It persists transfers and offers. Its lock is never
  held while connecting, because connection workers call into the queue.
- `internal/dcc` receives files over active TCP, TLS SSEND and passive TCP, and
  resumes partial files.
- `internal/extractor` runs `tar`, `unzip`, `7z` and `unrar` on finished
  archives. `internal/fsutil` moves results into place without overwriting, also
  between mounts.
- `internal/httpapi` serves the client through `net/http`, authenticates API
  and WebSocket requests and broadcasts events. Handlers depend only on the
  `IrcService` and `QueueService` interfaces, so M3 and M4 do not change them.
  Each WebSocket has one writer and a bounded queue. A client that falls
  behind is dropped and reconnects for a fresh snapshot.

### Pack search

`pack_search` is an FTS5 trigram index over the filename, bot and channel of
`channel_packs`. Triggers keep it current, including network cascades, and
skip repeated announcements that change only the timestamp. Startup builds the
index if the database has none.

A pack matches if every term is a substring of its filename, bot or channel.
`LIKE` defines the result, with ASCII case folding and literal `%`, `_` and
`\`. Terms of three or more characters narrow the candidates through the index
first. Terms of one or two characters have no trigram and use `LIKE` alone. If
the index reports 5,000 or more candidates, the search scans packs from newest
to oldest instead, which fills the 500-result limit sooner.

On a Ryzen 9 7940HS with 100,000 packs, a selective search takes about 1 ms, a
term that matches every pack about 2 ms, and a one or two character term with
no match about 40 ms, because it scans the table. Reproduce with
`go test -run XXX -bench . ./internal/db`.

### Batched writes

`MessageBatcher` collects messages and their packs and commits them in one
transaction every 200 ms or 50 messages. The caller that fills a batch writes
it, so a slow disk slows producers instead of growing memory. The callback
receives committed messages in order with their IDs. If a batch fails, its
messages are saved one by one so that one bad row does not lose the others.
`Flush` commits everything added so far and `Close` drains the buffer. Batches
of 50 store about 20,000 announcements per second on the same machine, against
3,000 with one transaction each.

## Milestones

1. **Foundation (M1), done.** Go module, config, models, parser, SQLite, YAML
   stores, static client, authentication, REST subset, WebSocket snapshot and
   a separate Docker image.
2. **API parity (M2), done.** Every REST route and WebSocket action of v1,
   FTS5 pack search, batched writes, alerts, archive passwords, factory reset,
   queue and offer state. See [M2 scope](#m2-scope).
3. **IRC engine (M3), done.** Live TCP/TLS, SASL, NickServ, CTCP, channel
   state, reconnect and flood protection, session restore, batched pack
   indexing, live bot filtering and departure pruning. DCC SEND, SSEND and
   ACCEPT are forwarded to an optional M4 hook.
4. **DCC and XDCC (M4), done.** Request engine, active, TLS and passive DCC,
   DCC RESUME, `splice(2)` receive path, and archive extraction. See
   [M4 scope](#m4-scope).
5. **Cutover (M5).** Compare both servers against shared API, WebSocket, IRC,
   and DCC fixtures. Benchmark CPU, memory, throughput and latency under
   identical workloads. Document how to move an existing `/config`, test amd64
   and arm64 images, then replace the Node server on `main` and switch Docker
   and GHCR publishing.

## M2 scope

All routes are under `${BASE_PATH}/api`. [api.md](api.md) describes the
payloads.

| Area | Routes |
| --- | --- |
| Server | `GET /config`, `GET /state`, `POST /reset` |
| Files | `GET /presets`, `GET /request-rules`, `GET`/`PUT`/`PATCH` on `/ui-prefs` and `/extract-passwords` |
| Settings | `GET`/`PUT`/`PATCH /settings` |
| Networks | `GET`/`POST /networks`, `GET`/`PUT`/`PATCH`/`DELETE /networks/{id}` |
| IRC actions | `POST /networks/{id}/` + `connect`, `disconnect`, `send`, `nickserv`, `read` |
| Buffers | `GET /networks/{id}/` + `buffers`, `channels`, `messages` |
| Alerts | `GET /alerts`, `GET /alerts/export`, `POST /alerts/{id}/ack`, `POST /alerts/ack-all`, `POST /alerts/purge` |
| Transfers | `GET`/`POST /xdcc/transfers`, `GET`/`PATCH`/`DELETE /xdcc/transfers/{id}`, `POST /xdcc/transfers/{id}/` + `pause`, `resume`, `cancel`, `retry`, `POST /xdcc/transfers/` + `resume-all`, `auto-resume`, `clear` |
| Offers | `GET /xdcc/offers`, `POST /xdcc/offers/{id}/accept`, `POST /xdcc/offers/{id}/reject` |
| Smart paste and search | `POST /xdcc/parse`, `POST /xdcc/import`, `GET /xdcc/search` |

`/ws` sends `init_state`, broadcasts updates and accepts `send` and
`mark_read`. An invalid or failed action returns an `error` event to its sender.
`GET /search` and `GET /history` remain as aliases from M1.

## M3 session and queue behavior

`session.yml` records desired membership by network ID with a host fallback.
Shutdown preserves the snapshot. An explicit disconnect overrides startup
defaults. Networks without a saved entry connect when `autoConnect` is set or
a transfer is queued. Registration joins the union of autojoin, restored and
queued channels. Factory reset removes the snapshot.

Differences from v1:

- Archive passwords live in `extract-passwords.txt` as UTF-8, one verbatim password per line.
  The editor preserves blank lines and duplicates. Extraction skips blank lines
  and tries each distinct password once, in file order.
- Validation errors are short messages instead of Zod issue lists.

## M4 scope

### Downloads

- Limits, timeouts, the 6 second retry delay, bot notices and the SSEND to SEND
  fallback follow v1. Adding, resuming or retrying a pack connects its network
  and joins its channel. An explicit disconnect is respected until then.
- Pausing or shutting down closes the socket at once and keeps the partial file.
- ACKs are 4 bytes, or 8 for files over 4 GiB. Intermediate ACKs have their own
  goroutine, so a bot that never reads them cannot stall a download. The final
  ACK follows the last write.
- Passive DCC with SSL is rejected, as in v1.

### Zero-copy receive

Plain TCP downloads without a speed limit use `io.Copy` from a `LimitedReader`
over the bare `*net.TCPConn`, 8 MiB at a time with a 200 ms read deadline. Go
turns this into `splice(2)` from the socket to a pipe to the file. Two details
matter. The file must not be opened with `O_APPEND`, because Go then silently
copies through user space, so resumed downloads seek instead. The connection must
not be wrapped. TLS and speed-limited downloads use a buffer of up to 2 MiB. If a
file system rejects spliced data, the retry and later downloads use it too.

`TestSpliceIsUsed` guards this with the `rchar` counter of `/proc/self/io`: about
150 bytes of a 64 MiB download pass through user space, against all of them with
the buffer. `strace` shows matching pairs of `splice` calls.

Receiving 1 GiB from a separate process over loopback on a Ryzen 9 7940HS:

| Destination | Mode | Throughput | CPU time |
| --- | --- | --- | --- |
| ext4 | splice | 2,400 MB/s | 0.46 s |
| ext4 | buffered | 2,250 MB/s | 0.49 s |
| tmpfs | splice | 3,540 MB/s | 0.31 s |
| tmpfs | buffered | 1,670 MB/s | 0.65 s |

On a disk file system most of the time goes to the page cache, which splice does
not avoid, so the saving there is small. At 1 Gbit/s either mode needs about 5% of
one core, without the cost of a real network card. Reproduce with `go test -run XXX -bench . ./internal/dcc`.

### Extraction

- Archives stay in the incomplete directory until extraction finishes. Output is
  staged there too and then moved, so the download folder never shows partial
  results. RAR volumes are the exception, because they have to be collected.
- Passwords come from `extract-passwords.txt` verbatim, after an attempt without
  one.
- Archives with absolute paths or `..` are refused before extraction. Links that
  resolve outside of the output are deleted, as are devices and pipes.
- An interrupted extraction is not repeated. The next start moves the archive to
  the download folder and deletes the unfinished output.

Differences from v1:

- The last volume of a RAR set to finish starts the extraction. v1 tried the first
  volume at once. While volumes are missing, transfers complete without an alert.
- A RAR with readable file names but encrypted contents now tries the saved
  passwords. v1 reported a generic failure.
- Zip archives with AES encryption, or with only some files encrypted, work.
- Removing a transfer during extraction moves its archive to the download folder
  instead of leaving it in the incomplete directory.

As in v1, the server treats `prompt` like `requested_only`: offers for requested
packs start without asking, although the settings page says otherwise.

### Image

`Dockerfile.go` adds `tar`, `unzip`, `7z`, `xz`, `bzip2`, `gzip`, `zstd` and
`unrar`. The amd64 image grows from 34.1 MB to 48.0 MB, or from 9.6 MB to 13.9 MB
compressed. The v1 image is 360 MB, or 68 MB compressed.

## Running the Go backend

Build from the repository root. This example uses a fresh volume and binds
only to localhost.

```sh
docker build -f Dockerfile.go -t webircchat:go-v2 .
docker run --rm -p 127.0.0.1:9000:9000 -v webircchat-v2:/config webircchat:go-v2
```

Open `http://127.0.0.1:9000/`. Both `/healthz` and the health endpoint
under `BASE_PATH` are public. The static client can load before login.
`AUTH_USERNAME` and `AUTH_PASSWORD` behave as in v1. The Go backend also accepts
`WEBIRC_USERNAME` and `WEBIRC_PASSWORD` as fallbacks.

To try v2 with existing data, stop v1 and copy the complete config directory,
including any SQLite sidecar files. Mount the copy at `/config` and keep the
original for rollback. Never run two backends on the same directory.

## Verification

Run the following from the repository root with Docker and Node installed. The
race detector needs CGO, and the release build does not.

```sh
docker run --rm -v "$PWD:/src" -w /src/packages/server-go golang:1-bookworm \
  sh -ec 'go vet ./... && go test -race ./... && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /tmp/webircchat ./cmd/webircchat'
npm ci
npm run build && npm test
```

Extractor tests skip formats whose tool is missing, and the Go image has only
`tar`. To cover all formats, run the compiled tests in the runtime image:

```sh
docker build -f Dockerfile.go -t webircchat:go-v2 .
docker run --rm -v "$PWD:/src:ro" -v webircchat-tests:/out -w /src/packages/server-go -e CGO_ENABLED=0 \
  golang:1-bookworm go test -c -o /out/ ./internal/extractor ./internal/queue
for p in extractor queue; do
  docker run --rm --entrypoint "/out/$p.test" -v "$PWD:/src:ro" -v webircchat-tests:/out \
    -w "/src/packages/server-go/internal/$p" webircchat:go-v2
done
docker volume rm webircchat-tests
```
