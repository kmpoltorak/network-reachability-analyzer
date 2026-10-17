#!/usr/bin/env python3
"""Exercise a real Compose deployment using only its private network targets."""

import argparse
import http.cookiejar
import json
from pathlib import Path
import subprocess
import time
import urllib.error
import urllib.request


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--engine", choices=["docker", "podman"], default="docker")
    args = parser.parse_args()
    root = Path(__file__).resolve().parents[1]
    values = dict(line.split("=", 1) for line in (root / ".env").read_text().splitlines() if line and not line.startswith("#"))
    base = "http://127.0.0.1:" + values.get("NRA_PORT", "8080")
    opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
    csrf = ""

    def request(path, method="GET", body=None):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(base + "/api/v1" + path, data, method=method, headers={
            "Content-Type": "application/json", "X-CSRF-Token": csrf,
        })
        with opener.open(req, timeout=10) as response:
            return json.load(response)

    session = request("/auth/login", "POST", {"username": values["NRA_ADMIN_USER"], "password": values["NRA_ADMIN_PASSWORD"]})
    csrf = session["csrf_token"]

    def eventually(description, check):
        for _ in range(90):
            try:
                result = check()
                if result:
                    return result
            except (urllib.error.URLError, TimeoutError, OSError):
                pass
            time.sleep(1)
        raise AssertionError("Timed out: " + description)

    agents = eventually("two registered agents", lambda: request("/agents")["items"] if request("/agents")["total"] == 2 else None)
    request("/policies/smoke", "PUT", {
        "name": "Private network smoke test", "mode": "replicated", "replicas": 2, "quorum": 2,
        "interval_seconds": 5, "timeout_ms": 500, "freshness_seconds": 30, "selector": {},
    })
    endpoint = request("/endpoints", "POST", {
        "name": "Private controller listener", "host": "controller", "port": 8080,
        "enabled": True, "policy_id": "smoke", "labels": {"test": "compose"},
    })
    path = "/endpoints/" + endpoint["id"]
    eventually("replicated TCP success", lambda: request(path)["state"] == "UP")
    observations = request(path + "/observations")["items"]
    assert len(observations) == 2, "Expected observations from both agents"

    # Change only the private target port; no external networks are probed.
    endpoint["port"] = 1
    request(path, "PUT", endpoint)
    eventually("replicated connection refusal", lambda: request(path)["state"] == "DOWN")
    incident = eventually("deterministic endpoint incident", lambda: next((i for i in request("/incidents?status=OPEN")["items"] if endpoint["id"] in i["evidence"]["endpoint_ids"]), None))
    assert incident["classification"] == "POSSIBLE_ENDPOINT_FAILURE"
    request("/incidents/" + incident["id"] + "/actions", "POST", {"action": "acknowledge", "note": "Compose smoke test"})

    command = [args.engine, "compose", "--project-directory", str(root), "--env-file", str(root / ".env")]
    subprocess.run(command + ["restart", "controller"], check=True, timeout=60)
    eventually("controller restart preserves endpoint state", lambda: request(path)["state"] == "DOWN")
    request("/agents/" + agents[0]["id"], "PUT", {"enabled": False})
    eventually("missing replica yields UNKNOWN", lambda: request(path)["state"] == "UNKNOWN")
    request("/agents/" + agents[0]["id"], "PUT", {"enabled": True})
    request("/incidents/" + incident["id"] + "/actions", "POST", {"action": "resolve", "note": "Smoke test completed"})
    request(path, "DELETE")
    print("Compose monitoring, replication, incidents, restart and missing-agent checks passed.")


if __name__ == "__main__":
    main()
