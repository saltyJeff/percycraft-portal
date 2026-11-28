"""Disposable Phase 4 integration tests; uses the Python standard library only."""

import io
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
import time
import unittest
import uuid

ROOT = Path(__file__).resolve().parents[1]
MOTD = "Percycraft native integration fixture"
HASHER = '''package main
import ("fmt"; "io"; "os"; "golang.org/x/crypto/bcrypt")
func main() {
    input, err := io.ReadAll(os.Stdin); if err != nil { panic(err) }
    hash, err := bcrypt.GenerateFromPassword(input, bcrypt.MinCost); if err != nil { panic(err) }
    fmt.Print(string(hash))
}
'''


def varint(n):
    result = bytearray()
    while n >= 128:
        result.append((n & 127) | 128)
        n >>= 7
    result.append(n)
    return bytes(result)


def read_varint(stream):
    value = 0
    for i in range(5):
        raw = stream.read(1)
        if not raw:
            raise EOFError("missing VarInt")
        byte = raw[0]
        value |= (byte & 127) << (i * 7)
        if byte < 128:
            return value
    raise ValueError("oversized VarInt")


def frame(payload):
    return varint(len(payload)) + payload


def handshake(protocol, state):
    return frame(b"\0" + varint(protocol) + b"\x09localhost\x63\xdd" + bytes([state]))


def response(stream, limit=65536):
    size = read_varint(stream)
    if not 0 < size <= limit:
        raise ValueError("invalid response length")
    data = stream.read(size)
    if len(data) != size:
        raise EOFError("incomplete response")
    packet = io.BytesIO(data)
    if read_varint(packet) != 0:
        raise ValueError("unexpected packet ID")
    length = read_varint(packet)
    body = packet.read()
    if len(body) != length:
        raise ValueError("invalid response text length")
    return json.loads(body)


@unittest.skipUnless(os.environ.get("MINECRAFT_EULA", "").upper() == "TRUE",
                     "set MINECRAFT_EULA=TRUE only if you accept https://aka.ms/MinecraftEULA")
class NativeComposeTests(unittest.TestCase):
    @classmethod
    def run_cmd(cls, *args, capture=False, timeout=300, data=None, env=None):
        return subprocess.run(args, cwd=ROOT, env=env or cls.env, input=data, text=True,
                              check=True, timeout=timeout, stdout=subprocess.PIPE if capture else None).stdout

    @classmethod
    def setUpClass(cls):
        temp = tempfile.TemporaryDirectory(prefix="percy-native-")
        cls.addClassCleanup(temp.cleanup)
        cls.temp = Path(temp.name)
        cls.env = dict(os.environ, PORTAL_BIND="127.0.0.1", PORTAL_PORT="0",
                       PORTAL_SECRETS_DIR=temp.name, MINECRAFT_EULA="TRUE", MOTD="",
                       AUTH_REFRESH_PERIOD="30d")
        hasher = cls.temp / "hash.go"
        hasher.write_text(HASHER, encoding="utf-8")
        for name in ("player.hash", "admin.hash"):
            path = cls.temp / name
            path.write_text(cls.run_cmd("go", "run", str(hasher), capture=True,
                                        data=secrets.token_urlsafe(32)), encoding="ascii")
            path.chmod(0o644)  # disposable credentials; the host temp directory is private
        runner_pw = cls.temp / "runner.password"
        runner_pw.write_text(secrets.token_urlsafe(32), encoding="ascii")
        runner_pw.chmod(0o644)
        override = cls.temp / "compression.json"
        override.write_text(json.dumps({"services": {"minecraft": {"environment": {
            "NETWORK_COMPRESSION_THRESHOLD": "256"}}}}), encoding="utf-8")
        cls.compose = ("docker", "compose", "-p", "percy-native-" + uuid.uuid4().hex[:10],
                       "-f", "compose.yaml", "-f", str(override))
        cls.addClassCleanup(cls.run_cmd, *cls.compose, "down", "-v", "--rmi", "local")
        cls.run_cmd(*cls.compose, "up", "--build", "-d", "--wait", "--wait-timeout", "180")
        endpoint = cls.run_cmd(*cls.compose, "port", "percycraft", "25565", capture=True).strip()
        host, port = endpoint.rsplit(":", 1)
        if host != "127.0.0.1":
            raise RuntimeError(f"fixture port must be loopback: {endpoint}")
        cls.address = (host, int(port))

    def query_status(self):
        with socket.create_connection(self.address, timeout=5) as conn, conn.makefile("rb") as stream:
            conn.sendall(handshake(777, 1) + frame(b"\0"))
            return response(stream)

    def test_motd_and_counts_after_paper_restart(self):
        original = self.query_status()
        self.assertIn("A Minecraft Server", json.dumps(original["description"]))
        self.run_cmd(*self.compose, "exec", "-T", "-u", "1000:1000", "minecraft",
                     "mc-image-helper", "set-properties", "-p", f"motd={MOTD}", "/data/server.properties")
        self.run_cmd(*self.compose, "restart", "minecraft")
        deadline = time.monotonic() + 60
        while True:
            status = self.query_status()
            if MOTD in json.dumps(status["description"]) or time.monotonic() >= deadline:
                break
            time.sleep(0.5)
        self.assertIn(MOTD, json.dumps(status["description"]))
        self.assertEqual(status["players"]["online"], 0)
        self.assertGreater(status["players"]["max"], 0)
        self.assertNotIn("sample", status["players"])

    def test_version_error_reports_protocol_numbers(self):
        with socket.create_connection(self.address, timeout=5) as conn, conn.makefile("rb") as stream:
            conn.sendall(handshake(778, 2))
            message = response(stream)
        self.assertEqual(message["text"], "Unsupported Minecraft protocol: client 778, server 777.")

    def test_encrypted_dialog_and_compressed_paper_handoff(self):
        self.run_cmd(*self.compose, "exec", "-T", "percycraft", "test", "-s", "/data/authorization.db")
        threshold = self.run_cmd(*self.compose, "exec", "-T", "minecraft", "grep", "^network-compression-threshold=",
                                 "/data/server.properties", capture=True)
        self.assertEqual(threshold.strip(), "network-compression-threshold=256")
        portal = self.run_cmd(*self.compose, "ps", "-q", "percycraft", capture=True).strip()
        image = self.run_cmd("docker", "inspect", "--format", "{{.Image}}", portal, capture=True).strip()
        arch = self.run_cmd("docker", "image", "inspect", "--format", "{{.Architecture}}", image, capture=True).strip()
        binary = self.temp / "native.test"
        self.run_cmd("go", "test", "-c", "-o", str(binary), ".",
                     env=dict(self.env, GOOS="linux", GOARCH=arch, CGO_ENABLED="0"))
        self.run_cmd("docker", "run", "--rm", "--network", f"container:{portal}", "--cap-drop", "ALL",
                     "--security-opt", "no-new-privileges", "-e", "PHASE4_PAPER_ADDRESS=127.0.0.1:25566",
                     "-v", f"{binary}:/native.test:ro", "--entrypoint", "/native.test", image,
                     "-test.v", "-test.run", "^TestNativeEncryptedDialogExchange$")


if __name__ == "__main__":
    unittest.main(verbosity=2)
