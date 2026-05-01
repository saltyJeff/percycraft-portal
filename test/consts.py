# Shared constants for PercyCraft testing harness.
# These values are used by conftest.py to generate percycraft.toml
# and by the tests to know where to connect.

SSH_PORT = 2222
HTTP_PORT = 8080
MINECRAFT_PORT = 25565
RCON_PORT = 25575
RCON_PASSWORD = "pass"

# Default users and passwords for testing
ADMIN_USER = "admin"
ADMIN_PASS = "admin"
PLAYER_USER = "player"
PLAYER_PASS = "player"

# Default paths
SSH_HOST_PRIVATE_KEY = "id_ed25519"
SSH_HOST_PUBLIC_KEY = "id_ed25519.pub"
PERCYCRAFT_TOML = "percycraft.toml"
