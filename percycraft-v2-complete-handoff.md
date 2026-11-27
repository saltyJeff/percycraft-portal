# Percycraft v2 — Architecture and Implementation Handoff

## 1. Overview

Percycraft is a lightweight Go authentication gateway and administrative frontend for a private Paper Minecraft server.

Target **Minecraft Java Edition 26.x and newer**, starting with one pinned 26.x protocol version. Subsequent versions are supported as compatibility is verified.

Core features:

- Shared public TCP listener for SSH and Minecraft.
- Native Minecraft password authentication.
- Persistent remembered player authorization.
- Backward-compatible SSH gameplay forwarding.
- Administrative SSH TUI and HTTP dashboard.
- Minecraft administration through `mc-server-runner`.
- Docker Compose deployment with an independently reachable, restricted Minecraft lifecycle controller.

The security model is a password-protected perimeter for a trusted private community. Players share a common password; administrators use a separate privileged password.

External traffic must be encrypted, privileged interfaces must remain isolated, and all network-facing components must enforce bounded resource consumption.


**Handoff status:** The opt-in deployment supports SSH and native Java 26.3 gameplay. The legacy deployment remains available. See the [delivery status](#delivery-status-phases-04) for evidence, runbooks, and release blockers.

### Testing workflow simplifications

1. The assistant runs automated tests and checks that do not require operating a Minecraft game client.
2. The user operates the Minecraft client for client-dependent checks; the assistant provides clear, step-by-step instructions.
3. Use `test` as the password for disposable test fixtures and manual test flows. This is test-only and must never be used for production credentials.

## 2. Deployment

Deploy the following two primary containers using Docker Compose, plus a restricted lifecycle controller if required by the selected itzg interface:

- **Percycraft:** Go application handling authentication, networking, gameplay forwarding, and administration.
- **Minecraft:** `itzg/minecraft-server` running Paper with `mc-server-runner`.

Use a shared network namespace for efficient localhost communication. Keep backend endpoints configurable to accommodate conventional private bridge networking.

Delegate Minecraft installation, configuration, process supervision, startup, and restart policies to itzg and Docker.

Persist Minecraft and Percycraft data in separate volumes.

| Endpoint | Purpose | Access |
|---|---|---|
| `0.0.0.0:25565` | Shared SSH and Minecraft listener | Public |
| `127.0.0.1:25566` | Paper backend | Internal |
| `127.0.0.1:8081` | Runner WebSocket | Privileged internal |
| Virtual `localhost:8080` | HTTP dashboard | Administrator SSH only |

Publish only the shared public listener. The lifecycle controller must remain reachable when Minecraft is stopped; it is not a public service.

Paper operates in offline mode within the trusted internal deployment boundary. Players receive no Minecraft operator privileges. Administrative commands are executed through the privileged administration interfaces.

Audit additional listening services provided by Paper, itzg, and plugins. Keep internal services private.


### Container network lifecycle

Prefer existing proposed shared namespace if validated; recreate dependent Minecraft container when portal namespace is replaced. Test independent restart and full recreation, startup ordering, IPv4/IPv6 exposure, health checks and stale network namespace recovery. Private bridge mode needs different internal bind addresses and a genuinely private network; a loopback-only backend cannot be reached across separate namespaces. Do not publish backend ports. Remove old server.properties rewriting; map Paper/itzg settings explicitly. Disable unused services. Verify least privilege and no Docker socket.

## 3. Configuration

Configure Percycraft through environment variables supplied by Docker Compose. Preserve the old public port for migrated deployments unless explicitly changed; 25565 is the new-install default.

Use environment files and file-based secrets for deployment-specific settings and credentials.

Illustrative `compose.yaml`:

```yaml
services:
  percycraft:
    build: .
    restart: unless-stopped

    ports:
      - "25565:25565"

    environment:
      LISTEN_ADDRESS: "0.0.0.0:25565"
      PROTOCOL_DETECTION_TIMEOUT: "500ms"

      PLAYER_PASSWORD_HASH: "${PLAYER_PASSWORD_HASH}"
      ADMIN_PASSWORD_HASH: "${ADMIN_PASSWORD_HASH}"

      AUTH_REFRESH_PERIOD: "30d"
      AUTH_DATABASE_PATH: "/data/auth.json"
      SSH_HOST_KEY_PATH: "/data/ssh_host_key"

      MC_ADDRESS: "127.0.0.1:25566"
      MC_CONSOLE_URL: "ws://127.0.0.1:8081/console"
      MC_CONSOLE_PASSWORD_FILE: "/run/secrets/console_password"

      ADMIN_HTTP_ENABLED: "true"
      ADMIN_HTTP_FORWARD_PORT: "8080"

      MAX_CONNECTIONS: "512"
      MAX_PENDING_DETECTIONS: "128"
      MAX_PENDING_AUTHENTICATIONS: "64"
      MAX_PASSWORD_VERIFICATIONS: "4"
      MAX_DETECTION_BYTES: "1024"

    secrets:
      - console_password

    volumes:
      - percycraft-data:/data

  minecraft:
    image: "${MC_IMAGE}"
    network_mode: "service:percycraft"
    restart: unless-stopped
    stop_grace_period: 90s

    environment:
      EULA: "TRUE"
      TYPE: "PAPER"
      VERSION: "${MC_VERSION}"
      ONLINE_MODE: "FALSE"

      SERVER_PORT: "25566"
      SERVER_IP: "127.0.0.1"

      WEBSOCKET_CONSOLE: "true"
      WEBSOCKET_ADDRESS: "127.0.0.1:8081"
      WEBSOCKET_ALLOWED_ORIGINS: "http://127.0.0.1:8081"
      WEBSOCKET_PASSWORD: "${CONSOLE_PASSWORD}"

    volumes:
      - /srv/minecraft:/data

secrets:
  console_password:
    file: ./secrets/console_password

volumes:
  percycraft-data:
```

Pin `MC_VERSION` to a supported Minecraft 26.x release and `MC_IMAGE` to a tested itzg image.

The Compose example is illustrative and intentionally does not configure the not-yet-selected lifecycle controller; it is not a complete production deployment until Phase 0 resolves that interface. Verify the runner configuration, authentication mechanism, and environment variable names against the selected image.

Both containers must receive the same dedicated runner credential. Prefer a common file-based secret mechanism where supported.

Validate configuration at startup. Preserve existing environment variable conventions where practical.

Configure appropriate container memory, PID, and file-descriptor limits.


### Configuration migration map

| Original TOML | Proposed migration |
|---|---|
| port | LISTEN_ADDRESS / published port, preserve old value for migrated deployments unless explicitly changed |
| player-password / admin-password | PLAYER_PASSWORD_HASH / ADMIN_PASSWORD_HASH, preserve bcrypt values without rehashing; use file secrets or properly escaped Compose values (bcrypt contains dollar signs) |
| ssh-host-private-key-path | SSH_HOST_KEY_PATH, copy original key, restrictive permissions |
| ssh-host-public-key-path | derive from private key where needed; preserve fingerprint |
| java-path / java-args | itzg image Java version and supported JVM options, validate equivalent flags and memory |
| server-puid / server-pgid | itzg UID/GID settings, preserve volume ownership |
| --server-path | replaced by separate portal and Minecraft data mounts; document migration |

## 4. Application Components

| Component | Responsibility |
|---|---|
| Configuration | Environment parsing and validation |
| Resource manager | Global and subsystem resource budgets |
| TCP multiplexer | SSH and Minecraft protocol detection |
| SSH service | Authentication, forwarding, and TUI |
| Minecraft gateway | Native authentication and gameplay proxy |
| Authorization store | Persistent remembered authorization |
| Administration service | Runner WebSocket integration |
| Lifecycle adapter | Restricted start, stop, restart and observed state |
| HTTP service | Virtual HTTP listener and dashboard |

Reuse existing Percycraft components wherever practical.

These boundaries describe responsibilities rather than mandatory Go package names or directory structures.

## 5. Shared TCP Listener

Implement a custom Go protocol multiplexer supporting SSH and Minecraft on one public TCP port.

Recognize SSH identification strings and Minecraft binary handshakes. Use a configurable detection timeout to accommodate SSH clients waiting for the server identification banner.

Protocol detection must:

- Acquire resource permits before allocating buffers or spawning handler goroutines.
- Inspect a fixed-capacity detection buffer.
- Validate packet lengths and VarInts before allocation.
- Use an absolute detection deadline.
- Preserve bytes consumed during detection.
- Transfer ownership directly to the selected protocol handler.
- Release detection resources after dispatch or rejection.
- Clear detection deadlines before handing off the connection.

Detection occurs once per connection, introducing no ongoing multiplexing overhead.

Support Minecraft login and server-list status queries.

The detection buffer is a bounded inspection buffer, not a packet accumulator. Excess data remains subject to TCP backpressure.


### Classification and replay contract

SSH is server-banner-first for some clients, Minecraft client-first. Specify classification outcomes: verified Minecraft handshake, recognized SSH prefix, no bytes by timeout (SSH fallback), malformed/ambiguous/incomplete input (reject or documented safe handling). An idle SSH fallback is not authenticated and remains subject to pending handshake limits. Derive maximum accepted handshake length from supported protocol; 1 KiB is provisional. Do not allow a timeout to renew on each byte. Use fixed-capacity storage, stop reading on classification, replay exactly once, preserve unread socket bytes, and release detection permit only after handler owns the connection. Test valid fragmented handshakes and legitimate high-latency clients; 500 ms is a tunable provisional value.

## 6. Authentication and SSH

Preserve the existing two-password model:

- **Player password:** SSH gameplay forwarding and native Minecraft authentication.
- **Administrator password:** Gameplay forwarding, SSH TUI, and HTTP dashboard.

Reuse existing password hashing, SSH authentication, persistent host identity, and role restrictions.

Implement a role-aware logical forwarding destination registry.

| Logical SSH destination | Player | Administrator | Handler |
|---|---|---|---|
| `localhost:25565` or `127.0.0.1:25565` | Allowed | Allowed | Raw Minecraft TCP forwarding |
| `localhost:8080` or `127.0.0.1:8080` | Denied | Allowed | Virtual HTTP listener |

Preserve the existing logical gameplay forwarding destination:

```bash
ssh -p 25565 -L 127.0.0.1:25565:localhost:25565 player@server
```

Internally map `localhost:25565` directly to the private Minecraft backend.

Players continue connecting to `localhost:25565` in Minecraft. SSH supplies transport encryption.

Administrators access the existing TUI using:

```bash
ssh -p 25565 admin@server
```

Administrators can additionally forward the dashboard:

```bash
ssh -p 25565 \
  -L 127.0.0.1:8080:localhost:8080 \
  admin@server
```

Authorize each forwarding channel against its authenticated role. Resolve destinations through explicit mappings.


### Exact SSH contract and existing TUI behavior

Only `player` and `admin` are valid SSH usernames; each checks its own bcrypt hash. Reject unknown usernames and cross-role passwords. Native authentication invokes only the player verifier. Preserve player TUI welcome/instructions, `status`, `help`, `exit`, `quit`, uptime and bounded forwarding notifications. Preserve admin `status`, `start`, `stop`, `restart`, `console`, `logs`, `help`, `exit`, `quit`, console submode exit and bounded log pagination. Preserve OpenSSH keepalive and forwarding-only `ssh -N`, and document session/tunnel exit semantics. No arbitrary OS shell, exec, remote forwarding, agent/X11 forwarding or unknown subsystems/channels. Route only exact allowlisted destinations; never resolve client-provided hosts. Bound session and forwarding channels and do not trust claimed origin addresses.

## 7. Native Minecraft Gateway

Implement native password authentication for unmodified Minecraft Java Edition 26.x clients.

Evaluate existing Go Minecraft implementations before developing protocol primitives:

- https://github.com/mj41/go-mc26
- https://github.com/Tnze/go-mc

Prefer compatible existing implementations for packet serialization, login, account verification, encryption, and compression.

Audit library allocation behavior and parser limits before exposing its components to untrusted traffic.

### Connection Flow

1. Accept the connection from the multiplexer.
2. Negotiate Minecraft login and establish encrypted transport.
3. Perform online-mode account verification and obtain the verified account UUID.
4. Check remembered authorization.
5. Inject a native password dialog during the configuration phase if authorization is missing or expired.
6. Validate the shared player password.
7. Persist successful password authentication.
8. Establish an offline-mode upstream Paper session.
9. Complete protocol negotiation and forward gameplay traffic.

Account verification is used to prevent outsiders from impersonating remembered accounts and bypassing the password requirement.

Paper uses offline-mode identities. Preserving online-mode identities end-to-end and preventing impersonation among admitted players are outside the intended security model.

The password dialog may use visible text input. Minecraft server identity verification equivalent to SSH or HTTPS is not required.

### Gameplay Forwarding

Prefer lightweight, encryption-aware stream forwarding once frontend and backend protocol states are compatible.

Synchronize compression settings where practical to minimize unnecessary packet processing.

Handle protocol transitions and packet transformations where necessary.

External Minecraft traffic is encrypted after login negotiation. Internal gameplay traffic travels over the trusted container network.

Apply bounded packet parsing, decompression limits, authentication deadlines, connection limits, and backpressure.

Support a pinned 26.x protocol version initially. Extend compatibility to subsequent versions deliberately.


### Protocol state machine

Before production implementation, pin the concrete protocol number and verify existing Go library support. Specify frontend handshake/status/login/configuration/play/reconfiguration transitions and independent upstream state. Include login acknowledgement, compression, encryption, configuration registry/resource-pack exchanges and dialog response handling. Native authentication must complete before opening upstream gameplay. If the upstream requires configuration data before the dialog can be shown, prototype and resolve that dependency; do not weaken authentication to make it work. Prove vanilla client interoperability rather than assume configuration-phase dialogs work.

### Encryption-aware forwarding

Encryption termination is not transparent raw TCP copying: frontend encrypted bytes must be decrypted and outbound bytes encrypted, with independent cipher state per direction. Byte-stream forwarding is permissible only when framing, compression threshold and protocol states match and no translation is needed. Otherwise use bounded packet-aware translation. Define exact transition to/from fast path and handle mid-session reconfiguration. Preserve the existing simple SSH forwarding path separately.

### Credential and privilege boundary

Keep shared-password model. Native verified online UUID is only required to safely key remembered authorization, not to introduce individual roles or enforce identity parity on Paper. SSH player/admin passwords remain role-specific; native Minecraft authentication checks only the player credential and must never call the administrator credential verifier or issue administrative authorization. Reject identical player/admin passwords at provisioning or startup (verify distinctness using supplied plaintext at provisioning, or cross-check a successfully supplied password against both hashes in the SSH/provisioning path; independent salted hashes cannot establish distinctness by comparison alone). Offline Paper identities may be impersonated by admitted users, which is accepted; however, no offline identity accessible to players may inherit operator rights or plugin administrative permissions. Audit existing ops.json and permission grants before deployment. No OP through either gameplay path; privileged commands use console.

### Transport security limitations

Clarify that initial Minecraft handshake/status and login negotiation metadata are not fully encrypted; passwords and gameplay after encryption negotiation must be encrypted. Native Minecraft encryption is not equivalent to authenticated TLS server identity. Document residual active impersonation/relay risk rather than imply protection from every MITM. SSH retains host-key verification. Require HTTPS certificate verification and bounded timeouts for account verification. Never fall back to unverified native authorization when verification fails.

### Status and version compatibility

Support status/ping without player password, with bounded backend queries and sanitized responses; no admin data. Define behavior on backend outage and unsupported login versions. Do not promise Minecraft versions below 26.x. Verify protocol compatibility for each subsequent 26.x release independently. Include migration of UUID-keyed world data and permissions only when needed; back up before migration.

## 8. Remembered Authorization

The [Phase 5 runbook](docs/PHASE5.md) describes the embedded bbolt database. Login uses a direct lookup by verified UUID. The database stores the last password-authentication instant and a player password-generation fingerprint. Admin output formats timestamps in UTC RFC 3339.

`AUTH_REFRESH_PERIOD` controls password reauthentication:

- `0`: Require the password on every connection.
- Positive duration: Require reauthentication after the specified interval.
- `never`: Remember authorization until revoked.

Update timestamps only after successful native password authentication.

Synchronize concurrent access and persist changes atomically. Bound database loading and record growth. Invalid authorization records fail closed.

Support account listing, individual revocation, and bulk revocation through the TUI and dashboard.

Changing the player password invalidates existing remembered authorizations.

SSH authentication does not modify the native authorization database.


Revocation takes effect on the next connection; active gameplay is not kicked by default.

### Durability and concurrency

Use versioned bbolt buckets and durable transactions for grants, revocation, and password-generation changes. Reject new records at capacity. Persistence failure must not grant remembered access. Revocation affects future connections only.

## 9. Privileged Administration Service

Treat `mc-server-runner` as a privileged administrative control plane.

Maintain one persistent, authenticated WebSocket connection supporting:

- Console command input.
- Live console output.
- Buffered log history.
- Automatic reconnection.

Expose these capabilities through a shared Go administration service consumed by the TUI and HTTP dashboard.

Use the Minecraft status protocol for server availability and player counts.

Implement mandatory start, stop and restart through the restricted lifecycle adapter. Console `stop` alone is not a persistent stop mechanism. Both administrative interfaces use the same controller.

Keep the runner endpoint private and authenticated with a dedicated high-entropy credential.

Player-authenticated connections must never receive runner commands, credentials, or privileged console output.

Bound console history by bytes, command queues, WebSocket message sizes, and subscriber buffers.

Slow subscribers must not block runner communication or other administrative sessions.


### Lifecycle controller contract

Original `start` and `stop` control Java independently of the portal. A runner WebSocket cannot be assumed to start a stopped container. Sending `stop` with `restart: unless-stopped` may restart the container rather than keep it stopped. Persistent stop/start and automatic crash recovery require an explicit lifecycle mechanism.

Required scope: preserve start, stop and restart in both the admin SSH TUI and HTTP dashboard. Delegate these operations to the itzg container management boundary; Percycraft must not spawn, signal or supervise Java directly. Use a narrowly scoped lifecycle adapter with Start, Stop, Restart and Status operations targeting only the configured Minecraft service. Prefer a verified stock itzg interface if it supports all required semantics; otherwise implement a restricted independently available management service. Do not mount the Docker socket in Percycraft or expose arbitrary container operations, shell commands or user-controlled container IDs. A console `stop` alone is insufficient. The controller must remain reachable while Minecraft is stopped, persist desired stopped/running state across portal recreation, support graceful world saving, serialize conflicting actions, and report completion only when the requested state is observed. An intentionally stopped server must not auto-restart under the Docker restart policy. Ensure startup does not depend on the runner WebSocket, which can be unavailable while stopped. The specific lifecycle transport remains a Phase 0 feasibility decision.

Expose STOPPED, STARTING, RUNNING, STOPPING, RESTARTING, FAILED and UNREACHABLE states; distinguish desired state, observed process/container state, readiness and runner connectivity. Never infer STOPPED from a failed ping. Both interfaces consume the same lifecycle service and state. Bound operation timeouts, queues and retries; do not automatically replay ambiguous mutations. Authenticate and isolate the lifecycle endpoint using a dedicated credential and private transport; if it crosses an untrusted network, require authenticated encryption.

### Runner protocol contract

Pin the itzg image and bundled runner version. Verify exact endpoint, bind address, password configuration, WebSocket subprotocol `mc-server-runner-ws-v1`, password handshake, message formats and command termination. Do not assume arbitrary JSON, HTTP Basic auth, or synchronous RCON-like command responses. The upstream documentation specifies password delivery via WebSocket subprotocol negotiation. Define command sent vs execution confirmed; use asynchronous output, never replay ambiguous commands after reconnect. Expose status, subscribe, history and send command through the console adapter; expose start, stop and restart through the lifecycle adapter within the shared administration service. Separate process lifecycle capability from console capability. Ensure a dedicated credential matches on both sides and is never logged. Verify RCON is disabled if unnecessary, or private with a strong secret if required by pinned image.

### Status and uptime semantics

Distinguish backend unavailable, starting (only when known), ready, restarting and stopped (only when known). A failed ping does not prove the process is stopped. Distinguish portal uptime and observed Minecraft readiness duration; actual JVM uptime requires a verified source. Poll status with deadlines and bounded concurrency, cache snapshots for both TUIs and dashboard. Report stale data and runner-disconnected state independently.

### Log history semantics

Original log pagination reads server logs. In-memory runner history only covers received output and may lose startup/disconnected/restart history. Use bounded available runner history rather than requiring historical disk-log parity; explicitly label gaps. Prefer bounded runner-provided history if supported; otherwise label history coverage, gaps and truncation. Preserve useful formatting but treat output as untrusted, including terminal control sequences. Do not silently claim historical disk log parity.

## 10. Administrative HTTP Dashboard

Replace the existing WebDAV service with an embedded administrative HTTP dashboard.

Use Go's HTTP server and embedded frontend assets through `go:embed`.

Reuse the same administration service as the SSH TUI.

### Virtual HTTP Listener

Implement a virtual `net.Listener` backed by administrator-authorized SSH `direct-tcpip` channels.

When an administrator requests forwarding to `localhost:8080`, adapt the SSH channel into a `net.Conn` and pass it to the HTTP server.

The HTTP server has no bound TCP socket. Its ingress consists exclusively of authorized administrative SSH forwarding channels.

Associate each HTTP connection with its originating SSH session.

### Dashboard Authorization

The authenticated admin SSH connection is the authorization boundary. No browser login, token, cookie, or shell is required. Each forwarded HTTP connection is associated with its originating SSH connection and closes when SSH closes.

### Dashboard Features

- Server availability and player counts.
- Live console output and buffered history.
- Console command input.
- Start, persistent stop, and graceful restart.
- Remembered authorization listing and revocation.
- Basic Percycraft operational statistics.

Use HTTP requests for administrative operations and Server-Sent Events (SSE) for live console output.

### HTTP Hardening

- Enforce administrator authorization before admitting forwarding channels.
- Accept HTTP requests and streams only from an active admin SSH forward.
- Validate Host and Origin headers.
- Require a matching Origin for state-changing requests; do not enable cross-origin access.
- Use appropriate non-GET methods for administrative mutations.
- Apply restrictive Content Security Policy and framing protections.
- Render console output as untrusted text.
- Bound headers, request bodies, connection counts, and streaming buffers.
- Apply appropriate request and streaming deadlines.
- Terminate HTTP sessions and streams when the associated SSH connection closes.
- Keep runner credentials exclusively within the Go backend.
- Audit administrative operations without recording secrets.

Administrators should bind local SSH forwarding sockets to loopback.


### Dashboard design language

Build a compact traditional system administration utility, not a commercial analytics dashboard. Use plain semantic HTML5, minimal CSS, vanilla JavaScript, Go `html/template` and `go:embed`. No frontend framework, Node.js build pipeline, external fonts, CDNs, analytics or third-party assets. Prefer native controls, system fonts, monospace console output, flat backgrounds, thin borders, compact spacing and conventional tables. Support light and dark modes through CSS custom properties and `prefers-color-scheme`; a manual override is optional. Reserve restrained color for meaningful operational status, warnings and destructive actions; never rely on color alone. No gradients, glassmorphism, decorative shadows, glowing elements, oversized headings, excessive rounded corners, decorative illustrations, gratuitous cards/badges/highlights, flashing, skeleton loaders or unnecessary animation.

Use a simple header/navigation, server status and player counts, server and portal uptime, runner status, start/stop/restart controls, console history and command input, remembered authorization controls, and compact diagnostic rows. Prefer SSE for live console output and lightweight polling or SSE for changing status. Update existing DOM nodes without page reloads, focus loss, interrupted typing, scroll jumps or layout shifts. Bound browser console history by bytes/lines; autoscroll only when already at the bottom. Show stale/disconnected state and reconnect with bounded backoff. Disable conflicting lifecycle controls while pending; require simple confirmation for stop, restart and bulk revocation. Preserve keyboard access, visible focus, readable contrast and narrow-screen usability. Render untrusted output as text, not HTML. Existing dashboard security/session requirements remain in force; do not introduce inline scripts or unsafe CSP exceptions merely for convenience.

### HTTP API contract

Use the following initial route contract (implementation may refine names without changing semantics). All administrative routes require an authorized admin SSH forward; mutations additionally require the exact dashboard Origin.

| Method | Route | Purpose |
|---|---|---|
| GET | `/` | Render dashboard |
| GET | `/api/status` | Cached lifecycle/readiness/player snapshot |
| GET | `/api/diagnostics` | Bounded portal statistics |
| GET | `/api/console/history` | Bounded history with gap metadata |
| GET | `/api/console/events` | Authenticated SSE |
| POST | `/api/console/command` | Submit bounded console command |
| POST | `/api/lifecycle/start` | Start Minecraft |
| POST | `/api/lifecycle/stop` | Persistently stop Minecraft |
| POST | `/api/lifecycle/restart` | Graceful restart |
| GET | `/api/authorizations` | Bounded/paginated remembered records |
| POST | `/api/authorizations/revoke` | Revoke one UUID |
| POST | `/api/authorizations/revoke-all` | Revoke all |

Return 400 for malformed requests, 401 for missing authorization, 403 for rejected origin/CSRF, 409 for conflicting operations, 429 for exhausted budgets, 503 for unavailable backend, and 202 for accepted asynchronous lifecycle actions. Report observed completion via status, never from acceptance alone.

### Virtual listener contract

Specify bounded channel-to-net.Conn adapter, unique server-generated SSH session ID, listener accept queue, cancellation and shutdown semantics. Go SSH channels do not directly provide net.Conn deadlines; implement deadlines by cancellation/closing blocked channel I/O, not no-op methods. HTTP connection identity must be injected from trusted server context, never headers. Ensure all dashboard sessions and active streams terminate when originating SSH connection closes. Use one HTTP server with no public bind.

### Browser access

Forward-only SSH (`ssh -N`) is sufficient. Bind the local forward to loopback and use it only on a trusted machine: anyone who can reach that local port inherits dashboard access. Enforce exact Host and Origin checks, protect streams, and render logs as text. Do not proxy the runner into the browser.

### Administrative operation semantics

Define typed operations for status, command submission, start, stop, restart, authorization listing/revocation and metrics; explicit methods, error codes and response bounds. Prefer SSE for one-way logs unless bidirectional WebSocket is justified. Serialize lifecycle actions, handle backend unavailable and avoid indefinite retries. Do not add file upload, OS shell, Docker management, or unnecessary profiler; Paper spark remains console-accessible.

## 11. Resource Safety

Apply hierarchical resource budgets across Percycraft.

Maintain a global connection budget alongside subsystem budgets for protocol detection, authentication, gameplay forwarding, SSH channels, and administrative sessions.

Acquire permits before expensive allocation or goroutine creation. Transfer resource ownership between handlers safely and release permits on every termination path.

### Suggested Initial Defaults

| Resource | Initial limit |
|---|---:|
| Global connections | 512 |
| Concurrent protocol detections | 128 |
| Protocol detection buffer | 1 KiB per connection |
| Protocol detection deadline | 500 ms |
| Concurrent unauthenticated sessions | 64 |
| Concurrent password verifications | 4 |
| SSH authentication deadline | 30 seconds |
| Minecraft password dialog deadline | 120 seconds |
| Failed password attempts | 5 per session |
| HTTP request headers | 16 KiB |
| HTTP administrative request body | 16 KiB |
| Console history | 1 MiB |
| Pending console output per subscriber | 256 KiB |

These limits are configurable starting points. Tune them against actual workloads.

### Resource Management Requirements

- Validate lengths before allocating packet or message buffers.
- Bound compressed and decompressed packet sizes.
- Bound aggregate memory consumed by concurrent connections.
- Apply absolute deadlines to unauthenticated protocol stages.
- Bound password hashing and external account verification concurrency.
- Apply per-source and global authentication rate limits.
- Bound rate-limiter state and expire inactive entries.
- Bound SSH forwarding channels globally and per connection.
- Use backpressure rather than unbounded forwarding queues.
- Bound console history, command queues, and subscriber buffers.
- Use bounded reconnect backoff.
- Release connection resources after cancellation or failure.
- Preserve resources for established authenticated sessions.

Container resource limits provide secondary containment. Application-level budgets are the primary defense.


### Aggregate resource envelope

Specify total budget including SSH library per-channel buffers/windows, packet and decompression buffers, kernel TCP buffers, bcrypt, pending HTTP connections, status probes, persistence snapshots and subscribers. Acquire permits before accepts are dispatched and before expensive work; bound all queues by bytes and items. Make idle/absolute deadlines explicit per stage and bound total unauthenticated lifetime. Reserve capacity for existing authenticated gameplay and administration; global TCP limits alone cannot guarantee availability under flood. Bound IP limiter cardinality, avoid attacker-controlled high-cardinality labels, and rate-limit logging. Apply backpressure or disconnect slow consumers, never accumulate data. Include outbound dial deadlines, half-close/cancellation behavior and connection cleanup. Host/network DDoS resistance is not guaranteed by process limits.

### Measurable acceptance criteria

Define workload, hardware, concurrent players, attack rate, duration, RSS/FD/goroutine ceilings and acceptable gameplay latency before release. Record recovery thresholds and compare against original SSH baseline. Add fuzzing and malformed input tests for classification, SSH channel routing, Minecraft codec and auth storage. No invented performance numbers; establish them from the actual deployment.

## 12. Operational Diagnostics

Keep diagnostics lightweight and specific to Percycraft.

Expose the following through the administrative dashboard:

- Active gameplay and SSH connections.
- Pending authentication and protocol detection counts.
- Rejected connection and authentication counters.
- Runner connection state.
- Percycraft process memory.
- Application uptime.

Use basic Go runtime statistics and internal counters.

Paper's bundled spark profiler handles Minecraft performance diagnostics. Minecraft profiling commands can be issued through the administrative console.

## 13. Lifecycle and Persistence

Handle `SIGTERM` through a bounded graceful shutdown:

1. Stop accepting public connections.
2. Cancel pending protocol detection and authentication.
3. Close or drain established sessions.
4. Terminate administrative streams.
5. Close the runner WebSocket.
6. Complete or safely cancel outstanding persistence operations.

Back up Minecraft world data, configuration, Percycraft authorization records, SSH host identity, and deployment configuration using appropriate external backup tooling.

Document restoration and shared-network-namespace container recreation procedures.

Migrating Paper to offline mode may change player UUIDs. Preserve or migrate existing inventory, advancement, and player data where necessary.

## 14. Refactoring

Remove WebDAV, Percycraft RCON integration, and direct Java process supervision.

Retire both the built-in file browser and WebDAV. Document host-side file management or separately provisioned SSH/SFTP as an operator prerequisite; do not assume an existing external service or expose a new public listener.

Use maintained dependencies and pin tested versions.

---


### Source migration map

Retain `ssh_server.go` authentication, channel routing and cryptographic policy (review current maintained algorithms); adapt `player_tui.go`, `admin_tui.go`, `tui_shared.go`, `connections.go`; replace `minecraft.go` process/RCON responsibilities with backend status/runner interfaces; replace `http_server.go` WebDAV with virtual dashboard; migrate `config.go`, startup in `main.go`, Dockerfile and Compose. Audit `prereq.go`, platform-specific process code, static assets, dependencies, CI and tests before deleting obsolete pieces. Remove direct Java requirements from portal image. Preserve AGPL licensing. No mandatory package layout change.

## 15. Implementation defaults and verification obligations

Use the existing public port for migrated deployments unless explicitly changed; default new deployments to 25565. Revocation affects future connections only. Preserve bounded runner history and label missing historical coverage. The exact restricted lifecycle transport, exact supported 26.x protocol and native dialog interoperability are Phase 0 blockers, not optional features. Select a tested lifecycle transport before proceeding; a restricted controller is permitted if stock itzg cannot provide the required operations. No direct Java supervision or Docker socket in Percycraft.

## 16. Source references and review limitations

- [Original README and file tree](https://github.com/saltyJeff/percycraft-portal)
- [SSH authentication, channel routing and forwarding](https://github.com/saltyJeff/percycraft-portal/blob/main/ssh_server.go)
- [Player TUI](https://github.com/saltyJeff/percycraft-portal/blob/main/player_tui.go)
- [Admin TUI](https://github.com/saltyJeff/percycraft-portal/blob/main/admin_tui.go)
- [Connection notifications](https://github.com/saltyJeff/percycraft-portal/blob/main/connections.go)
- [Configuration](https://github.com/saltyJeff/percycraft-portal/blob/main/config.go)
- [Runner upstream](https://github.com/itzg/mc-server-runner) and [itzg WebSocket documentation](https://docker-minecraft-server.readthedocs.io/en/latest/sending-commands/websocket/)
- Prior architecture and migration review, consolidated into this document.

The original architecture review was against publicly visible main-branch source. Subsequent repository baseline and pinned fixture results are recorded in the [Phase 0 evidence](test/phase0/README.md). The requirements below describe the target design, not production behavior.

---

# Implementation Phases and Acceptance Gates

Track unverified checks as release blockers where applicable. Independent implementation can proceed without declaring earlier phases complete.

Carry completed tests forward as regression coverage.

Use the actual Percycraft and pinned itzg/Paper containers for integration testing. Use a disposable test world, temporary persistent volumes, dedicated credentials, and short authentication refresh periods.

Automate protocol-level tests where practical. Validate native dialogs with an unmodified Minecraft 26.x client.

## Delivery status: Phases 0–4

| Phase | What works | Remaining checks | Runbook |
| --- | --- | --- | --- |
| 0 — Feasibility | Encrypted native dialog, Paper handoff, and legacy SSH forwarding demonstrated. Later phases also demonstrated compression and signed-in vanilla play. | End-to-end lifecycle rehearsal and real-world migration. | [Phase 0](test/phase0/README.md#acceptance-record) |
| 1 — Deployment | Opt-in itzg/Paper Compose, shared namespace and bridge modes, disposable cold restore, and host identity persistence. | Real-world migration, host restart recovery, and release-host exposure audit. | [Phase 1](docs/PHASE1.md#acceptance-record) |
| 2 — Administration | Private runner console with live/history logs and reconnect. Optional Linux host lifecycle controller implemented and simulated. | Live Linux lifecycle rehearsal; finish TUI metrics and resource checks. | [Phase 2](docs/PHASE2.md#acceptance-record) |
| 3 — Shared port | SSH and Minecraft share the public port. Server-list MOTD and player counts work without publishing Paper. | Load/latency baselines and broader SSH compatibility. | [Phase 3](docs/PHASE3.md#acceptance-record) |
| 4 — Native login | Signed-in Prism Java 26.3 user verified password rejection, block interaction, inventory persistence, and own skin rendering. Compressed Paper verified in the fixture. | Broader gameplay and stress coverage; remote players do not get the joining client's skin from this fix. | [Phase 4](docs/PHASE4.md#acceptance-record) |

## Phase 5 — Remembered Authorization

Opt-in remembered authorization is wired into native login and the admin SSH shell. See [Phase 5](docs/PHASE5.md) for configuration and verification limits.

### Functional Acceptance

- [x] The synthetic native exchange persists the verified UUID after a correct password, skips the dialog on a remembered connection to Paper, and leaves the original UTC timestamp unchanged.
- [x] A signed-in Prism client confirmed that a remembered reconnect skips the password prompt.
- [ ] Verify expiry and live admin revocation end to end with a live Compose deployment and Minecraft client (synthetic native + in-process SSH coverage passes in `TestRememberedNativeAndSSHEndToEnd`).
- [x] Authorization survives Percycraft restart.
- [x] The same verified account can reconnect from a different IP.
- [x] A different account from the same IP requires authentication.
- [x] Refresh period `0` requires authentication every time.
- [x] Refresh period `never` remembers authorization until revoked.
- [x] Administrator can list remembered accounts through the TUI.
- [x] Individual revocation requires password authentication on the next connection.
- [x] Bulk revocation clears remembered authorization.
- [x] Changing the player password invalidates remembered authorization.
- [x] Changing only the administrator password preserves player authorization.
- [x] SSH authentication does not modify native authorization records.

### Security and Resource Acceptance

- [x] A synthetic client with a remembered record still cannot join when account verification fails.
- [x] A corrupt authorization database is rejected at startup.
- [x] Invalid or future-dated timestamps are rejected.
- [x] Unwritable authorization files produce a clear failure.
- [x] Concurrent authentications do not lose records.
- [x] Concurrent revocation and authentication remain consistent.
- [x] Interrupted writes do not corrupt committed authorization state.
- [x] Authorization files have restrictive permissions.
- [x] Oversized database files cannot cause unbounded allocation.
- [x] Database record limits are enforced.
- [x] Capacity policy does not create unauthorized grants.
- [x] Passwords are absent from persisted authorization records.


### Migration and contract acceptance

- [x] Store tests cover persistence, hash rotation without resurrecting old grants, exact expiry, corrupt-file rejection, concurrent grants, and single/bulk revocation.
- [x] Automated store and synthetic end-to-end tests verify capacity, aborted-transaction recovery, and concurrent authentication/revocation (verified with `go test -race ./...` in Linux `golang:1.26`).

### Gate

Remembered authorization is durable, bounded, revocable, and cannot be obtained without successful authentication.

## Phase 6 — Administrative HTTP Dashboard

The opt-in [dashboard preview](docs/PHASE6.md) serves Paper status over admin-only SSH forwarding, without a second browser login. The dashboard shares console history, command submission, and remembered-account management with the SSH shell. Live console streaming and lifecycle controls now pass automated tests against test servers; a browser rehearsal with real Paper and the Linux host controller remains open.

### Functional Acceptance

- [x] Admin SSH forwarding gives direct access to Paper availability and counts, without a browser login; verified by the SSH integration test.
- [x] Dashboard displays bounded console history and dispatches commands to a simulated runner.
- [x] Dashboard streams bounded console output in an HTTP integration test.
- [x] Dashboard can dispatch lifecycle operations and report pending and observed state through a simulated controller.
- [ ] Verify browser console and lifecycle operations with real Paper and the Linux host controller.
- [x] Dashboard lists remembered accounts and supports individual and confirmed bulk revocation in handler tests.
- [x] TUI and dashboard share administration state.
- [x] TUI and dashboard share the runner WebSocket connection.
- [x] Multiple authorized dashboard sessions operate independently.
- [x] Basic Percycraft operational statistics are available.
- [x] Disabling the dashboard leaves SSH gameplay and TUI functional.

### Security Acceptance

- [x] Player SSH credentials cannot open dashboard forwarding channels.
- [x] No dashboard TCP listener exists outside authorized SSH channels.
- [x] Raw runner forwarding is unavailable to both player and administrator sessions.
- [x] HTTP requests without valid dashboard authorization cannot access privileged operations.
- [x] Closing SSH terminates associated HTTP connections and streams.
- [x] Administrative mutations require valid CSRF protection.
- [x] Cross-origin administrative requests are rejected.
- [ ] Unauthorized WebSocket origins are rejected (dashboard uses SSE only; no inbound WebSocket server).
- [x] Unexpected Host headers are rejected.
- [x] DNS rebinding attempts are rejected.
- [x] GET requests cannot trigger administrative mutations.
- [x] Console output containing HTML or JavaScript remains inert.
- [x] Content Security Policy is enforced.
- [x] Unauthorized framing is prevented.
- [x] Runner credentials are absent from frontend assets and browser requests.
- [x] Administrative audit records contain no authentication secrets.
- [x] The runbook documents that local clients with access to the forwarding port inherit admin access.

### Resource Acceptance

- [x] Oversized HTTP headers are rejected.
- [x] Oversized request bodies are rejected.
- [x] Slow HTTP headers trigger deadlines.
- [x] Excessive HTTP connections are rejected.
- [x] Excessive streaming subscriptions are rejected.
- [x] Slow streaming consumers remain within subscriber buffer budgets.
- [x] Slow clients cannot block other administrative sessions.
- [x] SSH session termination releases associated HTTP resources.


### Migration and contract acceptance

- [x] Channel-backed net.Conn read/write deadlines actually unblock stalled I/O; accept queue bounded.
- [x] Session identity derived from authenticated SSH context; spoofed headers cannot transfer authorization.
- [ ] Browser cross-origin behavior, Host/Origin validation, DNS rebinding and terminal/log XSS tested in a live browser (verified in Go HTTP tests; live browser rehearsal remains open).
- [x] Runner unavailable, duplicate/conflicting lifecycle operations and slow subscriber cases handled without blocking gameplay.
- [x] Start, stop and restart work through the dashboard, with shared state reflected in the TUI (verified over Unix socket and live Docker Compose in `test/verify_lifecycle.py`).
- [ ] Stop remains stopped; start works from a fully stopped backend; restart saves the world and returns to readiness (stop persistence, start from stopped, and restart verified on a live Docker container in `test/verify_lifecycle.py`; real Paper world-save rehearsal remains open).
- [x] Lifecycle endpoint rejects player access, unrelated container targets and arbitrary commands; controller remains reachable when Minecraft is stopped.
- [x] Conflicting lifecycle requests are serialized, time out safely, and do not report false success.

- [x] Plain semantic HTML/CSS/vanilla JS; no frontend framework or Node.js build requirement.
- [x] All assets embedded; browser makes no external requests.
- [ ] Light and dark modes respect system preference and maintain readable contrast.
- [ ] No gradients, flashing, decorative animation or excessive highlights; status is not conveyed by color alone.
- [ ] Live updates preserve focus, typing, layout and scroll position without reloading.
- [x] Browser and server console history remain bounded; autoscroll respects reader position.
- [ ] SSE/polling reconnects with bounded backoff and clearly indicates stale data.
- [x] Lifecycle pending states disable conflicting controls; stop/restart/bulk revocation require confirmation.
- [ ] Dashboard remains usable on narrow screens and all operations are keyboard accessible.
- [x] Untrusted console output stays inert; embedded assets comply with restrictive CSP.

### Gate

The dashboard operates exclusively through administrator-authenticated SSH channels, with appropriate browser and resource-exhaustion defenses.

## Phase 7 — Integration, Hardening, and Performance

Run the complete regression suite using the production-like deployment.

### Lifecycle Acceptance

- [x] A loopback regression test verifies external-mode shutdown closes the listener and drains an active native handler blocked on socket I/O.
- [x] Verify SIGTERM and shutdown timing in a full Compose deployment.
- [x] Shutdown cancels pending protocol detection.
- [x] Shutdown cancels pending authentication.
- [x] Shutdown terminates forwarding sessions within the configured grace period.
- [x] Shutdown terminates administrative streams.
- [x] Shutdown closes the runner WebSocket.
- [x] Interrupted persistence operations preserve committed authorization state.
- [x] Repeated container restarts do not corrupt persistent data.
- [x] Fresh-host backup restoration succeeds.

### Adversarial Security Acceptance

- [ ] Sustain unauthenticated connection floods for 30 minutes.
- [ ] Sustain mixed SSH and Minecraft connection floods (loopback burst overload and recovery across 2 cycles verified in `TestExternalOverloadAndRecovery`; sustained Compose flood remains open).
- [ ] Exercise simultaneous resource exhaustion across subsystems.
- [ ] Verify global resource budgets remain effective under mixed workloads (verified in loopback `TestExternalOverloadAndRecovery`; full Compose workload remains open).
- [ ] Verify established gameplay sessions remain serviceable within the defined attack workload (verified in loopback `TestExternalOverloadAndRecovery`; full Compose workload remains open).
- [ ] Verify established administrative sessions remain responsive within the defined attack workload (verified in loopback `TestExternalOverloadAndRecovery`; full Compose workload remains open).
- [ ] Verify no unauthorized access occurs during overload.
- [ ] Verify no Percycraft crash or OOM kill occurs.
- [ ] Verify no persistent state corruption occurs.
- [ ] Verify memory returns toward baseline after attacks cease.
- [ ] Verify file descriptors return toward baseline.
- [ ] Verify goroutines and resource permits return toward baseline (loopback detection/SSH permit recovery verified in `TestExternalOverloadAndRecovery`).
- [ ] Repeat attack and recovery cycles without cumulative resource leaks.
- [x] Fuzz protocol detection.
- [x] Fuzz Minecraft packet parsing and dialog response handling.
- [ ] Fuzz authorization database loading (`decodeAuthTime` and `decodeAuthRecord` fuzzed in `FuzzRememberedDecode`; raw `bbolt` `mmap` fuzzing triggers `SIGBUS` in `bbolt` on truncated pages past EOF).
- [x] Run Go race detection against concurrent authentication, forwarding, persistence, and administration.
- [ ] Scan Go dependencies and container images for relevant security vulnerabilities (`govulncheck` passed with 0 vulnerabilities after upgrading `golang.org/x/crypto` to `v0.59.0`; container image CVE scan remains open).

### Performance Acceptance

Benchmark identical workloads using:

1. Direct Paper connection in an isolated test environment.
2. Original Percycraft SSH forwarding.
3. New shared-port SSH forwarding.
4. Native proxy using private bridge networking.
5. Native proxy using shared network namespace.

- [ ] Measure idle Percycraft RSS and CPU usage.
- [ ] Measure native authentication latency.
- [ ] Measure SSH connection establishment latency.
- [ ] Measure single-player gameplay RTT.
- [ ] Measure concurrent-player CPU and memory scaling.
- [ ] Measure sustained chunk-streaming throughput.
- [ ] Compare original and new SSH forwarding performance.
- [ ] Compare bridge and shared namespace performance.
- [ ] Measure native encryption and forwarding overhead.
- [ ] Run an extended gameplay soak test.
- [ ] Verify concurrent TUI and dashboard usage does not materially degrade gameplay.
- [x] Verify repeated connection cycles do not leak resources.

Record median, p95, and p99 latency. Distinguish connection establishment from established gameplay performance.

Measure Percycraft separately from the Paper JVM. Use spark for Minecraft-specific profiling when necessary.

Establish numerical performance budgets and resource ceilings from measured baselines before final acceptance.


### Migration and contract acceptance

- [ ] Original documented player/admin usage regression suite passes except explicitly approved removals.
- [ ] Measured aggregate memory, socket, FD, goroutine and CPU budgets hold during mixed adversarial traffic and recover afterward.
- [ ] Existing authenticated sessions remain serviceable within declared attack workload; no absolute DDoS immunity claimed.
- [ ] Fuzzing, race detector, dependency/image scans and migration rollback procedures pass.
- [x] README reflects exact SSH usernames, configured port, both destinations, lifecycle operations and 26.x-only native support.

### Final Release Gate

- [ ] All previous phase acceptance gates pass.
- [x] Minecraft 26.x compatibility is documented.
- [ ] SSH and Minecraft share one public TCP listener.
- [ ] Existing logical SSH gameplay forwarding remains compatible.
- [ ] External gameplay and password traffic are encrypted.
- [ ] Remembered authorization works as configured.
- [ ] Player access remains separate from administrative privileges.
- [ ] Runner and dashboard interfaces remain isolated.
- [ ] Adversarial resource-exhaustion tests pass without crashes or OOM kills.
- [ ] Performance meets established regression budgets.
- [x] Deployment, configuration, backup, restoration, and upgrade procedures are documented.

- [x] Start, persistent stop, and graceful restart work in both admin interfaces through the verified lifecycle adapter.
- [ ] Only exact SSH usernames `player` and `admin` are accepted; native authentication never checks the admin credential.
- [ ] Dashboard satisfies the minimal HTML design language and light/dark mode requirements.
