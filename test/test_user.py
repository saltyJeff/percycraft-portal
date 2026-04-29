import consts
import os
import socket
import time
import unittest
import uuid
import random
import string

from test_helper import (
    kill_proc_tree, start_server, wait_for_port,
    start_dummy_listener, ssh, ssh_close,
)


def _enroll_user(test_dir: str) -> "tuple[str, str]":
    """Create a freshly-enrolled user; return (username, password)."""
    username = f"user_{uuid.uuid4().hex[:8]}"
    password = "".join(random.choices(string.ascii_letters + string.digits, k=12))
    stdout, _, _ = ssh(
        username="enroll", password="enroll",
        test_dir=test_dir,
        inputs=[username, password],
    )
    assert "Success: Enrollment complete!" in stdout, f"Enrollment failed: {stdout!r}"
    return username, password


class TestUserServer(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.test_dir = os.path.abspath(os.path.dirname(__file__))
        cls.server_proc = start_server(cls.test_dir)
        if not wait_for_port(consts.SSH_PORT):
            kill_proc_tree(cls.server_proc)
            raise RuntimeError("SSH server failed to start on port consts.SSH_PORT")
        cls.dummy_s = start_dummy_listener(consts.MINECRAFT_PORT)

    @classmethod
    def tearDownClass(cls):
        kill_proc_tree(cls.server_proc)
        cls.dummy_s.close()

    def test_01_enrolled_user_allowed_port_forward(self):
        username, password = _enroll_user(self.test_dir)
        fwd_proc = ssh(
            username=username, password=password,
            test_dir=self.test_dir,
            fwd_ports=[(25567, consts.MINECRAFT_PORT)],
            capture=False,
        )
        try:
            self.assertTrue(
                wait_for_port(25567),
                f"Enrolled user {username} should be able to forward port consts.MINECRAFT_PORT",
            )
        finally:
            ssh_close(fwd_proc)

    def test_02_enrolled_user_prohibited_port_forward(self):
        username, password = _enroll_user(self.test_dir)
        fwd_proc = ssh(
            username=username, password=password,
            test_dir=self.test_dir,
            fwd_ports=[(8082, consts.HTTP_PORT)],
            capture=False,
        )
        try:
            self.assertTrue(wait_for_port(8082), "SSH client should bind local port 8082")
            try:
                with socket.create_connection(("127.0.0.1", 8082), timeout=2) as s:
                    s.sendall(b"hello")
                    data = s.recv(1024)
                    self.assertFalse(data, "Prohibited forward should not carry data")
            except (ConnectionResetError, ConnectionAbortedError, socket.timeout):
                pass
        finally:
            ssh_close(fwd_proc)

    def test_03_enrolled_user_reconnect_disconnects_previous(self):
        username, password = _enroll_user(self.test_dir)

        proc1 = ssh(
            username=username, password=password,
            test_dir=self.test_dir,
            capture=False,
        )
        try:
            time.sleep(1)

            proc2 = ssh(
                username=username, password=password,
                test_dir=self.test_dir,
                capture=False,
            )
            try:
                time.sleep(1)
                self.assertIsNotNone(
                    proc1.poll(),
                    "First SSH connection should be terminated upon reconnection",
                )
            finally:
                ssh_close(proc2)
        finally:
            ssh_close(proc1)


if __name__ == "__main__":
    unittest.main()
