# percycraft-portal
Percycraft Portal is an all in one solution for Minecraft server hosting.

## Architecture
```mermaid
graph TD;
    mcclient["Minecraft Client"]
    mcclient <--connects via -L proxy--> ssh_proxy
        subgraph ssh [SSH Server]
            ssh_proxy["SSH Proxy"]
            auth["Auth Endpoint"]
            jar["Server JAR"]
            plugin["Auth Plugin"]
            ssh_proxy --TUI to manage jar-->jar
            ssh_proxy --provides logged in user info -->auth
            jar --loads plugin --> plugin
            plugin --retrieves authenticated users--> auth
    end
```

This repo provides the SSH Proxy and plugin.

## Admin Flow
Admins can start the SSH server with a provided admin user/password. Once they login, they have access to a full-power terminal UI that can do the following:

- start/stop the server
- access the server's management port via the RCON protocol
- view the server process' STDOUT/STDERR streams
- list all users, ban IP addresses from creating new users, and delete users
- open WebDAV webpage for the minecraft server's folder
- view uptime, server logs, etc.

## Admin TUI Commands
Once logged in as an admin user, the following commands are available in the TUI:
- `users`: List all active users, their ports, and connection time.
- `kick <user>`: Terminate the SSH connection for the specified user.
- `stop`: Stop the Minecraft server.
- `start`: Start the Minecraft server.
- `restart`: Restart the Minecraft server.
- `console`: Connect to the Minecraft server's console via RCON.
- `logs`: Paginate (less-style) the server's logs.

## Client Usage Flow
Provide an "enrollment" password to users. They will SSH using enrollment as username and enrollment password as password.

They will then be able to create a new user with a password.

After this, they can SSH using their new username and password, and will be allowed to proxy the server's port to their local machines.

Clients are provided with a minimal terminal UI through the SSH window. They are able to see which users are on, and if they choose, provide an SSH key to allow passwordless login.

## Offline mode
MC servers will be executed in offline mode. If the player connects with an authentic username, they will connect as normal. If not, the server will check if they have authenticated their username via SSH first.

## HTTP Auth API

The portal exposes a small HTTP server on port **25576** (localhost-only) for the Minecraft plugin to consume.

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