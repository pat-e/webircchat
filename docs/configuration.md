# Configuration & Development

## Environment variables

| Variable | Default | Description |
| --- | --- | --- |
| `PORT` | `9000` | HTTP / WebSocket listening port inside the container. |
| `HOST` | `0.0.0.0` | Bind address inside the container (bind `127.0.0.1:9000:9000` on the host when behind a reverse proxy). |
| `BASE_PATH` | *(empty)* | Optional URL subpath prefix, e.g. `/irc`. Both `/irc` and `/irc/` work; `/irc` redirects to `/irc/`. |
| `AUTH_USERNAME` | *(empty)* | Optional username paired with `AUTH_PASSWORD`. When set, built-in sign-in requires both username and password. |
| `AUTH_PASSWORD` | *(empty)* | Optional built-in password for standalone use. Leave empty when behind Authelia or another SSO proxy. |
| `EXTERNAL_AUTH` | *(empty)* | Optional display label for external reverse-proxy authentication shown in Settings (e.g. `Authelia`, `Nginx Basic Auth`). |
| `CONFIG_DIR` | `/config` *(prod)* / `./data/config` *(dev)* | Directory storing `webircchat.db` (networks, settings, scrollback, transfer history, pack index). Keep private. |
| `DOWNLOAD_DIR` | `/irc/downloads` *(prod)* / `./data/irc/downloads` *(dev)* | Completed XDCC downloads. |
| `INCOMPLETE_DIR` | `/irc/incomplete` *(prod)* / `./data/irc/incomplete` *(dev)* | In-progress transfers (moved atomically to `DOWNLOAD_DIR` when complete). |
| `HISTORY_LIMIT` | `2000` | Maximum stored chat messages per channel / conversation. |
| `PUID` / `PGID` | `1000` / `1000` | User and group ID the container runs as (controls file ownership on mounted volumes). |
| `UMASK` | `002` | File creation mask inside the container. |
| `TZ` | `UTC` | Container timezone (used for log timestamps). |
| `DCC_PASSIVE_ENABLED` | `false` | Initial default for Passive / Reverse DCC (can be toggled later in **Settings**). |
| `DCC_PASSIVE_PORT_MIN` | `50000` | Start of the TCP port range used for Passive DCC listeners. |
| `DCC_PASSIVE_PORT_MAX` | `50020` | End of the TCP port range used for Passive DCC listeners. |
| `DCC_PUBLIC_IP` | *(auto-detect)* | Public IPv4 address advertised to bots during Passive DCC. |

Settings changed in the web UI are persisted in SQLite and take precedence over environment defaults.

## Subpath routing & reverse proxy

When `BASE_PATH=/irc` is set:
- The web client loads from `/irc/` with relative asset paths.
- REST API endpoints live under `/irc/api/*`.
- WebSocket upgrades live at `/irc/ws`.
- Health checks respond on both `/healthz` and `/irc/healthz` (always unauthenticated).

Forward the full path (including `BASE_PATH`) and enable HTTP/1.1 WebSocket upgrades with a generous read timeout (e.g. `3600s`). See [docs/sbox-pack.md](sbox-pack.md) for a ready-to-use nginx snippet.

## Optional built-in authentication & external SSO

- **Built-in authentication:** Set `AUTH_PASSWORD` (and optionally `AUTH_USERNAME`) for standalone deployments:
  - The static client shell loads without credentials so the login modal can render.
  - All `/api/*` and `/ws` requests require `Authorization: Bearer <token>`, HTTP Basic auth, or `?token=<token>` on the WebSocket URL. When `AUTH_USERNAME` is set, `<token>` is `<username>:<password>` (and HTTP Basic must match both); otherwise `<token>` is `<password>`.
  - Avoid logging query strings in reverse-proxy access logs when using `?token=`.
- **External SSO / reverse proxy:** Leave `AUTH_PASSWORD` empty when protecting `/irc/` externally (e.g. Authelia, Authentik, Nginx Basic Auth) and set `EXTERNAL_AUTH=Authelia` (or your proxy label) so **Settings → Server paths** shows it as externally secured.

## Client identity & CTCP VERSION

On a fresh install, an optional **Quick setup** modal helps you pick a custom default nick/username (and can be reopened anytime from **Settings → Default IRC identity → First-start setup guide**). Under the same card, **CTCP VERSION reply** defaults to `WebIRCChat 1.1` with presets (`HexChat 2.16.1`, `mIRC v7.75`, `Irssi 1.4.5`, `WeeChat 4.2.2`, `AdiIRC 4.2`) or a custom string.

## Manual channel requests

On startup the server copies the [three active rules](../request-rules.yml) to `/config/request-rules.yml` if missing. For matching packs, Search and chat open a copy-and-paste helper instead of sending an automatic XDCC request.

```yaml
rules:
  - host: "example.net"
    announceChannel: "#packs"
    requestChannel: "#requests"
    commandPrefix: "!get"
    sslCommandPrefix: "!sget"
```

Quote channel names so YAML keeps the `#`. The optional `host` matches part of a server name. Omit it for all networks. The file is the entire rule list. Edit or delete individual entries, or use `rules: []` to disable all helpers. Remove the obsolete `includeBuiltIn` flag to avoid triggering the [legacy template upgrade](migration.md). The image file is used only when the runtime file is missing. To discover commands, read the channel topic or type `!help` in its companion chat channel.

Click **Refresh** in Search or reload the page after editing. No restart is needed. Check `GET /api/request-rules` for active rules and configuration warnings.

## Network presets

Startup copies missing [`presets.yml`](../presets.yml) and [`presets_manual.yml`](../presets_manual.yml) into `CONFIG_DIR` (normally `/config`). Edit `/config/presets.yml` to change or remove any of the 15 shipped networks. The image defaults apply only if this file is missing. Reopen **Add network** to reload both files live.

Use `/config/presets_manual.yml` for custom servers. A matching host (case-insensitive) and port replaces the entire default entry. TLS defaults to true, with port 6697 for TLS and 6667 otherwise. Set `includeDefaults: false` to show only manual entries. The old name `includeBuiltIn` is accepted in this file.

```yaml
includeDefaults: true
presets:
  - name: My Private IRC
    host: irc.example.org
    port: 6697
    tls: true
    autoJoin: ["#welcome", "#chat"] # quote channels so YAML keeps the #
```

**Factory Reset** deletes `presets_manual.yml`, saved networks, history, alerts, pending queue and preferences. It keeps downloads, `presets.yml`, `request-rules.yml` and `extract-passwords.txt`. Missing defaults are restored on reset. The manual template returns on the next server start.

## Session auto-rejoin (`session.yml`)

As you connect to networks and join or part channels, `webircchat` automatically keeps `${CONFIG_DIR}/session.yml` (normally `/config/session.yml`) up to date. On container restart or reboot, it reconnects to the networks and channels listed there so you pick up right where you left off.

- **Clean start:** Stop the container and delete `/config/session.yml` — on next start, `webircchat` uses only each network's saved `Auto-connect` and `Auto-join` settings.
- **Manual edits:** Stop the container and edit `/config/session.yml` (e.g. with `nano`) to add/remove channels or set `connected: false` for a network before starting it back up.

## Download queue (`downloads-queue.yml`)

Downloads pause after a restart by default to limit disk activity at boot. In **Downloads**, choose **Resume** or **Resume all** to request packs again. Partial files stay in `INCOMPLETE_DIR` for `DCC RESUME`. Enable **Auto-resume** on individual packs or the whole current queue to request them automatically after a restart. New downloads always start with this option off.

The queue is saved separately from the IRC session in `${CONFIG_DIR}/downloads-queue.yml`. Stop the container before editing the file. Set `autoResume` to `true` or `false`, remove a pack to cancel it, or delete the file to cancel all pending downloads on next startup. Completed and failed history stays in SQLite. On the first upgrade from a version without a queue file, existing unfinished transfers are imported paused.

## Auto-extract & archive passwords (`extract-passwords.txt`)

Enable **Auto-extract archives on download complete** in **Settings → Downloads** to unpack `.tar`, `.tar.gz`/`.tgz`, `.tar.bz2`, `.tar.xz`, `.tar.zst`, `.rar` (including multi-part & nested RAR-inside-TAR), `.zip`, and `.7z` archives automatically.

- **Clean staging:** Archives stay and extract inside `INCOMPLETE_DIR` (`/irc/incomplete`); only the final extracted output (and the source archive if *Delete source archive* is off) is moved to `DOWNLOAD_DIR` (`/irc/downloads`).
- **Password list:** On first startup, `webircchat` creates an empty `${CONFIG_DIR}/extract-passwords.txt` (one password per line; blank lines are ignored, with no comment syntax so passwords starting with `#` work literally). You can edit it from **Settings → Downloads → Archive passwords** or directly on disk — it is re-read fresh on every extraction with no restart needed.

## Synced UI preferences (`ui.yml`)

Your muted channels/bots (including timed mutes), protected chats (`keepUnread`), hidden queries, announce filter, and network sort order are stored server-side in `${CONFIG_DIR}/ui.yml` (normally `/config/ui.yml`) and synced live across browsers and devices. Stop the container and delete `/config/ui.yml` to reset UI preferences to defaults, or edit it directly.

## Passive / Reverse DCC

Standard DCC `SEND` uses outbound TCP connections from your server to the bot and requires **no inbound ports**.

Only enable Passive / Reverse DCC if you download from bots that sit behind NAT (`port = 0`):
1. Publish and allow the TCP port range (default `50000–50020`) through Docker and your firewall.
2. Enable **Passive / Reverse DCC** in **Settings** (or via `DCC_PASSIVE_ENABLED=true`).
3. Optionally set **Public IP override** if auto-detection doesn't match your server's external IPv4 address.

## Local development

Requires Node 20 and npm 9+.

```sh
npm ci
npm run build
npm test
```

Run the server and Vite dev client side by side:

```sh
npm run dev        # Fastify server on :9000
npm run dev:client # Vite dev server (proxies /api and /ws to :9000)
```

To test a production build under a subpath locally:

```sh
npm run build
BASE_PATH=/irc npm start
```
