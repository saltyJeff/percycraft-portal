# PercyCraft Testing Harness

This directory contains the integration tests for the PercyCraft portal.

## Prerequisites

1. **Python 3.10+**
2. **Minecraft Server**: You must provide a `minecraft.jar` in this directory.
3. **EULA**: You must have a `eula.txt` with `eula=true` to indicate agreement with the Minecraft EULA.
4. **Go**: Required to build the portal binary.

## Setup

Install the required Python dependencies:

```bash
pip install -r requirements.txt
```

## Running Tests

To run the tests, simply execute `pytest` from this directory or the project root:

```bash
pytest test/
```

### What happens automatically:
- **Build**: The Go binary is automatically built and placed in the `test/` directory as `server.exe`.
- **Config**: A `percycraft.toml` is generated with a fresh bcrypt-hashed password (`admin`/`admin`).
- **Checks**: The harness verifies the existence of `minecraft.jar`, `server.properties`, and `eula.txt` (accepted) before running.

## Test Structure

- `conftest.py`: Global setup, teardown, and fixtures.
- `test_helper.py`: Shared utilities for SSH, process management, and port checking.
- `test_*.py`: Individual test suites.
- `consts.py`: Shared constants between Go and Python.

## SSH Testing

The tests use the system's underlying `ssh` binary. A custom Python-based `SSH_ASKPASS` handler is used to provide credentials without requiring `sshpass`.
