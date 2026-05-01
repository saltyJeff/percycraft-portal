import consts
"""
Shared test helpers for percycraft-portal integration tests.
"""
import os
import socket
import subprocess
import threading
import time
import tempfile
from typing import Optional


SSH_PORT = consts.SSH_PORT


# ---------------------------------------------------------------------------
# Process helpers
# ---------------------------------------------------------------------------

def kill_proc_tree(proc: subprocess.Popen) -> None:
    """Terminate a process and all its children.

    On Windows, taskkill /F /T kills the whole job.
    On Unix, we send SIGTERM to the process group.
    """
    import sys
    import signal
    if sys.platform == "win32":
        try:
            subprocess.run(
                ["taskkill", "/F", "/T", "/PID", str(proc.pid)],
                capture_output=True,
            )
        except Exception:
            pass
    else:
        try:
            os.killpg(os.getpgid(proc.pid), signal.SIGTERM)
        except Exception:
            try:
                proc.terminate()
            except Exception:
                pass
    proc.wait()


def start_server(test_dir: str) -> subprocess.Popen:
    """Launch the portal binary and return its Popen handle."""
    server_exe = os.path.join(test_dir, "server.exe")
    kwargs = {}
    if os.name != "nt":
        kwargs["start_new_session"] = True
    return subprocess.Popen(
        [server_exe, "--server-path=.\\"],
        cwd=test_dir,
        **kwargs
    )


# ---------------------------------------------------------------------------
# Port helpers
# ---------------------------------------------------------------------------

def wait_for_port(port: int, timeout: float = 10) -> bool:
    """Return True once TCP port is accepting connections, False on timeout."""
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=1):
                return True
        except (socket.timeout, ConnectionRefusedError):
            time.sleep(0.1)
    return False


def start_dummy_listener(port: int) -> socket.socket:
    """Bind a TCP listener on *port* and keep every inbound connection open.

    Connections are held until the server socket is closed, which matches the
    behaviour of a real Minecraft server. Closing them immediately causes
    handleForward's io.Copy goroutines to get EOF right away, making the
    tracker deregister the port before any test can query it.

    Returns the server socket (caller must close it in teardown).
    """
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    s.bind(("127.0.0.1", port))
    s.listen(5)

    live_conns: list = []

    def _loop():
        try:
            while True:
                conn, _ = s.accept()
                live_conns.append(conn)  # keep reference so conn stays open
        except Exception:
            pass
        finally:
            for c in live_conns:
                try:
                    c.close()
                except Exception:
                    pass

    threading.Thread(target=_loop, daemon=True).start()
    return s


def free_local_port() -> int:
    """Return an OS-assigned free local port number."""
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


# ---------------------------------------------------------------------------
# SSH askpass helper
# ---------------------------------------------------------------------------

def _make_askpass(test_dir: str, password: str, name: str) -> str:
    """Write a Windows askpass .bat file and return its path."""
    path = os.path.join(test_dir, name)
    with open(path, "w") as f:
        f.write(f"@echo off\necho {password}\n")
    return path


# ---------------------------------------------------------------------------
# High-level SSH helper
# ---------------------------------------------------------------------------

def ssh(
    *,
    username: str,
    password: str,
    test_dir: str,
    fwd_ports: "list[tuple[int,int]]" = [],
    host: str = "localhost",
    inputs: "list[str]" = [],
    extra_flags: "list[str]" = [],
    capture: bool = True,
    timeout: float = 10,
) -> "tuple[Optional[str], Optional[str], int]":
    """Open an SSH session, optionally forward ports, send inputs, and return output.

    Parameters
    ----------
    username, password : str
        Credentials for the session.
    test_dir : str
        Directory where the askpass .bat file will be written.
    fwd_ports : list of (local_port, remote_port) tuples
        Each entry becomes a ``-L local:127.0.0.1:remote`` flag.
    host : str
        SSH host (default ``localhost``).
    inputs : list[str]
        Lines sent to stdin, each automatically newline-terminated.
    extra_flags : list[str]
        Appended verbatim to the ssh command line.
    capture : bool
        If True, stdout/stderr are captured and returned.
        If False, the Popen handle is returned instead of text output
        (useful for long-running port-forward sessions).
    timeout : float
        communicate() timeout in seconds (only used when capture=True).

    Returns (when capture=True)
    ---------------------------
    (stdout, stderr, returncode)

    Returns (when capture=False)
    ----------------------------
    The live Popen object; caller is responsible for cleanup.
    """
    askpass_name = f"_askpass_{username}_{os.getpid()}.bat"
    askpass_path = _make_askpass(test_dir, password, askpass_name)

    env = os.environ.copy()
    env["SSH_ASKPASS"] = askpass_path
    env["SSH_ASKPASS_REQUIRE"] = "force"

    cmd = [
        "ssh",
        "-p", str(SSH_PORT),
        "-o", "StrictHostKeyChecking=no",
        "-o", "UserKnownHostsFile=NUL",
    ]
    for local, remote in fwd_ports:
        cmd += ["-L", f"{local}:127.0.0.1:{remote}"]
    cmd += ["-T"] # Disable pseudo-terminal allocation for better piping
    cmd += extra_flags
    cmd.append(f"{username}@{host}")

    if capture:
        stdin_data = "".join(line if line.endswith("\n") else line + "\n"
                             for line in inputs)
        
        proc = subprocess.Popen(
            cmd, env=env,
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            bufsize=1,
        )
        
        stdout_data = []
        stderr_data = []
        
        def _read_stdout():
            try:
                for line in proc.stdout:
                    stdout_data.append(line)
            except Exception: pass

        def _read_stderr():
            try:
                for line in proc.stderr:
                    stderr_data.append(line)
            except Exception: pass

        t_out = threading.Thread(target=_read_stdout, daemon=True)
        t_err = threading.Thread(target=_read_stderr, daemon=True)
        t_out.start()
        t_err.start()

        try:
            for line in inputs:
                if not line.endswith("\n"):
                    line += "\n"
                proc.stdin.write(line)
                proc.stdin.flush()
                time.sleep(0.2) # Delay for TUI processing
            
            proc.stdin.close()
            
            try:
                proc.wait(timeout=timeout)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
            
            t_out.join(timeout=1)
            t_err.join(timeout=1)
            
            return "".join(stdout_data), "".join(stderr_data), proc.returncode
        except Exception:
            proc.kill()
            return "".join(stdout_data), "".join(stderr_data), -1
        finally:
            _remove(askpass_path)
    else:
        proc = subprocess.Popen(cmd, env=env)
        # Caller must clean up; store askpass path so it can be removed later.
        proc._askpass_path = askpass_path  # type: ignore[attr-defined]
        return proc


def ssh_close(proc: subprocess.Popen) -> None:
    """Kill a non-capturing SSH process and remove its askpass file."""
    proc.kill()
    proc.wait()
    _remove(getattr(proc, "_askpass_path", None))


def _remove(path: Optional[str]) -> None:
    if path and os.path.exists(path):
        try:
            os.remove(path)
        except OSError:
            pass
