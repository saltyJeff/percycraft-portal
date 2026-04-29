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

def start_dummy_listener(port):
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind(("127.0.0.1", port))
    s.listen(5)
    def accept_loop():
        try:
            while True:
                conn, addr = s.accept()
                conn.close()
        except:
            pass
    import threading
    t = threading.Thread(target=accept_loop, daemon=True)
    t.start()
    return s

class TestSSHServer(unittest.TestCase):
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
            
        # Start dummy listener on 25565
        cls.dummy_s = start_dummy_listener(25565)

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

    def test_01_admin_allowed_port_forward(self):
        askpass = self.create_askpass("jeff", "askpass_admin.bat")
        env = os.environ.copy()
        env["SSH_ASKPASS"] = askpass
        env["SSH_ASKPASS_REQUIRE"] = "force"
        
        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-L", "25566:127.0.0.1:25565", 
            "-N", 
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "jeff@localhost"
        ]
        
        proc = subprocess.Popen(ssh_cmd, env=env)
        try:
            self.assertTrue(wait_for_port(25566), "Admin should be able to forward port 25565")
        finally:
            proc.kill()
            proc.wait()
            if os.path.exists(askpass):
                os.remove(askpass)

    def test_02_admin_prohibited_port_forward(self):
        askpass = self.create_askpass("jeff", "askpass_admin_8080.bat")
        env = os.environ.copy()
        env["SSH_ASKPASS"] = askpass
        env["SSH_ASKPASS_REQUIRE"] = "force"
        
        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-L", "8081:127.0.0.1:8080", 
            "-N", 
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "jeff@localhost"
        ]
        
        proc = subprocess.Popen(ssh_cmd, env=env)
        try:
            self.assertTrue(wait_for_port(8081), "SSH client should bind to local port 8081")
            
            try:
                with socket.create_connection(("127.0.0.1", 8081), timeout=2) as s:
                    s.sendall(b"hello")
                    data = s.recv(1024)
                    self.assertFalse(data, "Data should not be received, connection should be closed")
            except (ConnectionResetError, ConnectionAbortedError, socket.timeout):
                pass
        finally:
            proc.kill()
            proc.wait()
            if os.path.exists(askpass):
                os.remove(askpass)

    def test_03_enroll_prohibited_port_forward(self):
        askpass = self.create_askpass("enroll", "askpass_enroll.bat")
        env = os.environ.copy()
        env["SSH_ASKPASS"] = askpass
        env["SSH_ASKPASS_REQUIRE"] = "force"
        
        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-L", "25566:127.0.0.1:25565", 
            "-N", 
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "enroll@localhost"
        ]
        
        proc = subprocess.Popen(ssh_cmd, env=env)
        try:
            self.assertTrue(wait_for_port(25566), "SSH client should bind to local port 25566")
            
            try:
                with socket.create_connection(("127.0.0.1", 25566), timeout=2) as s:
                    s.sendall(b"hello")
                    data = s.recv(1024)
                    self.assertFalse(data, "Enroll user should not be able to forward port 25565")
            except (ConnectionResetError, ConnectionAbortedError, socket.timeout):
                pass
        finally:
            proc.kill()
            proc.wait()
            if os.path.exists(askpass):
                os.remove(askpass)

    def test_04_enrolled_user_allowed_port_forward(self):
        # First enroll a new user
        import uuid
        import random
        import string
        
        username = f"user_{uuid.uuid4().hex[:8]}"
        password = ''.join(random.choices(string.ascii_letters + string.digits, k=12))
        
        askpass_enroll = self.create_askpass("enroll", f"askpass_enroll_{username}.bat")
        env_enroll = os.environ.copy()
        env_enroll["SSH_ASKPASS"] = askpass_enroll
        env_enroll["SSH_ASKPASS_REQUIRE"] = "force"
        
        ssh_enroll_cmd = [
            "ssh", "-p", "2222", 
            "-T",
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "enroll@localhost"
        ]
        
        proc_enroll = subprocess.Popen(ssh_enroll_cmd, env=env_enroll, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        try:
            stdout, stderr = proc_enroll.communicate(input=f"{username}\n{password}\n", timeout=10)
            self.assertIn("Success: Enrollment complete!", stdout)
        finally:
            proc_enroll.kill()
            proc_enroll.wait()
            if os.path.exists(askpass_enroll):
                os.remove(askpass_enroll)
                
        # Now test port forward with this new user
        askpass_user = self.create_askpass(password, f"askpass_user_{username}.bat")
        env_user = os.environ.copy()
        env_user["SSH_ASKPASS"] = askpass_user
        env_user["SSH_ASKPASS_REQUIRE"] = "force"
        
        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-L", "25567:127.0.0.1:25565", 
            "-N", 
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            f"{username}@localhost"
        ]
        
        proc = subprocess.Popen(ssh_cmd, env=env_user)
        try:
            self.assertTrue(wait_for_port(25567), f"Enrolled user {username} should be able to forward port 25565")
        finally:
            proc.kill()
            proc.wait()
            if os.path.exists(askpass_user):
                os.remove(askpass_user)

    def test_05_enrolled_user_prohibited_port_forward(self):
        # First enroll a new user
        import uuid
        import random
        import string
        
        username = f"user_{uuid.uuid4().hex[:8]}"
        password = ''.join(random.choices(string.ascii_letters + string.digits, k=12))
        
        askpass_enroll = self.create_askpass("enroll", f"askpass_enroll_{username}.bat")
        env_enroll = os.environ.copy()
        env_enroll["SSH_ASKPASS"] = askpass_enroll
        env_enroll["SSH_ASKPASS_REQUIRE"] = "force"
        
        ssh_enroll_cmd = [
            "ssh", "-p", "2222", 
            "-T",
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "enroll@localhost"
        ]
        
        proc_enroll = subprocess.Popen(ssh_enroll_cmd, env=env_enroll, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
        try:
            stdout, stderr = proc_enroll.communicate(input=f"{username}\n{password}\n", timeout=10)
            self.assertIn("Success: Enrollment complete!", stdout)
        finally:
            proc_enroll.kill()
            proc_enroll.wait()
            if os.path.exists(askpass_enroll):
                os.remove(askpass_enroll)
                
        # Now test port forward to prohibited port with this new user
        askpass_user = self.create_askpass(password, f"askpass_user_{username}.bat")
        env_user = os.environ.copy()
        env_user["SSH_ASKPASS"] = askpass_user
        env_user["SSH_ASKPASS_REQUIRE"] = "force"
        
        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-L", "8082:127.0.0.1:8080", 
            "-N", 
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            f"{username}@localhost"
        ]
        
        proc = subprocess.Popen(ssh_cmd, env=env_user)
        try:
            self.assertTrue(wait_for_port(8082), "SSH client should bind to local port 8082")
            
            try:
                with socket.create_connection(("127.0.0.1", 8082), timeout=2) as s:
                    s.sendall(b"hello")
                    data = s.recv(1024)
                    self.assertFalse(data, "Data should not be received, connection should be closed")
            except (ConnectionResetError, ConnectionAbortedError, socket.timeout):
                pass
        finally:
            proc.kill()
            proc.wait()
            if os.path.exists(askpass_user):
                os.remove(askpass_user)

if __name__ == "__main__":
    unittest.main()

