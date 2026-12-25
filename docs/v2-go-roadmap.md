# WebIRCChat v1.2 Go architecture and roadmap

WebIRCChat runs the Go backend in `packages/server-go` with the React client
and shared JSON contracts. See [migration](migration.md) for backup and server
migration details.

## Storage and IRC

- **SQLite with WAL.** The server creates missing columns and the FTS5 index
  when opening a v1 database. Keep a stopped backup for rollback.
- **Editable files.** `/config` keeps `presets.yml`, `presets_manual.yml`,
  `request-rules.yml`, `ui.yml`, `downloads-queue.yml` and `session.yml` as
  YAML. Keep `extract-passwords.txt` as bare UTF-8 text with one verbatim
  password per line. Spaces, punctuation and `#` are literal.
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
- `internal/db` uses `database/sql` and `modernc.org/sqlite`, without CGO. One
  connection writes. Reads, searches and checkpoints have their own connections
  and do not wait for it. It holds the pack search index and the batched message
  writer described below.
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
  extractions one at a time. It persists transfers and keeps offers in memory. Its lock is never
  held while connecting, because connection workers call into the queue.
- `internal/dcc` receives files over active TCP, TLS SSEND and passive TCP, and
  resumes partial files.
- `internal/extractor` runs `tar`, `unzip`, `7z` and `unrar` on finished
  archives. `internal/fsutil` moves results into place without overwriting, also
  between mounts.
- `internal/httpapi` serves the client through `net/http`, authenticates API
  and WebSocket requests and broadcasts events. Handlers depend only on the
  `IrcService` and `QueueService` interfaces.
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
first. Shorter terms have no trigram and only filter the candidates of the other
terms. What makes a search slow on a hard disk is the number of packs it reads,
so the number of candidates decides how to find the newest 500:

- Up to 1,000 candidates are all read and sorted.
- With more, the search walks the index of `updatedAt` from newest to oldest and
  reads only packs that are candidates.
- If a quarter of all packs or more are candidates, or if every term is short,
  it first tries the newest 4,000 packs, which is usually enough. Without a
  longer term, the fallback reads the whole table in order.

`pack_facets` holds the number of packs for each network, channel and bot.
Triggers keep it current. Search takes the filters and the total from it, and
excludes packs of bots that are offline before it applies the limit. The browser
cancels a search when the user starts another one or leaves the page, and the
server then interrupts SQLite.

`go test -run XXX -bench . ./internal/db` measures searches in 100,000 packs.

### Hard disks

- The database file is read once a minute to keep it in the page cache. See
  `WEBIRCCHAT_DB_WARMUP` in [configuration](configuration.md). Its descriptor
  stays open until shutdown, because closing it would drop SQLite's file locks.
- A repeated announcement writes nothing to the pack index if the pack is
  unchanged and its `updatedAt` is less than 24 hours old.
- The writer has a page cache of up to 128 MB for the pages that ingestion keeps
  changing. A larger one would mostly duplicate the page cache of the kernel. See
  `WEBIRCCHAT_DB_CACHE_MB`.
- A background connection checkpoints the write-ahead log every two minutes. The
  writer does so itself only at 8,000 pages.
- Packs of offline bots are hidden at once and deleted after 10 minutes, at most
  1,000 per second.

### Batched writes

`MessageBatcher` collects messages and their packs and commits them in one
transaction every 200 ms or 50 messages. The caller that fills a batch writes
it, so a slow disk slows producers instead of growing memory. The callback
receives committed messages in order with their IDs. If a batch fails, its
messages are saved one by one so that one bad row does not lose the others.
Pruning follows in separate steps, so that rows are archived before they are deleted.
It runs once for every 50 new rows of a kind in a buffer.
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
   ACCEPT are forwarded to the queue.
4. **DCC and XDCC (M4), done.** Request engine, active, TLS and passive DCC,
   DCC RESUME, `splice(2)` receive path, and archive extraction. See
   [M4 scope](#m4-scope).
5. **Cutover (M5), done.** The root Dockerfile builds the Go backend and
   React client. GitHub Actions gates publication on both the npm and Go
   checks. Pushes to `main` publish `latest` and a commit tag to GHCR.
   Version tags such as `v1.2` publish their tag and a commit tag. The
   supported image platform is `linux/amd64`.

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

- With `prompt`, even matched offers wait for approval in Downloads.
  Acceptance continues the original transfer, rejection cancels it and
  expiry fails it. The default `requested_only` policy still automatically
  accepts matching offers.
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

On Linux, a transfer that fills a whole 8 MiB chunk within one 200 ms deadline
(40 MB/s) sets `SO_RCVLOWAT` to 256 KiB, so that the kernel wakes the reader once
per 256 KiB instead of once per packet. Any shorter chunk and the end of the file
set it back to 1, so slow transfers and the last bytes are never held back. If the
kernel refuses the option, the transfer continues without it.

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

### Image

The root `Dockerfile` builds a static Go binary and the React bundle in
separate stages. The Alpine runtime includes `tar`, `unzip`, `7z`, `xz`,
`bzip2`, `gzip`, `zstd` and `unrar`. The amd64 image is about 48 MB
(13.9 MB compressed). The entrypoint prepares the mounts and runs
`su-exec "$PUID:$PGID" /usr/local/bin/webircchat` so config and downloads
share an owner.

## Running the Go backend

Build from the repository root. This example uses a fresh volume and binds
only to localhost.

```sh
docker build -t webircchat:v1.2-rc .
docker run --rm -p 127.0.0.1:9000:9000 -v webircchat-v12:/config webircchat:v1.2-rc
```

Open `http://127.0.0.1:9000/`. Both `/healthz` and the health endpoint
under `BASE_PATH` are public. The static client can load before login.
`AUTH_USERNAME` and `AUTH_PASSWORD` behave as in v1. The Go backend also accepts
`WEBIRC_USERNAME` and `WEBIRC_PASSWORD` as fallbacks.

To upgrade from Node v1, stop the old container and copy the complete config directory,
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

Extractor tests skip formats whose tool is missing, and the Go image lacks some
extractors. To cover all formats, run the compiled tests in the runtime image:

```sh
docker build -t webircchat:v1.2-rc .
docker run --rm -v "$PWD:/src:ro" -v webircchat-tests:/out -w /src/packages/server-go -e CGO_ENABLED=0 \
  golang:1-bookworm go test -c -o /out/ ./internal/extractor ./internal/queue
for p in extractor queue; do
  docker run --rm --entrypoint "/out/$p.test" -v "$PWD:/src:ro" -v webircchat-tests:/out \
    -w "/src/packages/server-go/internal/$p" webircchat:v1.2-rc
done
docker volume rm webircchat-tests
```
