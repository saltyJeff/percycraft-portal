import consts
import os
import socket
import unittest

from test_helper import (
    kill_proc_tree, start_server, wait_for_port,
    start_dummy_listener, ssh, ssh_close,
)


class TestPlayerFlow(unittest.TestCase):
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

    def test_01_player_allowed_minecraft_forward(self):
        # We expect this to fail initially because player@ is not implemented
        # and the password key in toml is still enrollment-password
        fwd_proc = ssh(
            username="player", password="enroll",
            test_dir=self.test_dir,
            fwd_ports=[(25567, consts.MINECRAFT_PORT)],
            capture=False,
        )
        try:
            self.assertTrue(wait_for_port(25567), "Player should be able to forward Minecraft port")
            with socket.create_connection(("127.0.0.1", 25567), timeout=2) as s:
                s.sendall(b"ping")
                # No recv needed since dummy listener is silent
        finally:
            ssh_close(fwd_proc)

    def test_02_player_denied_http_forward(self):
        fwd_proc = ssh(
            username="player", password="enroll",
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
                    self.assertFalse(data, "Player should not be able to forward HTTP port")
            except (ConnectionResetError, ConnectionAbortedError, socket.timeout):
                pass
        finally:
            ssh_close(fwd_proc)

if __name__ == "__main__":
    unittest.main()
