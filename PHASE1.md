# Phase 1: external Paper deployment preview

`compose.external.yaml` runs a non-root, Java-free Percycraft SSH gateway and a pinned Paper 26.3 container. The default `Dockerfile` and `--server-path` mode remain available for rollback. The new mode only provides SSH gameplay and a basic `status`/`help`/`exit` TUI. Native Minecraft on the public listener, the admin dashboard, runner operations, and WebDAV are **not** available in this mode. Paper runs offline; keep it and all plugin services private and do not grant operators to player identities.

## Start a fresh disposable deployment

1. Accept the Minecraft EULA before setting `MINECRAFT_EULA=TRUE`. Set `PORTAL_SECRETS_DIR` to an absolute path outside the repo containing `player.hash` and `admin.hash`, each with one bcrypt hash (cost 4–14). Use distinct passwords, not just distinct salts for the same password. On Linux keep the host directory private and make the mounted files readable by container UID 10001, for example by giving UID 10001 read access to each file. Compose file-backed secrets are bind mounts; do not rely on Compose to remap their permissions. For a local preview set `PORTAL_BIND=127.0.0.1`.
2. Run `docker compose -f compose.external.yaml up -d --build`. The portal can accept SSH before Paper becomes available. Check Paper readiness with `docker compose -f compose.external.yaml exec -T minecraft mc-health`.
3. Verify the SSH host fingerprint from your trusted deployment before connecting. Use `ssh -p 25565 -N -L 127.0.0.1:25565:localhost:25565 player@HOST`, then point Minecraft at the client-side `127.0.0.1:25565`. If the client and preview run on the same host using the same port, use `-L 127.0.0.1:25567:localhost:25565` and connect Minecraft to `127.0.0.1:25567`. The remote logical destination is still `localhost:25565`; the gateway maps it to Paper at `127.0.0.1:25566`.

Only the SSH port is published. RCON, query, JMX, and the runner socket are disabled. The portal has no Docker socket or Paper volume. `portal-data` holds the generated SSH key; `world-data` holds Paper data. Do not run `down -v` against a deployment you want to keep.

## Recreate the shared namespace

If replacing the portal container, remove its dependent Minecraft container first so it cannot retain the old namespace. In the commands below use the same Compose project, environment, and file as on initial deployment:

```sh
docker compose -f compose.external.yaml stop minecraft
docker compose -f compose.external.yaml rm -f minecraft
docker compose -f compose.external.yaml up -d --no-deps --force-recreate percycraft
docker compose -f compose.external.yaml up -d minecraft
```

Neither named volume is removed. Verify the SSH fingerprint and Paper readiness after recreation.

## Before migrating an existing deployment

Do not point the preview directly at a live world. Stop the original server and make offline copies of its files, plus a separate copy of the SSH private key and TOML configuration. Rehearse on copies. Compare online/offline UUIDs and player data, permissions, `ops.json`, and plugin grants before opening the new portal. Preserve the public port by setting `PORTAL_PORT` to the old TOML `port`. Copy the existing bcrypt hash values (do not rehash or interpolate dollar signs) into the two hash files. For an unchanged SSH fingerprint, seed `portal-data` with the original private key as `/data/ssh_host_key`, owned by UID/GID 10001 and readable only by that user, before the first gateway start. Preserve the Minecraft volume ownership with `MINECRAFT_UID` and `MINECRAFT_GID`; review old JVM flags before mapping them to itzg settings. Keep the original deployment and backup separate until restoration and player data are verified.

## Verification and limits

With Go, PowerShell, OpenSSH `ssh-keyscan`, Python with `bcrypt`, and local Docker, run `./test/verify-external.ps1 -AcceptMinecraftEula`. It uses temporary secrets and volumes, binds SSH to host loopback, and tests independent startup, Minecraft status through the authenticated SSH forward, rejection of unrelated destinations, and host key persistence and forwarding after shared namespace recreation. It does not exercise a vanilla world session in the new deployment. Docker host restart, private bridge mode, real-data migration and restore, and IPv6 exposure still need verification. The legacy mode still contains WebDAV and should not be mistaken for the new deployment.
