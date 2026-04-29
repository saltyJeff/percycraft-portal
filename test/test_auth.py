import os
import subprocess
import time
import socket
import unittest
import urllib.request
import json

def wait_for_port(port, timeout=10):
    start_time = time.time()
    while time.time() - start_time < timeout:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=1):
                return True
        except (socket.timeout, ConnectionRefusedError):
            time.sleep(0.1)
    return False

class TestAuthAPI(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.test_dir = os.path.abspath(os.path.dirname(__file__))
        cls.server_exe = os.path.join(cls.test_dir, "server.exe")
        
        # Start SSH server
        cls.server_proc = subprocess.Popen([cls.server_exe, "--server-path=.\\"], cwd=cls.test_dir)
        
        # Wait for HTTP Auth server to start
        if not wait_for_port(25576):
            cls.server_proc.terminate()
            raise RuntimeError("HTTP Auth server failed to start on port 25576")

    @classmethod
    def tearDownClass(cls):
        cls.server_proc.kill()
        cls.server_proc.wait()

    def test_logged_in_endpoint(self):
        url = "http://127.0.0.1:25576/logged-in"
        req = urllib.request.Request(url)
        with urllib.request.urlopen(req) as response:
            self.assertEqual(response.status, 200)
            data = response.read().decode('utf-8')
            parsed = json.loads(data)
            self.assertIsInstance(parsed, dict)

if __name__ == "__main__":
    unittest.main()
