"""Private TCP target and webhook receiver for runtime validation only."""

import http.server
import json
import socketserver
import threading
import time


class Check(socketserver.BaseRequestHandler):
    def handle(self):
        # TCP establishment is the measurement; no application bytes are needed.
        pass


class Webhook(http.server.BaseHTTPRequestHandler):
    received = []

    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0"))
        if length > 1048576:
            self.send_error(413)
            return
        self.rfile.read(length)
        type(self).received.append(time.time())
        self.send_response(204)
        self.end_headers()

    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps({"notifications": self.received}).encode())

    def log_message(self, *_args):
        pass


if __name__ == "__main__":
    socketserver.TCPServer.allow_reuse_address = True
    socketserver.TCPServer.request_queue_size = 512
    with socketserver.TCPServer(("0.0.0.0", 8080), Check) as tcp:
        threading.Thread(target=tcp.serve_forever, daemon=True).start()
        http.server.HTTPServer(("0.0.0.0", 8081), Webhook).serve_forever()
