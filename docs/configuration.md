# Configuration & Development

The Alpine image bundles the Go backend and the React UI into a single container. On startup, the entrypoint prepares your mounts, applies `UMASK`, and drops privileges to `PUID:PGID` via `su-exec`. Keep the entire [config directory](migration.md) together when upgrading or moving servers.

## Environment variables

| Variable | Default | Description |
| --- | --- | --- |
| `PORT` | `9000` | HTTP / WebSocket listening port inside the container. |
| `HOST` | `0.0.0.0` | Bind address inside the container (bind `127.0.0.1:9000:9000` on the host when behind a reverse proxy). |
| `BASE_PATH` | *(empty)* | Optional URL subpath prefix, e.g. `/irc`. Both `/irc` and `/irc/` work; `/irc` redirects to `/irc/`. |
| `AUTH_USERNAME` | *(empty)* | Optional username paired with `AUTH_PASSWORD`. When set, built-in sign-in requires both username and password. |
| `AUTH_PASSWORD` | *(empty)* | Optional built-in password for standalone use. Leave empty when behind Authelia or another SSO proxy. |
| `EXTERNAL_AUTH` | *(empty)* | Optional display label for external reverse-proxy authentication shown in Settings (e.g. `Authelia`, `Nginx Basic Auth`). |
| `CONFIG_DIR` | `/config` *(prod)* / `./data/config` *(dev)* | Directory storing `webircchat.db` (networks, settings, scrollback, transfer history) and `packs.bin.gz` ([pack index](#pack-index)). Keep private. |
| `DOWNLOAD_DIR` | `/irc/downloads` *(prod)* / `./data/irc/downloads` *(dev)* | Completed XDCC downloads. |
| `INCOMPLETE_DIR` | `/irc/incomplete` *(prod)* / `./data/irc/incomplete` *(dev)* | In-progress transfers (moved atomically to `DOWNLOAD_DIR` when complete). |
| `CHATLOG_DIR` | `chatlogs` beside `DOWNLOAD_DIR`, i.e. `/irc/chatlogs` *(prod)* / `./data/irc/chatlogs` *(dev)* | Exported `.txt` chatlogs, and archives of pruned messages in `archive/`. |
| `DEBUG_LOG_DIR` | The folder that holds `DOWNLOAD_DIR`, i.e. `/irc` *(prod)* / `./data/irc` *(dev)* | Dated debug trace logs (`debug-YYYY-MM-DD_HHMMSS.txt`, up to 5 MB each), written only while the debug switch in Settings is on. |
| `HISTORY_LIMIT` | `2000` | Conversation messages kept in SQLite per channel or PM (older ones spill over into [text archives](#long-history)). Bot announces and `join`/`part`/`quit`/`nick` events stay in memory instead (up to 200 per channel). |
| `PUID` / `PGID` | `1000` / `1000` | User and group ID the container runs as (controls file ownership on mounted volumes). |
| `UMASK` | `002` | File creation mask inside the container. |
| `TZ` | `UTC` | Container timezone (used for log timestamps and the daily [pack snapshot](#pack-index)). |
| `DCC_PASSIVE_ENABLED` | `false` | Initial default for Passive / Reverse DCC (can be toggled later in **Settings**). |
| `DCC_PASSIVE_PORT_MIN` | `50000` | Start of the TCP port range used for Passive DCC listeners. |
| `DCC_PASSIVE_PORT_MAX` | `50020` | End of the TCP port range used for Passive DCC listeners. |
| `DCC_PUBLIC_IP` | *(auto-detect)* | Public IPv4 address advertised to bots during Passive DCC. |
| `WEBIRCCHAT_MAX_PACKS` | `2000000` | Upper cap on indexed packs in RAM (evicts the oldest packs first when reached). Memory grows only with packs actually indexed (~550 MB RSS at startup for a full 2M index, up to ~800 MB peak; leave ~1 GB RAM available or lower this cap on smaller hosts). Minimum `1000`, or `0` for unlimited. |
| `WEBIRCCHAT_DB_CACHE_MB` | `16` | Upper limit (in MB, `16`–`256`) for SQLite's writer page cache. Allocated on demand rather than reserved up front. |
| `WEBIRCCHAT_DB_WARMUP` | *(deprecated)* | No longer used (replaced by the in-memory pack index in v1.3). Safely ignored if still set—you can remove it from your Compose file. |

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

On a fresh install, an optional **Quick setup** modal helps you pick a custom default nick/username (and can be reopened anytime from **Settings → Default IRC identity → First-start setup guide**). Under the same card, **CTCP VERSION reply** defaults to the current release (for example `WebIRCChat 1.3`, updating automatically on future minor/major releases), with presets (`HexChat 2.16.1`, `mIRC v7.75`, `Irssi 1.4.5`, `WeeChat 4.2.2`, `AdiIRC 4.2`) or a custom string.

## Channel requests (`request-rules.yml`)

On startup the server copies the [three active rules](../request-rules.yml) to `/config/request-rules.yml` if missing. For matching packs, Search and chat show a direct **`!get`** (or **`!sget`**) button that posts the command straight to `requestChannel` instead of sending `/msg <bot> xdcc send`. If you're connected to the network but haven't joined `requestChannel` yet, WebIRCChat joins it first and waits up to 5 seconds before sending the command.

When **Prefer encrypted transfers (XDCC SSEND)** is enabled, a rule defines `sslCommandPrefix`, and the bot name does not contain `|P|` (passive bots require plain `!get`), WebIRCChat automatically uses `sslCommandPrefix` (`!sget`). Under the default **Requested packs only** DCC policy, the server also remembers the requested filename for at least 90 seconds (or your request timeout if longer) so the bot's incoming offer auto-accepts with one click.

```yaml
rules:
  - host: "example.net"
    announceChannel: "#packs"
    requestChannel: "#requests"
    commandPrefix: "!get"
    sslCommandPrefix: "!sget"
```

Quote channel names so YAML keeps the `#`. The optional `host` matches part of a server name; omit it to match all networks. The file is the entire rule list—edit or delete individual entries, or use `rules: []` to disable channel request rules. Remove the obsolete `includeBuiltIn` flag to avoid triggering the [legacy template upgrade](migration.md). Existing `note` fields remain accepted for backwards compatibility. The image file is used only when the runtime file is missing. To discover commands for a new channel, read its topic or type `!help` in its companion chat channel.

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

**Factory Reset** deletes `presets_manual.yml`, saved networks, history, alerts, the pack index, pending queue, and preferences. It keeps downloads, exported and archived chatlogs, `presets.yml`, `request-rules.yml`, `extract-passwords.txt`, and `custom-filters.txt` (empty or delete those files if you want a full reset). Missing defaults are restored on reset, and the manual template returns on the next server start.

## Session auto-rejoin (`session.yml`)

As you connect to networks and join or part channels, `webircchat` automatically keeps `${CONFIG_DIR}/session.yml` (normally `/config/session.yml`) up to date. On container restart or reboot, it reconnects to the networks and channels listed there so you pick up right where you left off.

- **Clean start:** Stop the container and delete `/config/session.yml` — on next start, `webircchat` uses each network's saved `Auto-connect` and `Auto-join` settings and any queued transfers.
- **Manual edits:** Stop the container and edit `/config/session.yml` (e.g. with `nano`) to add/remove channels or set `connected: false` for a network before starting it back up.

## Incoming DCC offers

Choose a policy in **Settings**. Review pending offers under **Downloads**.

| Policy | Behavior |
| --- | --- |
| Requested packs only (default) | Automatically accepts offers matching a requesting or queued transfer by network and bot. Other offers need approval. |
| Always prompt | Requires approval for every offer, including packs you queued. Accepting continues the original transfer. Rejecting cancels it. |
| Auto-accept all | Queues every incoming offer, subject to the download limits. |

An unanswered offer expires after the request timeout (90 seconds by default).
The matching transfer then fails and can be retried manually. On Linux, plain
TCP transfers without a speed limit use `splice(2)` where supported.

## Download queue (`downloads-queue.yml`)

Downloads pause after a restart by default to limit disk activity at boot. In **Downloads**, choose **Resume** or **Resume all** to request packs again. Partial files stay in `INCOMPLETE_DIR` for `DCC RESUME`. Enable **Auto-resume** on individual packs or the whole current queue to request them automatically after a restart. New downloads always start with this option off.

The queue is saved separately from the IRC session in `${CONFIG_DIR}/downloads-queue.yml`. Stop the container before editing the file. Set `autoResume` to `true` or `false`, remove a pack to cancel it, or delete the file to cancel all pending downloads on next startup. Completed and failed history stays in SQLite. On the first upgrade from a version without a queue file, existing unfinished transfers are imported paused.

## Auto-extract & archive passwords (`extract-passwords.txt`)

Enable **Auto-extract archives on download complete** in **Settings → Downloads** to unpack `.tar`, `.tar.gz`/`.tgz`, `.tar.bz2`, `.tar.xz`, `.tar.zst`, `.rar` (including multi-part & nested RAR-inside-TAR), `.zip`, and `.7z` archives automatically.

Extraction stages output in `INCOMPLETE_DIR` before moving it to `DOWNLOAD_DIR`.
Multipart RAR volumes collect in the download directory until the set is complete.

The server creates an empty `/config/extract-passwords.txt` on first startup.
Keep it as bare UTF-8 text, one verbatim password per line. Leading and trailing
spaces, quotes, backslashes and `#` are literal. There is no comment syntax.
Edit the file directly or use **Settings → Downloads → Archive passwords**.
Extraction reads it each time, skips blank lines and tries distinct passwords
in file order after trying the archive without a password.

## Chatlogs & retention

Right-click a channel, conversation or `*status` in the sidebar to **Export
chatlog (.txt)** or **Clear chat**. The `/clear` command does the same as
**Clear chat**. Clearing deletes the stored history and leaves one
`Chat cleared` notice. It never leaves the channel.

Exports are UTF-8 text without IRC formatting codes, and NickServ passwords
stay masked. The server writes them to `CHATLOG_DIR` as
`YYYY-MM-DD_HH-MM-SS_<network>_<target>.txt`. It adds ` (1)` if the name is
taken and writes no file when there is nothing to export.

Change these under **Settings → Chatlogs & retention**.

| Setting | Default | Behavior |
| --- | --- | --- |
| `chatlogAutoExportOnClear` | `true` | Export before clearing, including auto-clear. If the export fails, nothing is deleted. |
| `chatlogExcludeAnnounces` | `true` | Leave XDCC bot announces out of channel exports. |
| `chatlogArchivePruned` | `true` | Move messages beyond `HISTORY_LIMIT` to text archives. When off, they are deleted. |
| `chatRetentionDays` | `0` (off) | Delete messages older than this many days (up to 3650). |
| `chatRetentionIncludeArchives` | `false` | Apply daily auto-clear to spillover archives when `chatRetentionDays` is positive. Manual exports are kept. |

Auto-clear runs one minute after startup and then every 24 hours. With auto-export
on, it first saves the expiring messages of each buffer to a file ending in
`_archive.txt`.

### Long history

Each channel and conversation has three tiers. Scroll to the top of a chat to go
back through them.

1. **SQLite** keeps the newest `HISTORY_LIMIT` conversation messages per buffer.
   From a `HISTORY_LIMIT` of 100 on, up to 50 more wait to be moved or deleted
   together.
2. **Text archive:** `CHATLOG_DIR/archive/<network>/<target>.txt` receives older
   conversation messages. Bot announces and those four events are excluded from
   both `.txt` and `.gz` archives. The format is the
   same as in exports, with NickServ passwords masked.
3. **Deep archives:** at 5 MiB the text file is compressed to `<target>.1.gz` and
   older files move up to `.2.gz` and so on. The oldest of 10 is dropped.

The client asks once before it opens each archive file, then loads the rest of it
while you scroll. Names with special characters get a short hash, and a second
network with the same name gets its own folder. Renaming a network starts a new
folder. If an archive cannot be written, the messages stay in SQLite.

XDCC bot announcements, `join`/`part`/`quit`/`nick` events, and messages matching [custom channel filters](#custom-channel-filters-custom-filterstxt) are never written to SQLite. Instead, WebIRCChat keeps the newest 200 per channel (or `HISTORY_LIMIT` if lower) in an in-memory ring buffer and merges them seamlessly into your chat view while the server is running. That means monitoring noisy XDCC channels causes zero disk writes to `/config`. After a restart, those ephemeral lines start fresh while all real conversation messages—including bot replies to your own searches—remain intact. Chatlog exports include whatever announces/events are currently in memory for that channel (unless `chatlogExcludeAnnounces` filters announces out), while newly custom-filtered messages are always left out of exports and archives.

**Bookmark here** saves the first visible archived message in this browser.
Each chat has one bookmark. Use **Bookmark** in the header to return to it.
**Unload archive & jump to latest** removes archived rows from the chat and
releases the server's cached files for that chat unless it has a bookmark.
The server caches up to two files, each for 15 minutes after its last use.
It clears the cache after 15 seconds without a connected browser.

Clear chat and Factory Reset keep the archives. Auto-clear also keeps them by
default. With `chatRetentionIncludeArchives` enabled, the daily sweep deletes
`.txt` and rotated `.gz` archives last modified before the cutoff and removes
older timestamped lines from the remaining `.txt` archives.

## Pack index

The entire XDCC pack index lives in RAM (~80 MB live heap / ~120 MB RSS for 420k packs, ~315 MB RSS at 800k packs, and ~400 MB live heap / ~550 MB startup RSS at the full 2,000,000 default cap), so live bot announcements, `NUKED` removals, bot removal lines (such as `removed - #22301 - ...` or `Removed Pack 42`), invalid-pack replies, and offline-bot cleanups never touch the disk—and searches across hundreds of thousands or millions of packs finish in milliseconds. Bulk bot removal summaries (like `removed - 176 packs (files deleted)`) are also treated as bot announce noise so they stay in memory and stay hidden under your announce filter.

WebIRCChat saves a compact snapshot to `${CONFIG_DIR}/packs.bin.gz` automatically on clean shutdown and once a day (skipping the write if nothing has changed). If the server loses power unexpectedly, only packs announced since the last snapshot are missed and will repopulate naturally as bots announce. If `packs.bin.gz` is missing or unreadable on startup, WebIRCChat logs a warning and starts cleanly with an empty index. You can adjust the schedule or optional stale-pack expiry anytime under **Settings → Pack index**—schedule changes take effect immediately without restarting.

| Setting | Default | Behavior |
| --- | --- | --- |
| `packSnapshotEnabled` | `true` | Enables the daily background snapshot (clean shutdown always saves when changed). |
| `packSnapshotTime` | `04:10` | Daily snapshot and expiry sweep time (`HH:MM`, `00:00`–`23:59`) in the container's `TZ`. Offset slightly past `04:00` to avoid colliding with scheduled system jobs. |
| `packMaxAgeDays` | `0` (off) | Optional expiry for packs not re-announced in this many days (`0`–`3650`; UI offers **Off**, **30 days**, **60 days**, and **90 days**). Runs on startup and daily right before the snapshot. Because archive bots often keep packs online for months without re-announcing them, leaving this **Off** is safest unless you want stale listings pruned automatically. |

## Synced UI preferences (`ui.yml`)

Your muted channels/bots (including timed mutes), protected chats (`keepUnread`), hidden queries, announce/event/custom filters, and network sort order are stored server-side in `${CONFIG_DIR}/ui.yml` (normally `/config/ui.yml`) and synced live across browsers and devices. Stop the container and delete `/config/ui.yml` to reset UI preferences to defaults, or edit it directly.

**Auto-closing bot chats (`autoCloseBotChats`, on by default):** Under **Settings → Downloads**, WebIRCChat automatically marks a bot's PM read and hides it in `ui.yml` 5 seconds after its last transfer completes cleanly (including overnight while no browser is open). Failed or cancelled transfers, bots with another unfinished transfer or pending offer, and chats marked **Keep unread** stay open. History is always preserved—late `Transfer Completed` notices stay quiet without reopening the chat, while a new transfer or any other message brings the PM right back.

## Custom channel filters (`custom-filters.txt`)

To hide recurring channel ad bots or non-pack bot spam that isn't caught by the built-in XDCC announce filter, add rules to `${CONFIG_DIR}/custom-filters.txt` or edit them directly under **Settings → Interface → Custom channel filters**.

- **Plain text, one rule per line:** No YAML or comment syntax—characters like `#` and `:` work verbatim (so you can highlight a channel banner in chat, copy it with the normal browser right-click menu, and paste it straight into the list).
- **Text rules:** Any non-blank line of 3 or more characters matches channel messages case-insensitively as a substring (after stripping mIRC color codes). Shorter lines are ignored so an accidental typo can't hide all of IRC.
- **Command rules (`!cmd`):** Any line starting with `!` and at least 2 characters (for example `!s`, `!g`, `!search`, or `!latest`) matches only at the **start** of a channel message on a word boundary (followed by whitespace or end of line, case-insensitive). That lets you filter short bot triggers like `!s ...` or `!g` without accidentally matching `!search`, `!sniper`, or `!s` in the middle of normal chat. A bare `!` by itself is ignored.
- **Sender rules (`nick:SpamBot`):** Prefix a line with `nick:` (for example `nick:!s` or `nick:LoveBot`) to match every channel message sent by that nick (case-insensitive, including short 1–2 character nicks). Surrounding `< >` brackets copied from chat (like `nick:<LoveBot>`) are stripped automatically.
- **Built-in guardrails:** Custom filters only apply to incoming channel messages—never `*status`, private messages (such as `NickServ`), your own messages, or replies to your own searches—and never interfere with XDCC pack indexing.
- **Zero disk writes & live toggle:** Newly matched messages stay in the 200-row per-channel RAM ring buffer (never written to SQLite, exported, or archived), while older matching lines already in SQLite are hidden in the UI immediately. Use **Hide custom filtered messages** in the Channel Filters menu (on by default, synced in `ui.yml`) to toggle visibility anytime. If you edit `custom-filters.txt` on disk by hand, click **Reload from disk** in Settings (or reload the page) to apply it live across all tabs.
- **Preserved on Factory Reset:** Like `extract-passwords.txt`, `custom-filters.txt` is kept during a Factory Reset—empty or delete the file if you want to wipe your custom rules too.

## Passive / Reverse DCC

Standard DCC `SEND` uses outbound TCP connections from your server to the bot and requires **no inbound ports**.

Only enable Passive / Reverse DCC if you download from bots that sit behind NAT (`port = 0`):
1. Publish and allow the TCP port range (default `50000–50020`) through Docker and your firewall.
2. Enable **Passive / Reverse DCC** in **Settings** (or via `DCC_PASSIVE_ENABLED=true`).
3. Optionally set **Public IP override** if auto-detection doesn't match your server's external IPv4 address.

## Remote NAS downloads (SMB / NFS)

Always keep `/config` on local disk. If you want completed downloads to land on a NAS (such as a Synology share over SMB or NFS), keep `/irc` itself local—for `incomplete/`, `chatlogs/`, and debug logs—and mount **only `/irc/downloads`** from the NAS:

```yaml
services:
  webircchat:
    image: ghcr.io/pat-e/webircchat:latest
    restart: unless-stopped
    # Give buffered writes time to flush to the NAS before Docker force-stops the container.
    stop_grace_period: 2m
    volumes:
      - ./config:/config
      - ./irc:/irc                      # local disk: incomplete, chatlogs, debug logs
      - type: bind
        source: /mnt/nas/irc-downloads  # subfolder that exists only when the NAS is mounted
        target: /irc/downloads
        bind:
          create_host_path: false
```

Pointing `source` at a subfolder inside your NAS mount with `create_host_path: false` prevents Docker from starting and silently writing to your local disk if the container boots before the NAS share is mounted.

**Recommended host mount options:**
- **SMB / CIFS:** `vers=3.1.1,uid=<PUID>,gid=<PGID>,file_mode=0664,dir_mode=0775,_netdev` (matching the container's `PUID`/`PGID` avoids timestamp and permission errors in `tar`/`7z`; add `mfsymlinks` if you want symlinks inside archives preserved).
- **NFS:** `hard,_netdev`, with the target folder already created and owned by `PUID:PGID` on the NAS (especially when `root_squash` or `all_squash` is enabled).

**Why the split layout works better than mounting all of `/irc`:**
- Active downloads and archive extraction run at full local disk speed (with local space needed for the archive plus its extracted output), and a brief NAS hiccup never stalls IRC chatlog archiving.
- Finished files copy into `/irc/downloads` under a hidden `.webircchat-tmp-*` name and rename atomically once complete (stale temp files from a crash are cleaned up automatically on startup).
- While copying, the UI shows **Moving to downloads…**. If the NAS is briefly unreachable during the move, retrying moves the completed local file without re-downloading it from IRC (for transfers with an announced file size).
- Unsupported symlinks on a share are skipped with a warning rather than failing the move, and non-fatal `chown` warnings on mounted `/irc` directories won't crash startup.
- **SMB recycle bin note:** keeping `incomplete/` local avoids dumping staging files and single-file archives into `#recycle`. Multi-part RAR sets still collect in `/irc/downloads` before extraction, so if you enable **Delete source archive after successful extraction** on an SMB share with a recycle bin, schedule automatic recycle bin cleanup on your NAS.

## Local development

Use Node 20.19+ and npm for the React client and shared contracts. Run these
commands at the repository root.

```sh
npm ci
npm run build
npm test
```

Run the Go backend and built client in Docker. In a second terminal, run
`npm run dev:client` for Vite with live updates. Vite proxies `/api` and `/ws`
to port 9000. Rebuild the image when changing Go code.

```sh
docker build -t webircchat:dev .
docker run --rm -p 127.0.0.1:9000:9000 -v webircchat-dev:/config webircchat:dev
```

To test the built client under a subpath, add `-e BASE_PATH=/irc` before
the image name and open `http://127.0.0.1:9000/irc/`. See the [verification
commands](v2-go-roadmap.md#verification) for Go tests and the static build.
