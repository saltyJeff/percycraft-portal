# Percycraft Portal (v2)

Percycraft Portal is a lightweight Go authentication gateway and administrative frontend for a private Paper Minecraft server.

## Overview

- **Target Minecraft version:** **Minecraft Java Edition 26.x** (currently pinned to **26.3**, protocol `777`). Versions below 26.x are not supported for native login.
- **Single public TCP port (`25565` default):** Automatically multiplexes SSH and Minecraft connections on one listener (`LISTEN_ADDRESS`, default `0.0.0.0:25565`).
- **Two-password security model:**
  - `player`: SSH gameplay forwarding and native Minecraft password dialog authentication.
  - `admin`: Gameplay forwarding, SSH administrative shell, and the SSH-forwarded HTTP dashboard.
- **Remembered native authorization:** Verified Mojang UUIDs can be remembered in `/data/authorization.db` (`bbolt`) for `AUTH_REFRESH_PERIOD` (`0`, duration such as `30d`, or `never`).
- **Isolated backend & control plane:** Runs Paper in offline mode inside a shared network namespace (or private bridge network) without publishing Paper ports, RCON, or WebDAV.

## Quickstart

1. **Create secrets (`./secrets`):**
   ```bash
   mkdir -p secrets && chmod 700 secrets
   # Generate distinct bcrypt hashes (cost 12) for player and admin
   htpasswd -nbBC 12 "" "your-player-password" | tr -d ':\n' > secrets/player.hash
   htpasswd -nbBC 12 "" "your-admin-password"  | tr -d ':\n' > secrets/admin.hash
   # Generate a 32+ char URL-safe runner token
   openssl rand -base64 32 | tr '+/' '-_' | tr -d '=' > secrets/runner.password
   chmod 644 secrets/player.hash secrets/admin.hash secrets/runner.password
   ```
   *(Keep `./secrets` mode `700`; `644` inside it lets the non-root portal UID `10001` read mounted Docker secrets.)*

2. **Configure `.env`:**
   ```env
   MINECRAFT_EULA=TRUE
   PORTAL_SECRETS_DIR=./secrets
   PORTAL_PORT=25565
   MOTD=My Paper Server
   AUTH_REFRESH_PERIOD=30d
   ```

3. **Start the stack (native login + runner console + SSH admin dashboard):**
   ```bash
   docker compose -f compose.external.yaml -f compose.native.yaml -f compose.runner.yaml -f compose.dashboard.yaml up -d
   ```

4. **Connect:**
   - **Direct Minecraft Java 26.3 login:** add `your-server:25565` in Minecraft and enter your player password in the dialog (remembered for `AUTH_REFRESH_PERIOD`).
   - **SSH gameplay tunnel (no Minecraft password prompt):**
     ```bash
     ssh -N -p 25565 -L 127.0.0.1:25565:localhost:25565 player@your-server
     ```
     Then connect in Minecraft to `127.0.0.1:25565`.
   - **Admin HTTP dashboard:**
     ```bash
     ssh -N -p 25565 -L 127.0.0.1:8080:localhost:8080 admin@your-server
     ```
     Open `http://127.0.0.1:8080/` in your browser.

5. **Graceful shutdown:** `docker compose stop` sends `SIGTERM` to `mc-server-runner`, which sends `stop` to Paper and waits up to `STOP_DURATION` (60s) inside Docker's `stop_grace_period` (90s) so worlds save before exit.

## Deployment (Docker Compose)

Percycraft v2 runs with [compose.external.yaml](compose.external.yaml) and optional feature overrides:

| File | Purpose |
|---|---|
| [compose.external.yaml](compose.external.yaml) | Base two-container deployment (`percycraft` + `itzg/minecraft-server` Paper) |
| [compose.native.yaml](compose.native.yaml) | Enables native Minecraft password dialog (`NATIVE_LOGIN=true`) |
| [compose.runner.yaml](compose.runner.yaml) | Enables private `mc-server-runner` WebSocket console (`127.0.0.1:8081`) |
| [compose.dashboard.yaml](compose.dashboard.yaml) | Enables SSH-only admin HTTP dashboard (`ADMIN_DASHBOARD=true`) |
| [compose.lifecycle.yaml](compose.lifecycle.yaml) | Connects to optional restricted Linux host lifecycle controller |
| [compose.bridge.yaml](compose.bridge.yaml) | Switches from shared network namespace to a private Docker bridge network |

### Secrets & Environment Variables

Create `${PORTAL_SECRETS_DIR}` containing:
- `player.hash` and `admin.hash`: distinct bcrypt hashes (`cost` 4–14).
- `runner.password` (if using `compose.runner.yaml`): 32–128 character URL-safe token.
- `lifecycle.token` (if using `compose.lifecycle.yaml`): 32–128 character URL-safe token.

Key environment variables:
- `PORTAL_PORT` (default `25565`), `PORTAL_BIND` (default `0.0.0.0`)
- `MINECRAFT_EULA=TRUE` (required if you accept the Minecraft EULA)
- `MOTD` (default `A Minecraft Server`, up to 4096 bytes)
- `AUTH_REFRESH_PERIOD` (`0` default, `30d`, `12h`, or `never`)

Start the stack:

```bash
docker compose -f compose.external.yaml -f compose.native.yaml -f compose.runner.yaml -f compose.dashboard.yaml up -d
```

See the phase runbooks for detailed walkthroughs:
- [Phase 1 — External Deployment](docs/PHASE1.md)
- [Phase 2 — Runner Console & Lifecycle Controller](docs/PHASE2.md)
- [Phase 3 — Shared Public Port](docs/PHASE3.md)
- [Phase 4 — Native Login](docs/PHASE4.md)
- [Phase 5 — Remembered Authorization](docs/PHASE5.md)
- [Phase 6 — Admin HTTP Dashboard](docs/PHASE6.md)

## SSH Access & Forwarding Destinations

Only exact SSH usernames `player` and `admin` are accepted.

| Logical SSH Destination | `player` | `admin` | Handler |
|---|---|---|---|
| `localhost:25565` or `127.0.0.1:25565` | Allowed | Allowed | Gameplay TCP forward to Paper (`MC_ADDRESS`) |
| `localhost:8080` or `127.0.0.1:8080` | Denied | Allowed | Virtual admin HTTP dashboard (`ADMIN_DASHBOARD=true`) |

### Player SSH Gameplay Tunnel

```bash
ssh -N -p 25565 -L 127.0.0.1:25565:localhost:25565 player@your-server
```

Connect in Minecraft to `127.0.0.1:25565` (or connect directly without SSH when `compose.native.yaml` is enabled).

### Admin SSH Shell & Dashboard

Open the admin shell:

```bash
ssh -p 25565 admin@your-server
```

Available admin shell commands:
- `status`, `help`, `exit`, `quit`
- Console (with `compose.runner.yaml`): `logs`, `watch`, `unwatch`, `console <command>`
- Lifecycle (with `compose.lifecycle.yaml`): `start`, `stop`, `restart`
- Remembered logins (with `AUTH_REFRESH_PERIOD != 0`): `auth-list`, `auth-revoke <id|uuid>`, `auth-revoke-all confirm`

Forward the administrative HTTP dashboard (bind only to loopback on a trusted machine — anyone able to reach the local forwarded port inherits admin access):

```bash
ssh -N -p 25565 -L 127.0.0.1:8080:localhost:8080 admin@your-server
```

Open `http://127.0.0.1:8080/` or `http://localhost:8080/` for the **Status** (Paper reachability, player counts, portal diagnostics, lifecycle controls), **Console** (live SSE output and command submission), and **Remembered Players** tabs.

## Operations: File Management, Backups, Upgrades

- **File management:** WebDAV and the built-in browser file editor are retired. Manage server files directly on the host volume (`world-data`) or via a separately provisioned host SSH/SFTP service.
- **Backups & restoration:** Stop the portal and Minecraft (`docker compose stop`), then back up `portal-data` (`/data/ssh_host_key`, `/data/authorization.db`), `world-data` (`/data`), your Compose files, and `${PORTAL_SECRETS_DIR}`. When restoring an older `portal-data` snapshot, revoke remembered grants if credentials were rotated after the backup.
- **Shared-namespace recreation / upgrades:** When recreating or upgrading the `percycraft` container under `network_mode: service:percycraft`, recreate the dependent `minecraft` container together so it reattaches to the new network namespace (and update the host lifecycle controller target if the container ID changed):

```bash
docker compose -f compose.external.yaml up -d --force-recreate
```
