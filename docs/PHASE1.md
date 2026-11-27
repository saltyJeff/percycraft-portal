# Phase 1: external Paper deployment preview

`compose.external.yaml` runs a non-root, Java-free Percycraft SSH gateway and a pinned Paper 26.3 container. The default `Dockerfile` and `--server-path` mode remain available for rollback. The new mode only provides SSH gameplay and a basic `status`/`help`/`exit` TUI. The public listener answers vanilla server-list pings. Joining requires an SSH gameplay tunnel unless you enable the [native login preview](PHASE4.md). The admin dashboard and WebDAV are not available in this mode; the runner console is an [optional override](PHASE2.md). Paper runs offline; keep it and all plugin services private and do not grant operators to player identities.

## Start a fresh disposable deployment

1. Accept the Minecraft EULA before setting `MINECRAFT_EULA=TRUE`. Set `PORTAL_SECRETS_DIR` to an absolute path outside the repo containing `player.hash` and `admin.hash`, each with one bcrypt hash (cost 4–14). Use distinct passwords, not just distinct salts for the same password. On Linux keep the host directory private and make the mounted files readable by container UID 10001, for example by giving UID 10001 read access to each file. Compose file-backed secrets are bind mounts; do not rely on Compose to remap their permissions. For a local preview set `PORTAL_BIND=127.0.0.1`.
2. Run `docker compose -f compose.external.yaml up -d --build`. The portal can accept SSH before Paper becomes available. Check Paper readiness with `docker compose -f compose.external.yaml exec -T minecraft mc-health`.
3. Verify the SSH host fingerprint from your trusted deployment before connecting. Use `ssh -p 25565 -N -L 127.0.0.1:25565:localhost:25565 player@HOST`, then point Minecraft at the client-side `127.0.0.1:25565`. If the client and preview run on the same host using the same port, use `-L 127.0.0.1:25567:localhost:25565` and connect Minecraft to `127.0.0.1:25567`. The remote logical destination is still `localhost:25565`; the gateway maps it to Paper at `127.0.0.1:25566`.

Only the SSH port is published. RCON, query, JMX, and the runner socket are disabled. The portal has no Docker socket or Paper volume. `portal-data` holds the generated SSH key; `world-data` holds Paper data. Do not run `down -v` against a deployment you want to keep.

## Minecraft server-list ping

Set `MOTD` in your Compose environment or `.env` file. The public ping uses Paper’s advertised MOTD and online/max counts, without player names. Results are cached for two seconds. If Paper is unavailable, the gateway shows the configured MOTD and reports zero online. Point a vanilla server-list entry at the public listener to see this status.

## Optional private bridge

With Docker Compose 2.24.4 or newer, add `-f compose.bridge.yaml` after `-f compose.external.yaml` for every Compose command. Start with a fresh project or stop both services before changing topology. The gateway reaches `minecraft:25566` on a dedicated project network, and neither service shares the other's network namespace. Either container can be recreated independently.

The bridge permits outbound downloads and does not publish Paper's port. Paper listens on its container interface: do not attach untrusted containers, enable direct routing, or expose the backend through host firewall rules or another proxy. This is not a boundary against Docker administrators or processes on the Docker host.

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

## Backup and restore rehearsal

Run `./test/verify-external.ps1 -AcceptMinecraftEula -Bridge -Restore` to rehearse a cold backup into a separate Compose project. It stops both source services, archives their volumes separately, restores into empty volumes, and checks that Paper answers through SSH, the SSH fingerprint is unchanged, and a world marker survived. The script deletes the fixture projects and archives on exit. It is not a production backup tool.

For a real backup, retain both volume archives, the Compose configuration and overrides, and the secrets as separate protected backups. Treat the portal archive as a private key. Rehearse restoration with the same numeric volume ownership and never unpack an untrusted archive into a deployment. Verify a known player's inventory and permissions before cutover.

## Verification and limits

With Go, PowerShell, OpenSSH `ssh-keyscan`, Python with `bcrypt`, and local Docker, run `./test/verify-external.ps1 -AcceptMinecraftEula`. Add `-Bridge` to verify the optional bridge topology. Both runs use temporary secrets and volumes, bind SSH to host loopback, and check that Paper publishes no ports. They verify startup, Minecraft status through authenticated SSH, rejection of unrelated SSH destinations, and preservation of the host key and world volume across recreation. Bridge mode additionally checks that Paper keeps running when the portal is replaced. Neither run exercises a vanilla world session. Docker host restart, real-data migration and restoration, and IPv6 exposure still need verification. The legacy mode still contains WebDAV and should not be mistaken for the new deployment.

## Acceptance record

### Functional Acceptance

- [ ] Fresh deployment starts both containers automatically.
- [x] Percycraft accepts SSH before Paper starts (verified in the disposable Compose project).
- [ ] Services recover following Docker host restart.
- [x] The disposable world volume survives container recreation (marker retained; real player data not assessed).
- [x] The portal's SSH host key survives container recreation.
- [x] Shared namespace communication operates through loopback (Paper status through the authenticated SSH forward).
- [x] The optional project-private bridge reaches Paper at `minecraft:25566` through the authenticated SSH forward.
- [x] Environment-based configuration works in external backend mode.
- [x] Invalid external addresses and bcrypt hashes produce configuration errors.
- [ ] Existing player data is preserved or successfully migrated.
- [x] Disposable cold backup restored into a fresh Compose deployment; authenticated Paper status, the SSH identity, and the world marker were verified.
- [x] Shared namespace recreation procedure is documented and tested.
- [x] WebDAV is absent in external backend mode; the opt-in legacy launch path still has it.

### Security and Resource Acceptance

- [ ] Only the configured public listener is externally accessible.
- [ ] Direct access to the Paper backend is unavailable externally.
- [ ] Direct access to the runner endpoint is unavailable externally.
- [ ] Additional Paper, itzg, and plugin listeners are audited.
- [ ] RCON and other internal services remain private.
- [x] The external portal runs as UID 10001 with no Docker socket and all capabilities dropped.
- [x] The external portal does not mount the Minecraft volume.
- [ ] Credentials are loaded securely.
- [ ] Persistent authorization files and SSH host keys have restrictive permissions.
- [ ] Container memory, PID, and file-descriptor limits are active.
- [ ] Missing or invalid credentials fail securely.


### Migration and contract acceptance

- [ ] Migrate original TOML bcrypt hashes (including dollar signs), host key, Java settings and volume ownership.
- [ ] Existing SSH host fingerprint is unchanged; configured port migration instructions work.
- [ ] Back up and restore world data, player data and permissions; no player-accessible offline identity has privileged rights.
- [x] Verify independent portal recreation in bridge mode and the documented shared-namespace recreation procedure.
- [ ] Verify IPv6 exposure on the deployment host.
- [ ] External file management procedure works without restoring public WebDAV or granting Docker socket access.

### Gate

The containerized deployment is isolated, persistent, recoverable, and appropriately resource-limited.
