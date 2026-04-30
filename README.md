# percycraft-portal
Percycraft Portal is an all-in-one solution for Minecraft server hosting, providing secure access via SSH port forwarding.

## Setup
1. Create a folder (we'll refer to this as `server_folder`) for your Minecraft data. Place into it:
    - A Minecraft server jar named `minecraft.jar`.
    - A `percycraft.toml` configuration file (see below).
    - An SSH host key pair (e.g., `ssh-keygen -t ed25519 -f server_folder/id_ed25519 -N ""`).
2. Run the Minecraft server once manually (`java -jar minecraft.jar`) to generate files and accept the EULA.
3. Replace the `admin-password` and `player-password` fields in `percycraft.toml` with bcrypt hashes.
4. Run the portal: `./percycraft-portal --server-path /path/to/server_folder`
5. (Optional) Run with Docker: See the [Docker](#running-with-docker) section below.

### Configuration (`percycraft.toml`)
```toml
port = "2222"
admin-password = "$2a$..." # bcrypt hash for admin@
player-password = "$2a$..." # bcrypt hash for player@
ssh-host-private-key-path = "./id_ed25519"
ssh-host-public-key-path = "./id_ed25519.pub"
java-args = "-Xmx6g -XX:+UseZGC"
```

## Usage

### Admin Access
Log in to manage the server:
```bash
ssh -L 8080:localhost:8080 -L 25565:localhost:25565 admin@your-portal-ip -p 2222
```
Admins have access to a terminal UI with the following commands:
- `stop`, `start`, `restart`: Manage the Minecraft server process.
- `console`: Interactive RCON console to the Minecraft server.
- `logs`: View and paginate server logs.

Admins can also access files via the http://localhost:8080/ endpoint.

### Player Access
Players connect using the shared `player` account:
```bash
ssh -L 25565:localhost:25565 player@your-portal-ip -p 2222
```
Once connected via SSH, players can join the Minecraft server at `localhost:25565`.

## Running with Docker

You can run the portal and your Minecraft server inside a container. The image includes Java 25.

### 1. Build the image
```bash
docker build -t percycraft-portal .
```

### 2. Run the container
You must mount your server folder (containing `percycraft.toml`, `minecraft.jar`, etc.) to the `/server` directory in the container.

```bash
docker run -d \
  --name percycraft-portal \
  -p 2222:2222 \
  -v /path/to/your/server_folder:/server \
  percycraft-portal
```

- `-p 2222:2222`: Exposes the SSH portal port.
- `-v ...:/server`: Mounts your server data. The portal defaults to `--server-path /server` when run in the container.

## Architecture
```mermaid
graph TD;
    mcclient["Minecraft Client"]
    mcclient <--connects via -L proxy--> ssh_proxy
        subgraph ssh [SSH Server]
            ssh_proxy["SSH Proxy"]
            http["HTTP API"]
            jar["Server JAR"]
            ssh_proxy --TUI to manage jar-->jar
            ssh_proxy --provides tunnel info -->http
    end
```

## Security
- **Online Mode**: The Minecraft server is forced to `online-mode=true`. The portal ensures that only players with an active SSH session can connect by requiring authentication at the SSH layer.
- **Shared Account**: All players share the `player@` account. This simplifies onboarding while maintaining secure access control to the server's network port.


## HTTP API
The portal exposes an HTTP server on port **8080** (localhost-only).
- `ANY /webdav/*`: A WebDAV interface for remote file management.

