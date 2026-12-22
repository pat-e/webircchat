#!/bin/sh
set -eu

: "${PUID:=1000}" "${PGID:=1000}" "${UMASK:=002}" "${TZ:=UTC}"
export TZ
umask "$UMASK"

mkdir -p "$CONFIG_DIR" "$DOWNLOAD_DIR" "$INCOMPLETE_DIR"
chown -R "$PUID:$PGID" "$CONFIG_DIR"
for dir in /irc "$DOWNLOAD_DIR" "$INCOMPLETE_DIR"; do
    if [ -d "$dir" ] && [ "$(stat -c '%u:%g' "$dir")" != "$PUID:$PGID" ]; then
        chown "$PUID:$PGID" "$dir"
    fi
done

if [ -x /usr/local/bin/webircchat ]; then
    exec su-exec "$PUID:$PGID" /usr/local/bin/webircchat
fi
exec su-exec "$PUID:$PGID" node /app/packages/server/dist/index.js
