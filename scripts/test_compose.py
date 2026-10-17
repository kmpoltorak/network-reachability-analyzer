import http.server
from pathlib import Path
import socket
import tempfile
import threading
import unittest
import urllib.request

from scripts.compose import read_environment, wait_ready


class ComposeBootstrapTests(unittest.TestCase):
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
