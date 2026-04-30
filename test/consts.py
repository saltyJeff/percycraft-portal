import os
import re

# Path to the Go constants file (flattened root)
CONSTS_GO_PATH = os.path.join(os.path.dirname(__file__), "..", "consts.go")
# Path to the test configuration
PERCYCRAFT_TOML = os.path.join(os.path.dirname(__file__), "percycraft.toml")

# Defaults
MINECRAFT_PORT = 25565
HTTP_PORT = 8080
SSH_PORT = 2222
RCON_PORT = 25575
RCON_PASSWORD = "pass"

# Load from percycraft.toml (higher priority for test-specific overrides)
if os.path.exists(PERCYCRAFT_TOML):
    with open(PERCYCRAFT_TOML, "r") as f:
        content = f.read()
        # Simple regex for TOML key-value pairs
        m = re.search(r'port\s*=\s*"(\d+)"', content)
        if m:
            SSH_PORT = int(m.group(1))

# Load shared constants from Go source
if os.path.exists(CONSTS_GO_PATH):
    with open(CONSTS_GO_PATH, "r") as f:
        content = f.read()
        for match in re.finditer(r"([A-Z_]+)\s*=\s*([0-9]+|\"[^\"]*\")", content):
            key = match.group(1)
            val = match.group(2)
            if key == "SSH_PORT": continue # Prefer TOML for SSH port in tests
            if val.startswith('"'):
                globals()[key] = val.strip('"')
            else:
                globals()[key] = int(val)
