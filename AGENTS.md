# WebIRCChat

- WebIRCChat v1.2 runs the Go backend in `packages/server-go` and the React UI in `packages/client`. Keep JSON contracts aligned with `packages/shared`. The Node v1 reference is archived on `v1-node`. See [the roadmap](docs/v2-go-roadmap.md) for Docker verification commands.
- Keep human-editable YAML in `/config` for `presets.yml`, `presets_manual.yml`, `request-rules.yml`, `ui.yml`, `downloads-queue.yml` and `session.yml`. Never hardcode IRC server lists or channel request rules in Go or TypeScript. Save edits by atomic rename.
- **`extract-passwords.txt` must stay bare UTF-8 plain text, one verbatim password per line.** Never parse it as YAML, JSON or INI, strip `#` comments, or trim leading or trailing whitespace. Hashes, dollar signs, at signs, percent signs, slashes, backslashes, backticks, quotes and spaces can all be part of a password.
- Store internal state, history and the pack index in SQLite with WAL, FTS5 trigram search and batched message and pack ingestion. Classify XDCC announcements before mentions. Keep raw NickServ secrets out of SQLite history.
- Keep the single-UID Alpine runtime. `docker-entrypoint.sh` uses `su-exec "$PUID:$PGID"` so config and downloads have consistent ownership across backups and server migrations.
