# Phase 3 shared-port runbook

External mode serves SSH, Minecraft status, and (with `compose.native.yaml`) native login on the same listener. The legacy launch path remains SSH-only. Gameplay forwarding still targets the logical SSH destination `localhost:25565` and resolves to the private Paper backend.

Run `go test ./...` for detector, replay, status and protocol checks. The disposable [Compose runbook](PHASE1.md) exercises SSH forwarding. The [native runbook](PHASE4.md) exercises status and login routing. Cross-platform OpenSSH coverage, burst tests, and performance baselines are not complete.

## Acceptance record

### Functional Acceptance

- [ ] SSH connections reach the SSH handler.
- [ ] Minecraft connections reach the Minecraft handler.
- [x] External mode answers Minecraft server-list status and latency pings with Paper's MOTD and player counts, without player samples.
- [ ] SSH and Minecraft operate simultaneously on one port.
- [ ] SSH clients waiting for the server banner connect successfully.
- [ ] Fragmented SSH identification strings are handled correctly.
- [ ] Fragmented Minecraft handshakes are handled correctly.
- [ ] Buffered handshake bytes reach downstream handlers intact.
- [ ] Additional packets arriving with the handshake are preserved correctly.
- [ ] Detection deadlines do not interrupt established sessions.
- [ ] Existing player and administrator SSH passwords work.
- [ ] Incorrect SSH passwords are rejected.
- [ ] Existing logical destination `localhost:25565` remains functional.
- [ ] Gameplay forwarding resolves directly to the private backend.
- [ ] Gameplay forwarding works using different client-side local ports.
- [ ] Windows and macOS OpenSSH clients remain compatible.
- [ ] SSH host identity survives Percycraft restart.
- [ ] Backend endpoint changes do not affect logical forwarding destinations.

### Security and Resource Acceptance

- [ ] Protocol detection uses fixed-capacity buffers.
- [ ] Continuous invalid byte streams cannot grow detection buffers.
- [ ] Oversized declared Minecraft handshake lengths are rejected before allocation.
- [ ] Overflowing and unterminated VarInts are rejected.
- [ ] Slow handshakes cannot extend absolute detection deadlines.
- [ ] Idle connections are eventually terminated.
- [ ] Concurrent pending detection limits are enforced.
- [ ] Floods of fragmented handshakes remain within aggregate memory budgets.
- [ ] Valid handshakes followed by large bursts do not cause unbounded pre-buffering.
- [ ] Rejected connections release sockets, permits, and goroutines.
- [ ] Resource ownership transfers safely between protocol handlers.
- [ ] Malformed or ambiguous protocol prefixes cannot bypass authentication.
- [ ] Global connection limits remain effective across both protocols.
- [ ] SSH authentication deadlines are enforced.
- [ ] Password verification concurrency remains bounded under load.
- [ ] SSH forwarding channel limits are enforced.
- [ ] Player credentials cannot open the administrative TUI.
- [ ] Unauthorized forwarding destinations are rejected.
- [ ] Recursive forwarding into the public listener is prevented.
- [ ] Stalled gameplay readers cannot cause unbounded buffering.

### Performance Acceptance

- [ ] Record original SSH forwarding throughput, latency, and CPU baseline.
- [ ] Measure shared-port SSH connection establishment overhead.
- [ ] Verify established SSH sessions introduce no additional TCP hop.
- [ ] Verify protocol detection introduces no ongoing gameplay processing.


### Migration and contract acceptance

- [ ] Only exact `player` and `admin` usernames accepted with matching password; unknown names and cross-role passwords rejected (assuming distinct configured passwords).
- [ ] Both loopback aliases accepted for permitted logical destinations; all others rejected without DNS lookup.
- [ ] Forwarding-only `ssh -N`, both TUIs, keepalive, simultaneous channels and forward notifications operate.
- [ ] Remote forwarding, arbitrary shell execution, agent/X11, unsupported subsystems and unauthorized destinations denied.
- [ ] SSH silent-client fallback and malformed/partial prefix behavior pass tests; replay bytes exactly once.
- [ ] Detection, handshake, channel and global limits hold under burst and slow-reader load; cleanup returns permits.

### Gate

Both protocols operate through one public listener while preserving SSH compatibility and resisting unauthenticated resource exhaustion.
