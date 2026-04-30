import consts
import os
import unittest

from test_helper import kill_proc_tree, start_server, wait_for_port, ssh


class TestAdminTUI(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.test_dir = os.path.abspath(os.path.dirname(__file__))
        cls.server_proc = start_server(cls.test_dir)
        if not wait_for_port(consts.SSH_PORT):
            kill_proc_tree(cls.server_proc)
            raise RuntimeError("SSH server failed to start on port consts.SSH_PORT")

    @classmethod
    def tearDownClass(cls):
        kill_proc_tree(cls.server_proc)

    def test_admin_help_command(self):
        stdout, stderr, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=["help", "exit"],
        )
        self.assertIn("Available commands:", stdout)
        for cmd in ("users", "kick", "stop", "start", "restart", "console", "logs"):
            self.assertIn(cmd, stdout)

    def test_admin_connected_command(self):
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=["connected", "exit"],
        )
        self.assertTrue(
            "No active user connections." in stdout or "Username" in stdout
        )


if __name__ == "__main__":
    unittest.main()
