#!/usr/bin/env python3
"""Sync vendor-agnostic plugin metadata to Claude, AGY, and Pi configs.

Canonical sources per plugin in .claude-plugin/marketplace.json:
  - plugin.json   (symlinked at .claude-plugin/plugin.json for Claude Code)
  - .mcp.json     (standard mcpServers schema for Claude Code and Pi)

Generated outputs:
  - <plugin>/mcp_config.json        (AGY format: url -> serverUrl, drop type/oauth)
    A ${VAR:-default} in a url becomes its default: AGY does not expand it.
  - .agents/plugins/<name>          (symlinks to each plugin dir)
  - .agents/plugins.json            (AGY plugin index)
  - .pi/mcp.json (on demand, via `pi` subcommand; gitignored)
    A ${VAR:-default} in a url is resolved from this command's environment,
    because Pi expands variables only in env and headers.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
from collections.abc import Mapping
from pathlib import Path
from typing import Any

MARKETPLACE_REL = Path(".claude-plugin/marketplace.json")
AGENTS_PLUGINS_JSON_REL = Path(".agents/plugins.json")
AGENTS_PLUGINS_DIR_REL = Path(".agents/plugins")
ROOT_MCP_REL = Path(".mcp.json")
PI_MCP_REL = Path(".pi/mcp.json")
PI_GLOBAL_MCP = Path.home() / ".pi" / "agent" / "mcp.json"
PI_SCHEMA = "https://pi.dev/schemas/mcp.schema.json"
PRESERVED_PI_KEYS = ("enabled", "exposure", "toolExposure")
URL_VARIABLE = re.compile(r"\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}")

# Plugins no longer in the marketplace, so `pi --remove` can still clean up a
# config that holds their servers. "replacement" is the server that takes over
# their enabled and exposure settings when it is added in the same command.
_OLD_KRILL_SPEC = ["krill-mcp-prod", "krill-mcp-dev", "krill-mcp-tilt"]
RETIRED_PLUGINS: dict[str, dict[str, Any]] = {
    "krill-design": {
        "replacement": "krill",
        "servers": [
            *_OLD_KRILL_SPEC,
            "krill-mcp-design-prod",
            "krill-mcp-design-dev",
            "krill-mcp-design-tilt",
        ],
    },
    "krill-work": {
        "replacement": "krill",
        "servers": [
            *_OLD_KRILL_SPEC,
            "krill-mcp-work-prod",
            "krill-mcp-work-dev",
            "krill-mcp-work-tilt",
        ],
    },
}


def find_repo_root(start: Path | None = None) -> Path:
    if env_root := os.environ.get("BUILD_WORKSPACE_DIRECTORY"):
        return Path(env_root).resolve()
    cur = (start or Path.cwd()).resolve()
    for candidate in (cur, *cur.parents):
        if (candidate / MARKETPLACE_REL).is_file():
            return candidate
    raise SystemExit(f"could not locate {MARKETPLACE_REL} above {cur}")


def load_json(path: Path) -> dict[str, Any]:
    with path.open("r", encoding="utf-8") as f:
        return json.load(f)


def dump_json(data: dict[str, Any]) -> str:
    return json.dumps(data, indent=2) + "\n"


def normalize_source(source: str) -> str:
    cleaned = source.strip()
    if cleaned.startswith("./"):
        cleaned = cleaned[2:]
    return cleaned.rstrip("/")


def load_marketplace(root: Path) -> list[dict[str, str]]:
    data = load_json(root / MARKETPLACE_REL)
    plugins: list[dict[str, str]] = []
    for entry in data.get("plugins", []):
        plugins.append(
            {
                "name": entry["name"],
                "source": normalize_source(entry["source"]),
            }
        )
    return plugins


def resolve_url(url: str, env: Mapping[str, str]) -> str:
    """Expand ${VAR} and ${VAR:-default}. As in a shell, an empty VAR takes the default."""

    def value(match: re.Match[str]) -> str:
        name, default = match.groups()
        resolved = env.get(name) or default
        if resolved is None:
            raise SystemExit(f"{name} is not set, and {url!r} gives no default for it")
        return resolved

    return URL_VARIABLE.sub(value, url)


def to_pi_mcp_entry(
    scfg: dict[str, Any], env: Mapping[str, str] | None = None
) -> dict[str, Any]:
    entry = dict(scfg)
    if "url" in entry:
        entry["url"] = resolve_url(entry["url"], os.environ if env is None else env)
    oauth = entry.get("oauth")
    if isinstance(oauth, dict):
        oauth_copy = dict(oauth)
        # Pi defaults callbackPort to 127.0.0.1; match Claude Code / Keycloak's localhost URI.
        if "callbackPort" in oauth_copy and "callbackUrl" not in oauth_copy:
            oauth_copy["callbackUrl"] = f"http://localhost:{oauth_copy['callbackPort']}/callback"
        entry["oauth"] = oauth_copy
    return entry


def to_agy_mcp_config(canonical: dict[str, Any]) -> dict[str, Any]:
    out_servers: dict[str, Any] = {}
    for name, cfg in canonical.get("mcpServers", {}).items():
        if "url" in cfg:
            agy_entry: dict[str, Any] = {"serverUrl": resolve_url(cfg["url"], {})}
            for key, value in cfg.items():
                if key in ("type", "url", "oauth"):
                    continue
                agy_entry[key] = value
            out_servers[name] = agy_entry
        else:
            out_servers[name] = dict(cfg)
    return {"mcpServers": out_servers}


def _url_variables(url: str) -> list[tuple[str, str | None]]:
    return [(m.group(1), m.group(2)) for m in URL_VARIABLE.finditer(url)]


def validate_canonical_mcp(rel_path: Path, data: dict[str, Any]) -> list[str]:
    issues: list[str] = []
    servers = data.get("mcpServers")
    if not isinstance(servers, dict):
        return [f"{rel_path}: missing or invalid mcpServers object"]
    for name, cfg in servers.items():
        if not isinstance(cfg, dict):
            issues.append(f"{rel_path}: server {name!r} must be an object")
            continue
        if "serverUrl" in cfg:
            issues.append(
                f"{rel_path}: server {name!r} uses AGY-only 'serverUrl'; use 'type': 'http' and 'url'"
            )
        if cfg.get("type") == "sse":
            issues.append(f"{rel_path}: server {name!r} uses unsupported 'sse' transport")
        has_cmd = "command" in cfg
        has_url = "url" in cfg
        if has_cmd == has_url:
            issues.append(
                f"{rel_path}: server {name!r} must define exactly one of 'command' or 'url'"
            )
        if any(default is None for _, default in _url_variables(cfg.get("url", ""))):
            issues.append(
                f"{rel_path}: server {name!r} url needs a default, as in ${{VAR:-https://...}}"
            )
    return issues


def expected_plugin_symlink_target(plugin_dir: Path, agents_plugins_dir: Path) -> str:
    return os.path.relpath(plugin_dir, agents_plugins_dir)


def reconcile(root: Path, write: bool) -> list[str]:
    issues: list[str] = []
    plugins = load_marketplace(root)
    agents_plugins_dir = root / AGENTS_PLUGINS_DIR_REL
    if write:
        agents_plugins_dir.mkdir(parents=True, exist_ok=True)

    expected_names: set[str] = set()
    expected_entries: list[dict[str, str]] = []

    for plugin in plugins:
        name = plugin["name"]
        source = plugin["source"]
        expected_names.add(name)
        expected_entries.append({"path": source})

        plugin_dir = root / source
        if not plugin_dir.is_dir():
            issues.append(f"missing plugin directory: {source}")
            continue

        # 1. Canonical plugin.json + Claude symlink
        plugin_json = plugin_dir / "plugin.json"
        if not plugin_json.is_file():
            issues.append(f"{source}/plugin.json: missing canonical manifest")
        else:
            meta = load_json(plugin_json)
            if not meta.get("name"):
                issues.append(f"{source}/plugin.json: missing 'name'")

        claude_plugin_json = plugin_dir / ".claude-plugin" / "plugin.json"
        want_target = "../plugin.json"
        if not (claude_plugin_json.is_symlink() and os.readlink(claude_plugin_json) == want_target):
            issues.append(
                f"{source}/.claude-plugin/plugin.json: expected symlink -> {want_target}"
            )
            if write:
                claude_plugin_json.parent.mkdir(parents=True, exist_ok=True)
                if claude_plugin_json.exists() or claude_plugin_json.is_symlink():
                    claude_plugin_json.unlink()
                claude_plugin_json.symlink_to(want_target)

        # 2. Canonical .mcp.json + generated AGY mcp_config.json
        mcp_json = plugin_dir / ".mcp.json"
        if not mcp_json.is_file():
            issues.append(f"{source}/.mcp.json: missing canonical MCP config")
        else:
            canonical_mcp = load_json(mcp_json)
            mcp_issues = validate_canonical_mcp(Path(source) / ".mcp.json", canonical_mcp)
            issues.extend(mcp_issues)
            if mcp_issues:
                continue
            want_agy = dump_json(to_agy_mcp_config(canonical_mcp))
            agy_path = plugin_dir / "mcp_config.json"
            have_agy = agy_path.read_text(encoding="utf-8") if agy_path.is_file() else None
            if have_agy != want_agy:
                issues.append(f"{source}/mcp_config.json: out of sync with .mcp.json")
                if write:
                    agy_path.write_text(want_agy, encoding="utf-8")

        # 3. .agents/plugins/<name> symlink
        link_path = agents_plugins_dir / name
        want_link = expected_plugin_symlink_target(plugin_dir, agents_plugins_dir)
        if not (link_path.is_symlink() and os.readlink(link_path) == want_link):
            issues.append(f".agents/plugins/{name}: expected symlink -> {want_link}")
            if write:
                if link_path.exists() or link_path.is_symlink():
                    link_path.unlink()
                link_path.symlink_to(want_link)

    # 4. Stale symlinks in .agents/plugins/
    if agents_plugins_dir.is_dir():
        for child in sorted(agents_plugins_dir.iterdir()):
            if child.name in expected_names:
                continue
            if child.is_symlink():
                issues.append(f".agents/plugins/{child.name}: stale symlink not in marketplace")
                if write:
                    child.unlink()
            else:
                issues.append(
                    f".agents/plugins/{child.name}: unexpected non-symlink not in marketplace"
                )

    # 5. .agents/plugins.json
    agents_json_path = root / AGENTS_PLUGINS_JSON_REL
    want_agents_json = dump_json({"entries": expected_entries})
    have_agents_json = (
        agents_json_path.read_text(encoding="utf-8") if agents_json_path.is_file() else None
    )
    if have_agents_json != want_agents_json:
        issues.append(".agents/plugins.json: out of sync with marketplace.json")
        if write:
            agents_json_path.parent.mkdir(parents=True, exist_ok=True)
            agents_json_path.write_text(want_agents_json, encoding="utf-8")

    return issues


def parse_csv_set(values: list[str] | None) -> set[str]:
    out: set[str] = set()
    for item in values or []:
        for part in item.split(","):
            stripped = part.strip()
            if stripped:
                out.add(stripped)
    return out


def expand_targets(
    targets: set[str],
    plugin_servers: dict[str, list[str]],
    all_servers: set[str],
) -> set[str]:
    expanded: set[str] = set()
    for item in targets:
        if item in plugin_servers:
            expanded.update(plugin_servers[item])
        elif item in all_servers:
            expanded.add(item)
        else:
            raise SystemExit(f"unknown plugin or server: {item!r}")
    return expanded


def inherit_pi_settings(retired: list[dict[str, Any]]) -> dict[str, Any]:
    """Settings a replacement server takes from the ones it replaces.

    It is enabled if any of them was. Exposure comes only from the enabled ones,
    and only when they agree, because they had different tools.
    """
    enabled = [s for s in retired if s.get("enabled", True) is not False]
    settings: dict[str, Any] = {} if enabled else {"enabled": False}
    active = enabled or retired
    exposures = {s.get("exposure") for s in active}
    if len(exposures) == 1 and None not in exposures:
        settings["exposure"] = exposures.pop()
    elif len(exposures) > 1:
        print("note: the replaced servers had different exposures; set it again with /mcp in Pi")
    tool_exposure: dict[str, Any] = {}
    for server in active:
        for tool, exposure in server.get("toolExposure", {}).items():
            tool_exposure.setdefault(tool, exposure)
    if tool_exposure:
        settings["toolExposure"] = tool_exposure
    return settings


def cmd_pi(root: Path, args: argparse.Namespace) -> int:
    plugins = load_marketplace(root)
    plugins_by_name = {p["name"]: p for p in plugins}
    target_path = (
        PI_GLOBAL_MCP
        if args.global_config
        else Path(args.output).expanduser()
        if args.output
        else root / PI_MCP_REL
    )

    existing: dict[str, Any] = {}
    if target_path.is_file():
        existing = load_json(target_path).get("mcpServers", {})

    plugin_servers: dict[str, list[str]] = {}
    for p in plugins:
        mcp_path = root / p["source"] / ".mcp.json"
        if mcp_path.is_file():
            plugin_servers[p["name"]] = list(load_json(mcp_path).get("mcpServers", {}).keys())
        else:
            plugin_servers[p["name"]] = []

    if args.list:
        for p in plugins:
            names = plugin_servers[p["name"]]
            present = [n for n in names if n in existing]
            enabled = [
                n for n in present if existing[n].get("enabled", True) is not False
            ]
            print(
                f"{p['name']:28s} {len(present)}/{len(names)} present, "
                f"{len(enabled)} enabled  ({p['source']})"
            )
        for name, old in RETIRED_PLUGINS.items():
            present = [n for n in old["servers"] if n in existing]
            if name not in plugins_by_name and present:
                print(
                    f"{name:28s} {len(present)} old servers present; replaced by "
                    f"{old['replacement']!r}, clean up with --remove {name}"
                )
        return 0

    if args.replace and args.remove:
        raise SystemExit("--replace cannot be combined with --remove")

    add_names = parse_csv_set(args.add) | parse_csv_set(args.plugins)
    remove_names = parse_csv_set(args.remove)

    retired_names = {n for n in remove_names if n in RETIRED_PLUGINS and n not in plugins_by_name}
    for name in sorted((add_names | remove_names) - retired_names):
        if name not in plugins_by_name:
            raise SystemExit(
                f"unknown plugin {name!r}; available: {', '.join(sorted(plugins_by_name))}"
            )

    overlap_plugins = add_names & remove_names
    if overlap_plugins:
        raise SystemExit(f"plugins specified in both --add and --remove: {sorted(overlap_plugins)}")

    selected_plugins: list[dict[str, str]] = (
        list(plugins) if args.all else [plugins_by_name[n] for n in sorted(add_names)]
    )

    adding_any = bool(args.replace or args.all or selected_plugins)
    merged: dict[str, dict[str, Any]] = {}
    sources: dict[str, str] = {}

    def add_servers(label: str, path: Path) -> None:
        if not path.is_file():
            return
        data = load_json(path)
        issues = validate_canonical_mcp(path, data)
        if issues:
            raise SystemExit("\n".join(issues))
        for sname, scfg in data.get("mcpServers", {}).items():
            if sname in merged:
                if merged[sname] != scfg:
                    raise SystemExit(
                        f"conflicting definitions for server {sname!r} in {sources[sname]} and {label}"
                    )
                continue
            merged[sname] = dict(scfg)
            sources[sname] = label

    if adding_any and not args.no_root:
        add_servers(str(ROOT_MCP_REL), root / ROOT_MCP_REL)

    for p in selected_plugins:
        add_servers(p["name"], root / p["source"] / ".mcp.json")

    if args.replace:
        final_servers: dict[str, dict[str, Any]] = {}
        for sname, scfg in merged.items():
            entry = to_pi_mcp_entry(scfg)
            prev = existing.get(sname)
            if isinstance(prev, dict):
                for key in PRESERVED_PI_KEYS:
                    if key in prev:
                        entry[key] = prev[key]
            elif not args.enable_new:
                entry["enabled"] = False
            final_servers[sname] = entry
    else:
        remove_server_names: set[str] = set()
        for name in remove_names - retired_names:
            remove_server_names.update(plugin_servers[name])
        inherited: dict[str, dict[str, Any]] = {}
        for replacement in {RETIRED_PLUGINS[n]["replacement"] for n in retired_names}:
            old_names = dict.fromkeys(
                s
                for n in sorted(retired_names)
                if RETIRED_PLUGINS[n]["replacement"] == replacement
                for s in RETIRED_PLUGINS[n]["servers"]
                if s in existing
            )
            remove_server_names.update(old_names)
            if old_names and replacement in merged and replacement not in existing:
                inherited[replacement] = inherit_pi_settings([existing[s] for s in old_names])
        # Keep any server still owned by root (if present), an added plugin,
        # or another currently-installed plugin.
        keep_server_names: set[str] = set(merged.keys())
        root_mcp_path = root / ROOT_MCP_REL
        if root_mcp_path.is_file():
            keep_server_names.update(
                s for s in load_json(root_mcp_path).get("mcpServers", {}) if s in existing
            )
        for pname, pservers in plugin_servers.items():
            if pname in remove_names or not pservers:
                continue
            if all(s in existing for s in pservers):
                keep_server_names.update(pservers)
        remove_server_names -= keep_server_names

        final_servers = {
            sname: dict(scfg)
            for sname, scfg in existing.items()
            if sname not in remove_server_names
        }
        for sname, scfg in merged.items():
            entry = to_pi_mcp_entry(scfg)
            prev = existing.get(sname)
            if isinstance(prev, dict):
                for key in PRESERVED_PI_KEYS:
                    if key in prev:
                        entry[key] = prev[key]
            elif sname in inherited:
                entry.update(inherited[sname])
            elif not args.enable_new:
                entry["enabled"] = False
            final_servers[sname] = entry

    all_server_names = set(final_servers.keys())
    known_plugin_servers = {
        name: [s for s in snames if s in all_server_names]
        for name, snames in plugin_servers.items()
    }
    enable_set = expand_targets(
        parse_csv_set(args.enable), known_plugin_servers, all_server_names
    )
    disable_set = expand_targets(
        parse_csv_set(args.disable), known_plugin_servers, all_server_names
    )

    overlap = enable_set & disable_set
    if overlap:
        raise SystemExit(f"servers specified in both --enable and --disable: {sorted(overlap)}")

    for sname in enable_set:
        final_servers[sname].pop("enabled", None)
    for sname in disable_set:
        final_servers[sname]["enabled"] = False

    output = {
        "$schema": PI_SCHEMA,
        "mcpServers": final_servers,
    }
    target_path.parent.mkdir(parents=True, exist_ok=True)
    target_path.write_text(dump_json(output), encoding="utf-8")

    enabled_count = sum(1 for v in final_servers.values() if v.get("enabled", True) is not False)
    print(f"wrote {target_path}: {len(final_servers)} servers ({enabled_count} enabled)")
    return 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="command")

    sub.add_parser("sync", help="Regenerate derived plugin symlinks and configs (default)")
    sub.add_parser("check", help="Fail if derived plugin symlinks or configs are out of sync")

    pi_p = sub.add_parser("pi", help="Generate or update Pi's mcp.json from canonical .mcp.json files")
    pi_p.add_argument("--list", action="store_true", help="List marketplace plugins and current Pi status")
    pi_p.add_argument("--all", action="store_true", help="Add/refresh every plugin in the marketplace")
    pi_p.add_argument("--add", action="append", help="Comma-separated plugin names to add or refresh")
    pi_p.add_argument("--plugins", action="append", help="Alias for --add (or full set with --replace)")
    pi_p.add_argument("--remove", action="append", help="Comma-separated plugin names to remove, including retired ones")
    pi_p.add_argument(
        "--replace",
        action="store_true",
        help="Replace mcpServers with only root .mcp.json + selected plugins (drops other entries)",
    )
    pi_p.add_argument("--no-root", action="store_true", help="Do not include root .mcp.json servers")
    pi_p.add_argument("--enable", action="append", help="Comma-separated server or plugin names to enable")
    pi_p.add_argument("--disable", action="append", help="Comma-separated server or plugin names to disable")
    pi_p.add_argument(
        "--enable-new",
        action="store_true",
        help="Leave newly added servers enabled instead of defaulting to enabled: false",
    )
    pi_p.add_argument(
        "--global",
        dest="global_config",
        action="store_true",
        help="Write ~/.pi/agent/mcp.json instead of <repo>/.pi/mcp.json",
    )
    pi_p.add_argument("--output", help="Custom output path for Pi mcp.json")
    return parser


def main(argv: list[str] | None = None) -> int:
    parser = build_parser()
    args = parser.parse_args(argv)
    command = args.command or "sync"
    root = find_repo_root()

    if command == "sync":
        issues = reconcile(root, write=True)
        # Re-check so any unfixable canonical errors still fail loudly.
        remaining = reconcile(root, write=False)
        for msg in remaining:
            print(f"error: {msg}", file=sys.stderr)
        if remaining:
            return 1
        print(f"synced {len(load_marketplace(root))} plugins ({len(issues)} updated)")
        return 0

    if command == "check":
        issues = reconcile(root, write=False)
        for msg in issues:
            print(f"drift: {msg}", file=sys.stderr)
        if issues:
            print("run `bazel run //tools/scripts:sync_plugins` to fix", file=sys.stderr)
            return 1
        print(f"ok: {len(load_marketplace(root))} plugins in sync")
        return 0

    if command == "pi":
        return cmd_pi(root, args)

    parser.error(f"unknown command: {command}")
    return 2


if __name__ == "__main__":
    raise SystemExit(main())
