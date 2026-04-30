import consts
import os
import unittest
import time

from test_helper import kill_proc_tree, start_server, wait_for_port, ssh, ssh_close

class TestBanKick(unittest.TestCase):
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

    def test_ban_system(self):
        # 1. Register a user
        username = f"ban_test_{int(time.time())}"
        stdout, _, _ = ssh(
            username="enroll", password="enroll",
            test_dir=self.test_dir,
            inputs=[username, "mypassword"],
        )
        self.assertIn("Success", stdout)

        # 2. Ban the user
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=[f"ban {username}", "exit"],
        )
        self.assertIn(f"banned IP", stdout)

        # 3. Try to enroll from the same IP (127.0.0.1)
        username2 = f"ban_test2_{int(time.time())}"
        stdout, _, _ = ssh(
            username="enroll", password="enroll",
            test_dir=self.test_dir,
            inputs=[username2, "mypassword"],
        )
        self.assertIn("Rejected", stdout)
        self.assertIn("IP is banned", stdout)

        # 4. Unban the user
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=[f"unban {username}", "exit"],
        )
        self.assertIn("Unbanned user", stdout)

        # 5. Try to enroll again, should work
        username3 = f"ban_test3_{int(time.time())}"
        stdout, _, _ = ssh(
            username="enroll", password="enroll",
            test_dir=self.test_dir,
            inputs=[username3, "mypassword"],
        )
        self.assertIn("Success", stdout)

    def test_reserved_usernames(self):
        for reserved in ["admin", "enroll"]:
            stdout, _, _ = ssh(
                username="enroll", password="enroll",
                test_dir=self.test_dir,
                inputs=[reserved, "mypassword"],
            )
            self.assertIn("Rejected", stdout)
            self.assertIn("username is reserved", stdout)

    def test_kick_system(self):
        username = f"kick_test_{int(time.time())}"
        ssh(
            username="enroll", password="enroll",
            test_dir=self.test_dir,
            inputs=[username, "mypassword"],
        )

        # Keep a background connection open
        proc = ssh(
            username=username, password="mypassword",
            test_dir=self.test_dir,
            capture=False,
            inputs=[],
            extra_flags=["-T"]
        )

        # Give it a second to connect
        time.sleep(1.0)

        # Verify it's connected (still running)
        self.assertIsNone(proc.poll(), "Process should still be running")

        # Admin kicks the user
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=[f"kick {username}", "exit"],
        )
        self.assertIn(f"Kicked user", stdout)

        # Wait a bit for the connection to be severed
        time.sleep(2.0)

        # Verify the process has terminated
        self.assertIsNotNone(proc.poll(), "The kicked user's SSH process should have terminated")
        
        ssh_close(proc)

if __name__ == "__main__":
    unittest.main()
