import os
import subprocess
import time
import socket
import unittest

def wait_for_port(port, timeout=10):
    start_time = time.time()
    while time.time() - start_time < timeout:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=1):
                return True
        except (socket.timeout, ConnectionRefusedError):
            time.sleep(0.1)
    return False

class TestAdminTUI(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.test_dir = os.path.abspath(os.path.dirname(__file__))
        cls.server_exe = os.path.join(cls.test_dir, "server.exe")
        
        # Start SSH server
        cls.server_proc = subprocess.Popen([cls.server_exe, "--server-path=.\\"], cwd=cls.test_dir)
        
        # Wait for SSH server to start
        if not wait_for_port(2222):
            cls.server_proc.terminate()
            raise RuntimeError("SSH server failed to start on port 2222")

    @classmethod
    def tearDownClass(cls):
        cls.server_proc.kill()
        cls.server_proc.wait()
        
    def create_askpass(self, password, filename):
        filepath = os.path.join(self.test_dir, filename)
        with open(filepath, "w") as f:
            f.write(f"@echo off\necho {password}\n")
        return filepath

    def test_admin_help_command(self):
        askpass = self.create_askpass("jeff", "askpass_admin_test.bat")
        env = os.environ.copy()
        env["SSH_ASKPASS"] = askpass
        env["SSH_ASKPASS_REQUIRE"] = "force"
        
        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-T",
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "jeff@localhost"
        ]
        
        proc = subprocess.Popen(ssh_cmd, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        try:
            stdout, stderr = proc.communicate(input="help\nexit\n", timeout=10)
            self.assertIn("Available commands:", stdout)
            self.assertIn("users", stdout)
            self.assertIn("kick", stdout)
            self.assertIn("stop", stdout)
            self.assertIn("start", stdout)
            self.assertIn("restart", stdout)
            self.assertIn("console", stdout)
            self.assertIn("logs", stdout)
        finally:
            proc.kill()
            proc.wait()
            if os.path.exists(askpass):
                os.remove(askpass)

    def test_admin_users_command(self):
        askpass = self.create_askpass("jeff", "askpass_admin_users.bat")
        env = os.environ.copy()
        env["SSH_ASKPASS"] = askpass
        env["SSH_ASKPASS_REQUIRE"] = "force"
        
        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-T",
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "jeff@localhost"
        ]
        
        proc = subprocess.Popen(ssh_cmd, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        try:
            stdout, stderr = proc.communicate(input="users\nexit\n", timeout=10)
            self.assertTrue("No active user connections." in stdout or "Username" in stdout)
        finally:
            proc.kill()
            proc.wait()
            if os.path.exists(askpass):
                os.remove(askpass)

if __name__ == "__main__":
    unittest.main()
