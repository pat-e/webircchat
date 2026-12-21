# Backup & Server Migration

`webircchat` is designed to be straightforward to back up and move between Docker hosts (home server, VPS, or seedbox). There are no machine-bound encryption keys, host IDs, mixed-UID subfolders, or hidden files outside your mounted volumes.

Every file created by the container belongs strictly to the single `PUID:PGID` user you configured, so plain file tools (`rsync`, `scp`, `tar`, `mc`) work as your regular user without root workarounds.

## What lives where

| Volume | What's inside | Required for migration? |
| --- | --- | --- |
| `/config` | `webircchat.db` (networks, NickServ & SASL credentials, settings, chat history, alerts, pack index, transfer history), `session.yml`, `ui.yml`, `downloads-queue.yml`, `presets.yml`, `presets_manual.yml`, `request-rules.yml`, and `extract-passwords.txt` | **Yes** — this is the entire application state |
| `/irc` (`downloads/`, `incomplete/`) | Completed downloads and in-progress/staging files | **Optional** — if empty on the new host, `downloads/` and `incomplete/` are recreated automatically on startup |

Back up all three YAML files before upgrading. Startup copies missing files from the image.

- `presets.yml` contains the editable network defaults. If the old file has `includeBuiltIn: true` and no `presets_manual.yml` exists, startup moves any listed servers into `presets_manual.yml` with `includeDefaults: true` and installs the 15 shipped defaults. An old file with `includeBuiltIn: false` remains the complete default list.
- `presets_manual.yml` overrides defaults by host and port. Set `includeDefaults: false` here to hide defaults. Reopen **Add network** or check `GET /api/presets` after restoring.
- `request-rules.yml` contains all active rules. Startup replaces the old empty template (`includeBuiltIn: true` and `rules: []`) with the three shipped rules. Other files keep only their listed rules. Copy any wanted defaults from the [shipped file](../request-rules.yml) into a customized file. Remove the legacy flag when disabling all helpers with `rules: []`. Refresh Search or check `GET /api/request-rules`.

Factory Reset deletes `presets_manual.yml` along with saved networks, history, alerts, preferences and the pending queue. It preserves `presets.yml`, `request-rules.yml`, `extract-passwords.txt` and downloaded files.

## Step-by-step migration

1. **Stop the container on the old host** so SQLite cleanly checkpoints its WAL journal (`webircchat.db`) and flushes `session.yml` / `downloads-queue.yml`:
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
   All networks, SASL/NickServ passwords, joined channels, muted/filtered buffers, archive passwords, and chat history come back immediately without re-entering credentials.

## Notes & gotchas

- **Don't run both instances at the same time:** Keep the old container stopped (or remove it) before starting the new one so two instances don't connect to the same IRC networks with the same nick and SASL credentials.
- **UID/GID differences:** On startup, the entrypoint automatically runs `chown -R "$PUID:$PGID" /config` and fixes top-level ownership on `/irc`, `/irc/downloads`, and `/irc/incomplete`. If you copied existing files inside `/irc/downloads` or `/irc/incomplete` from a host with a different UID/GID, run `chown -R <uid>:<gid> /path/to/irc` once on the new host.
- **Passive / Reverse DCC `Public IP Override`:** If you manually entered the old server's static IP under **Settings → DCC → Public IP Override**, update or clear it (leave blank for `auto-detect`) after starting on the new host. If Passive DCC is disabled or Public IP Override is blank, nothing needs to be changed.
- **Browser login:** When using built-in authentication (`AUTH_PASSWORD` / `AUTH_USERNAME`) on a new URL/domain, sign in once in your browser (the session token is stored per origin). Behind Authelia or Nginx Basic Auth, your proxy handles this automatically.
- **Keep `/config` private:** `webircchat.db` stores your IRC, NickServ, and SASL passwords, and `extract-passwords.txt` stores archive passwords. Treat `/config` backups as sensitive data.
