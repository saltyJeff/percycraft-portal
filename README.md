# percycraft-portal
Percycraft Portal is an all in one solution for Minecraft server hosting.

## Architecture
```mermaid
graph TD;
    mcclient["Minecraft Client"]
    mcclient <--connects via -L proxy--> ssh_proxy
        subgraph ssh [SSH Server]
            ssh_proxy["SSH Proxy"]
            http["HTTP API"]
            jar["Server JAR"]
            plugin["Auth Plugin"]
            ssh_proxy --TUI to manage jar-->jar
            ssh_proxy --provides tunnel info -->http
            jar --loads plugin --> plugin
            plugin --queries active tunnels--> http
    end
```

This repo provides the SSH Proxy and plugin.

## Admin Flow
Admins can start the SSH server with a provided admin user/password. Once they login, they have access to a full-power terminal UI that can do the following:
- `connected`: List all connected users, their ports, and connection time.
- `users`: List all registered users, whether they're currently connected, the IP they enrolled from, and whether they've set an SSH key.
- `kick <user>`: Terminate the SSH connection for the specified user and delete their enrollment.
- `ban <user>`: Kicks the user, and bans their enrollment IP from further enrollments.
- `unban <user>`: Unbans the specified user and their associated IP.
- `stop`: Stop the Minecraft server.
- `start`: Start the Minecraft server.
- `restart`: Restart the Minecraft server.
- `console`: Connect to the Minecraft server's console via RCON.
- `logs`: Paginate (less-style) the server's logs.

## Client Usage Flow
Provide an "enrollment" password to users. They will SSH using enrollment as username and enrollment password as password.

They will then be able to create a new user with a password.

After this, they can SSH using their new username and password, and will be allowed to proxy the server's port to their local machines.

Clients are provided with a minimal terminal UI through the SSH window that can do the following:
- `connected`: does the same as the admin version
- `add_key`: Add an SSH key for passwordless login

## Offline mode
MC servers will be executed in offline mode. If the player connects with an authentic username, they will connect as normal. If not, the server will check if they have authenticated their username via SSH first.

## HTTP API

The portal exposes a small HTTP server on port **8080** (localhost-only) for the Minecraft plugin to consume, as well as providing a WebDAV interface.

### `GET /minecraft-tunnels`

Returns a JSON object mapping SSH usernames to the local port of their active Minecraft tunnel.  
A username only appears in the response while a port-forward to port **25565** is live.

**Response** `200 OK`, `Content-Type: application/json`

```json
{
  "alice": 54321,
  "bob":   54890
}
```

- Key: SSH username
- Value: ephemeral local port on the server side of the TCP tunnel (non-zero)

The plugin uses this to decide whether to allow or deny a player's connection: if the player's username is present, they have an authenticated SSH tunnel active.

### `ANY /webdav/*`

Provides a WebDAV interface that serves only the folder passed as the `--server-path` CLI argument. This allows for remote management of the Minecraft server's files via WebDAV clients.