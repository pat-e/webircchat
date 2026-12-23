# webircchat on pat-e/sbox-pack

This integration assumes sbox-pack already manages Docker, nginx and Authelia, and treats `webircchat` as an optional (default-off) Compose profile (`profiles: ["webircchat"]`) that users opt into in the installer or `COMPOSE_PROFILES`. Use the master account for Compose and check that loopback port 9000 is free.

WebIRCChat v1.2 serves React from the Go backend in a single Alpine image.
For an upgrade from Node v1, [back up the stopped service](migration.md)
before recreating it with a copy of `~/docker/webircchat`.

## Compose fragment

Save as `src/docker/compose.d/webircchat.yml` in the sbox-pack checkout. For a local-only deployment, merge the same service into `~/docker/docker-compose.override.yml` and skip the render and install commands. Keep one top-level `services` key. Pin to `ghcr.io/pat-e/webircchat:v1.2` if you prefer fixed releases over `:latest`.

```yaml
services:
  webircchat:
    image: ghcr.io/pat-e/webircchat:latest
    profiles: ["webircchat"]
    restart: unless-stopped
    ports:
      - "127.0.0.1:9000:9000"
      # - "50000-50020:50000-50020" # public: Passive DCC TCP
    environment:
      - PUID=${PUID}
      - PGID=${PGID}
      - UMASK=${UMASK}
      - TZ=${TZ}
      - BASE_PATH=/irc
      - EXTERNAL_AUTH=Authelia
      # - DCC_PASSIVE_ENABLED=true
      # - DCC_PUBLIC_IP=${DCC_PUBLIC_IP}
    volumes:
      - ${SBOX_HOME}/docker/webircchat:/config
      - ${SBOX_HOME}/irc:/irc
```

From the sbox-pack checkout, review and install the generated project:

```sh
src/scripts/sbox-compose render
sudo src/scripts/sbox-compose install
```

Append `webircchat` to the comma-separated `COMPOSE_PROFILES` in `~/docker/.env`, preserving existing profiles. Keep the existing master UID, GID, umask, timezone and home values.

```sh
cd ~/docker
mkdir -p webircchat ~/irc/downloads ~/irc/incomplete
docker compose config --quiet
docker compose up -d webircchat
curl -fsS http://127.0.0.1:9000/irc/api/config
```

The entrypoint runs the server and extractors as `PUID:PGID`. Keep `~/docker/webircchat` private. It includes SQLite credentials and history, editable YAML and `extract-passwords.txt` (bare UTF-8, one verbatim password per line). The single `~/irc` mount allows atomic moves from incomplete to completed downloads.

## nginx and Authelia

Save this as `/etc/nginx/apps/webircchat.conf` on the host. The sbox-pack HTTPS server includes this directory and defines `$connection_upgrade`. Its auth snippet strips Authorization, so leave `AUTH_PASSWORD` unset and let Authelia protect the entire route. The upstream URL has no trailing slash so nginx preserves the prefix.

```nginx
# Authenticated: yes (Authelia protects chat, API and WebSocket traffic)
location ^~ /irc/ {
    include snippets/auth.conf;
    proxy_pass http://127.0.0.1:9000;
    proxy_http_version 1.1;
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection $connection_upgrade;
    proxy_read_timeout 3600s;
    proxy_buffering off;
}
```

Run `sudo nginx -t && sudo systemctl reload nginx`. Visit `/irc/` on the HTTPS host in a private window, confirm the Authelia login and check that `/irc/ws` upgrades with HTTP 101 after login.

## Optional passive DCC

Leave the public ports closed for ordinary transfers. For reverse DCC, uncomment the port range and both DCC variables, set `DCC_PUBLIC_IP` in `~/docker/.env` to the reachable public IPv4 address and recreate the service. Check the app’s saved settings, which override environment defaults. Match TCP 50000–50020 to the listener range and forward those same ports through any upstream firewall or NAT.

Docker DNAT can bypass host nftables input rules. Review forwarding rules and provider filtering before publishing. For a managed fragment, register the public exception in sbox-pack’s Compose lint rules and `docs/apps/ports.md`, and follow its nftables rollout procedure. Keep port 9000 on loopback.
