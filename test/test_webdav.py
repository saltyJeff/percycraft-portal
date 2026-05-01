import consts
import socket
import time
import pytest
import urllib.request
from test_helper import ssh, ssh_close, free_local_port

@pytest.mark.usefixtures("portal_server", "dummy_minecraft")
class TestWebDAV:
    def test_webdav_endpoint(self, test_dir):
        local_port = free_local_port()
        fwd_proc = ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            fwd_ports=[(local_port, consts.HTTP_PORT)],
            capture=False,
        )
        try:
            # Wait for tunnel to be established
            time.sleep(2)
            
            # Simple check if port is open
            with socket.create_connection(("127.0.0.1", local_port), timeout=2) as trigger:
                req = urllib.request.Request(f"http://127.0.0.1:{local_port}/webdav/")
                req.get_method = lambda: "PROPFIND"
                
                with urllib.request.urlopen(req) as resp:
                    assert resp.status == 207, f"Expected 207 Multi-Status, got {resp.status}"
                    content = resp.read().decode('utf-8')
                    # Should contain some file names from the test directory
                    assert "consts.py" in content or "conftest.py" in content
        finally:
            ssh_close(fwd_proc)
