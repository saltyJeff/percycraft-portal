# Phase 2 admin console preview

Add `-f compose.runner.yaml` after `-f compose.external.yaml` to enable the console on the shared-network deployment. Do not combine it with `compose.bridge.yaml`. Keep the runner bound to loopback and unpublished. Set up a `runner.password` file beside the two bcrypt hash files containing a separate random URL-safe token (32–128 characters). Give UID 10001 read access via file permissions and keep the containing host directory private. Do not reuse the player or admin password.

Connect as `admin` using SSH. `status` reports backend TCP reachability and runner connectivity separately. `logs` shows up to 20 recent entries, `watch` streams new output, `unwatch` stops it, and `console <command>` submits one command. A successful send does not confirm execution; check output. Disconnected or ambiguous commands are not retried. Slow watches are dropped rather than blocking other sessions; use `logs` for retained output. Reconnection starts a new history window and may leave gaps. Player sessions have no runner commands, and neither role can forward to the runner port.

Run `./test/verify-external.ps1 -AcceptMinecraftEula -Runner` with the prerequisites in [PHASE1.md](PHASE1.md). Console `stop` is not a persistent lifecycle operation. The HTTP dashboard and TUI player counts are not implemented.

## Optional lifecycle controller (Linux Docker host)

The controller runs on the Docker host, under a dedicated account with access to Docker. Treat that account as privileged. It serves one fixed, full container ID over a Unix socket and never mounts the Docker socket in the portal. Both shared-namespace and bridge deployments can mount the controller directory.

1. Start the base deployment and obtain the full Minecraft container ID with `docker compose -f compose.external.yaml ps -q minecraft` (include any existing override files). Use that ID, not a container name. If Paper is recreated, restart the controller with the replacement ID.
2. Create a dedicated host socket directory owned by the controller account, with a group for portal socket access and mode `2750`. Set `LIFECYCLE_DIR` to that directory and `LIFECYCLE_GID` to its numeric group ID. Set `LIFECYCLE_SOCKET` on the host to `$LIFECYCLE_DIR/controller.sock`. Create a separate random URL-safe token (32–128 characters) in `$PORTAL_SECRETS_DIR/lifecycle.token` and set `LIFECYCLE_TOKEN_FILE` to its path on the host. Allow the controller account and portal UID 10001 to read it, and no other users. Keep the socket directory separate from the secrets directory.
3. Run `percycraft-portal --lifecycle-container <full-container-id>` on the host, with those two host variables set. Use a service supervisor for deployment. If an unclean shutdown leaves a stale socket, verify the old controller is not running before removing it.
4. Enable `-f compose.lifecycle.yaml` alongside the existing overrides. In shared-namespace mode, follow the [recreation procedure](PHASE1.md#recreate-the-shared-namespace) when changing the portal and retarget the host controller to the new Paper ID. Connect as `admin` and use `status`, `start`, `stop`, or `restart`.

Docker's manual stop preserves the stopped state under `unless-stopped`; normal startup does not require the runner. The controller checks Docker state and health before reporting success. After a timeout, check `status` instead of assuming the action failed or retrying automatically. Controller logic has been tested with a simulated Docker backend; the Linux socket mount and lifecycle operations still need a deployment rehearsal.

## Acceptance record

### Functional Acceptance

- [x] Administrator SSH authentication succeeds in the disposable deployment.
- [ ] Existing administrative TUI opens correctly (preview uses the external-mode shell).
- [x] The external SSH shell reports backend and runner connectivity separately.
- [ ] TUI displays player counts.
- [x] Console commands execute through the runner.
- [x] Live console output appears in the external SSH shell.
- [x] Buffered log history is available.
- [ ] Multiple administrators receive console output.
- [ ] Concurrent administrator commands are transmitted correctly.
- [ ] Start, persistent stop, and graceful restart save the world as applicable and achieve their observed target state.
- [x] The runner reconnects after stopping and starting the disposable Paper container while the portal stays up.
- [ ] Intentionally stopped backend is reported as unavailable.
- [ ] Runner interruption does not silently replay commands.
- [ ] Percycraft administration operates without its former RCON client.

### Security and Resource Acceptance

- [x] Player credentials cannot access console commands or history.
- [x] The runner uses a separate credential file.
- [ ] Invalid runner credentials fail securely.
- [x] Raw runner access is unavailable through SSH forwarding for both roles.
- [ ] Runner credentials are absent from logs and client output.
- [x] A test verifies the console history byte budget.
- [ ] Oversized WebSocket messages are handled safely.
- [ ] Administrative command queues remain bounded.
- [ ] Slow console subscribers cannot block other sessions.
- [x] A test verifies the subscription cap and release of capacity.
- [ ] Repeated runner disconnections do not cause reconnect storms.
- [ ] Extended high-volume logging does not cause unbounded memory growth.


### Migration and contract acceptance

- [ ] Both TUIs retain help, status and exit/quit; player TUI exposes no privileged logs or commands.
- [ ] Admin console exit returns to admin prompt; log pagination/history gap behavior is documented and tested.
- [ ] Restart saves world and returns to ready; no ambiguous command is replayed on reconnect.
- [ ] Start, stop and restart work through the admin TUI and the shared lifecycle controller; intentional stop survives portal restart and start works with runner disconnected.
- [ ] Portal uptime, readiness duration and actual server uptime are not conflated.

### Gate

Existing TUI functionality operates through a private, authenticated, resource-bounded administration service.
