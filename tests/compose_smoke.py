#!/usr/bin/env python3
"""Exercise a real Compose deployment using only its private network targets."""

import http.cookiejar
import json
import os
from pathlib import Path
import subprocess
import time
import urllib.error
import urllib.request
import urllib.parse


def main():
    root = Path(__file__).resolve().parents[1]
    values = dict(
        line.split("=", 1)
        for line in (root / ".env").read_text().splitlines()
        if line and not line.startswith("#")
    )
    base = "http://127.0.0.1:" + os.environ.get(
        "NRA_PORT", values.get("NRA_PORT", "8080")
    )
    opener = urllib.request.build_opener(
        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())
    )
    csrf = ""

    def request(path, method="GET", body=None):
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(
            base + "/api/v1" + path,
            data,
            method=method,
            headers={
                "Content-Type": "application/json",
                "X-CSRF-Token": csrf,
            },
        )
        with opener.open(req, timeout=10) as response:
            return json.load(response)

    session = request(
        "/auth/login",
        "POST",
        {
            "username": values["NRA_ADMIN_USER"],
            "password": values["NRA_ADMIN_PASSWORD"],
        },
    )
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

    agents = eventually(
        "two registered agents",
        lambda: (
            request("/agents")["items"] if request("/agents")["total"] == 2 else None
        ),
    )
    request(
        "/policies/smoke",
        "PUT",
        {
            "name": "Private network smoke test",
            "mode": "replicated",
            "replicas": 2,
            "quorum": 2,
            "interval_seconds": 5,
            "timeout_ms": 500,
            "freshness_seconds": 30,
            "selector": {},
        },
    )
    endpoint = request(
        "/endpoints",
        "POST",
        {
            "name": "Private controller listener",
            "host": "controller",
            "port": 8080,
            "enabled": True,
            "policy_id": "smoke",
            "labels": {"test": "compose"},
        },
    )
    path = "/endpoints/" + endpoint["id"]
    eventually("replicated TCP success", lambda: request(path)["state"] == "UP")
    observations = request(path + "/observations")["items"]
    assert len(observations) == 2, "Expected observations from both agents"

    # Change only the private target port; no external networks are probed.
    endpoint["port"] = 1
    request(path, "PUT", endpoint)
    eventually(
        "replicated connection refusal", lambda: request(path)["state"] == "DOWN"
    )
    incident = eventually(
        "deterministic endpoint incident",
        lambda: next(
            (
                i
                for i in request("/incidents?status=OPEN")["items"]
                if endpoint["id"] in i["evidence"]["endpoint_ids"]
            ),
            None,
        ),
    )
    assert incident["classification"] == "POSSIBLE_ENDPOINT_FAILURE"
    request(
        "/incidents/" + incident["id"] + "/actions",
        "POST",
        {"action": "acknowledge", "note": "Compose smoke test"},
    )

    command = [
        "docker",
        "compose",
        "-f",
        str(root / "compose.yaml"),
        "--env-file",
        str(root / ".env"),
    ]
    subprocess.run(command + ["restart", "controller"], check=True, timeout=60)
    eventually(
        "controller restart preserves endpoint state",
        lambda: request(path)["state"] == "DOWN",
    )
    request("/agents/" + agents[0]["id"], "PUT", {"enabled": False})
    eventually(
        "missing replica yields UNKNOWN", lambda: request(path)["state"] == "UNKNOWN"
    )
    request("/agents/" + agents[0]["id"], "PUT", {"enabled": True})
    request(
        "/incidents/" + incident["id"] + "/actions",
        "POST",
        {"action": "resolve", "note": "Smoke test completed"},
    )
    request(path, "DELETE")

    # Point the real controller at another database through the same variable
    # used for a remote PostgreSQL service. The local fixture stays separate.
    subprocess.run(
        command + ["exec", "-T", "postgres", "createdb", "-U", "nra", "nra_selected"],
        check=True,
        timeout=20,
    )
    selected = urllib.parse.urlsplit(values["NRA_DATABASE_URL"])
    selected = selected._replace(path="/nra_selected").geturl()
    environment = dict(os.environ, NRA_DATABASE_URL=selected)
    subprocess.run(
        command
        + [
            "up",
            "-d",
            "--force-recreate",
            "--wait",
            "--wait-timeout",
            "90",
            "controller",
        ],
        env=environment,
        check=True,
        timeout=120,
    )
    session = request(
        "/auth/login",
        "POST",
        {
            "username": values["NRA_ADMIN_USER"],
            "password": values["NRA_ADMIN_PASSWORD"],
        },
    )
    csrf = session["csrf_token"]
    assert (
        request("/agents")["total"] == 0
    ), "Controller ignored the selected database URL"
    assert (
        request("/endpoints")["total"] == 0
    ), "Selected database should have no imported targets"
    result = subprocess.run(
        command
        + [
            "exec",
            "-T",
            "postgres",
            "psql",
            "-U",
            "nra",
            "-d",
            "nra_selected",
            "-Atc",
            "SELECT count(*) FROM operators",
        ],
        check=True,
        capture_output=True,
        text=True,
        timeout=20,
    )
    assert (
        result.stdout.strip() == "1"
    ), "Controller did not migrate/bootstrap the selected database"
    print(
        "Compose monitoring, replication, incidents, restart and missing-agent checks passed."
    )
    print("Configured database URL selection, migrations and controller login passed.")


if __name__ == "__main__":
    main()
