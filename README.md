# webircchat (Beta)

> [!WARNING]
> **Early Beta:** This project is under active development and has not been exhaustively tested across all IRC networks, bots, or edge cases. Back up `/config` before upgrading.

Self-hosted single-user Web IRC client and managed XDCC download manager, built for Docker and [`sbox-pack`](https://github.com/pat-e/sbox-pack). The repository contains the shared TypeScript protocol and parser, a Fastify IRC and XDCC server, and a React 18 + Vite + Tailwind web client (`packages/client`).

## Quickstart with Docker Compose

From the repository root, run as the user who should own the downloads:

```sh
PUID="$(id -u)" PGID="$(id -g)" docker compose up -d
```

Open [http://127.0.0.1:9000/](http://127.0.0.1:9000/). Compose pulls `ghcr.io/pat-e/webircchat:latest`. To build locally, uncomment `build: .` and add `--build` to the command. Persist non-default IDs in `.env` for future recreations. Defaults are UID/GID 1000, umask 002 and UTC.

- `./config` holds the SQLite database. Keep it private.
- `~/irc/incomplete` holds transfers in progress.
- `~/irc/downloads` holds completed files. Both folders share one mount for atomic renames.

For HTTPS, Authelia and WebSockets under `/irc/`, see the [sbox-pack integration guide](docs/sbox-pack.md).

## Development and configuration

Use Node 20.19.2 and npm 9.2.0.

```sh
npm ci
npm run build
npm test
BASE_PATH=/irc npm start
```

The server listens on `HOST` and `PORT` (defaults `0.0.0.0` and `9000`). Set `NODE_ENV=production` for `CONFIG_DIR=/config`, `DOWNLOAD_DIR=/irc/downloads` and `INCOMPLETE_DIR=/irc/incomplete`. Development uses those paths under `./data`. Mount persistent writable storage. SQLite contains network credentials and message history. `HISTORY_LIMIT` defaults to 2000 per target.

Keep the service behind Authelia and restrict direct access. An empty `AUTH_PASSWORD` disables the application login. Otherwise use HTTP Basic with any username or Bearer with that password. WebSocket connections also accept a URL-encoded `token` query parameter. Avoid logging token URLs. Both health routes are public.

Forward the complete path, including `BASE_PATH`, with WebSocket upgrades enabled. The default prefix is empty. With `BASE_PATH=/irc/`, the server redirects `/irc` to `/irc/`, mounts client assets from `packages/client/dist` when present, and exposes `/irc/api/config`, `/irc/ws`, `/irc/healthz` and `/healthz`.

Reverse DCC is disabled by default. To enable it, set `DCC_PASSIVE_ENABLED=true`, forward TCP ports `DCC_PASSIVE_PORT_MIN` through `DCC_PASSIVE_PORT_MAX` (50000–50020), and set `DCC_PUBLIC_IP` to the advertised IPv4 address or allow discovery via ipify. Saved settings override environment defaults. Rate limits apply per transfer.

## Web client

`npm run build` builds shared, server and client. The server serves `packages/client/dist`. All asset URLs are relative and the client derives `BASE_PATH` from the URL it was loaded from (or `window.__BASE_PATH__` if a host page sets it), so one build works at `/` and under `/irc/`. For development run `npm run dev` for the server and `npm run dev:client` for Vite, which proxies `/api` and `/ws` to port 9000.

With `AUTH_PASSWORD` set, `/api` and `/ws` require the password but the static client files do not, so the login form can load. The client keeps the password as a Bearer token in `localStorage`, sends it on every request and passes `?token=` on the WebSocket. `GET /api/config` also reports `downloadDir`, `incompleteDir`, `configDir`, `historyLimit` and `authEnabled` for the Settings page.

## Client contract

All paths below are relative to `BASE_PATH/api`. IDs are strings, message IDs are integers, and timestamps are Unix milliseconds. Responses contain JSON unless downloading a file. See the shared types for field definitions.

| Method and path                           | Request or result                                                                                                                                                      |
| ----------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| GET /config, /state                       | Base path or full initial state                                                                                                                                        |
| GET, POST /networks                       | List or create. Only host is required to create                                                                                                                        |
| GET, PATCH, PUT, DELETE /networks/:id     | Read, merge or delete. Passwords and perform commands are write-only. Reconnect for connection changes                                                                 |
| POST /networks/:id/connect or /disconnect | Updated network state                                                                                                                                                  |
| GET /networks/:id/channels or /buffers    | Joined channels or all runtime buffers including `*status`                                                                                                             |
| GET /networks/:id/messages                | Query `target`, optional exclusive `before` ID and `limit` (1–500). Oldest first                                                                                       |
| POST /networks/:id/send or /read          | `{target,text}` for chat and slash commands, `{target}` for read                                                                                                       |
| GET, POST /xdcc/transfers                 | List or enqueue `{networkId,channel?,bot,packNumber}`                                                                                                                  |
| GET, DELETE /xdcc/transfers/:id           | Read or remove the record. Files remain on disk                                                                                                                        |
| POST /xdcc/transfers/:id/cancel or /retry | Updated transfer                                                                                                                                                       |
| POST /xdcc/transfers/clear                | Remove completed records                                                                                                                                               |
| GET /xdcc/offers                          | Pending unsolicited offers                                                                                                                                             |
| POST /xdcc/offers/:id/accept or /reject   | Enqueue or discard an offer                                                                                                                                            |
| POST /xdcc/parse or /xdcc/import          | `{text,bot?,networkId?,channel?}` returns parsed URLs and requests or queued transfers. Import connects all URLs and assigns requests to the selected or first network |
| GET /xdcc/search                          | Optional query `q` (blank browses recent packs). Filters by live channel presence and returns `{results,warnings,totalIndexed}`                                        |
| GET, PATCH, PUT /settings                 | Read or merge settings                                                                                                                                                 |
| GET /downloads/:id/file                   | Completed download by transfer ID                                                                                                                                      |

Connect to `BASE_PATH/ws`. Server frames use `{type,data}` with an initial `init_state` snapshot. Updates include `network_state`, `channel_update`, `channel_list`, `users_update`, `message`, `cleared`, `transfer_update`, `transfer_removed`, `pending_offer`, `offer_removed`, `settings_update` and `error`. Removal events carry an ID. Client frames use `{type:"send",networkId,target,text}` or `{type:"mark_read",networkId,target}`.
