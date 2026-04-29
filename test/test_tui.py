import consts
import os
import unittest
import time
import subprocess

from test_helper import kill_proc_tree, start_server, wait_for_port, ssh

class TestTUI(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.test_dir = os.path.abspath(os.path.dirname(__file__))
        cls.server_proc = start_server(cls.test_dir)
        if not wait_for_port(consts.SSH_PORT):
            kill_proc_tree(cls.server_proc)
            raise RuntimeError(f"SSH server failed to start on port {consts.SSH_PORT}")

    @classmethod
    def tearDownClass(cls):
        kill_proc_tree(cls.server_proc)

    def test_admin_connected_command(self):
        stdout, _, _ = ssh(
            username="jeff", password="jeff",
            test_dir=self.test_dir,
            inputs=["connected", "exit"],
        )
        self.assertTrue(
            "No active user connections." in stdout or "Username" in stdout
        )

    def test_admin_users_command(self):
        stdout, _, _ = ssh(
            username="jeff", password="jeff",
            test_dir=self.test_dir,
            inputs=["users", "exit"],
        )
        self.assertTrue("USERNAME" in stdout and "ENROLLMENT IP" in stdout)

    def test_admin_ban_unban(self):
        username = f"ban_test_{int(time.time())}"
        stdout, stderr, rc = ssh(
            username="enroll", password="enroll",
            test_dir=self.test_dir,
            inputs=[username, "mypassword"],
        )
        self.assertIn("Success", stdout)

        # Ban the user
        stdout, _, _ = ssh(
            username="jeff", password="jeff",
            test_dir=self.test_dir,
            inputs=[f"ban {username}", "exit"],
        )
        self.assertIn(f"banned IP", stdout)

        # Try to enroll from the same IP (127.0.0.1)
        username2 = f"ban_test2_{int(time.time())}"
        stdout, _, _ = ssh(
            username="enroll", password="enroll",
            test_dir=self.test_dir,
            inputs=[username2, "mypassword"],
        )
        self.assertIn("Rejected", stdout)
        self.assertIn("IP is banned", stdout)

        # Unban the user
        stdout, _, _ = ssh(
            username="jeff", password="jeff",
            test_dir=self.test_dir,
            inputs=[f"unban {username}", "exit"],
        )
        self.assertIn("Unbanned user", stdout)

        # Try to enroll again, should work
        username3 = f"ban_test3_{int(time.time())}"
        stdout, _, _ = ssh(
            username="enroll", password="enroll",
            test_dir=self.test_dir,
            inputs=[username3, "mypassword"],
        )
        self.assertIn("Success", stdout)

    def test_user_add_key(self):
        username = f"key_test_{int(time.time())}"
        ssh(
            username="enroll", password="enroll",
            test_dir=self.test_dir,
            inputs=[username, "mypassword"],
        )

        with open(os.path.join(self.test_dir, "id_ed25519.pub"), "r") as f:
            pub_key = f.read().strip()

        stdout, _, _ = ssh(
            username=username, password="mypassword",
            test_dir=self.test_dir,
            inputs=["add_key", pub_key, "exit"],
        )
        self.assertIn("SSH key successfully added", stdout)

if __name__ == "__main__":
    unittest.main()
