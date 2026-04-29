import os
import subprocess
import time
import socket
import unittest
import random
import string

def wait_for_port(port, timeout=10):
    start_time = time.time()
    while time.time() - start_time < timeout:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=1):
                return True
        except (socket.timeout, ConnectionRefusedError):
            time.sleep(0.1)
    return False

class TestEnrollFlow(unittest.TestCase):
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

    def test_enroll_flow(self):
        # Generate random username and password
        username = ''.join(random.choices(string.ascii_lowercase + string.digits, k=10))
        password = ''.join(random.choices(string.ascii_letters + string.digits, k=12))
        
        askpass = self.create_askpass("enroll", f"askpass_{username}.bat")
        env = os.environ.copy()
        env["SSH_ASKPASS"] = askpass
        env["SSH_ASKPASS_REQUIRE"] = "force"
        
        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-T",
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "enroll@localhost"
        ]
        
        # Try to enroll
        proc = subprocess.Popen(ssh_cmd, env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        
        try:
            stdout, stderr = proc.communicate(input=f"{username}\n{password}\n", timeout=10)
            
            print(f"STDOUT: {stdout}")
            print(f"STDERR: {stderr}")
            
            self.assertIn("Success: Enrollment complete!", stdout)
            
        finally:
            proc.kill()
            proc.wait()
            if os.path.exists(askpass):
                os.remove(askpass)

        # Now test duplicate enrollment
        askpass_dup = self.create_askpass("enroll", f"askpass_dup_{username}.bat")
        env_dup = os.environ.copy()
        env_dup["SSH_ASKPASS"] = askpass_dup
        env_dup["SSH_ASKPASS_REQUIRE"] = "force"
        
        proc_dup = subprocess.Popen(ssh_cmd, env=env_dup, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        
        try:
            stdout_dup, stderr_dup = proc_dup.communicate(input=f"{username}\nwrongpass\n", timeout=10)
            
            print(f"STDOUT DUP: {stdout_dup}")
            print(f"STDERR DUP: {stderr_dup}")
            
            self.assertIn("Rejected: Username already taken.", stdout_dup)
            
        finally:
            proc_dup.kill()
            proc_dup.wait()
            if os.path.exists(askpass_dup):
                os.remove(askpass_dup)

if __name__ == "__main__":
    unittest.main()
