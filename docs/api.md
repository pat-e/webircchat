# REST API & WebSocket Reference

All REST paths below are relative to `${BASE_PATH}/api`. IDs are strings, message IDs are integers, and timestamps are Unix milliseconds. Responses are JSON unless downloading a file. See [`packages/shared/src/index.ts`](../packages/shared/src/index.ts) for full TypeScript definitions.

## REST endpoints

| Method & path | Description |
| --- | --- |
| `GET /config` | Server configuration (`basePath`, `downloadDir`, `incompleteDir`, `configDir`, `historyLimit`, `authEnabled`). |
| `GET /presets` | Active network presets merged from built-ins, image `presets.yml`, and `${CONFIG_DIR}/presets.yml` (`{ presets, includeBuiltIn, configPath, warning? }`). |
| `GET /state` | Full initial snapshot: networks, live connection states, transfers, pending DCC offers, and settings. |
| `GET /networks` | List configured networks (passwords and perform commands redacted). |
| `POST /networks` | Create a network (only `host` is required; defaults inherit from Settings). |
| `GET /networks/:id` | Read a single network. |
| `PATCH` / `PUT /networks/:id` | Update a network. Passwords and perform commands are write-only; reconnect to apply connection changes. |
| `DELETE /networks/:id` | Delete a network and disconnect if active. |
| `POST /networks/:id/connect` | Connect to a network. |
| `POST /networks/:id/disconnect` | Disconnect from a network. |
| `GET /networks/:id/channels` | List joined channels. |
| `GET /networks/:id/buffers` | List all runtime buffers (including `*status` and PMs). |
| `GET /networks/:id/messages` | Scrollback history (`target`, optional exclusive `before` message ID, `limit` 1–500, oldest first). |
| `POST /networks/:id/send` | Send chat text or a slash command (`{ target, text }`). |
| `POST /networks/:id/nickserv` | Run NickServ `register`, `identify`, or `verify` (supports using saved default password, updating Perform commands, and saving defaults). |
| `POST /networks/:id/read` | Mark a buffer as read (`{ target }`). |
| `GET /xdcc/transfers` | List queued, paused, active, and historical transfers. |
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
| `GET /xdcc/offers` | List pending unsolicited DCC offers awaiting approval. |
| `POST /xdcc/offers/:id/accept` | Accept a pending DCC offer and start downloading. |
| `POST /xdcc/offers/:id/reject` | Discard a pending DCC offer. |
| `POST /xdcc/parse` | Parse pasted text (`{ text, bot? }`) into `irc://` URLs and XDCC pack requests. |
| `POST /xdcc/import` | Parse and import pasted text (`{ text, bot?, networkId?, channel? }`), auto-connecting missing networks/channels and queueing all packs. |
| `GET /xdcc/search` | Browse or search packs announced in joined channels (optional query `q`; blank lists recent packs). Filters by live channel presence and returns `{ results, warnings, totalIndexed }`. |
| `GET /settings` | Read current settings. |
| `PATCH` / `PUT /settings` | Update settings (default IRC identity, concurrency, speed limit, DCC policy, Passive DCC). |
| `GET /downloads/:id/file` | Download a completed file directly in the browser by transfer ID. |

Health check: `GET /healthz` and `GET ${BASE_PATH}/healthz` return `{"ok":true}` without authentication.

## WebSocket protocol

Connect to `${BASE_PATH}/ws` (with `?token=<password>` if `AUTH_PASSWORD` is enabled).

**Server → Client frames** (`{ type, data }`):
- `init_state` — full initial state snapshot on connect
- `network_state` — network connection status and buffer list update
- `channel_update` — single buffer update (topic, unread/mention counts, joined state)
- `channel_list` — `/list` browser payload (`{ networkId, status: "loading" | "done", channels }`)
- `users_update` — channel user list update
- `message` — new incoming or outgoing message
- `messages_masked` — ephemeral debug password overlay scrubbed back to `********`
- `nickserv_prompt` — server returned `477` (registered nick required to join channel)
- `cleared` — buffer history cleared
- `transfer_update` / `transfer_removed` — XDCC transfer progress/status change or removal
- `pending_offer` / `offer_removed` — unsolicited DCC offer awaiting decision
- `settings_update` — settings changed
- `error` — server error toast

**Client → Server frames**:
- `{ type: "send", networkId, target, text }`
- `{ type: "mark_read", networkId, target }`
