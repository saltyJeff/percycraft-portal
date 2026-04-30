import consts
import os
import socket
import time
import unittest
import urllib.request

from test_helper import (
    kill_proc_tree, start_server, wait_for_port,
    start_dummy_listener, free_local_port, ssh, ssh_close,
)

class TestWebDAV(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.test_dir = os.path.abspath(os.path.dirname(__file__))
        # Dummy listener prevents the Go binary from trying to launch Java
        # (which would fail in CI because there's no minecraft.jar started yet).
        cls.dummy_s = start_dummy_listener(consts.MINECRAFT_PORT)
        cls.server_proc = start_server(cls.test_dir)
        if not wait_for_port(consts.HTTP_PORT):
            kill_proc_tree(cls.server_proc)
            cls.dummy_s.close()
            raise RuntimeError(f"HTTP server failed to start on port {consts.HTTP_PORT}")

    @classmethod
    def tearDownClass(cls):
        kill_proc_tree(cls.server_proc)
        cls.dummy_s.close()

    def test_webdav_endpoint(self):
        local_port = free_local_port()
        fwd_proc = ssh(
            username="admin", password="jeff",
            test_dir=self.test_dir,
            fwd_ports=[(local_port, consts.HTTP_PORT)],
            capture=False,
        )
        try:
            time.sleep(3)
            trigger = socket.create_connection(("127.0.0.1", local_port), timeout=2)
            time.sleep(1)

            req = urllib.request.Request(f"http://127.0.0.1:{local_port}/webdav/")
            req.get_method = lambda: "PROPFIND"
            
            with urllib.request.urlopen(req) as resp:
                self.assertEqual(resp.status, 207) # Multi-status
                content = resp.read().decode('utf-8')
                # It should serve the server directory, so it should list files in the test directory, like consts.py
                self.assertIn("consts.py", content)

            trigger.close()
        finally:
            ssh_close(fwd_proc)

if __name__ == "__main__":
    unittest.main()
