"""Exercise isolated Docker processes, resource use, failover and backup restore."""

import argparse
import datetime
import http.cookiejar
import json
from pathlib import Path
import platform
import re
import secrets
import statistics
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request

from scripts.compose import wait_ready


def memory_bytes(value):
    number, unit = re.fullmatch(r"([0-9.]+)([A-Za-z]+)", value.strip()).groups()
    scale = {
        "B": 1,
        "KiB": 1024,
        "MiB": 1024**2,
        "GiB": 1024**3,
        "kB": 1000,
        "MB": 1000**2,
        "GB": 1000**3,
    }
    return int(float(number) * scale[unit])


def configuration(root, directory, project, count, password):
    database = f"postgres://nra:{password}@postgres:5432/nra?sslmode=disable"
    controller = {
        "image": project + "-controller",
        "build": {"context": str(root), "target": "controller"},
        "environment": {
            "NRA_LISTEN": "0.0.0.0:8080",
            "NRA_DATABASE_URL": database,
            "NRA_ADMIN_PASSWORD": password,
            "NRA_SECURE_COOKIES": "false",
            "NRA_BATCH_SIZE": "200",
            "NRA_LEASE_SECONDS": "65",
            "NRA_AGENT_DEAD_SECONDS": "45",
            "NRA_LLM_ENABLED": "false",
            "HTTP_PROXY": "",
            "HTTPS_PROXY": "",
            "ALL_PROXY": "",
            "NO_PROXY": "*",
        },
        "read_only": True,
        "cap_drop": ["ALL"],
        "security_opt": ["no-new-privileges:true"],
        "depends_on": {"postgres": {"condition": "service_healthy"}},
    }
    services = {
        "postgres": {
            "image": "postgres:17-alpine",
            "environment": {
                "POSTGRES_USER": "nra",
                "POSTGRES_DB": "nra",
                "POSTGRES_PASSWORD": password,
            },
            "volumes": ["database:/var/lib/postgresql/data"],
            "healthcheck": {
                "test": ["CMD", "pg_isready", "-U", "nra", "-d", "nra"],
                "interval": "2s",
                "timeout": "2s",
                "retries": 30,
            },
        },
        "controller": controller,
        "controller-two": controller.copy(),
        "target": {
            "image": "python:3.14-alpine",
            "command": ["python", "/target.py"],
            "volumes": [str(root / "tests/runtime_target.py") + ":/target.py:ro"],
            "networks": {"default": {"ipv4_address": "198.51.100.10"}},
            "read_only": True,
            "cap_drop": ["ALL"],
        },
    }
    volumes = {"database": {}}
    hosts = {f"target-{i}.example.net": "198.51.100.10" for i in range(count)}
    for name in ("west", "east", "north"):
        service = "agent-" + name
        volumes[service] = {}
        services[service] = {
            "image": project + "-agent",
            "build": {"context": str(root), "target": "agent"},
            "environment": {
                "NRA_CONTROLLER": "http://"
                + ("controller" if name == "west" else "controller-two")
                + ":8080",
                "HTTP_PROXY": "",
                "HTTPS_PROXY": "",
                "ALL_PROXY": "",
                "NO_PROXY": "*",
            },
            "volumes": [
                str(directory / "agent.json") + ":/agent.json:ro",
                service + ":/var/lib/nra",
            ],
            "command": ["-config", "/agent.json"],
            "extra_hosts": hosts,
            "read_only": True,
            "cap_drop": ["ALL"],
            "security_opt": ["no-new-privileges:true"],
        }
    return {
        "services": services,
        "volumes": volumes,
        "networks": {
            "default": {"internal": True, "ipam": {"config": [{"subnet": "198.51.100.0/24"}]}}
        },
    }


class API:
    def __init__(self, base, password):
        self.base, self.csrf = base, ""
        self.opener = urllib.request.build_opener(
            urllib.request.ProxyHandler({}),
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()),
        )
        wait_ready(self.opener, base)
        self.csrf = self.request(
            "/auth/login", "POST", {"username": "admin", "password": password}
        )["csrf_token"]

    def request(self, path, method="GET", body=None):
        data = None if body is None else json.dumps(body).encode()
        request = urllib.request.Request(
            self.base + "/api/v1" + path,
            data,
            method=method,
            headers={"Content-Type": "application/json", "X-CSRF-Token": self.csrf},
        )
        with self.opener.open(request, timeout=20) as response:
            return json.load(response)

    def items(self, path):
        result, offset = [], 0
        while True:
            page = self.request(f"{path}{'&' if '?' in path else '?'}limit=200&offset={offset}")
            assert (
                page["items"] or not page["total"]
            ), "pagination stopped before the reported total"
            result.extend(page["items"])
            if len(result) >= page["total"]:
                return result
            offset += len(page["items"])


class Deployment:
    def __init__(self, root, directory, count):
        self.directory = directory
        self.project = "nra-runtime-" + secrets.token_hex(5)
        self.password = secrets.token_hex(24)
        self.file = directory / "compose.json"
        self.config = configuration(root, directory, self.project, count, self.password)
        self.command = ["docker", "compose", "-p", self.project, "-f", str(self.file)]
        self.samples, self.sample_errors = [], []
        self.stop_sampling = threading.Event()
        self.phase = "startup"
        self.sampler = None
        (directory / "agent.json").write_text(
            json.dumps(
                {
                    "allow_http": True,
                    "controller": "http://controller:8080",
                    "state_file": "/var/lib/nra/agent-state.json",
                    "concurrency": 64,
                    "batch_size": 64,
                    "poll_seconds": 1,
                }
            )
        )
        self.save()

    def save(self):
        self.file.write_text(json.dumps(self.config))
        self.file.chmod(0o600)

    def compose(self, *args, timeout=120):
        return subprocess.run(
            self.command + list(args), check=True, capture_output=True, text=True, timeout=timeout
        ).stdout.strip()

    def sql(self, query, database="nra"):
        return self.compose(
            "exec", "-T", "postgres", "psql", "-U", "nra", "-d", database, "-At", "-c", query
        )

    def api(self, service="controller"):
        # Linux hosts can reach their own internal bridge. Publishing ports on
        # an internal-only network is ignored by Docker; keep egress disabled.
        container = self.compose("ps", "-q", service)
        address = subprocess.run(
            [
                "docker",
                "inspect",
                "--format",
                "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}",
                container,
            ],
            check=True,
            capture_output=True,
            text=True,
            timeout=20,
        ).stdout.strip()
        return API("http://" + address + ":8080", self.password)

    def eventually(self, description, check, seconds=180):
        deadline = time.monotonic() + seconds
        while time.monotonic() < deadline:
            try:
                result = check()
                if result:
                    return result
            except (urllib.error.URLError, TimeoutError, OSError):
                pass
            time.sleep(1)
        raise AssertionError("Timed out: " + description)

    def collect_resources(self):
        while not self.stop_sampling.is_set():
            try:
                ids = self.compose("ps", "-q", timeout=20).splitlines()
                if ids:
                    output = subprocess.run(
                        ["docker", "stats", "--no-stream", "--format", "{{json .}}"] + ids,
                        check=True,
                        capture_output=True,
                        text=True,
                        timeout=20,
                    ).stdout
                    for line in output.splitlines():
                        sample = json.loads(line)
                        service = sample["Name"].removeprefix(self.project + "-").rsplit("-", 1)[0]
                        self.samples.append(
                            {
                                "phase": self.phase,
                                "service": service,
                                "cpu_percent": float(sample["CPUPerc"].rstrip("%")),
                                "memory_bytes": memory_bytes(sample["MemUsage"].split("/")[0]),
                            }
                        )
            except (
                subprocess.SubprocessError,
                OSError,
                ValueError,
                KeyError,
                AttributeError,
            ) as error:
                self.sample_errors.append(type(error).__name__)
            self.stop_sampling.wait(1)

    def close(self):
        self.stop_sampling.set()
        if self.sampler is not None:
            self.sampler.join(timeout=45)
        self.compose("down", "--volumes", "--remove-orphans", "--rmi", "local", timeout=120)
        images = subprocess.run(
            [
                "docker",
                "image",
                "ls",
                "--format",
                "{{.Repository}}:{{.Tag}}",
                "--filter",
                "reference=" + self.project + "-*",
            ],
            check=True,
            capture_output=True,
            text=True,
            timeout=20,
        ).stdout.splitlines()
        if images:
            subprocess.run(
                ["docker", "image", "rm"] + images, check=True, capture_output=True, timeout=30
            )
        if self.sampler is not None and self.sampler.is_alive():
            raise RuntimeError("resource sampler did not stop")


def policy(name, replicas=2, selector=None, timeout=500):
    return {
        "name": name,
        "mode": "replicated" if replicas > 1 else "sharded",
        "replicas": replicas,
        "quorum": replicas,
        "interval_seconds": 86400,
        "timeout_ms": timeout,
        "freshness_seconds": 172800,
        "selector": selector or {"runtime": "bulk"},
    }


def exercise(deployment, count):
    deployment.compose("build", "controller", "agent-west", timeout=900)
    deployment.compose(
        "up", "-d", "--build", "postgres", "controller", "controller-two", "target", timeout=900
    )
    first, second = deployment.api(), deployment.api("controller-two")
    deployment.sampler = threading.Thread(target=deployment.collect_resources, daemon=True)
    deployment.sampler.start()
    first.request("/policies/runtime", "PUT", policy("Private replicated runtime checks"))
    started = time.monotonic()
    endpoints = []
    for i in range(count):
        endpoints.append(
            first.request(
                "/endpoints",
                "POST",
                {
                    "host": f"target-{i}.example.net",
                    "port": 8080,
                    "name": f"Private target {i}",
                    "policy_id": "runtime",
                    "enabled": True,
                    "labels": {"runtime": "bulk"},
                },
            )
        )
    report = {
        "endpoints": count,
        "replicas": 2,
        "inventory_seconds": time.monotonic() - started,
        "configuration": {
            "controller_processes": 2,
            "agent_processes": 3,
            "agent_capacity": 64,
            "agent_poll_seconds": 1,
            "scheduler_batch": 200,
            "lease_seconds": 65,
        },
    }
    for name in ("west", "east", "north"):
        token = first.request(
            "/agents/provision",
            "POST",
            {
                "name": "runtime-" + name,
                "region": name,
                "network": name,
                "capacity": 64,
                "capabilities": ["tcp"],
                "labels": {"runtime": "bulk", "solo": "yes" if name == "west" else "no"},
            },
        )["provision_token"]
        deployment.config["services"]["agent-" + name]["environment"]["NRA_PROVISION_TOKEN"] = token
    deployment.save()
    deployment.phase = "first_round"
    started = time.monotonic()
    deployment.compose("up", "-d", "agent-west", "agent-east", "agent-north", timeout=120)
    deployment.eventually("three registered agents", lambda: first.request("/agents")["total"] == 3)
    deployment.eventually(
        "all replicated targets UP", lambda: second.request("/endpoints?state=UP")["total"] == count
    )
    report["first_round_seconds"] = time.monotonic() - started
    observations = int(deployment.sql("SELECT count(*) FROM latest_results"))
    assert observations == count * 2, "replication lost observations"
    report["first_round_observations"] = observations
    report["first_round_observations_per_second"] = observations / report["first_round_seconds"]
    report["scheduling_delay_ms"] = float(
        deployment.sql(
            "SELECT avg(extract(epoch FROM ((result->>'started_at')::timestamptz"
            " - scheduled_at))) * 1000 FROM latest_results"
        )
    )
    identities = {agent["name"]: agent["id"] for agent in first.items("/agents")}

    print("Runtime baseline passed; testing process loss and real lease expiry.", flush=True)
    deployment.phase = "failover"
    first.request(
        "/policies/failover", "PUT", policy("Isolated unassigned address", 1, {"solo": "yes"}, 5000)
    )
    probe = first.request(
        "/endpoints",
        "POST",
        {
            "host": "198.51.100.99",
            "port": 65000,
            "enabled": True,
            "policy_id": "failover",
        },
    )
    # This address is unused inside the internal Docker subnet. A slow connect
    # leaves enough time to kill the actual leasing process, with no external probe.
    task = deployment.eventually(
        "west has leased the failover check",
        lambda: deployment.sql(
            f"SELECT id FROM assignments WHERE endpoint_id = '{probe['id']}'"
            f" AND state = 'leased' AND agent_id = '{identities['runtime-west']}'"
        ),
        seconds=30,
    )
    started = time.monotonic()
    deployment.compose("kill", "-s", "SIGKILL", "agent-west", "controller")
    second.request(
        "/policies/failover", "PUT", policy("Eligible surviving agents", 1, timeout=5000)
    )
    deployment.eventually(
        "survivor completes the abandoned assignment",
        lambda: deployment.sql(
            f"SELECT count(*) FROM assignments WHERE id = '{task}' AND state = 'done'"
            f" AND attempts > 0 AND agent_id != '{identities['runtime-west']}'"
        )
        == "1",
        seconds=100,
    )
    report["lease_failover_seconds"] = time.monotonic() - started
    assert deployment.sql(f"SELECT count(*) FROM latest_results WHERE task_id = '{task}'") == "1"
    second.request("/endpoints/" + probe["id"], "DELETE")
    deployment.compose("start", "controller", "agent-west")
    first = deployment.api()
    deployment.eventually(
        "agent restart preserves identity",
        lambda: all(agent["online"] for agent in first.items("/agents")),
    )
    assert identities == {agent["name"]: agent["id"] for agent in first.items("/agents")}

    print("Process failover passed; exercising a correlated failure/alert storm.", flush=True)
    deployment.phase = "failure_storm"
    first.request(
        "/destinations/runtime",
        "PUT",
        {"name": "Private receiver", "kind": "webhook", "url": "http://target:8081/notify"},
    )
    first.request(
        "/alert_rules/runtime",
        "PUT",
        {
            "name": "Runtime failures",
            "enabled": True,
            "destinations": ["runtime"],
            "cooldown_seconds": 300,
            "recovery": True,
            "labels": {"runtime": "bulk"},
        },
    )
    started = time.monotonic()
    for endpoint in endpoints:
        endpoint["port"] = 1
        first.request("/endpoints/" + endpoint["id"], "PUT", endpoint)
    deployment.eventually(
        "all private target refusals aggregate DOWN",
        lambda: first.request("/endpoints?state=DOWN")["total"] == count,
    )
    deployment.eventually(
        "endpoint incidents for all failed targets",
        lambda: int(
            deployment.sql(
                "SELECT count(*) FROM incidents"
                " WHERE classification = 'POSSIBLE_ENDPOINT_FAILURE' AND status = 'OPEN'"
                " AND evidence->'labels' @> '{\"runtime\":\"bulk\"}'"
            )
        )
        == count,
    )
    deployment.eventually(
        "storm notifications are delivered and suppressed",
        lambda: deployment.sql(
            "SELECT (count(*) FILTER (WHERE status = 'sent') > 0"
            " AND count(*) FILTER (WHERE status = 'suppressed') > 0) FROM deliveries"
        )
        == "t",
    )
    report["failure_storm_seconds"] = time.monotonic() - started
    # Check every observed admission window rather than comparing only totals.
    admitted = int(deployment.sql("""
        SELECT COALESCE(max(window_count), 0) FROM (
          SELECT count(*) OVER (ORDER BY run_after
            RANGE BETWEEN interval '59.999 seconds' PRECEDING AND CURRENT ROW) AS window_count
          FROM deliveries WHERE status IN ('queued', 'processing', 'sent') AND destination_id = 'runtime'
        ) AS windows"""))
    assert admitted <= 20, "notification admission exceeded 20 per minute"
    report["maximum_notifications_admitted_per_minute"] = admitted
    received = json.loads(
        deployment.compose(
            "exec",
            "-T",
            "target",
            "python",
            "-c",
            "import urllib.request; print(urllib.request.urlopen('http://127.0.0.1:8081').read().decode())",
        )
    )["notifications"]
    assert received, "no notification reached the private webhook"
    report["webhook_notifications_received"] = len(received)
    incident = next(
        item
        for item in first.items("/incidents?status=OPEN")
        if item["classification"] == "POSSIBLE_ENDPOINT_FAILURE"
        and item["evidence"].get("labels", {}).get("runtime") == "bulk"
    )
    first.request(
        "/incidents/" + incident["id"] + "/actions",
        "POST",
        {"action": "acknowledge", "note": "restore validation note"},
    )
    restore(deployment, endpoints, incident, identities, report)
    return report


def restore(deployment, endpoints, incident, identities, report):
    print("Failure storm passed; restoring database and private agent state.", flush=True)
    deployment.phase = "backup_restore"
    deployment.compose(
        "stop",
        "-t",
        "20",
        "agent-west",
        "agent-east",
        "agent-north",
        "controller",
        "controller-two",
    )
    tables = deployment.sql(
        "SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY tablename"
    ).splitlines()
    assert tables and all(
        re.fullmatch("[a-z_]+", table) for table in tables
    ), "unexpected backup table name"

    def checksum(table, database="nra"):
        return deployment.sql(
            f"SELECT md5(COALESCE(string_agg(to_jsonb(t)::text, '' ORDER BY to_jsonb(t)::text), '')) FROM {table} t",
            database,
        )

    expected = {table: checksum(table) for table in tables}
    for name in ("west", "east", "north"):
        backup = deployment.directory / (name + "-state.json")
        deployment.compose("cp", "agent-" + name + ":/var/lib/nra/agent-state.json", str(backup))
        backup.chmod(0o600)
    deployment.compose(
        "exec",
        "-T",
        "postgres",
        "pg_dump",
        "-U",
        "nra",
        "-d",
        "nra",
        "-Fc",
        "-f",
        "/tmp/runtime.dump",
    )
    deployment.compose("exec", "-T", "postgres", "createdb", "-U", "nra", "restored")
    started = time.monotonic()
    deployment.compose(
        "exec",
        "-T",
        "postgres",
        "pg_restore",
        "-U",
        "nra",
        "--exit-on-error",
        "--no-owner",
        "-d",
        "restored",
        "/tmp/runtime.dump",
    )
    assert expected == {
        table: checksum(table, "restored") for table in tables
    }, "restored database differs from backup"
    report["database_restore_seconds"] = time.monotonic() - started
    report["restored_tables_verified"] = list(tables)
    try:
        deployment.compose(
            "exec",
            "-T",
            "postgres",
            "pg_restore",
            "-U",
            "nra",
            "--exit-on-error",
            "-d",
            "restored",
            "/dev/null",
        )
    except subprocess.CalledProcessError:
        report["corrupt_backup_rejected"] = True
    else:
        raise AssertionError("empty backup was accepted")
    for name in ("west", "east", "north"):
        service = "agent-" + name
        deployment.compose(
            "run",
            "--rm",
            "--no-deps",
            "-T",
            "--entrypoint",
            "sh",
            service,
            "-c",
            "rm /var/lib/nra/agent-state.json",
        )
        # Restore as the image's unprivileged user; neither chown capabilities nor
        # secrets in command arguments are needed. The directory is already private.
        state = (deployment.directory / (name + "-state.json")).read_bytes()
        subprocess.run(
            deployment.command
            + [
                "run",
                "--rm",
                "--no-deps",
                "-T",
                "--entrypoint",
                "sh",
                service,
                "-c",
                "umask 077; cat > /var/lib/nra/agent-state.json",
            ],
            input=state,
            check=True,
            capture_output=True,
            timeout=60,
        )
    for service in ("controller", "controller-two"):
        environment = deployment.config["services"][service]["environment"].copy()
        environment["NRA_DATABASE_URL"] = environment["NRA_DATABASE_URL"].replace(
            "/nra?", "/restored?"
        )
        deployment.config["services"][service]["environment"] = environment
    deployment.save()
    deployment.compose("up", "-d", "--force-recreate", "controller", "controller-two")
    first = deployment.api()
    restored = first.request("/incidents/" + incident["id"])
    assert restored["status"] == "ACKNOWLEDGED", "incident action lost on restore"
    timeline = first.request("/incidents/" + incident["id"] + "/timeline")["items"]
    assert any(
        item["note"] == "restore validation note" for item in timeline
    ), "operator note lost on restore"
    restored_after = deployment.sql("SELECT clock_timestamp()::text", "restored")
    deployment.compose("start", "agent-west", "agent-east", "agent-north")
    deployment.eventually(
        "restored agents authenticate with new heartbeats",
        lambda: deployment.sql(
            f"SELECT count(*) FROM agents WHERE last_seen > '{restored_after}'", "restored"
        )
        == "3",
    )
    assert identities == {
        agent["name"]: agent["id"] for agent in first.items("/agents")
    }, "identity changed on restore"
    for name in ("west", "east", "north"):
        assert (
            deployment.compose(
                "exec", "-T", "agent-" + name, "stat", "-c", "%a", "/var/lib/nra/agent-state.json"
            )
            == "600"
        )
    deployment.phase = "restored_monitoring"
    for endpoint in endpoints:
        endpoint["port"] = 8080
        first.request("/endpoints/" + endpoint["id"], "PUT", endpoint)
    deployment.eventually(
        "restored deployment monitors every target",
        lambda: first.request("/endpoints?state=UP")["total"] == len(endpoints),
    )
    report["agent_identities_restored"] = True
    report["monitoring_after_restore"] = True


def summarize(samples):
    result = {}
    for service in sorted({sample["service"] for sample in samples}):
        values = [sample for sample in samples if sample["service"] == service]
        result[service] = {
            "samples": len(values),
            "mean_cpu_percent": statistics.mean(s["cpu_percent"] for s in values),
            "maximum_cpu_percent": max(s["cpu_percent"] for s in values),
            "maximum_memory_bytes": max(s["memory_bytes"] for s in values),
        }
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--endpoints", type=int, default=200)
    parser.add_argument("--output", type=Path, required=True)
    arguments = parser.parse_args()
    if platform.system() != "Linux":
        parser.error(
            "run this drill on a Linux Docker host; Docker Desktop's private bridge is inside its VM"
        )
    if not 40 <= arguments.endpoints <= 10000:
        parser.error("endpoints must be 40..10000; a storm must exceed the admission cap")
    root = Path(__file__).resolve().parents[1]
    docker = json.loads(
        subprocess.run(
            ["docker", "info", "--format", "{{json .}}"],
            check=True,
            capture_output=True,
            text=True,
            timeout=20,
        ).stdout
    )
    with tempfile.TemporaryDirectory(prefix="nra-runtime-") as directory:
        deployment = Deployment(root, Path(directory), arguments.endpoints)
        try:
            started_at = datetime.datetime.now(datetime.UTC).isoformat()
            report = exercise(deployment, arguments.endpoints)
        except BaseException as error:
            # This deployment contains only random test credentials. Never dump
            # configuration, process environments, database dumps or state files.
            logs = deployment.compose("logs", "--no-color", "--tail", "60")
            print(logs, flush=True)
            if isinstance(error, subprocess.CalledProcessError):
                print(error.stderr, flush=True)
            raise
        finally:
            deployment.close()
        if deployment.sample_errors:
            raise AssertionError("resource sampling failed: " + ",".join(deployment.sample_errors))
        report["resources"] = summarize(deployment.samples)
        assert len(report["resources"]) == 7, "resource samples missing a runtime component"
        report["docker"] = {
            key: docker[key]
            for key in ("ServerVersion", "OSType", "Architecture", "NCPU", "MemTotal")
        }
        report["revision"] = subprocess.run(
            ["git", "rev-parse", "HEAD"], check=True, capture_output=True, text=True
        ).stdout.strip()
        report["started_at"] = started_at
        report["resource_samples"] = deployment.samples
        arguments.output.parent.mkdir(parents=True, exist_ok=True)
        arguments.output.write_text(json.dumps(report, indent=2) + "\n")
        print(
            "Runtime validation, isolated failover, notification bounds and backup restoration passed.",
            flush=True,
        )


if __name__ == "__main__":
    main()
