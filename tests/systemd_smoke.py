#!/usr/bin/env python3
"""Verify the installed Linux service against a real local controller and TCP target."""

import hashlib
import http.cookiejar
import json
import os
from pathlib import Path
import secrets
import socketserver
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request

from scripts.compose import wait_ready


def main():
    root = Path(__file__).resolve().parents[1]
    base = "http://127.0.0.1:18080"
    opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
    password = secrets.token_hex(24)
    environment = dict(os.environ,
        NRA_DATABASE_URL=os.environ["NRA_TEST_DATABASE_URL"],
        NRA_ADMIN_USER="systemd-test", NRA_ADMIN_PASSWORD=password,
        NRA_LISTEN="127.0.0.1:18080", NRA_SECURE_COOKIES="false",
    )
    csrf = ""

    def request(path, method="GET", body=None):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(base + "/api/v1" + path, data, method=method, headers={
            "Content-Type": "application/json", "X-CSRF-Token": csrf,
        })
        with opener.open(req, timeout=10) as response:
            return json.load(response)

    def eventually(check):
        for _ in range(45):
            if check():
                return
            time.sleep(1)
        raise AssertionError("Native service did not reach the expected state")

    def systemctl(*arguments, capture=False):
        return subprocess.run(["sudo", "systemctl", *arguments], check=True,
            timeout=40, capture_output=capture, text=True)

    class Target(socketserver.BaseRequestHandler):
        def handle(self):
            self.request.close()

    target = socketserver.ThreadingTCPServer(("127.0.0.1", 0), Target)
    thread = threading.Thread(target=target.serve_forever)
    thread.start()
    controller = subprocess.Popen([str(root / "bin/controller")], env=environment)
    installed = False
    try:
        wait_ready(opener, base)
        csrf = request("/auth/login", "POST", {"username": "systemd-test", "password": password})["csrf_token"]
        provision = request("/agents/provision", "POST", {
            "name": "systemd-smoke", "region": "test", "network": "loopback",
            "capacity": 4, "labels": {}, "capabilities": ["tcp"],
        })
        subprocess.run(["sudo", "sh", "scripts/install-agent.sh", "bin/nra-agent-linux-amd64", "--no-start"], check=True, timeout=60)
        installed = True
        subprocess.run(["systemd-analyze", "verify", "deployments/systemd/nra-agent.service"], check=True, timeout=30)
        with tempfile.TemporaryDirectory() as directory:
            config = Path(directory) / "agent.yaml"
            config.write_text(
                "controller: " + base + "\nallow_http: true\n"
                "state_file: /var/lib/nra-agent/agent-state.json\n"
                "concurrency: 4\nbatch_size: 4\npoll_seconds: 1\n"
            )
            env_file = Path(directory) / "agent.env"
            env_file.write_text("NRA_PROVISION_TOKEN=" + provision["provision_token"] + "\n")
            env_file.chmod(0o600)
            subprocess.run(["sudo", "install", "-o", "root", "-g", "nra-agent", "-m", "0640", str(config), "/etc/nra-agent/agent.yaml"], check=True)
            subprocess.run(["sudo", "install", "-o", "root", "-g", "root", "-m", "0600", str(env_file), "/etc/nra-agent/agent.env"], check=True)
            config_hash = hashlib.sha256(config.read_bytes()).hexdigest()
        systemctl("start", "nra-agent")
        eventually(lambda: request("/agents")["total"] == 1)
        identity = request("/agents")["items"][0]["id"]
        assert systemctl("is-enabled", "nra-agent", capture=True).stdout.strip() == "enabled"
        request("/policies/native", "PUT", {
            "name": "Native smoke", "mode": "sharded", "replicas": 1, "quorum": 1,
            "interval_seconds": 5, "timeout_ms": 500, "freshness_seconds": 30, "selector": {},
        })
        endpoint = request("/endpoints", "POST", {
            "host": "127.0.0.1", "port": target.server_address[1], "enabled": True, "policy_id": "native",
        })
        eventually(lambda: request("/endpoints/" + endpoint["id"])["state"] == "UP")
        before = systemctl("show", "-p", "MainPID", "--value", "nra-agent", capture=True).stdout.strip()
        systemctl("kill", "--signal=SIGKILL", "--kill-whom=main", "nra-agent")
        eventually(lambda: systemctl("show", "-p", "MainPID", "--value", "nra-agent", capture=True).stdout.strip() not in ("0", before))
        assert request("/agents")["total"] == 1
        assert request("/agents")["items"][0]["id"] == identity
        permissions = subprocess.run(["sudo", "stat", "-c", "%a %U %G", "/var/lib/nra-agent/agent-state.json"], check=True, capture_output=True, text=True).stdout.strip()
        assert permissions == "600 nra-agent nra-agent", permissions
        subprocess.run(["sudo", "sh", "scripts/install-agent.sh", "bin/nra-agent-linux-amd64"], check=True, timeout=60)
        installed_hash = subprocess.run(["sudo", "sha256sum", "/etc/nra-agent/agent.yaml"], check=True, capture_output=True, text=True).stdout.split()[0]
        assert installed_hash == config_hash, "Upgrade replaced configuration"
        assert request("/agents")["total"] == 1
        print("Linux service startup, real TCP checks, crash restart, identity, permissions and upgrade passed.")
    finally:
        try:
            if installed:
                subprocess.run(["sudo", "sh", "scripts/uninstall-agent.sh"], check=True, timeout=60)
                assert not Path("/etc/systemd/system/nra-agent.service").exists()
                subprocess.run(["sudo", "test", "-f", "/var/lib/nra-agent/agent-state.json"], check=True)
        finally:
            try:
                controller.terminate()
                controller.wait(timeout=30)
            finally:
                target.shutdown()
                target.server_close()
                thread.join()


if __name__ == "__main__":
    main()
