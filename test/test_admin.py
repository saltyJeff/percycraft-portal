import consts
import pytest
import time
from test_helper import wait_for_port, ssh

@pytest.mark.usefixtures("portal_server")
class TestAdminTUI:
    def test_help_command(self, test_dir):
        stdout, _, _ = ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            inputs=["help", "exit"],
        )
        assert "Available commands:" in stdout
        for cmd in ("status", "stop", "start", "restart", "console", "logs", "exit"):
            assert cmd in stdout

    def test_status_command(self, test_dir):
        stdout, _, _ = ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            inputs=["status", "exit"],
        )
        assert "Minecraft server is RUNNING" in stdout or "Minecraft server is STOPPED" in stdout
        if "RUNNING" in stdout:
            assert "Uptime:" in stdout

    def test_server_lifecycle_commands(self, test_dir):
        # Stop
        ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            inputs=["stop", "exit"],
        )
        # Give it a second to update state
        time.sleep(2)
        
        stdout, _, _ = ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            inputs=["status", "exit"],
        )
        assert "Minecraft server is STOPPED" in stdout

        # Start
        ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            inputs=["start", "exit"],
        )
        # Wait for RCON port to know it's really up
        assert wait_for_port(consts.RCON_PORT, timeout=60), "Server failed to start (RCON timeout)"
        
        stdout, _, _ = ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            inputs=["status", "exit"],
        )
        assert "Minecraft server is RUNNING" in stdout

        # Restart
        ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            inputs=["restart", "exit"],
        )
        assert wait_for_port(consts.RCON_PORT, timeout=60), "Server failed to restart (RCON timeout)"
        
        stdout, _, _ = ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            inputs=["status", "exit"],
        )
        assert "Minecraft server is RUNNING" in stdout

    def test_console_rcon(self, test_dir):
        stdout, _, _ = ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            inputs=["console", "list", "exit", "exit"],
        )
        assert "Connected to RCON" in stdout
        assert "There are 0 of a max" in stdout
        assert "Leaving RCON console." in stdout

    def test_logs_pagination(self, test_dir):
        stdout, _, _ = ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            inputs=["logs", "\x1b[6~", "q", "exit"],
        )
        assert "--- Minecraft Server Logs" in stdout
        assert "--- Press SPACE/PGDN" in stdout

    def test_unknown_command(self, test_dir):
        stdout, _, _ = ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            inputs=["invalid_cmd_123", "exit"],
        )
        assert "Unknown command: invalid_cmd_123" in stdout
