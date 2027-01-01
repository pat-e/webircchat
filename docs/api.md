# REST API & WebSocket Reference

WebIRCChat serves the React UI, REST API, and WebSocket stream from the same Go process. Use these endpoints to integrate with the server without opening its SQLite database.

All REST paths below are relative to `${BASE_PATH}/api`. IDs are strings, message IDs are integers, and timestamps are Unix milliseconds. Responses are JSON except for `GET /alerts/export`, which returns plain text. See [`packages/shared/src/index.ts`](../packages/shared/src/index.ts) for full TypeScript definitions.

## REST endpoints

| Method & path | Description |
| --- | --- |
| `GET /config` | Server configuration (`basePath`, `downloadDir`, `incompleteDir`, `chatlogDir`, `debugLogDir`, `debugLogFile`, `configDir`, `historyLimit`, `authEnabled`, `authUsernameEnabled`, `externalAuth`, `defaultCtcpVersion`). |
| `GET /presets` | Reloads `presets.yml` and optional `presets_manual.yml` from `CONFIG_DIR`. Returns `{ presets, includeDefaults, configPath, manualPath, warning? }`. Defaults have `builtIn: true`. Manual entries have `builtIn: false` and override by case-insensitive host and port. Set `includeDefaults: false` in the manual file to hide defaults. |
| `GET /request-rules` | Reloads `request-rules.yml` from `CONFIG_DIR`. Returns `{ rules, configPath, warning? }`. An empty list disables channel request overrides. State and WebSocket `init_state` expose the same list as `requestRules`. |
| `GET /state` | Full initial snapshot: networks, live connection states, alerts, transfers, pending DCC offers, settings, and synced UI preferences. |
| `GET /alerts` | List active, resolved, and acknowledged alerts (connection, channel, NickServ, download, debug, system). |
| `POST /alerts/:id/ack` | Acknowledge a single alert. |
| `POST /alerts/ack-all` | Acknowledge all active alerts. |
| `POST /alerts/purge` | Purge resolved/acknowledged alerts (`{ olderThanDays?, includeActive? }`). |
| `GET /alerts/export` | Download alerts as a plain-text report (`webircchat-alerts.txt`). |
| `GET /networks` | List configured networks (passwords and perform commands redacted). |
| `POST /networks` | Create a network (only `host` is required; defaults inherit from Settings). |
| `GET /networks/:id` | Read a single network. |
| `PATCH` / `PUT /networks/:id` | Update a network (including `saslEnabled`, `saslUseNickServ`). Passwords and perform commands are write-only; reconnect to apply connection changes. |
| `DELETE /networks/:id` | Delete a network and disconnect if active. |
| `POST /networks/:id/connect` | Connect to a network. |
| `POST /networks/:id/disconnect` | Disconnect from a network. |
| `GET /networks/:id/channels` | List joined channels. |
| `GET /networks/:id/buffers` | List all runtime buffers (including `*status` and PMs). |
| `GET /networks/:id/messages` | Scrollback history (`target`, optional exclusive `before` message ID, `limit` 1–500, oldest first). Set `hideAnnounces=1` for channel XDCC announcements, `hideEvents=1` for join/part/quit/nick events, or `hideFiltered=1` for messages matching `custom-filters.txt`. All accept `true` and apply before the limit. Announcements, events, and newly custom-filtered lines are kept in memory only (up to 200 per channel) and start fresh after a restart. IDs increase monotonically but are not consecutive. The `GET /history` alias also takes `networkId`. |
| `GET /networks/:id/archive/info` | List the archives of messages pruned from a buffer (`target`) without reading them. Returns `{ hasTxt, txtBytes, deepArchives: [{ index, name, bytes }] }`. Index 1 is the newest. |
| `GET /networks/:id/archive/messages` | Read an archive backwards (`target`, `tier` `txt` or `gz`, `index` 1–10 for `gz`, `offset` in lines from the end, `limit` 1–500, default 100). Returns `{ messages, hasMore, nextOffset, totalLines, label, generation }`, oldest first. Message IDs are negative and sort before saved messages. When `generation` changes, a rotation renamed the files, so start over. |
| `POST /networks/:id/archive/unload` | Send `{ target }` to release this buffer’s text and compressed archives from memory. Returns `{ ok: true }`. Saved messages and archive files stay intact. |
| `POST /networks/:id/send` | Send chat text or a slash command (`{ target, text }`). |
| `POST /networks/:id/nickserv` | Run NickServ `register`, `verify`, or `identify` (supports using saved default password, updating Perform commands, and saving defaults). |
| `POST /networks/:id/read` | Mark a buffer as read (`{ target }`). |
| `POST /networks/:id/export` | Write a buffer's history to a `.txt` file in `CHATLOG_DIR` (`{ target }`). Returns `{ ok, filename, path, messageCount }`. With nothing to export, the count is `0`, the strings are empty and no file is written. |
| `POST /networks/:id/clear` | Clear a buffer's history without leaving the channel (`{ target, export? }`). `export` overrides `chatlogAutoExportOnClear`. Returns `{ ok, exported, filename, path, messageCount }`. A failed export clears nothing. |
| `GET /xdcc/transfers` | List queued, paused, active, extracting, and historical transfers. |
| `POST /xdcc/check-duplicate` | Check `{ networkId, bot, packNumber, filename? }` against completed paths and the downloads directory. Returns `{ duplicate, filename?, existingPath?, completedAt? }` only flagging files or folders still on disk. Send `{ items: [...] }` for an array in request order. |
| `POST /xdcc/transfers` | Enqueue a pack (`{ networkId, channel?, bot, packNumber }`). |
| `GET /xdcc/transfers/:id` | Read a single transfer record. |
| `DELETE /xdcc/transfers/:id` | Remove a transfer record (files on disk are never deleted). |
| `POST /xdcc/transfers/:id/pause` | Pause a queued or active transfer and keep its partial file. |
| `POST /xdcc/transfers/:id/resume` | Requeue a paused transfer and connect or join as needed. |
| `POST /xdcc/transfers/resume-all` | Resume all paused transfers within the configured concurrency limits. |
| `PATCH /xdcc/transfers/:id` | Set `{ autoResume: boolean }` for one unfinished transfer. Defaults to `false`. |
| `POST /xdcc/transfers/auto-resume` | Set `{ enabled: boolean }` for all currently unfinished transfers on the next restart. |
| `POST /xdcc/transfers/:id/cancel` | Cancel an active, paused, or queued transfer. |
| `POST /xdcc/transfers/:id/retry` | Re-queue a failed or cancelled transfer. |
| `POST /xdcc/transfers/clear` | Clear completed transfer records. |
| `GET /xdcc/offers` | List incoming offers awaiting approval, including matched packs under `prompt`. |
| `POST /xdcc/offers/:id/accept` | Accept and return the matched transfer or queue a new transfer, subject to concurrency limits. |
| `POST /xdcc/offers/:id/reject` | Discard the offer and cancel its matched transfer, if any. |
| `POST /xdcc/parse` | Parse pasted text (`{ text, bot? }`) into `irc://` URLs and XDCC pack requests. |
| `POST /xdcc/import` | Parse and import pasted text (`{ text, bot?, networkId?, channel? }`), auto-connecting missing networks/channels and queueing all packs. |
| `POST /xdcc/channel-request` | Send a direct channel request (`{ networkId?, host?, requestChannel, command, bot?, packNumber?, filename? }`). Resolves the network by `networkId` or case-insensitive `host`, auto-joins `requestChannel` (waiting up to 5s) if needed, posts `command` as plain text, and registers a short-lived expectation so `requested_only` auto-accepts the matching incoming offer. Returns `{ ok, networkId, channel, command }` (or `400`/`404`/`409` on invalid input, unknown network, disconnected network, or join failure). |
| `GET /xdcc/search` | Browse or search packs announced in joined channels (optional query `q`; optional `channel`, `networkId`, `bot` (case-insensitive), and `order=oldest` to return the oldest 500 matches instead of the newest 500). Filters by live channel presence and returns `{ results, channels, networkChannels, bots, warnings, totalIndexed }`, with each result including `updatedAt` (Unix ms of its last announcement/refresh). `channels` merges case variants per network, `networkChannels` lists `{ networkId, channel }` entries, and `bots` lists live bots in the selected channel (or all channels). |
| `GET /settings` | Read current settings. Set `debugLogEnabled` via PATCH or PUT to trace private messages, queue events and DCC connections with passwords masked. Each enable starts a new `debug-YYYY-MM-DD_HHMMSS.txt` in `debugLogDir`, and `debugLogFile` in `GET /config` names the current or latest one. Old files are never overwritten or deleted. A restart resumes the current file. At 5 MB tracing stops and raises a debug notice. |
| `PATCH` / `PUT /settings` | Update settings (default IRC identity, `ctcpVersion` (`""` uses the server's current `defaultCtcpVersion`), concurrency, speed limit, `autoExtract`, `deleteArchiveAfterExtract`, `autoCloseBotChats` (boolean, default `true`), `preferSslDcc`, DCC policy, Passive DCC, `chatlogAutoExportOnClear`, `chatlogExcludeAnnounces`, `chatlogArchivePruned`, `chatRetentionDays` 0–3650, `chatRetentionIncludeArchives` (boolean, default `false`, applies to spillover archives only when retention is enabled), `packSnapshotEnabled` (boolean, default `true`), `packSnapshotTime` (`"HH:MM"` from `00:00` to `23:59` in the server's time zone, default `"04:10"`), `packMaxAgeDays` (integer `0`–`3650`, default `0` = off; prunes packs older than N days on startup and daily before the snapshot)). |
| `GET /extract-passwords` | Read `${CONFIG_DIR}/extract-passwords.txt` (`{ content, count, path }`). |
| `PATCH` / `PUT /extract-passwords` | Atomically write `${CONFIG_DIR}/extract-passwords.txt` (`{ content }`, bare UTF-8 text, one verbatim password per line, preserving spaces and `#`). |
| `GET /custom-filters` | Read `${CONFIG_DIR}/custom-filters.txt` (`{ content, count, path }`) and reload live rules from disk. |
| `PATCH` / `PUT /custom-filters` | Atomically write `${CONFIG_DIR}/custom-filters.txt` (`{ content }`, bare UTF-8 text, one rule per line—plain substring ≥3 chars, start-of-line `!cmd` ≥2 chars on a word boundary, or `nick:BotName`, preserving `#` and `:`), reload rules, and broadcast `custom_filters_update`. |
| `GET /ui-prefs` | Read server-synced UI preferences from `${CONFIG_DIR}/ui.yml`. |
| `PATCH` / `PUT /ui-prefs` | Update synced UI preferences (mutes, protected chats, filters, auto-scroll, streamer mode, sort order) and broadcast to connected clients. |
| `POST /reset` | Factory Reset clears networks, history, alerts, the pack index, pending queue, and preferences and removes `presets_manual.yml`. Keeps files in `DOWNLOAD_DIR`, `presets.yml` (seeds if missing), `request-rules.yml`, `extract-passwords.txt`, and `custom-filters.txt`. |

The `autoAcceptPolicy` setting controls which offers need approval.

- `requested_only` (default) accepts offers matching an active request or queued pack by network and bot, as well as a single matching offer from a recent `POST /xdcc/channel-request` (matched by network and filename, ignoring case and space/underscore differences, within at least 90s or `requestTimeoutSec`).
- `prompt` requires approval for every offer. Accepting a match preserves the transfer ID and pack number. Expiry after `requestTimeoutSec` fails the matching transfer without an automatic retry.
- `all` accepts every offer.

Every term in a pack search matches a case-insensitive (ASCII) substring of the filename, bot, or channel. Prefix a term with `!` to exclude it (for example, `show 1080p !-GROUP`). Queries return up to 500 matches, newest first by default (or oldest first with `order=oldest`).

`GET /healthz` and `GET ${BASE_PATH}/healthz` return `{"ok":true}` without authentication.

## WebSocket protocol

Connect to `${BASE_PATH}/ws` (when `AUTH_PASSWORD` is enabled, pass `?token=<password>` or `?token=<username>:<password>` if `AUTH_USERNAME` is also set).

**Server → Client frames** (`{ type, data }`):
- `init_state` — full initial state snapshot on connect
- `network_state` — network connection status (`connectedAt`, `nickSince`, `identified`) and buffer list update
- `channel_update` — single buffer update (topic, unread/announceUnread/mention counts, joined state)
- `channel_list` — `/list` browser payload (`{ networkId, status: "loading" | "done" | "cooldown", channels, message?, retryAt? }`)
- `users_update` — channel user list update
- `message` — new incoming or outgoing message
- `messages_masked` — ephemeral debug password overlay scrubbed back to `********`
- `nickserv_prompt` — server returned `477` (registered nick required to join channel)
- `cleared` — buffer history cleared, followed by a `message` with the `Chat cleared` notice
- `alert_update` / `alerts_sync` — single alert change or full alert list sync
- `ui_prefs_update` — synced UI preference update across browser tabs/devices
- `custom_filters_update` — custom channel filter list updated (`{ content, count }`)
- `transfer_update` / `transfer_removed` — XDCC transfer/extraction progress change or removal
- `pending_offer` / `offer_removed` — offer awaiting approval or ID of a removed offer
- `settings_update` — settings changed
- `error` — server error toast
- `server_shutdown` — the server is stopping (`{ reason? }`), followed by close code `1001`. Poll `/healthz` before reconnecting; the bundled client checks every 10 seconds

**Client → Server frames**:
- `{ type: "send", networkId, target, text }`
- `{ type: "mark_read", networkId, target }`
