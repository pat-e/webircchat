# Backup and Migration

The Go backend and React UI ship together in a single Alpine image. On startup, the entrypoint prepares your mounts and runs the server and archive extractors under a single `PUID:PGID` via `su-exec`. Always back up the entire private `/config` directory together.

## Upgrading from v1.2.x (automatic one-time migration)

Through v1.2.19, WebIRCChat stored the XDCC pack index and channel noise lines inside `webircchat.db`. On your first start with **v1.3.0+**, the server migrates everything automatically:

1. Reads all existing packs from SQLite into RAM and writes `/config/packs.bin.gz` atomically first (so your pack list is safely on disk before SQLite is touched).
2. Removes legacy bot announce and `join`/`part`/`quit`/`nick` rows from SQLite (all real chat messages, PMs, and search replies stay intact), then drops the old pack and FTS5 tables.
3. Runs a quick `VACUUM` so `webircchat.db` immediately shrinks—typically from hundreds of megabytes down to a few dozen megabytes or less.

This takes ~1–2 seconds on an SSD and a few seconds on an HDD. If startup is interrupted halfway through, the next start picks up safely where it left off; if `packs.bin.gz` cannot be written, the SQLite pack tables are left untouched and the server still starts normally. Compacting needs temporary free space of roughly 3× the remaining (post-pack) database size; if disk space is tight, WebIRCChat skips the immediate `VACUUM` and reclaims the free pages incrementally in the background.

> **Downgrade note:** Versions before v1.3.0 cannot read `packs.bin.gz`, so downgrading starts with an empty pack index that repopulates as bots announce.

Before upgrading across major versions, it's good practice to stop the container and copy `/config` (including any `-wal` / `-shm` sidecar files):

```sh
docker compose stop webircchat
cp -a ./config ./config-backup
```

Then pull the new image (`ghcr.io/pat-e/webircchat:latest` or a pinned tag like `v1.3.0`) and start it with `docker compose up -d webircchat`. Allow a few extra seconds on that first start for the migration, then check `/healthz`, your networks, and Search.

To roll back, stop the container, switch back to the previous image tag, restore a fresh copy of your pre-upgrade `/config` backup, and start it again. Never point two running instances at the same writable `/config` directory.

## What lives where

| Volume | What's inside | Required for migration? |
| --- | --- | --- |
| `/config` | `webircchat.db` (networks, NickServ & SASL credentials, settings, chat history, alerts, transfer history), `packs.bin.gz` (pack index), `session.yml`, `ui.yml`, `downloads-queue.yml`, `presets.yml`, `presets_manual.yml`, `request-rules.yml`, `extract-passwords.txt`, and `custom-filters.txt` | **Yes** — this is the entire application state |
| `/irc` (`downloads/`, `incomplete/`) | Completed downloads and in-progress/staging files | **Optional** — if empty on the new host, `downloads/` and `incomplete/` are recreated automatically on startup |

Keep `extract-passwords.txt` as bare UTF-8 text with one verbatim password per line. Preserve whitespace, punctuation and lines starting with `#`. The server saves edits by atomic rename. Startup seeds missing preset and request rule files from the image.

- `presets.yml` contains the editable network defaults. If the old file has `includeBuiltIn: true` and no `presets_manual.yml` exists, startup moves any listed servers into `presets_manual.yml` with `includeDefaults: true` and installs the 15 shipped defaults. An old file with `includeBuiltIn: false` remains the complete default list.
- `presets_manual.yml` overrides defaults by host and port. Set `includeDefaults: false` here to hide defaults. Reopen **Add network** or check `GET /api/presets` after restoring.
- `request-rules.yml` contains all active rules. Startup replaces the old empty template (`includeBuiltIn: true` and `rules: []`) with the three shipped rules. Other files keep only their listed rules. Copy any wanted defaults from the [shipped file](../request-rules.yml) into a customized file. Remove the legacy flag when disabling all channel request rules with `rules: []`. Refresh Search or check `GET /api/request-rules`.

Factory Reset deletes `presets_manual.yml` along with saved networks, history, alerts, the pack index, preferences, and the pending queue. It preserves `presets.yml`, `request-rules.yml`, `extract-passwords.txt`, `custom-filters.txt`, and downloaded files.

## Step-by-step migration

1. **Stop the container on the old host** so SQLite cleanly checkpoints its WAL journal (`webircchat.db`), saves the pack index (`packs.bin.gz`) and flushes `session.yml` / `downloads-queue.yml`:
   ```sh
   docker compose stop webircchat
   ```
2. **Stop the container on the new host** (if already created).
3. **Copy `/config` to the new host** (the whole directory, including any `webircchat.db-wal` / `webircchat.db-shm` files if present):
   ```sh
   rsync -av /path/to/old/config/ user@newhost:/path/to/new/config/
   ```
   Optionally copy `/irc` as well if you want to bring existing downloads or partial transfers along. If you leave `/irc` empty on the new host, `webircchat` recreates `downloads/` and `incomplete/` automatically and starts normally (old entries in **Completed & failed** remain as history and do not error).
4. **Start the container on the new host**:
   ```sh
   docker compose up -d webircchat
   ```
   Check the restored networks, channels, preferences and history. Pending transfers pause unless you enabled auto-resume. Copy partial files to resume from the previous byte offset.

## Notes & gotchas

- **Don't run both instances at the same time:** Keep the old container stopped (or remove it) before starting the new one so two instances don't connect to the same IRC networks with the same nick and SASL credentials.
- **UID/GID differences:** On startup, the entrypoint automatically runs `chown -R "$PUID:$PGID" /config` and fixes top-level ownership on `/irc`, `/irc/downloads`, `/irc/incomplete`, and `/irc/chatlogs`. If you copied existing files inside `/irc/downloads` or `/irc/incomplete` from a host with a different UID/GID, run `chown -R <uid>:<gid> /path/to/irc` once on the new host.
- **Passive / Reverse DCC `Public IP Override`:** If you manually entered the old server's static IP under **Settings → DCC → Public IP Override**, update or clear it (leave blank for `auto-detect`) after starting on the new host. If Passive DCC is disabled or Public IP Override is blank, nothing needs to be changed.
- **Browser login:** When using built-in authentication (`AUTH_PASSWORD` / `AUTH_USERNAME`) on a new URL/domain, sign in once in your browser (the session token is stored per origin). Behind Authelia or Nginx Basic Auth, your proxy handles this automatically.
- **Keep `/config` private:** `webircchat.db` stores your IRC, NickServ, and SASL passwords, and `extract-passwords.txt` stores archive passwords. Treat `/config` backups as sensitive data.
