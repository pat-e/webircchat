# WebIRCChat

WebIRCChat is a self-hosted, single-user IRC client and XDCC download manager built for Docker. The Go backend stays connected to your IRC networks and handles downloads in the background even when you close your browser. The Alpine image is ~48 MB on `linux/amd64`.

![WebIRCChat chat view](docs/images/chat-preview.png)

## What it does

- **Persistent IRC chat** — Stays connected to multiple networks in the background with SQLite scrollback, long-history text/gzip archives, mIRC colors/formatting, nick tab-completion, NickServ & SASL helper, `/list` channel browser (direct join, banned-channel markers, warmup cooldowns), Streamer Mode, Alerts history, and Discord-style right-click mute/filter menus synced across browsers.
- **Managed XDCC downloads** — Active & Passive (Reverse) DCC, TLS-encrypted `DCC SSEND`, `DCC RESUME`, 64-bit ACKs for >4 GB files, per-bot concurrency limits, automatic retries, paused-on-restart safety, optional auto-extract (`.tar*`, `.rar`, `.zip`, `.7z`, nested RARs, literal password list), auto-closing bot PMs after completed transfers, and safe atomic or cross-mount moves (`incomplete/` → `downloads/`, including remote SMB/NFS NAS shares).
- **Smart Paste & direct channel requests** — Paste `irc://...` links or `/msg Bot xdcc send|ssend|batch ...` lines to connect, join, and queue automatically—or click **`!get`** / **`!sget`** straight from Search and chat for companion channels configured in `request-rules.yml`.
- **Channel Pack Browser & Search** — Passively indexes up to 2,000,000 packs in RAM from your joined channels (with announce, join/part/quit, and custom `!cmd` / `nick:` / text spam filters), excludes terms with `!word`, sorts by announcement time (newest or oldest first), exports results to a clean `.txt` file, and keeps listings fresh via bot removal notices, offline-bot pruning, and optional stale-pack expiry.
- **Built for Docker & reverse proxies** — Small Alpine (`linux/amd64`) image with `PUID`/`PGID`/`UMASK`/`TZ`, clean subpath support (`BASE_PATH=/irc`), optional built-in auth (`AUTH_PASSWORD` + optional `AUTH_USERNAME`), and `EXTERNAL_AUTH` support when behind Authelia or Nginx Basic Auth.

### How it stays light on disk and fast on Search

Human chat messages and app state are batched into SQLite (WAL mode), while the **pack index** (up to 2,000,000 packs by default), **XDCC bot announcements**, **`join`/`part`/`quit`/`nick` events**, and **custom-filtered channel spam** live strictly in RAM. Monitoring busy announce channels produces zero live disk writes—keeping HDDs and SSDs quiet—and searching hundreds of thousands or millions of packs finishes in milliseconds. The pack index is persisted to `/config/packs.bin.gz` once a day (configurable in **Settings**, default `04:10`) and automatically on clean shutdown.

On Linux, unencrypted TCP downloads without a speed limit use zero-copy `splice(2)` with adaptive `SO_RCVLOWAT` batching on fast transfers; TLS and rate-limited transfers use a userspace buffer.

> **Upgrading from v1.2.18–v1.2.19?** `WEBIRCCHAT_DB_WARMUP` is no longer needed now that the pack index lives in memory. If it is still in your Compose file, WebIRCChat safely ignores it—you can remove it whenever you like.

## Quick start

Run with Docker Compose (works on any Linux host or NAS such as UGREEN, Synology, Unraid, or Portainer):

```sh
docker compose up -d
```

Then open **http://\<your-server-or-nas-ip\>:9000/**.

- **[docker-compose.yml](docker-compose.yml)** — General-purpose Compose file with plain comments for NAS & home servers (change `./config`, `./irc`, `PUID`/`PGID`, and `TZ` to match your system, and uncomment `AUTH_PASSWORD` to enable the built-in login screen).
- **[docker-compose.sbox.yml](docker-compose.sbox.yml)** — Localhost-only (`127.0.0.1:9000`) Compose file for `sbox` / reverse-proxy setups (nginx + Authelia).

By default, Compose pulls `ghcr.io/pat-e/webircchat:latest` (or pin a release tag such as `ghcr.io/pat-e/webircchat:v1.3.11`). Compose uses the following mounts:

| Host path | Purpose |
| --- | --- |
| `./config` | SQLite database, pack index (`packs.bin.gz`), `presets.yml`, `presets_manual.yml`, `request-rules.yml`, `session.yml`, `downloads-queue.yml`, `ui.yml`, `extract-passwords.txt`, and `custom-filters.txt`. Keep private. |
| `./irc/incomplete` | Active transfers and auto-extract staging (created automatically). |
| `./irc/downloads` | Completed files (same `/irc` mount as `incomplete` for instant atomic moves, or a separate SMB/NFS NAS mount). |
| `./irc/chatlogs` | Exported `.txt` chatlogs and `.txt`/`.gz` spillover archives. |

The entrypoint runs the server and extractors as `PUID:PGID` via `su-exec`. Keep `/config/extract-passwords.txt` and `/config/custom-filters.txt` as bare UTF-8 plain text, one entry per line (`#` is literal, never treated as a comment).

*(To build locally instead of pulling from GHCR, uncomment `build: .` in [docker-compose.yml](docker-compose.yml) and run with `--build`.)*

Edit [`/config/presets.yml`](presets.yml) to change or remove the 15 shipped networks. Add custom servers in [`/config/presets_manual.yml`](presets_manual.yml). Matching hosts and ports override defaults. Set `includeDefaults: false` in the manual file to hide all defaults. Reopen **Add network** to reload.

**Factory Reset** clears saved networks, history, alerts, the pack index, the pending queue, preferences, and `presets_manual.yml`. It keeps downloads, `presets.yml`, `request-rules.yml`, `extract-passwords.txt`, and `custom-filters.txt` (empty or delete those files if you want to clear them too).

Edit [`/config/request-rules.yml`](request-rules.yml) to configure direct 1-click channel requests (such as `!get` / `!sget` in `#beast-chat` or `#THE.LOUNGE`) for packs announced in companion channels. Remove individual rules or set `rules: []` to fall back to standard `/msg <bot> xdcc send` everywhere. Click **Refresh** in Search or reload the page to apply changes.

## Documentation

- [sbox-pack integration](docs/sbox-pack.md) — Compose profile fragment, nginx `/irc/` WebSocket + Authelia config, and Passive DCC notes
- [Configuration & development](docs/configuration.md) — Environment variables, subpath routing, auth, Passive DCC, remote SMB/NFS downloads, and running from source
- [Backup & server migration](docs/migration.md) — Moving `/config` (and optionally `/irc`) cleanly between Docker hosts
- [REST API & WebSocket reference](docs/api.md) — Endpoints and realtime WebSocket event protocol
- [Go architecture and verification](docs/v2-go-roadmap.md) — Milestones, benchmarks and Docker test commands
