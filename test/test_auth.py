import os
import subprocess
import time
import socket
import unittest
import urllib.request
import json
import threading

def wait_for_port(port, timeout=10):
    start_time = time.time()
    while time.time() - start_time < timeout:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=1):
                return True
        except (socket.timeout, ConnectionRefusedError):
            time.sleep(0.1)
    return False

def start_dummy_listener(port):
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind(("127.0.0.1", port))
    s.listen(5)
    def accept_loop():
        try:
            while True:
                conn, addr = s.accept()
                # Keep it alive
        except:
            pass
    t = threading.Thread(target=accept_loop, daemon=True)
    t.start()
    return s

class TestAuthAPI(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.test_dir = os.path.abspath(os.path.dirname(__file__))
        cls.server_exe = os.path.join(cls.test_dir, "server.exe")
        
        # Start a dummy Minecraft server listener
        cls.dummy_s = start_dummy_listener(25565)

        # Start SSH server
        cls.server_proc = subprocess.Popen([cls.server_exe, "--server-path=.\\"], cwd=cls.test_dir)
        
        # Wait for HTTP Auth server to start
        if not wait_for_port(25576):
            cls.server_proc.terminate()
            cls.dummy_s.close()
            raise RuntimeError("HTTP Auth server failed to start on port 25576")

    @classmethod
    def tearDownClass(cls):
        cls.server_proc.kill()
        cls.server_proc.wait()
        cls.dummy_s.close()

    def create_askpass(self, password, filename):
        filepath = os.path.join(self.test_dir, filename)
        with open(filepath, "w") as f:
            f.write(f"@echo off\necho {password}\n")
        return filepath

    def test_logged_in_endpoint_with_forwarding(self):
        askpass = self.create_askpass("jeff", "askpass_auth_test.bat")
        env = os.environ.copy()
        env["SSH_ASKPASS"] = askpass
        env["SSH_ASKPASS_REQUIRE"] = "force"

        # Find an open local port for testing forwarding
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
            s.bind(("127.0.0.1", 0))
            forward_local_port = s.getsockname()[1]

        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-L", f"{forward_local_port}:127.0.0.1:25565",
            "-N",
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "jeff@localhost"
        ]
        
        # Connect over SSH
        ssh_proc = subprocess.Popen(ssh_cmd, env=env, text=True, cwd=self.test_dir)
        try:
            # Wait for SSH channel to establish
            time.sleep(3)

            if ssh_proc.poll() is not None:
                print("SSH process died early! Return code:", ssh_proc.poll())

            # Trigger port forwarding by opening a dummy connection to the local forwarded port
            trigger_conn = socket.create_connection(("127.0.0.1", forward_local_port), timeout=2)
            
            time.sleep(1) # wait for tracker to register

            # Query logged-in API
            url = "http://127.0.0.1:25576/logged-in"
            req = urllib.request.Request(url)
            with urllib.request.urlopen(req) as response:
                self.assertEqual(response.status, 200)
                data = response.read().decode('utf-8')
                parsed = json.loads(data)
                
                self.assertIn("jeff", parsed)
                self.assertGreater(parsed["jeff"], 0)

            trigger_conn.close()
        finally:
            ssh_proc.kill()
            ssh_proc.wait()
            if os.path.exists(askpass):
                os.remove(askpass)

if __name__ == "__main__":
    unittest.main()
