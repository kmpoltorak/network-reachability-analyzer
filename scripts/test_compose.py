import http.server
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest.mock import patch
import urllib.request
import urllib.parse

from scripts.compose import prepare_environment, read_environment, wait_ready


class ComposeBootstrapTests(unittest.TestCase):
    def setUp(self):
        environment = {
            key: value
            for key, value in os.environ.items()
            if not key.startswith(("NRA_", "POSTGRES_", "COMPOSE_"))
        }
        isolated = patch.dict(os.environ, environment, clear=True)
        isolated.start()
        self.addCleanup(isolated.stop)

    def test_invalid_url_fails_without_exposing_credentials(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "scripts").mkdir()
            script = Path(__file__).with_name("compose.py")
            shutil.copy2(script, root / "scripts" / "compose.py")
            path = root / ".env"
            path.write_text(
                "NRA_ADMIN_PASSWORD=local-test-admin-password\n"
                "NRA_DATABASE_URL=postgres://user:private-test-marker@[invalid/db\n"
            )
            path.chmod(0o600)
            result = subprocess.run(
                [sys.executable, str(root / "scripts" / "compose.py"), "start"],
                capture_output=True,
                text=True,
                timeout=20,
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("Compose setup failed (ValueError)", result.stderr)
            self.assertNotIn("private-test-marker", result.stdout + result.stderr)
            self.assertNotIn("Traceback", result.stderr)

    def test_shell_override_is_used_without_rewriting_environment_file(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / ".env"
            original = prepare_environment(path)
            contents = path.read_bytes()
            url = "postgres://nra:remote-test-password@db.example.net:5432/monitoring?sslmode=verify-full"
            with patch.dict(os.environ, {"NRA_DATABASE_URL": url}):
                effective = prepare_environment(path)
            self.assertEqual(effective["NRA_DATABASE_URL"], url)
            self.assertEqual(path.read_bytes(), contents)
            self.assertNotEqual(original["NRA_DATABASE_URL"], url)

    def test_new_environment_selects_local_database_and_keeps_credentials(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / ".env"
            values = prepare_environment(path)
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            url = urllib.parse.urlsplit(values["NRA_DATABASE_URL"])
            self.assertEqual(url.hostname, "postgres")
            self.assertEqual(url.password, values["POSTGRES_PASSWORD"])
            original = path.read_bytes()
            self.assertEqual(prepare_environment(path), values)
            self.assertEqual(path.read_bytes(), original)

    def test_compose_uses_selected_database_and_requires_a_url(self):
        root = Path(__file__).resolve().parents[1]
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / ".env"
            command = [
                "docker",
                "compose",
                "-f",
                str(root / "compose.yaml"),
                "--env-file",
                str(path),
            ]
            for url, profiles, expected in [
                (
                    "postgres://nra:local-test-password@postgres:5432/nra?sslmode=disable",
                    ["--profile", "local-db"],
                    {"controller", "postgres"},
                ),
                (
                    "postgres://nra:remote-test-password@db.example.net:5432/monitoring?sslmode=verify-full",
                    [],
                    {"controller"},
                ),
            ]:
                path.write_text(
                    "NRA_ADMIN_PASSWORD=local-test-admin-password\nNRA_DATABASE_URL="
                    + url
                    + "\n"
                )
                path.chmod(0o600)
                if profiles:
                    with path.open("a") as output:
                        output.write("POSTGRES_PASSWORD=local-test-password\n")
                values = prepare_environment(path)
                self.assertEqual(values["NRA_DATABASE_URL"], url)
                result = subprocess.run(
                    command + profiles + ["config", "--format", "json"],
                    check=True,
                    capture_output=True,
                    text=True,
                    timeout=20,
                )
                model = json.loads(result.stdout)
                self.assertEqual(set(model["services"]), expected)
                self.assertEqual(
                    model["services"]["controller"]["environment"]["NRA_DATABASE_URL"],
                    url,
                )
                self.assertNotIn(
                    "postgres", model["services"]["controller"].get("depends_on", {})
                )
            path.write_text("NRA_ADMIN_PASSWORD=local-test-admin-password\n")
            with self.assertRaisesRegex(RuntimeError, "NRA_DATABASE_URL"):
                prepare_environment(path)
            result = subprocess.run(
                command + ["config", "--format", "json"],
                capture_output=True,
                text=True,
                timeout=20,
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("NRA_DATABASE_URL", result.stderr)

    def test_example_environment_defaults_to_docker_database(self):
        root = Path(__file__).resolve().parents[1]
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / ".env"
            path.write_text(
                (root / ".env.example")
                .read_text()
                .replace(
                    "POSTGRES_PASSWORD=\n", "POSTGRES_PASSWORD=local-test-password\n"
                )
                .replace(
                    "NRA_ADMIN_PASSWORD=\n",
                    "NRA_ADMIN_PASSWORD=local-test-admin-password\n",
                )
            )
            result = subprocess.run(
                [
                    "docker",
                    "compose",
                    "-f",
                    str(root / "compose.yaml"),
                    "--env-file",
                    str(path),
                    "--profile",
                    "local-db",
                    "config",
                    "--format",
                    "json",
                ],
                check=True,
                capture_output=True,
                text=True,
                timeout=20,
            )
            model = json.loads(result.stdout)
            url = urllib.parse.urlsplit(
                model["services"]["controller"]["environment"]["NRA_DATABASE_URL"]
            )
            self.assertEqual(url.hostname, "postgres")
            self.assertEqual(
                url.password,
                model["services"]["postgres"]["environment"]["POSTGRES_PASSWORD"],
            )

    def test_local_database_requires_its_password(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / ".env"
            path.write_text(
                "NRA_ADMIN_PASSWORD=local-test-admin-password\n"
                "NRA_DATABASE_URL=postgres://nra@postgres:5432/nra\n"
            )
            path.chmod(0o600)
            with self.assertRaisesRegex(RuntimeError, "POSTGRES_PASSWORD"):
                prepare_environment(path)

    def test_retries_reset_connections_until_controller_is_ready(self):
        class ResetThenReady(http.server.BaseHTTPRequestHandler):
            calls = 0

            def do_GET(self):
                type(self).calls += 1
                if self.calls < 3:
                    self.connection.shutdown(socket.SHUT_RDWR)
                    self.connection.close()
                    return
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b'{"status":"ready"}')

            def log_message(self, *_args):
                pass

        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), ResetThenReady)
        thread = threading.Thread(target=server.serve_forever)
        thread.start()
        try:
            base = "http://127.0.0.1:" + str(server.server_port)
            wait_ready(urllib.request.build_opener(), base, attempts=4, delay=0)
            self.assertEqual(ResetThenReady.calls, 3)
        finally:
            server.shutdown()
            server.server_close()
            thread.join()

    def test_environment_file_must_be_private(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / ".env"
            path.write_text("NRA_ADMIN_USER=admin\n")
            path.chmod(0o644)
            with self.assertRaises(RuntimeError):
                read_environment(path)
            path.chmod(0o600)
            self.assertEqual(read_environment(path), {"NRA_ADMIN_USER": "admin"})


if __name__ == "__main__":
    unittest.main()
