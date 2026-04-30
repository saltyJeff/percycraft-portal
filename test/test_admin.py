import consts
import os
import unittest
import time

from test_helper import kill_proc_tree, start_server, wait_for_port, ssh


class TestAdminTUI(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.test_dir = os.path.abspath(os.path.dirname(__file__))
        cls.server_proc = start_server(cls.test_dir)
        if not wait_for_port(consts.SSH_PORT):
            kill_proc_tree(cls.server_proc)
            raise RuntimeError(f"SSH server failed to start on port {consts.SSH_PORT}")
        # Wait for RCON port (Minecraft server startup)
        if not wait_for_port(consts.RCON_PORT, timeout=30):
            kill_proc_tree(cls.server_proc)
            raise RuntimeError(f"Minecraft RCON failed to start on port {consts.RCON_PORT}")

    @classmethod
    def tearDownClass(cls):
        kill_proc_tree(cls.server_proc)

    def test_01_help_command(self):
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=["help", "exit"],
        )
        self.assertIn("Available commands:", stdout)
        for cmd in ("status", "stop", "start", "restart", "console", "logs", "exit"):
            self.assertIn(cmd, stdout)

    def test_02_status_command(self):
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=["status", "help", "exit"],
        )
        self.assertIn("Minecraft server is RUNNING", stdout)
        self.assertIn("Available commands:", stdout)
        self.assertIn("Uptime:", stdout)

    def test_03_server_lifecycle_commands(self):
        # Stop
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=["stop", "status", "exit"],
        )
        self.assertIn("Minecraft server stopped.", stdout)
        self.assertIn("Minecraft server is STOPPED", stdout)

        # Start
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=["start", "exit"],
        )
        self.assertIn("Minecraft server starting...", stdout)
        # Wait for RCON port to know it's really up
        self.assertTrue(wait_for_port(consts.RCON_PORT, timeout=30), "Server failed to start")

        # Restart
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=["restart", "exit"],
        )
        self.assertIn("Minecraft server restarted.", stdout)
        self.assertTrue(wait_for_port(consts.RCON_PORT, timeout=30), "Server failed to restart")

    def test_04_console_rcon(self):
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=["console", "list", "exit", "exit"],
        )
        self.assertIn("Connected to RCON", stdout)
        self.assertIn("There are 0 of a max", stdout) # Output of 'list' command
        self.assertIn("Leaving RCON console.", stdout)

    def test_05_logs_pagination(self):
        # We'll send a Page Down sequence (\x1b[6~) and then 'q' to exit logs
        # Note: In a TUI, we might need to be careful with how inputs are sent.
        # The current ssh helper sends lines with newlines. 
        # For logs, it reads raw bytes.
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=["logs", "\x1b[6~", "q", "exit"],
        )
        self.assertIn("--- Minecraft Server Logs", stdout)
        self.assertIn("--- Press SPACE/PGDN", stdout)

    def test_06_unknown_command(self):
        stdout, _, _ = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            inputs=["invalid_cmd_123", "exit"],
        )
        self.assertIn("Unknown command: invalid_cmd_123", stdout)


if __name__ == "__main__":
    unittest.main()
