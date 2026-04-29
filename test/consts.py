import os
import re

CONSTS_GO_PATH = os.path.join(os.path.dirname(__file__), "..", "ssh", "consts.go")

MINECRAFT_PORT = 25565
HTTP_PORT = 8080
SSH_PORT = 2222
RCON_PORT = 25575
RCON_PASSWORD = "pass"

if os.path.exists(CONSTS_GO_PATH):
    with open(CONSTS_GO_PATH, "r") as f:
        content = f.read()
        for match in re.finditer(r"([A-Z_]+)\s*=\s*([0-9]+|\"[^\"]*\")", content):
            key = match.group(1)
            val = match.group(2)
            if val.startswith('"'):
                globals()[key] = val.strip('"')
            else:
                globals()[key] = int(val)
