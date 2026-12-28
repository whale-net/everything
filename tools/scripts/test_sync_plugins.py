import json
import os
import tempfile
import unittest
from pathlib import Path

from tools.scripts import sync_plugins


def _write_json(path: Path, data: dict) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data, indent=2) + "\n", encoding="utf-8")


class SyncPluginsTest(unittest.TestCase):
    def _make_repo(self, tmp: str) -> Path:
        root = Path(tmp)
        _write_json(
            root / ".mcp.json",
            {
                "mcpServers": {
                    "grafana": {
                        "type": "stdio",
                        "command": "uvx",
                        "args": ["mcp-grafana"],
                    }
                }
            },
        )
        _write_json(
            root / ".claude-plugin" / "marketplace.json",
            {
                "name": "test-marketplace",
                "plugins": [
                    {"name": "alpha", "source": "./tools/alpha"},
                    {"name": "beta", "source": "./sub/beta"},
                ],
            },
        )
        _write_json(root / "tools" / "alpha" / "plugin.json", {"name": "alpha"})
        _write_json(
            root / "tools" / "alpha" / ".mcp.json",
            {
                "mcpServers": {
                    "alpha-http": {
                        "type": "http",
                        "url": "https://mcp.example.app/alpha",
                        "headers": {"X-Test": "1"},
                        "oauth": {"clientId": "alpha", "callbackPort": 8766},
                    },
                    "alpha-stdio": {
                        "command": "uvx",
                        "args": ["alpha-mcp"],
                    },
                }
            },
        )
        _write_json(root / "sub" / "beta" / "plugin.json", {"name": "beta"})
        _write_json(
            root / "sub" / "beta" / ".mcp.json",
            {
                "mcpServers": {
                    "alpha-http": {
                        "type": "http",
                        "url": "https://mcp.example.app/alpha",
                        "headers": {"X-Test": "1"},
                        "oauth": {"clientId": "alpha", "callbackPort": 8766},
                    },
                    "beta-http": {
                        "type": "http",
                        "url": "https://mcp.example.app/beta",
                    },
                }
            },
        )
        return root

    def test_reconcile_creates_symlinks_agy_and_index(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = self._make_repo(tmp)
            # Plant a stale symlink to verify cleanup.
            stale = root / ".agents" / "plugins" / "stale"
            stale.parent.mkdir(parents=True, exist_ok=True)
            stale.symlink_to("../../gone")

            self.assertTrue(sync_plugins.reconcile(root, write=False))
            sync_plugins.reconcile(root, write=True)
            self.assertEqual(sync_plugins.reconcile(root, write=False), [])

            self.assertFalse(stale.exists() or stale.is_symlink())
            self.assertEqual(
                os.readlink(root / "tools" / "alpha" / ".claude-plugin" / "plugin.json"),
                "../plugin.json",
            )
            self.assertEqual(
                os.readlink(root / ".agents" / "plugins" / "alpha"),
                "../../tools/alpha",
            )
            agy = json.loads((root / "tools" / "alpha" / "mcp_config.json").read_text())
            self.assertEqual(
                agy["mcpServers"]["alpha-http"],
                {
                    "serverUrl": "https://mcp.example.app/alpha",
                    "headers": {"X-Test": "1"},
                },
            )
            self.assertEqual(
                agy["mcpServers"]["alpha-stdio"],
                {"command": "uvx", "args": ["alpha-mcp"]},
            )
            agents_idx = json.loads((root / ".agents" / "plugins.json").read_text())
            self.assertEqual(
                agents_idx,
                {"entries": [{"path": "tools/alpha"}, {"path": "sub/beta"}]},
            )

    def test_validate_rejects_server_url_in_canonical(self) -> None:
        issues = sync_plugins.validate_canonical_mcp(
            Path("x/.mcp.json"),
            {"mcpServers": {"bad": {"serverUrl": "https://example.app"}}},
        )
        self.assertTrue(any("serverUrl" in msg for msg in issues))

    def test_pi_incremental_preserves_external_and_existing_plugins(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = self._make_repo(tmp)
            out = root / ".pi" / "mcp.json"
            _write_json(
                out,
                {
                    "mcpServers": {
                        "external-mcp": {
                            "url": "https://external.example.app/mcp",
                        }
                    }
                },
            )

            args = sync_plugins.build_parser().parse_args(
                ["pi", "--add", "alpha", "--enable", "grafana", "--output", str(out)]
            )
            self.assertEqual(sync_plugins.cmd_pi(root, args), 0)
            cfg = json.loads(out.read_text())
            self.assertIn("external-mcp", cfg["mcpServers"])
            self.assertIn("alpha-http", cfg["mcpServers"])
            self.assertNotIn("enabled", cfg["mcpServers"]["grafana"])
            self.assertEqual(cfg["mcpServers"]["alpha-http"]["enabled"], False)

            # Simulate user enabling alpha-http via /mcp, then add beta incrementally.
            del cfg["mcpServers"]["alpha-http"]["enabled"]
            cfg["mcpServers"]["alpha-http"]["exposure"] = "deferred"
            _write_json(out, cfg)

            args2 = sync_plugins.build_parser().parse_args(
                ["pi", "--add", "beta", "--output", str(out)]
            )
            self.assertEqual(sync_plugins.cmd_pi(root, args2), 0)
            cfg2 = json.loads(out.read_text())
            self.assertIn("external-mcp", cfg2["mcpServers"])
            self.assertIn("alpha-http", cfg2["mcpServers"])
            self.assertIn("beta-http", cfg2["mcpServers"])
            self.assertNotIn("enabled", cfg2["mcpServers"]["alpha-http"])
            self.assertEqual(cfg2["mcpServers"]["alpha-http"]["exposure"], "deferred")

            # Remove beta only; external-mcp and alpha (including shared alpha-http) stay intact.
            args3 = sync_plugins.build_parser().parse_args(
                ["pi", "--remove", "beta", "--output", str(out)]
            )
            self.assertEqual(sync_plugins.cmd_pi(root, args3), 0)
            cfg3 = json.loads(out.read_text())
            self.assertIn("external-mcp", cfg3["mcpServers"])
            self.assertNotIn("beta-http", cfg3["mcpServers"])
            self.assertIn("alpha-http", cfg3["mcpServers"])
            self.assertIn("alpha-stdio", cfg3["mcpServers"])

            # --replace explicitly drops external and unselected plugin servers.
            args4 = sync_plugins.build_parser().parse_args(
                ["pi", "--replace", "--plugins", "alpha", "--output", str(out)]
            )
            self.assertEqual(sync_plugins.cmd_pi(root, args4), 0)
            cfg4 = json.loads(out.read_text())
            self.assertNotIn("external-mcp", cfg4["mcpServers"])
            self.assertIn("alpha-http", cfg4["mcpServers"])

    def test_pi_preserves_toggles_and_dedupes_identical(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = self._make_repo(tmp)
            out = root / ".pi" / "mcp.json"
            args = sync_plugins.build_parser().parse_args(
                ["pi", "--plugins", "alpha,beta", "--enable", "grafana", "--output", str(out)]
            )
            self.assertEqual(sync_plugins.cmd_pi(root, args), 0)
            cfg = json.loads(out.read_text())
            self.assertEqual(cfg["$schema"], sync_plugins.PI_SCHEMA)
            self.assertNotIn("enabled", cfg["mcpServers"]["grafana"])
            self.assertEqual(cfg["mcpServers"]["alpha-http"]["enabled"], False)
            self.assertEqual(cfg["mcpServers"]["beta-http"]["enabled"], False)

            # Simulate user enabling alpha-http via /mcp and re-running with --replace.
            del cfg["mcpServers"]["alpha-http"]["enabled"]
            cfg["mcpServers"]["alpha-http"]["exposure"] = "deferred"
            _write_json(out, cfg)

            args2 = sync_plugins.build_parser().parse_args(
                ["pi", "--replace", "--plugins", "alpha", "--output", str(out)]
            )
            self.assertEqual(sync_plugins.cmd_pi(root, args2), 0)
            cfg2 = json.loads(out.read_text())
            self.assertNotIn("beta-http", cfg2["mcpServers"])
            self.assertNotIn("enabled", cfg2["mcpServers"]["alpha-http"])
            self.assertEqual(cfg2["mcpServers"]["alpha-http"]["exposure"], "deferred")

    def test_to_pi_mcp_entry_adds_localhost_callback_url(self) -> None:
        converted = sync_plugins.to_pi_mcp_entry(
            {
                "type": "http",
                "url": "https://mcp.example.app",
                "oauth": {"clientId": "example", "callbackPort": 8766},
            }
        )
        self.assertEqual(
            converted["oauth"]["callbackUrl"],
            "http://localhost:8766/callback",
        )
        explicit = sync_plugins.to_pi_mcp_entry(
            {
                "type": "http",
                "url": "https://mcp.example.app",
                "oauth": {
                    "clientId": "example",
                    "callbackPort": 8766,
                    "callbackUrl": "http://127.0.0.1:8766/custom",
                },
            }
        )
        self.assertEqual(explicit["oauth"]["callbackUrl"], "http://127.0.0.1:8766/custom")

    def test_pi_rejects_conflicting_server_definitions(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            root = self._make_repo(tmp)
            _write_json(
                root / "sub" / "beta" / ".mcp.json",
                {
                    "mcpServers": {
                        "alpha-http": {
                            "type": "http",
                            "url": "https://other.example.app/alpha",
                        }
                    }
                },
            )
            args = sync_plugins.build_parser().parse_args(
                ["pi", "--plugins", "alpha,beta", "--output", str(root / ".pi" / "mcp.json")]
            )
            with self.assertRaises(SystemExit) as ctx:
                sync_plugins.cmd_pi(root, args)
            self.assertIn("conflicting definitions", str(ctx.exception))


if __name__ == "__main__":
    unittest.main()
