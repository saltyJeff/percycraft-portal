# Phase 4 native login preview

Add `-f compose.native.yaml` after `-f compose.external.yaml` to enable native Minecraft login on the public listener. SSH and server-list status remain available on the same port. The gateway currently implements Java 26.3's protocol 777, tested with a synthetic client and Paper build 263. Other 26.x releases are not assumed compatible; the gateway checks the wire protocol and reports the actual protocol numbers on a mismatch.

Use your signed-in vanilla client to join the public address. The gateway verifies the account with Mojang, then asks for the existing player password over the encrypted connection. The dialog input is visible on screen and accepts 1–72 printable ASCII bytes. Submit once or disconnect to cancel. Keep the player password distinct from the admin password. Password verification does not use the admin hash, and remembered authorization is not enabled.

Keep Paper private and in offline mode. The gateway presents the offline UUID that Paper expects; verify existing inventories and permissions on a copy before migration. Do not grant operator privileges or equivalent plugin permissions to gameplay identities reachable through this deployment. Backend login plugins, resource packs, dimension changes, and live configuration reentry have not been validated. Paper may use its normal compression setting; the gateway translates the backend's framing while keeping native client traffic encrypted.

## Verify on Linux or Windows

With Python 3, Go and a local Docker Engine with Compose, set `MINECRAFT_EULA=TRUE` only if you accept the Minecraft EULA, then run `python test/verify_native.py`. The fixture uses Python's standard-library `unittest`, publishes the portal only on loopback, and creates and removes disposable volumes. It verifies public MOTD/counts, a protocol mismatch, and encrypted dialog handoff to compressed Paper through receipt of a chunk. The synthetic account verifier in the test does not exercise Mojang or replace the signed-in vanilla acceptance check.
