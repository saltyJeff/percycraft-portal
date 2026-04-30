import consts
import os
import socket
import unittest

from test_helper import (
    kill_proc_tree, start_server, wait_for_port,
    start_dummy_listener, ssh, ssh_close,
)


class TestSSHServer(unittest.TestCase):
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

    def test_01_admin_allowed_port_forward(self):
        fwd_proc = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            fwd_ports=[(25566, consts.MINECRAFT_PORT)],
            capture=False,
        )
        try:
            self.assertTrue(wait_for_port(25566), "Admin should be able to forward port consts.MINECRAFT_PORT")
        finally:
            ssh_close(fwd_proc)

    def test_02_admin_prohibited_port_forward(self):
        fwd_proc = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            fwd_ports=[(8081, consts.HTTP_PORT)],
            capture=False,
        )
        try:
            self.assertTrue(wait_for_port(8081), "SSH client should bind local port 8081")
            try:
                with socket.create_connection(("127.0.0.1", 8081), timeout=2) as s:
                    s.sendall(b"hello")
                    data = s.recv(1024)
                    self.assertFalse(data, "Connection should be rejected by server")
            except (ConnectionResetError, ConnectionAbortedError, socket.timeout):
                pass
        finally:
            ssh_close(fwd_proc)

    def test_03_enroll_prohibited_port_forward(self):
        fwd_proc = ssh(
            username="enroll", password="enroll",
            test_dir=self.test_dir,
            fwd_ports=[(25566, consts.MINECRAFT_PORT)],
            capture=False,
        )
        try:
            self.assertTrue(wait_for_port(25566), "SSH client should bind local port 25566")
            try:
                with socket.create_connection(("127.0.0.1", 25566), timeout=2) as s:
                    s.sendall(b"hello")
                    data = s.recv(1024)
                    self.assertFalse(data, "Enroll user should not forward port consts.MINECRAFT_PORT")
            except (ConnectionResetError, ConnectionAbortedError, socket.timeout):
                pass
        finally:
            ssh_close(fwd_proc)


if __name__ == "__main__":
    unittest.main()
