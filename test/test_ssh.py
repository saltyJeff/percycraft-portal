import os
import subprocess
import time
import socket
import sys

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

def create_askpass(password, filename):
    filepath = os.path.abspath(filename)
    with open(filepath, "w") as f:
        f.write(f"@echo off\necho {password}\n")
    return filepath

def main():
    test_dir = os.path.abspath(os.path.dirname(__file__))
    
    # 1. Start SSH server
    server_exe = os.path.join(test_dir, "server.exe")
    server_proc = subprocess.Popen([server_exe, "--server-path=.\\"], cwd=test_dir)
    
    # Wait for SSH server to start
    if not wait_for_port(2222):
        print("SSH server failed to start on port 2222")
        server_proc.terminate()
        sys.exit(1)
        
    print("SSH server started on port 2222")
    
    # Start dummy listener on 25565
    dummy_s = start_dummy_listener(25565)
    
    success = True
    
    try:
        # Test Admin Login & Port Forwarding (Allowed)
        askpass_admin = create_askpass("jeff", os.path.join(test_dir, "askpass_admin.bat"))
        env = os.environ.copy()
        env["SSH_ASKPASS"] = askpass_admin
        env["SSH_ASKPASS_REQUIRE"] = "force"
        
        # We use -L 25566:127.0.0.1:25565 so local client binds to 25566
        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-L", "25566:127.0.0.1:25565", 
            "-N", 
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "jeff@localhost"
        ]
        
        admin_client = subprocess.Popen(ssh_cmd, env=env)
        
        if wait_for_port(25566):
            print("[PASS] Admin allowed to forward 25565 (via local 25566)")
        else:
            print("[FAIL] Admin could not forward 25565")
            success = False
            
        admin_client.terminate()
        
        # Test Admin Port Forwarding (Prohibited)
        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-L", "8081:127.0.0.1:8080", 
            "-N", 
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "jeff@localhost"
        ]
        
        admin_client = subprocess.Popen(ssh_cmd, env=env)
        
        if wait_for_port(8081):
            try:
                with socket.create_connection(("127.0.0.1", 8081), timeout=2) as s:
                    s.sendall(b"hello")
                    data = s.recv(1024)
                    if not data:
                        print("[PASS] Admin blocked from forwarding 8080 (connection closed)")
                    else:
                        print("[FAIL] Admin allowed to forward 8080")
                        success = False
            except (ConnectionResetError, ConnectionAbortedError, socket.timeout):
                print("[PASS] Admin blocked from forwarding 8080")
        else:
            print("[FAIL] SSH client failed to bind 8081")
            success = False
            
        admin_client.terminate()
        
        # Test Enroll Login & Port Forwarding (Prohibited)
        askpass_enroll = create_askpass("enroll", os.path.join(test_dir, "askpass_enroll.bat"))
        env["SSH_ASKPASS"] = askpass_enroll
        
        ssh_cmd = [
            "ssh", "-p", "2222", 
            "-L", "25566:127.0.0.1:25565", 
            "-N", 
            "-o", "StrictHostKeyChecking=no", 
            "-o", "UserKnownHostsFile=NUL", 
            "enroll@localhost"
        ]
        
        enroll_client = subprocess.Popen(ssh_cmd, env=env)
        
        if wait_for_port(25566):
            try:
                with socket.create_connection(("127.0.0.1", 25566), timeout=2) as s:
                    s.sendall(b"hello")
                    data = s.recv(1024)
                    if not data:
                        print("[PASS] Enroll blocked from forwarding 25565 (connection closed)")
                    else:
                        print("[FAIL] Enroll allowed to forward 25565")
                        success = False
            except (ConnectionResetError, ConnectionAbortedError, socket.timeout):
                print("[PASS] Enroll blocked from forwarding 25565")
        else:
            print("[FAIL] SSH client failed to bind 25566 for enroll")
            success = False
            
        enroll_client.terminate()
        
    finally:
        server_proc.terminate()
        dummy_s.close()
        for f in ["askpass_admin.bat", "askpass_enroll.bat"]:
            path = os.path.join(test_dir, f)
            if os.path.exists(path):
                os.remove(path)
                
    if not success:
        sys.exit(1)

if __name__ == "__main__":
    main()
