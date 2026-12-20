#!/bin/bash
set -euo pipefail

: "${PUID:=1000}" "${PGID:=1000}" "${UMASK:=002}" "${TZ:=UTC}"
export TZ
umask "$UMASK"

if ! getent group "$PGID" >/dev/null; then
    groupadd --gid "$PGID" webircchat
fi
if ! getent passwd "$PUID" >/dev/null; then
    useradd --uid "$PUID" --gid "$PGID" --no-create-home --shell /usr/sbin/nologin webircchat
fi

mkdir -p "$CONFIG_DIR" "$DOWNLOAD_DIR" "$INCOMPLETE_DIR"
chown -R "$PUID:$PGID" "$CONFIG_DIR"
for dir in /irc "$DOWNLOAD_DIR" "$INCOMPLETE_DIR"; do
    if [[ -d "$dir" && $(stat -c '%u:%g' "$dir") != "$PUID:$PGID" ]]; then
        chown "$PUID:$PGID" "$dir"
    fi
done

exec gosu "$PUID:$PGID" node /app/packages/server/dist/index.js
