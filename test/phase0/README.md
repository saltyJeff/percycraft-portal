# Percycraft v2 Phase 0 evidence

**Status: in progress.** This is a disposable feasibility probe, not the v2 deployment. Do not publish its ports, point it at an existing world, or use real portal credentials. The original production code is unchanged.

## Versions under test

| Component | Pin |
|---|---|
| Minecraft Java Edition | Stable 26.3, protocol 777, world data version 5023 (from vanilla client `version.json`) |
| Paper | `26.3-263-main@894b2e1`, [build 263](https://fill.papermc.io/v3/projects/paper/versions/26.3/builds/263), server JAR SHA-256 `949a1b05063d5bfd9ca324509d1d4726f2051e5bc81bc5f6f5d96f56f3a6e392` |
| Java | Temurin 25.0.5.1+2 inside the pinned image |
| itzg | `itzg/minecraft-server:java25@sha256:11a4faa1439bc782c062e7bb882d2c8ce89ae7b5dbdd503bbfad82ac16d976c0`, tested on Linux amd64 |
| Runner | `v0.0.0-20261126214147-2fc432bd2870`, verified with `go version -m` on the bundled binary |
| Go protocol source | `github.com/mj41/go-mc26@v0.263.2`; `Tnze/go-mc` at `539b4a3a` advertises server protocol 764 and bot protocol 767, not 777 |

## Reproduce

From the repo root with Go, PowerShell and a **local** Linux Docker engine:

```powershell
# Only if you accept the Minecraft EULA: https://aka.ms/MinecraftEULA
./test/phase0/verify.ps1 -AcceptMinecraftEula
```

The script creates a randomly named project and temporary volume, runs the native, legacy SSH, and runner probes inside its network namespace, checks host-side stop/start/restart, and removes the fixture. It publishes no ports. Paper binds `127.0.0.1:25565` in this fixture so that the production legacy SSH handler can forward to its existing logical destination `localhost:25565`. The runner also binds loopback. The fixture disables RCON and compression; wire compatibility under compression has not been proven.

```sh
# Unit tests, no Docker:
cd test/phase0
go test ./...
go vet ./...
go test -race ./...     # requires a CGO toolchain
go test ./native -run '^$' -fuzz '^FuzzFrame$' -fuzztime 10s
go test ./native -run '^$' -fuzz '^FuzzDialogResponse$' -fuzztime 10s
```

## Manual vanilla check (no Docker or backend)

1. From the repo root, run `cd test/phase0`, then `go run ./native --disposable-test-password`. Keep the terminal open. The probe listens only on `127.0.0.1:25570`.
2. Launch unmodified **Minecraft Java 26.3** on the same machine, signed in with a Microsoft account. In Multiplayer → Direct Connection, enter `127.0.0.1:25570`. Seeing the **Percycraft Phase 0** dialog means the live account verification succeeded; it is not bypassed.
3. Submit `test`. Expect `Probe: encrypted password accepted. No Paper connection opened.` This disconnect is intentional. Reconnect and submit `wrong`; expect `Probe: password rejected. No Paper connection opened.` Reconnect once more and leave without submitting. If the dialog or expected message does not appear, record the exact client error and whether the dialog was visible. Do not share account tokens or credentials.
4. Stop the probe with Ctrl+C.

## Manual vanilla world check

1. Stop the backend-free probe if running. From the repo root, run `./test/phase0/verify.ps1 -AcceptMinecraftEula -ManualNative` and wait for `Vanilla probe ready`. The relay binds only `127.0.0.1:25570` and uses `docker exec` to reach the probe inside the disposable namespace. No Docker ports are published. Do not run this with a remote Docker engine.
2. Connect from the same signed-in vanilla 26.3 client. Try `wrong`, then reconnect and disconnect without submitting. Neither attempt should reach Paper. Use the `docker logs -f` command printed by the script to check that neither attempt produces `disposable Paper dial requested after password acceptance`.
3. Reconnect and submit `test`. Expect to join the world rather than receive the backend-free success message. Verify movement, chunk display, and a basic block interaction within the three-minute gameplay session. Report where any failure occurs.
4. Disconnect and press Ctrl+C in the fixture terminal to remove the relay, containers, and temporary world.

To check the transport without a game client, run `./test/phase0/verify.ps1 -AcceptMinecraftEula -ManualNative -CheckTransport`. It checks the native encryption request and unauthenticated status/pong over separate relay connections, then exits. This passed on Docker Desktop; it does not authenticate an account or join a world.

The probe now responds to Minecraft's server-list status and latency ping before login. Add `127.0.0.1:25570` to the multiplayer server list to see the Phase 0 message and ping. This works with or without the Paper fixture and while a login or gameplay session occupies the single login slot. The response describes the probe only; it does not expose player counts, names, or backend readiness.

## Observations and remaining checks

- The user reported that the manual vanilla world flow worked. Individual gameplay and negative-case results were not separately recorded.

- Latest checks: `go test ./...` and `go vet ./...` in both Go modules, `python -m pytest test/ -q --tb=short` (11 passed), both probe fuzz targets (4 seconds each), PowerShell parse, Compose config validation and Linux amd64 cross-builds passed. Linux `go test -race ./...` passed for both modules in the prior evidence run.
- The full `verify.ps1 -AcceptMinecraftEula` run passed with the revised fixture. `TestPhase0SSHForwardToPaper` invokes the production legacy connection handler with an ephemeral host key and fixture password callback. The pinned-host-key client used encrypted SSH `direct-tcpip` to `localhost:25565`, received 32 Paper registry packets, entered play, and received a chunk. The SSH client hop is encrypted; the Paper hop stays plaintext on loopback. This does not exercise the legacy launcher or the future shared-port listener.
- The synthetic frontend carried out RSA/AES-CFB8 negotiation, decoded a configuration dialog before any upstream dial, and sent an encrypted, nonce-bound response. Wrong password, wrong action ID, failed verification, and disconnecting at the dialog did not hand off. Account verification was a test double: this proves the gate wiring, not a successful live Mojang `hasJoined` or actual rendering in vanilla. The executable uses HTTPS with certificate verification, a fixed endpoint, a bounded response and timeout, and no fallback for a failed verification.
- The direct offline client, encrypted synthetic frontend, and synthetic SSH client all joined the same disposable Paper world in the full fixture run. The frontend was already in configuration when the proxy independently logged in to Paper, acknowledged login, checked the offline profile, replayed bounded client settings if present, and cleared the dialog. Paper sent 32 registry packets and a play chunk through the splice. Both sides used uncompressed framing; the frontend kept independent decrypt/encrypt streams and the backend stayed plaintext on loopback. No claim of vanilla movement, interactions, chat, resource packs, reconfiguration or compressed gameplay. The test-only splice has an absolute three-minute lifetime and cannot deliver the production resource envelope.
- The vanilla 26.3 configuration protocol uses `ClientboundShowDialogPacket.CONTEXT_FREE_STREAM_CODEC`, so the probe sends context-free network NBT for the dialog, not the registry-holder encoding used by the play codec. This was inspected in the client bytecode; actual UI and response encoding still need the vanilla run. Login uses the 26.3 session UUID field. The backend-bound frontend profile matches Paper's offline UUID, which is never used to verify a player. No remembered authorization store is implemented.
- Candidate parser audit: go-mc26's uncompressed packet path bounds payloads at 2 MiB. Its compressed path copies the declared outer size into a pooled buffer before validating an inflated size, and it does not apply the same advertised-size check to the zero-data-length branch. Several field/composite decoders allocate from a decoded length before proving those bytes are present. Do not use these inbound paths on untrusted traffic without separate outer/inner limits and validation; the prototype uses bounded inbound framing and a narrow dialog response shape. It uses go-mc26 for CFB8, trusted outbound values and packet IDs, not general client packet decoding.
- Pinned runner: `/console`, `WEBSOCKET_CONSOLE`, `WEBSOCKET_ADDRESS`, `WEBSOCKET_PASSWORD`, `WEBSOCKET_ALLOWED_ORIGINS`; offer `mc-server-runner-ws-v1, <password>` plus the exact allowlisted `Origin`. The tested server did not echo a selected WebSocket subprotocol. A wrong password returned 401 and mismatched origin 403. The first message was `logHistory`; JSON text `{"type":"stdin","data":"say <marker>"}` without a trailing newline produced async `stdout` containing Paper's marker. A successful WebSocket write is not execution confirmation. The pinned runner source warrants additional robustness review before production: client-map removal is outside the mutex; keep debug logging disabled and never forward the runner socket to SSH clients.
- Docker host smoke: `stop` triggered world saving and an exit code of 0; after 12 seconds the container remained stopped under `unless-stopped`. `start` and `restart` returned to observed Paper readiness. This confirms Docker's primitive lifecycle semantics, not a Percycraft lifecycle transport. The runner is in the stopped container and cannot implement start. Candidate: a host-owned Unix-socket controller mounted separately from the engine socket into the portal, authenticating a dedicated credential, targeting a fixed Compose project/service, serializing actions and persisting desired state. It must be validated across portal/container recreation, engine restart, and hung- or failed-operation cases. Do not give the portal the Docker socket or promote the smoke script into the production controller.
- Before migrating real worlds, back up first. Compare current online/offline mode and UUID-keyed `playerdata`, advancements, stats and plugin data. Audit existing `ops.json` and plugin grants separately. The fixture does not determine migration requirements for the real deployment or change any world data outside its disposable volume.

## Acceptance record

### Functional Acceptance

- [x] Select and pin an initial Minecraft 26.x protocol version: 26.3 / 777.
- [x] Identify suitable Go networking and protocol components.
- [x] Establish an encrypted frontend Minecraft session (synthetic client).
- [ ] Verify online-mode account authentication against the live service using a signed-in client.
- [x] Send a native configuration-phase password dialog packet (synthetic client; actual vanilla rendering below).
- [x] Receive and validate synthetic dialog responses.
- [x] Establish an offline-mode Paper backend session.
- [x] Complete login and join the world through the prototype with a synthetic frontend.
- [ ] Demonstrate movement, chunk loading, and basic interactions.
- [x] Demonstrate raw SSH gameplay forwarding to the same offline-mode backend (synthetic client reached play and received a chunk).
- [x] Identify required packet transformations and protocol state synchronization for the uncompressed 26.3 prototype; compression and reconfiguration still need verification.
- [ ] Determine existing player data migration requirements.

### Security Acceptance

- [x] Verify password submission is encrypted in transit (synthetic exchange).
- [x] Verify external native gameplay traffic remains encrypted (synthetic join and chunk stream).
- [x] Verify the client-facing hop to the pinned fixture uses encrypted SSH (the Paper hop is plaintext on loopback).
- [x] Verify the prototype rejects wrong-password and wrong-action responses.
- [ ] Verify remembered authorization can rely on a verified account UUID.
- [x] Verify failed account verification, wrong password and wrong dialog action cannot open the prototype's upstream gameplay session.
- [x] Audit candidate protocol libraries for unbounded packet allocations and decompression.


### Migration and contract acceptance

- [x] Pin exact Minecraft 26.x protocol, Paper, Java, itzg image and runner versions.
- [ ] Demonstrate actual vanilla password dialog before upstream gameplay connection, including required configuration prerequisites.
- [ ] Demonstrate cipher/compression/state synchronization and valid transition to any fast path (uncompressed synthetic splice passes; compression remains unverified).
- [x] Verify runner handshake, credential transport, message format and command/response semantics against the pinned version (`/console`).
- [ ] Demonstrate a verified lifecycle interface that can start a stopped Minecraft service, stop it persistently, and restart it gracefully without direct Java supervision or Docker socket access in Percycraft.

### Gate

Proceed once native authentication, encrypted transport, offline-mode Paper interoperability, and raw SSH forwarding have been demonstrated.
