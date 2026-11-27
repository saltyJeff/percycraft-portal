"""Disposable Compose SIGTERM, restart, and backup/restore tests; uses Python stdlib only."""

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
HASHER = '''package main
import ("fmt"; "io"; "os"; "golang.org/x/crypto/bcrypt")
func main() {
    input, err := io.ReadAll(os.Stdin); if err != nil { panic(err) }
    hash, err := bcrypt.GenerateFromPassword(input, bcrypt.MinCost); if err != nil { panic(err) }
    fmt.Print(string(hash))
}
'''


def varint(n):
    out = bytearray()
    while n >= 128:
        out.append((n & 127) | 128)
        n >>= 7
    out.append(n)
    return bytes(out)


def read_varint(stream):
    val = 0
    for i in range(5):
        b = stream.read(1)
        if not b:
            raise EOFError("missing VarInt")
        val |= (b[0] & 127) << (i * 7)
        if b[0] < 128:
            return val
    raise ValueError("oversized VarInt")


def query_status(host, port):
    handshake = varint(1 + 2 + 1 + 9 + 2 + 1) + b"\0" + varint(777) + b"\x09localhost\x63\xdd\x01"
    with socket.create_connection((host, port), timeout=5) as conn, conn.makefile("rb") as stream:
        conn.sendall(handshake + b"\x01\x00")
        size = read_varint(stream)
        if not 0 < size <= 65536:
            raise ValueError("invalid status frame length")
        packet = io.BytesIO(stream.read(size))
        if read_varint(packet) != 0:
            raise ValueError("unexpected packet ID")
        length = read_varint(packet)
        return json.loads(packet.read(length))


class ComposeOperationsTests(unittest.TestCase):
    @classmethod
    def run_cmd(cls, *args, capture=False, timeout=300, data=None, env=None):
        return subprocess.run(
            args, cwd=ROOT, env=env or cls.env, input=data, text=True,
            check=True, timeout=timeout, stdout=subprocess.PIPE if capture else None,
        ).stdout

    @classmethod
    def setUpClass(cls):
        temp = tempfile.TemporaryDirectory(prefix="percy-ops-")
        cls.addClassCleanup(temp.cleanup)
        cls.temp = Path(temp.name)
        cls.env = dict(
            os.environ,
            PORTAL_BIND="127.0.0.1",
            PORTAL_PORT="0",
            PORTAL_SECRETS_DIR=temp.name,
            MINECRAFT_EULA="TRUE",
            MOTD="Percycraft ops test",
            AUTH_REFRESH_PERIOD="30d",
        )
        hasher = cls.temp / "hash.go"
        hasher.write_text(HASHER, encoding="utf-8")
        for filename in ("player.hash", "admin.hash"):
            p = cls.temp / filename
            p.write_text(cls.run_cmd("go", "run", str(hasher), capture=True,
                                     data=secrets.token_urlsafe(24)), encoding="ascii")
            p.chmod(0o644)

        cls.override = cls.temp / "ops-override.json"
        cls.override.write_text(json.dumps({
            "services": {
                "minecraft": {
                    "image": "alpine:3.23",
                    "entrypoint": ["sh", "-c", "trap 'exit 0' TERM INT; while true; do sleep 1; done"],
                    "healthcheck": {
                        "test": ["CMD", "true"],
                        "interval": "1s",
                        "timeout": "1s",
                        "retries": 3,
                        "start_period": "0s",
                    },
                }
            }
        }), encoding="utf-8")

        cls.project = "percy-ops-" + uuid.uuid4().hex[:10]
        cls.compose = (
            "docker", "compose", "-p", cls.project,
            "-f", "compose.external.yaml",
            "-f", "compose.native.yaml",
            "-f", "compose.dashboard.yaml",
            "-f", str(cls.override),
        )
        cls.addClassCleanup(subprocess.run, [*cls.compose, "down", "-v", "--rmi", "local"],
                            cwd=ROOT, env=cls.env, check=False)
        cls.run_cmd(*cls.compose, "up", "--build", "-d", "--wait", "--wait-timeout", "120")

    def portal_port(self, compose_cmd):
        endpoint = self.run_cmd(*compose_cmd, "port", "percycraft", "25565", capture=True).strip()
        host, port = endpoint.rsplit(":", 1)
        self.assertEqual(host, "127.0.0.1")
        return host, int(port)

    def test_01_repeated_restarts_and_sigterm_timing(self):
        initial_sha = self.run_cmd(*self.compose, "exec", "-T", "percycraft",
                                   "sha256sum", "/data/ssh_host_key", capture=True).strip()
        self.run_cmd(*self.compose, "exec", "-T", "percycraft", "test", "-s", "/data/authorization.db")

        for _ in range(3):
            self.run_cmd(*self.compose, "restart", "percycraft")
            host, port = self.portal_port(self.compose)
            status = query_status(host, port)
            self.assertIn("Percycraft ops test", json.dumps(status["description"]))
            sha = self.run_cmd(*self.compose, "exec", "-T", "percycraft",
                               "sha256sum", "/data/ssh_host_key", capture=True).strip()
            self.assertEqual(sha, initial_sha)
            self.run_cmd(*self.compose, "exec", "-T", "percycraft", "test", "-s", "/data/authorization.db")

        cid = self.run_cmd(*self.compose, "ps", "-q", "percycraft", capture=True).strip()
        start = time.monotonic()
        self.run_cmd(*self.compose, "stop", "-t", "10", "percycraft")
        elapsed = time.monotonic() - start
        self.assertLess(elapsed, 5.0, f"SIGTERM drain took {elapsed:.2f}s")
        state = self.run_cmd("docker", "inspect", "--format", "{{.State.ExitCode}} {{.State.Running}}",
                             cid, capture=True).strip()
        self.assertEqual(state, "0 false")

    def test_02_fresh_host_backup_and_restore(self):
        self.run_cmd(*self.compose, "stop")
        orig_sha = subprocess.check_output([
            "docker", "run", "--rm", "-v", f"{self.project}_portal-data:/data:ro",
            "alpine:3.23", "sha256sum", "/data/ssh_host_key",
        ], text=True).strip()
        backup_tar = subprocess.check_output([
            "docker", "run", "--rm", "-v", f"{self.project}_portal-data:/data:ro",
            "alpine:3.23", "tar", "-C", "/data", "-cf", "-", ".",
        ])
        self.assertGreater(len(backup_tar), 0)

        # Tear down the original deployment completely before restoring onto a fresh project.
        self.run_cmd(*self.compose, "down", "-v", "--rmi", "local")

        restored_project = "percy-restore-" + uuid.uuid4().hex[:8]
        restored_compose = (
            "docker", "compose", "-p", restored_project,
            "-f", "compose.external.yaml",
            "-f", "compose.native.yaml",
            "-f", "compose.dashboard.yaml",
            "-f", str(self.override),
        )
        self.addCleanup(subprocess.run, [*restored_compose, "down", "-v", "--rmi", "local"],
                        cwd=ROOT, env=self.env, check=False)
        self.run_cmd(*restored_compose, "create")
        subprocess.run([
            "docker", "run", "--rm", "-i", "-v", f"{restored_project}_portal-data:/data",
            "alpine:3.23", "tar", "-C", "/data", "-xpf", "-",
        ], input=backup_tar, check=True)

        self.run_cmd(*restored_compose, "up", "-d", "--wait", "--wait-timeout", "120")
        restored_sha = self.run_cmd(*restored_compose, "exec", "-T", "percycraft",
                                    "sha256sum", "/data/ssh_host_key", capture=True).strip()
        self.assertEqual(restored_sha, orig_sha)
        self.run_cmd(*restored_compose, "exec", "-T", "percycraft", "test", "-s", "/data/authorization.db")
        host, port = self.portal_port(restored_compose)
        status = query_status(host, port)
        self.assertIn("Percycraft ops test", json.dumps(status["description"]))


if __name__ == "__main__":
    unittest.main(verbosity=2)
