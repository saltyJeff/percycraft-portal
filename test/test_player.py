import consts
import socket
import pytest
from test_helper import ssh, ssh_close, wait_for_port

@pytest.mark.usefixtures("portal_server", "dummy_minecraft")
class TestPlayerFlow:
    def test_player_allowed_minecraft_forward(self, test_dir):
        fwd_proc = ssh(
            username=consts.PLAYER_USER, password=consts.PLAYER_PASS,
            test_dir=str(test_dir),
            fwd_ports=[(25567, consts.MINECRAFT_PORT)],
            capture=False,
        )
        try:
            assert wait_for_port(25567), "Player should be able to forward Minecraft port"
            with socket.create_connection(("127.0.0.1", 25567), timeout=2) as s:
                s.sendall(b"ping")
        finally:
            ssh_close(fwd_proc)

    def test_player_denied_http_forward(self, test_dir):
        fwd_proc = ssh(
            username=consts.PLAYER_USER, password=consts.PLAYER_PASS,
            test_dir=str(test_dir),
            fwd_ports=[(8082, consts.HTTP_PORT)],
            capture=False,
        )
        try:
            assert wait_for_port(8082), "SSH client should bind local port 8082"
            try:
                with socket.create_connection(("127.0.0.1", 8082), timeout=2) as s:
                    s.sendall(b"hello")
                    data = s.recv(1024)
                    assert not data, "Player should not be able to forward HTTP port"
            except (ConnectionResetError, ConnectionAbortedError, socket.timeout):
                pass
        finally:
            ssh_close(fwd_proc)
