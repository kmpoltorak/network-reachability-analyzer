import json
from pathlib import Path
import subprocess
import tempfile
import unittest

from tests.runtime_validation import configuration, memory_bytes, summarize


class RuntimeValidationTests(unittest.TestCase):
    def test_resource_units_and_summary(self):
        self.assertEqual(memory_bytes("12.5MiB"), 13107200)
        self.assertEqual(memory_bytes("2GB"), 2000000000)
        self.assertEqual(memory_bytes("0B"), 0)
        with self.assertRaises((ValueError, AttributeError)):
            memory_bytes("not-a-memory-value")
        result = summarize(
            [
                {"service": "postgres", "cpu_percent": 20, "memory_bytes": 100},
                {"service": "postgres", "cpu_percent": 40, "memory_bytes": 90},
            ]
        )
        self.assertEqual(
            result["postgres"],
            {
                "samples": 2,
                "mean_cpu_percent": 30,
                "maximum_cpu_percent": 40,
                "maximum_memory_bytes": 100,
            },
        )

    def test_compose_model_is_private_and_parses_without_a_daemon(self):
        root = Path(__file__).resolve().parents[1]
        with tempfile.TemporaryDirectory() as directory:
            model = configuration(
                root, Path(directory), "nra-unit-fixture", 40, "local-test-password"
            )
            path = Path(directory) / "compose.json"
            path.write_text(json.dumps(model))
            output = subprocess.run(
                [
                    "docker",
                    "compose",
                    "-p",
                    "nra-unit-fixture",
                    "-f",
                    str(path),
                    "config",
                    "--format",
                    "json",
                ],
                check=True,
                capture_output=True,
                text=True,
                timeout=20,
            )
            parsed = json.loads(output.stdout)
            self.assertTrue(parsed["networks"]["default"]["internal"])
            self.assertEqual(
                parsed["services"]["target"]["networks"]["default"]["ipv4_address"], "198.51.100.10"
            )
            self.assertTrue(
                all(not service.get("ports") for service in parsed["services"].values())
            )
            for name in ("agent-west", "agent-east", "agent-north"):
                service = parsed["services"][name]
                hosts = service["extra_hosts"]
                self.assertEqual(len(hosts), 40)
                self.assertTrue(all(host.endswith("=198.51.100.10") for host in hosts))
                self.assertEqual(service["environment"]["NO_PROXY"], "*")
                self.assertEqual(service["environment"]["HTTP_PROXY"], "")


if __name__ == "__main__":
    unittest.main()
