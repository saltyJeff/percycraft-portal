# percycraft-portal
Percycraft Portal is an all-in-one solution for Minecraft server hosting, providing secure access via SSH port forwarding.

For the opt-in two-container setup, see the [Phase 1 external Paper deployment preview](docs/PHASE1.md). The instructions below describe the legacy setup.

## Setup
Prereq: you know how to port forward on your router to allow external connections to the portal host.

1. Create a folder (we'll refer to this as `server_folder`) for your Minecraft data. Place into it:
    - A Minecraft server jar named `minecraft.jar`.
    - A `percycraft.toml` configuration file (see below).
    - An SSH host key pair (e.g., `ssh-keygen -t ed25519 -f server_folder/id_ed25519 -N ""`).
2. Run the Minecraft server once manually (`java -jar minecraft.jar`) to generate files and accept the EULA.
3. Replace the `admin-password` and `player-password` fields in `percycraft.toml` with bcrypt hashes.
4. Either:
    - (RECOMMENDED) Run with Docker: See the [Docker](#running-with-docker) section below.
    - Run with binary directly: `go build -o percycraft-portal . && ./percycraft-portal --server-path <server_folder>`

### Running with Docker
1. Build the image: `docker build -t percycraft-portal .`
2. Run the container: `docker run -d --name percycraft-portal -p 2222:2222 -v /path/to/your/server_folder:/server percycraft-portal`
    - `-p 2222:2222`: Exposes the SSH portal port.
    - `-v ...:/server`: Mounts your server data. The portal defaults to `--server-path /server` when run in the container.

Docker security benefits:
- the portal overwrites `server.properties` on startup and sets a weak password for RCON. Running within Docker prevents this port from being exposed publicly.
- running in Docker prevents the portal from being circumvented because the Minecraft server is accidentally exposed
- running in Docker prevents the webdav endpoint from being accidentally exposed to non-admins. The WebDAV endpoint is not authenticated and can be used to upload malware. The docker container also prevents malware from affecting your wider system.

### Sample Configuration (`percycraft.toml`)
```toml
port = 2222
admin-password = "$2a$..." # bcrypt hash for admin@
player-password = "$2a$..." # bcrypt hash for player@
ssh-host-private-key-path = "./id_ed25519"
ssh-host-public-key-path = "./id_ed25519.pub"
server-puid = 1000
server-pgid = 1000
java-args = "-Xmx6g -XX:+UseZGC"
```

I use [bcrypt.online](https://bcrypt.online/) to generate password hashes. You should be suspicious of using online services to generate your hashes though :D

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
The `/webdav/*` path is also available for WebDAV clients.

### Player Access
Players connect using the shared `player` account:
```bash
ssh -L 25565:localhost:25565 player@your-portal-ip -p 2222
```
Once connected, players are greeted with a TUI where they can use the following commands:
- `status`: Show current server status and uptime.
- `exit`, `quit`: Disconnect from the portal.

Players can join the Minecraft server at `localhost` once the SSH tunnel is established.