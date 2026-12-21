# webircchat (Beta)

> [!WARNING]
> **Early Beta:** This project is under active development and hasn't been tested across every IRC network, bot, or edge case yet. Back up `/config` before upgrading.

A lightweight, single-user **Web IRC client** with a built-in **XDCC download manager**, designed to run in Docker on your home server, VPS, or seedbox (such as [`sbox-pack`](https://github.com/pat-e/sbox-pack)).

Use it like a classic always-connected IRC client (think The Lounge, mIRC, or HexChat) **and** download files directly to your server's disk without keeping your browser open.

## What it does

- **Persistent IRC chat** — Stays connected to multiple networks in the background with SQLite scrollback, mIRC colors/formatting, nick tab-completion, `/list` channel browser, and a collapsible **XDCC Bots** sidebar section so bot PMs don't clutter real chats.
- **Managed XDCC downloads** — Active & Passive (Reverse) DCC, TLS-encrypted `DCC SSEND`, `DCC RESUME`, 64-bit ACKs for >4 GB files, per-bot concurrency limits, automatic retries, optional auto-extract (`.tar*`, `.rar`, `.zip`, `.7z`, nested RARs, password list), and safe atomic moves (`incomplete/` → `downloads/`).
- **Smart Paste & `irc://` quick-connect** — Paste `irc://...` links or `/msg Bot xdcc send|batch ...` lines copied from your favorite search sites; `webircchat` connects to the server, joins the channel, and queues every pack automatically.
- **Channel Pack Browser & Search** — Passively indexes packs announced by bots in your joined channels (with an optional channel header toggle to hide announce spam from chat) and automatically prunes packs if a bot goes offline for more than 10 seconds.
- **Built for Docker & reverse proxies** — Small Alpine (`linux/amd64`) image with `PUID`/`PGID`/`UMASK`/`TZ`, clean subpath support (`BASE_PATH=/irc`), and optional built-in auth (off by default when behind Authelia).

## Quick start

Run with Docker Compose as the user who should own the downloaded files:

```sh
PUID="$(id -u)" PGID="$(id -g)" docker compose up -d
```

Then open **http://127.0.0.1:9000/**.

By default, [docker-compose.yml](docker-compose.yml) pulls `ghcr.io/pat-e/webircchat:latest` and keeps all data neatly separated from your home directory:

| Host path | Purpose |
| --- | --- |
| `./config` | SQLite database, `presets.yml`, `session.yml`, `downloads-queue.yml`, `ui.yml`, and `extract-passwords.txt`. Keep private. |
| `~/irc/incomplete` | Active transfers and auto-extract staging. |
| `~/irc/downloads` | Completed files (same mount as `incomplete` for instant atomic moves). |

*(To build locally instead of pulling from GHCR, uncomment `build: .` in [docker-compose.yml](docker-compose.yml) and run with `--build`.)*

## Documentation

- [sbox-pack integration](docs/sbox-pack.md) — Compose profile fragment, nginx `/irc/` WebSocket + Authelia config, and Passive DCC notes
- [Configuration & development](docs/configuration.md) — Environment variables, subpath routing, auth, Passive DCC, and running from source
- [REST API & WebSocket reference](docs/api.md) — Endpoints and realtime WebSocket event protocol
