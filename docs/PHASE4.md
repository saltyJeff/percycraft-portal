# Phase 4 native login preview

Add `-f compose.native.yaml` after `-f compose.external.yaml` to enable native Minecraft login on the public listener. SSH and server-list status remain available on the same port. The gateway currently implements Java 26.3's protocol 777, tested with a synthetic client and Paper build 263. Other 26.x releases are not assumed compatible; the gateway checks the wire protocol and reports the actual protocol numbers on a mismatch.

Use your signed-in vanilla client to join the public address. The gateway verifies the account with Mojang, then asks for the existing player password over the encrypted connection. The dialog input is visible on screen and accepts 1–72 printable ASCII bytes. Submit once or disconnect to cancel. Keep the player password distinct from the admin password. Password verification does not use the admin hash, and remembered authorization is not enabled.

Keep Paper private and in offline mode. The gateway keeps the offline UUID that Paper expects and sends Mojang's signed skin property to the joining native client. This does not change what other players see or alter Paper's stored profile. Verify existing inventories and permissions on a copy before migration. Do not grant operator privileges or equivalent plugin permissions to gameplay identities reachable through this deployment. Backend login plugins, resource packs, dimension changes, and live configuration reentry have not been validated. Paper may use its normal compression setting; the gateway translates the backend's framing while keeping native client traffic encrypted.

## Verify on Linux or Windows

With Python 3, Go and a local Docker Engine with Compose, set `MINECRAFT_EULA=TRUE` only if you accept the Minecraft EULA, then run `python test/verify_native.py`. The fixture uses Python's standard-library `unittest`, publishes the portal only on loopback, and creates and removes disposable volumes. It verifies public MOTD/counts, a protocol mismatch, and encrypted dialog handoff to compressed Paper through receipt of a chunk. The synthetic account verifier in the test does not exercise Mojang. A separate manual check with a signed-in Prism vanilla client confirmed login, wrong-password rejection, breaking a block, and retaining it in inventory after reconnect. The initial manual check found a skin mismatch. A later fixture verified delivery of the texture property, and the signed-in Prism player confirmed that their online skin rendered after the fix.

## Acceptance record

### Functional Acceptance

- [x] A signed-in Prism vanilla client connected with Java 26.3.
- [x] The signed-in vanilla client received the password dialog.
- [x] The correct player password granted access.
- [x] An incorrect password denied access.
- [ ] Administrator password does not grant native player authentication.
- [ ] Cancelling the dialog denies access.
- [ ] Successful authentication establishes an upstream Paper session.
- [ ] Minecraft server-list status information is accurate.
- [ ] Players can move, chat, and interact with blocks.
- [ ] Chunk loading and unloading operate correctly.
- [x] Signed-in vanilla client disconnected and rejoined with its inventory intact.
- [ ] Native and SSH players can play simultaneously.
- [ ] Respawning and changing dimensions work.
- [ ] Resource pack negotiation works where configured.
- [x] Synthetic native login reached play and received a chunk with Paper compression enabled.
- [ ] Configuration-state reentry works.
- [ ] Backend restart disconnects clients cleanly.
- [x] The Compose fixture verified that a protocol mismatch reports the client and server protocol numbers.
- [ ] Expected Paper plugin compatibility is documented.
- [x] Visible input and accepted password characters are documented in this runbook.

### Security and Resource Acceptance

- [ ] Password submission occurs over encrypted Minecraft transport.
- [ ] External native gameplay traffic remains encrypted.
- [ ] Password submissions are absent from logs.
- [ ] Unauthorized native clients cannot establish upstream gameplay sessions.
- [ ] Forged account identities cannot establish remembered authorization.
- [ ] Replayed dialog responses cannot bypass authentication.
- [ ] Premature gameplay packets cannot bypass authentication.
- [ ] Malformed Minecraft packets are safely rejected.
- [ ] Oversized packet lengths cannot trigger excessive allocation.
- [ ] Compressed packets cannot cause excessive decompression allocations.
- [ ] Authentication deadlines terminate abandoned dialogs.
- [ ] Failed password attempts trigger rate limiting.
- [ ] Password hashing concurrency remains bounded.
- [ ] External account verification requests have deadlines.
- [ ] External account verification concurrency remains bounded.
- [ ] Authentication service outages fail closed.
- [ ] Rate-limiter state remains bounded across many source addresses.
- [ ] Stalled clients cannot cause unbounded forwarding buffers.
- [ ] Disconnecting during any authentication stage releases resources.
- [ ] Player identities have no Minecraft operator privileges.


### Migration and contract acceptance

- [ ] Password and post-negotiation gameplay encrypted; initial unencrypted protocol metadata documented.
- [ ] Verified UUID cannot be forged; account service failure never bypasses password/remembered authorization.
- [ ] Native admin password rejected; native handler never invokes administrator credential verification or creates an admin session; no native or SSH gameplay identity has OP or equivalent plugin privilege.
- [ ] Reconfiguration, resource packs, compression and frontend/backend cipher transitions exercised.

- [x] The joining player confirmed their online skin renders in Prism after the fix.

### Gate

Native authentication works with supported Minecraft 26.x clients, external traffic is encrypted, and untrusted protocol processing remains bounded.
