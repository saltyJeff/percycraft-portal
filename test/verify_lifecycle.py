"""Disposable live Docker lifecycle integration tests; uses Python stdlib only."""

import json
import os
from pathlib import Path
import secrets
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


class LiveLifecycleComposeTests(unittest.TestCase):
    @classmethod
    def run_cmd(cls, *args, capture=False, timeout=300, data=None, env=None):
        return subprocess.run(
            args, cwd=ROOT, env=env or cls.env, input=data, text=True,
            check=True, timeout=timeout, stdout=subprocess.PIPE if capture else None,
        ).stdout

    @classmethod
    def setUpClass(cls):
        temp = tempfile.TemporaryDirectory(prefix="percy-lifecycle-")
        cls.addClassCleanup(temp.cleanup)
        cls.temp = Path(temp.name)
        cls.player_pw = secrets.token_urlsafe(16)
        cls.admin_pw = secrets.token_urlsafe(16)
        cls.project = "percy-lc-" + uuid.uuid4().hex[:10]
        cls.sock_vol = f"{cls.project}_lifecycle-sock"
        cls.env = dict(
            os.environ,
            PORTAL_BIND="127.0.0.1",
            PORTAL_PORT="0",
            PORTAL_SECRETS_DIR=temp.name,
            MINECRAFT_EULA="TRUE",
            LIFECYCLE_DIR="lifecycle-sock",
            LIFECYCLE_GID="0",
        )
        hasher = cls.temp / "hash.go"
        hasher.write_text(HASHER, encoding="utf-8")
        for filename, secret in (("player.hash", cls.player_pw), ("admin.hash", cls.admin_pw)):
            p = cls.temp / filename
            p.write_text(cls.run_cmd("go", "run", str(hasher), capture=True, data=secret), encoding="ascii")
            p.chmod(0o644)
        token_file = cls.temp / "lifecycle.token"
        token_file.write_text(secrets.token_urlsafe(32), encoding="ascii")
        token_file.chmod(0o644)
        runner_pw = cls.temp / "runner.password"
        runner_pw.write_text(secrets.token_urlsafe(32), encoding="ascii")
        runner_pw.chmod(0o644)

        override = cls.temp / "lifecycle-override.json"
        override.write_text(json.dumps({
            "services": {
                "percycraft": {
                    "group_add": ["0"],
                    "environment": {
                        "LIFECYCLE_SOCKET": "/run/percycraft-lifecycle/controller.sock",
                        "LIFECYCLE_TOKEN_FILE": "/run/secrets/lifecycle_token",
                    },
                    "volumes": ["lifecycle-sock:/run/percycraft-lifecycle:ro"],
                    "secrets": ["lifecycle_token"],
                },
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
                },
            },
            "secrets": {
                "lifecycle_token": {"file": str(token_file)},
            },
            "volumes": {
                "lifecycle-sock": {"name": cls.sock_vol},
            },
        }), encoding="utf-8")

        cls.compose = (
            "docker", "compose", "-p", cls.project,
            "-f", "compose.yaml",
            "-f", str(override),
        )
        cls.addClassCleanup(cls.run_cmd, *cls.compose, "down", "-v", "--rmi", "local")
        cls.run_cmd(*cls.compose, "up", "--build", "-d", "--wait", "--wait-timeout", "120")

        portal_cid = cls.run_cmd(*cls.compose, "ps", "-q", "percycraft", capture=True).strip()
        mc_cid = cls.run_cmd(*cls.compose, "ps", "-q", "minecraft", capture=True).strip()
        if len(mc_cid) != 64:
            raise RuntimeError(f"expected 64-char minecraft container ID, got {mc_cid!r}")

        binary_host = cls.temp / "percycraft-portal"
        cls.run_cmd("docker", "cp", f"{portal_cid}:/usr/local/bin/percycraft-portal", str(binary_host))

        cls.host_ctrl = f"{cls.project}-host-ctrl"
        cls.addClassCleanup(subprocess.run, ["docker", "rm", "-f", cls.host_ctrl], check=False)
        cls.run_cmd(
            "docker", "create", "--name", cls.host_ctrl,
            "-e", "LIFECYCLE_SOCKET=/run/percycraft-lifecycle/controller.sock",
            "-e", "LIFECYCLE_TOKEN_FILE=/lifecycle.token",
            "-v", f"{cls.sock_vol}:/run/percycraft-lifecycle",
            "-v", "/var/run/docker.sock:/var/run/docker.sock",
            "docker:29-cli",
            "sh", "-c", f"chmod 2750 /run/percycraft-lifecycle && exec /usr/local/bin/percycraft-portal --lifecycle-container {mc_cid}",
        )
        cls.run_cmd("docker", "cp", str(binary_host), f"{cls.host_ctrl}:/usr/local/bin/percycraft-portal")
        cls.run_cmd("docker", "cp", str(token_file), f"{cls.host_ctrl}:/lifecycle.token")
        cls.run_cmd("docker", "start", cls.host_ctrl)

        deadline = time.time() + 15
        while time.time() < deadline:
            probe = subprocess.run(
                ["docker", "exec", portal_cid, "test", "-S", "/run/percycraft-lifecycle/controller.sock"],
                check=False,
            )
            if probe.returncode == 0:
                break
            time.sleep(0.2)
        else:
            raise RuntimeError("controller.sock did not appear")

        endpoint = cls.run_cmd(*cls.compose, "port", "percycraft", "25565", capture=True).strip()
        host, port = endpoint.rsplit(":", 1)
        if host != "127.0.0.1":
            raise RuntimeError(f"fixture port must be loopback: {endpoint}")
        cls.ssh_address = f"{host}:{port}"

        key_pem = cls.run_cmd(*cls.compose, "exec", "-T", "percycraft", "cat", "/data/ssh_host_key", capture=True)
        cls.key_pem_path = cls.temp / "ssh_host_key"
        cls.key_pem_path.write_text(key_pem, encoding="ascii")

    def test_live_docker_lifecycle_through_ssh(self):
        derive = self.temp / "pub.go"
        derive.write_text('''package main
import ("encoding/base64"; "fmt"; "os"; "golang.org/x/crypto/ssh")
func main() {
    b, err := os.ReadFile(os.Args[1]); if err != nil { panic(err) }
    s, err := ssh.ParsePrivateKey(b); if err != nil { panic(err) }
    fmt.Print(base64.StdEncoding.EncodeToString(s.PublicKey().Marshal()))
}
''', encoding="utf-8")
        pub_b64 = self.run_cmd("go", "run", str(derive), str(self.key_pem_path), capture=True).strip()
        env = dict(
            self.env,
            LIVE_LIFECYCLE_SSH_ADDRESS=self.ssh_address,
            LIVE_LIFECYCLE_SSH_KEY=pub_b64,
            LIVE_LIFECYCLE_PLAYER_PASSWORD=self.player_pw,
            LIVE_LIFECYCLE_ADMIN_PASSWORD=self.admin_pw,
        )
        self.run_cmd("go", "test", "-v", "-run", "^TestLiveDockerLifecycle$", ".", env=env, timeout=120)


if __name__ == "__main__":
    unittest.main(verbosity=2)
