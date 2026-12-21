# webircchat (Beta)

> [!WARNING]
> **Early Beta:** This project is under active development and hasn't been tested across every IRC network, bot, or edge case yet. Back up `/config` before upgrading.

A lightweight, single-user **Web IRC client** with a built-in **XDCC download manager**, designed to run in Docker on your home server, VPS, or seedbox (such as [`sbox-pack`](https://github.com/pat-e/sbox-pack)).

Use it like a classic always-connected IRC client (think The Lounge, mIRC, or HexChat) **and** download files directly to your server's disk without keeping your browser open.

## What it does

- **Persistent IRC chat** — Stays connected to multiple networks in the background with SQLite scrollback, mIRC colors/formatting, nick tab-completion, NickServ & SASL helper, `/list` channel browser (direct join, banned-channel markers, warmup cooldowns), Streamer Mode, Alerts history, and Discord-style right-click mute/filter menus synced across browsers.
- **Managed XDCC downloads** — Active & Passive (Reverse) DCC, TLS-encrypted `DCC SSEND`, `DCC RESUME`, 64-bit ACKs for >4 GB files, per-bot concurrency limits, automatic retries, paused-on-restart safety, optional auto-extract (`.tar*`, `.rar`, `.zip`, `.7z`, nested RARs, literal password list), and safe atomic moves (`incomplete/` → `downloads/`).
- **Smart Paste & `irc://` quick-connect** — Paste `irc://...` links or `/msg Bot xdcc send|ssend|batch ...` lines copied from your favorite search sites; `webircchat` connects to the server, joins the channel, and queues every pack automatically.
- **Channel Pack Browser & Search** — Passively indexes packs announced by bots in your joined channels (with channel announce & join/part/quit filters) and automatically prunes packs if a bot goes offline for more than 10 seconds.
- **Built for Docker & reverse proxies** — Small Alpine (`linux/amd64`) image with `PUID`/`PGID`/`UMASK`/`TZ`, clean subpath support (`BASE_PATH=/irc`), optional built-in auth (`AUTH_PASSWORD` + optional `AUTH_USERNAME`), and `EXTERNAL_AUTH` support when behind Authelia or Nginx Basic Auth.

## Quick start

Run with Docker Compose as the user who should own the downloaded files:

```sh
PUID="$(id -u)" PGID="$(id -g)" docker compose up -d
```

Then open **http://127.0.0.1:9000/**.

By default, [docker-compose.yml](docker-compose.yml) pulls `ghcr.io/pat-e/webircchat:latest` (versioned tags such as `ghcr.io/pat-e/webircchat:v1.1-beta` are also published) and keeps all data neatly separated from your home directory:

| Host path | Purpose |
| --- | --- |
| `./config` | SQLite database, `presets.yml`, `presets_manual.yml`, `request-rules.yml`, `session.yml`, `downloads-queue.yml`, `ui.yml`, and `extract-passwords.txt`. Keep private. |
| `~/irc/incomplete` | Active transfers and auto-extract staging. |
| `~/irc/downloads` | Completed files (same mount as `incomplete` for instant atomic moves). |

*(To build locally instead of pulling from GHCR, uncomment `build: .` in [docker-compose.yml](docker-compose.yml) and run with `--build`.)*

Edit [`/config/presets.yml`](presets.yml) to change or remove the 15 shipped networks. Add custom servers in [`/config/presets_manual.yml`](presets_manual.yml). Matching hosts and ports override defaults. Set `includeDefaults: false` in the manual file to hide all defaults. Reopen **Add network** to reload.

**Factory Reset** clears saved networks, history, alerts, the pending queue, preferences and `presets_manual.yml`. It keeps downloads, `presets.yml`, `request-rules.yml` and `extract-passwords.txt`.

Edit [`/config/request-rules.yml`](request-rules.yml) to open a copy-and-paste helper for packs that require manual requests. Remove individual rules or set `rules: []` to disable all helpers. Click **Refresh** in Search or reload the page to apply changes.

## Documentation

- [sbox-pack integration](docs/sbox-pack.md) — Compose profile fragment, nginx `/irc/` WebSocket + Authelia config, and Passive DCC notes
- [Configuration & development](docs/configuration.md) — Environment variables, subpath routing, auth, Passive DCC, and running from source
- [Backup & server migration](docs/migration.md) — Moving `/config` (and optionally `/irc`) cleanly between Docker hosts
- [REST API & WebSocket reference](docs/api.md) — Endpoints and realtime WebSocket event protocol
