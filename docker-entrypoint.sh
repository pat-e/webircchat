#!/bin/sh
set -eu

: "${PUID:=1000}" "${PGID:=1000}" "${UMASK:=002}" "${TZ:=UTC}"
export TZ
umask "$UMASK"

warn() { echo "WARNING: $*" >&2; }

# /config is always on a local disk, so any failure here is a real error.
mkdir -p "$CONFIG_DIR"
chown -R "$PUID:$PGID" "$CONFIG_DIR"

# The other folders can be SMB or NFS mounts, which often refuse chown or give
# root no access. Only what the server itself can do there matters.
for dir in /irc "$DOWNLOAD_DIR" "$INCOMPLETE_DIR" "$CHATLOG_DIR"; do
    if [ ! -d "$dir" ]; then
        [ "$dir" != /irc ] || continue
        # With root_squash, PUID may create a folder where root may not.
        if ! mkdir -p "$dir" 2>/dev/null && ! su-exec "$PUID:$PGID" mkdir -p "$dir"; then
            warn "Cannot create $dir. Check that the share is mounted and that PUID=$PUID PGID=$PGID may write to it."
            continue
        fi
    fi
    chowned=yes
    if [ "$(stat -c '%u:%g' "$dir" 2>/dev/null)" != "$PUID:$PGID" ]; then
        chown "$PUID:$PGID" "$dir" 2>/dev/null || chowned=no
    fi
    # Do not test with a real file. It would end up in the recycle bin of a NAS.
    # "test" looks only at the mode, so find read-only mounts with touch.
    if su-exec "$PUID:$PGID" test -w "$dir" &&
        ! su-exec "$PUID:$PGID" touch -c "$dir" 2>&1 | grep -q "Read-only file system"; then
        [ "$chowned" = yes ] || echo "Cannot change the owner of $dir, but it is writable. This is normal for network shares."
    elif [ "$dir" != /irc ]; then
        warn "$dir is not writable for PUID=$PUID PGID=$PGID (owner $(stat -c '%u:%g, mode %a' "$dir" 2>/dev/null || echo unknown))." \
            "Set PUID and PGID to a user with write access, or fix the mount: uid=$PUID,gid=$PGID for SMB/CIFS, or the export permissions and squash settings for NFS."
    fi
done

exec su-exec "$PUID:$PGID" /usr/local/bin/webircchat
