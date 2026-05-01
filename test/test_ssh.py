import consts
import socket
import pytest
from test_helper import ssh, ssh_close, wait_for_port

@pytest.mark.usefixtures("portal_server", "dummy_minecraft")
class TestSSHServer:
    def test_admin_allowed_port_forward(self, test_dir):
        fwd_proc = ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            fwd_ports=[(25566, consts.MINECRAFT_PORT)],
            capture=False,
        )
        try:
            assert wait_for_port(25566), f"Admin should be able to forward port {consts.MINECRAFT_PORT}"
        finally:
            ssh_close(fwd_proc)

    def test_admin_prohibited_port_forward(self, test_dir):
        fwd_proc = ssh(
            username=consts.ADMIN_USER, password=consts.ADMIN_PASS,
            test_dir=str(test_dir),
            fwd_ports=[(8081, 1234)], # Some random port
            capture=False,
        )
        try:
            assert wait_for_port(8081), "SSH client should bind local port 8081"
            try:
                with socket.create_connection(("127.0.0.1", 8081), timeout=2) as s:
                    s.sendall(b"hello")
                    data = s.recv(1024)
                    assert not data, "Connection should be rejected by server"
            except (ConnectionResetError, ConnectionAbortedError, socket.timeout):
                pass
        finally:
            ssh_close(fwd_proc)
