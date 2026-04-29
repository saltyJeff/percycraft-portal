import consts
import os
import uuid
import random
import string
import unittest

from test_helper import (
    kill_proc_tree, start_server, wait_for_port, ssh,
)


def _enroll_user(test_dir: str) -> "tuple[str, str]":
    username = f"user_{uuid.uuid4().hex[:8]}"
    password = "".join(random.choices(string.ascii_letters + string.digits, k=12))
    stdout, _, _ = ssh(
        username="enroll", password="enroll",
        test_dir=test_dir,
        inputs=[username, password],
    )
    assert "Success: Enrollment complete!" in stdout, f"Enrollment failed: {stdout!r}"
    return username, password


class TestEnrollFlow(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.test_dir = os.path.abspath(os.path.dirname(__file__))
        cls.server_proc = start_server(cls.test_dir)
        if not wait_for_port(consts.SSH_PORT):
            kill_proc_tree(cls.server_proc)
            raise RuntimeError("SSH server failed to start on port consts.SSH_PORT")

    @classmethod
    def tearDownClass(cls):
        kill_proc_tree(cls.server_proc)

    def test_enroll_flow(self):
        username, password = _enroll_user(self.test_dir)

        # Duplicate username should be rejected
        stdout, _, _ = ssh(
            username="enroll", password="enroll",
            test_dir=self.test_dir,
            inputs=[username, "wrongpass"],
        )
        self.assertIn("Rejected: Username already taken.", stdout)


if __name__ == "__main__":
    unittest.main()
