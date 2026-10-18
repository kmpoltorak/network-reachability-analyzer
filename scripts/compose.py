#!/usr/bin/env python3
"""Bootstrap Compose using the real API; no tokens or passwords are printed."""

import argparse
import http.cookiejar
import json
import os
from pathlib import Path
import secrets
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request


def read_environment(path):
    if path.stat().st_mode & 0o077:
        raise RuntimeError(".env must be private: chmod 600 .env")
    values = {}
    for line in path.read_text().splitlines():
        if line and not line.startswith("#") and "=" in line:
            key, value = line.split("=", 1)
            values[key] = value.strip().strip("\"'")
    return values


def wait_ready(opener, base, attempts=90, delay=1):
    # Published container ports may reset before the application has bound its
    # listener. Treat that short startup window like a refused connection.
    for _ in range(attempts):
        try:
            with opener.open(base + "/readyz", timeout=3) as response:
                if response.status == 200:
                    return
        except (urllib.error.URLError, TimeoutError, OSError):
            time.sleep(delay)
    raise RuntimeError("Controller did not become ready within the retry budget")


def prepare_environment(environment_file):
    if not environment_file.exists():
        database_password = secrets.token_hex(24)
        descriptor = os.open(
            environment_file, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600
        )
        with os.fdopen(descriptor, "w") as output:
            output.write(
                f"POSTGRES_PASSWORD={database_password}\n"
                f"NRA_DATABASE_URL=postgres://nra:{database_password}"
                "@postgres:5432/nra?sslmode=disable\n"
                "NRA_ADMIN_USER=admin\n"
                f"NRA_ADMIN_PASSWORD={secrets.token_hex(24)}\n"
                f"NRA_METRICS_TOKEN={secrets.token_hex(32)}\n"
            )
    values = read_environment(environment_file)
    # Match Compose's process-environment precedence without rewriting the file.
    values.update(
        {
            key: value
            for key, value in os.environ.items()
            if key.startswith("NRA_") or key == "POSTGRES_PASSWORD"
        }
    )
    for key in ("NRA_DATABASE_URL", "NRA_ADMIN_PASSWORD"):
        if not values.get(key):
            raise RuntimeError(f"Set {key} in the private .env file")
    if urllib.parse.urlsplit(
        values["NRA_DATABASE_URL"]
    ).hostname == "postgres" and not values.get("POSTGRES_PASSWORD"):
        raise RuntimeError("Set POSTGRES_PASSWORD for the optional local database")
    return values


def start(root):
    environment_file = root / ".env"
    values = prepare_environment(environment_file)
    command = [
        "docker",
        "compose",
        "-f",
        str(root / "compose.yaml"),
        "--env-file",
        str(environment_file),
    ]
    # Explicitly targeting the optional service activates its local-db profile.
    # Remote URLs do not start it or require a local database password.
    if urllib.parse.urlsplit(values["NRA_DATABASE_URL"]).hostname == "postgres":
        subprocess.run(
            command + ["up", "-d", "--wait", "--wait-timeout", "90", "postgres"],
            check=True,
            timeout=120,
        )
    subprocess.run(
        command + ["up", "-d", "--build", "controller"], check=True, timeout=900
    )
    base = "http://127.0.0.1:" + os.environ.get(
        "NRA_PORT", values.get("NRA_PORT", "8080")
    )
    opener = urllib.request.build_opener(
        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())
    )
    wait_ready(opener, base)

    def request(path, body, csrf=""):
        data = json.dumps(body).encode()
        request = urllib.request.Request(
            base + "/api/v1" + path,
            data,
            headers={
                "Content-Type": "application/json",
                "X-CSRF-Token": csrf,
            },
        )
        with opener.open(request, timeout=20) as response:
            return json.load(response)

    session = request(
        "/auth/login",
        {
            "username": os.environ.get(
                "NRA_ADMIN_USER", values.get("NRA_ADMIN_USER", "admin")
            ),
            "password": os.environ.get(
                "NRA_ADMIN_PASSWORD", values["NRA_ADMIN_PASSWORD"]
            ),
        },
    )
    # Keep provisioning credentials until the agents have persisted identities.
    # Re-running start uses their volumes and never replaces those identities.
    for region in ("west", "east"):
        key = "NRA_PROVISION_TOKEN_" + region.upper()
        if not values.get(key):
            result = request(
                "/agents/provision",
                {
                    "name": "compose-" + region,
                    "region": region,
                    "network": "compose-" + region,
                    "capacity": 32,
                    "labels": {"deployment": "compose"},
                    "capabilities": ["tcp"],
                },
                session["csrf_token"],
            )
            with environment_file.open("a") as output:
                output.write(key + "=" + result["provision_token"] + "\n")
    subprocess.run(
        command + ["--profile", "agents", "up", "-d", "--build"],
        check=True,
        timeout=900,
    )
    print(f"Controller: {base}")
    print("Read the administrator credentials from the private .env file.")
    print("No endpoints are created automatically. Add only authorized targets.")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["start"])
    parser.parse_args()
    try:
        start(Path(__file__).resolve().parents[1])
    except (
        OSError,
        RuntimeError,
        ValueError,
        subprocess.SubprocessError,
        urllib.error.URLError,
    ) as error:
        # URLs, credentials and response bodies are deliberately not included.
        raise SystemExit(
            f"Compose setup failed ({type(error).__name__}). Check container logs and private configuration."
        )


if __name__ == "__main__":
    main()
