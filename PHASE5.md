# Phase 5 remembered native authorization

With the [native login override](PHASE4.md), set `AUTH_REFRESH_PERIOD` in the Compose environment: `0` (default) always asks for the password, `30d` remembers it for 30 days from the last password submission, and `never` remembers until revocation or a player hash change. Other durations of at least one second, such as `12h`, also work. Every connection still needs fresh Mojang account verification. A reconnect without a password does not extend the expiry, and neither SSH login nor a change of IP changes the record.

`/data/authorization.db` in `portal-data` is an embedded bbolt database. The account bucket uses raw 16-byte verified UUIDs as keys; login performs one indexed lookup. Values store the UTC authentication time in whole Unix seconds, a stable numeric ID for the grant, and the last verified username. Existing grants receive IDs on upgrade and their timestamps are rounded down to whole seconds, so they may expire up to a second earlier. Their usernames fill in on the next verified login. A separate metadata bucket stores a SHA-256 fingerprint of the configured player bcrypt hash, not the password or the hash itself. Changing the player hash clears old grants transactionally, even if it was only re-salted. The unused JSON prototype was never enabled and is not imported.

In the admin SSH shell:

- `auth-list` prints every stored record in numeric ID order, with username, UUID, and last password login (UTC).
- `auth-revoke <id>` deletes one record by numeric ID or UUID; `auth-revoke-all confirm` clears all. Neither disconnects an existing session.

There is a 2,048-record cap, including expired records. At capacity, or if a write fails, the correct password still authorizes that connection but no new grant is stored. Use admin revocation to reclaim capacity. The database has a single process owner; back up its volume with the portal stopped. A database that cannot be opened is a startup error; invalid records and future timestamps never authorize a reconnect. Restoring an old backup can restore grants, so revoke them after a rollback if necessary.

Run `go test ./...` and the Python `test/verify_native.py` Compose fixture. The synthetic integration verifies the remembered path reaches compressed Paper without prompting and does not renew the timestamp. The signed-in Prism client confirmed that reconnecting skipped the password prompt. Live SSH admin revocation and vanilla expiry rehearsals remain open.
