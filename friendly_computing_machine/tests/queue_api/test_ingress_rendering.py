"""The rendered public ingress must not route /internal/ to the web app.

Renders the shared chart ingress template for FCM's ``web`` app (an
external-api) with the real helm binary, then checks every Ingress path.
"""

import os
import re
import subprocess
import tempfile
from pathlib import Path

import pytest
import yaml

QUEUE_API_INTERNAL_PATH = "/internal/queue/v1/probe"
_TEMPLATE_REL = Path("tools/helm/templates/ingress.yaml.tmpl")

_CHART_YAML = """apiVersion: v2
name: bot-services
version: 0.0.0
"""

_VALUES_YAML = """global:
  environment: dev
  namespace: fcm
ingressDefaults:
  enabled: true
  className: nginx
  annotations: {}
apps:
  web:
    type: external-api
    port: 8000
    exposeIngress: false
"""


def _roots() -> list[Path]:
    roots: list[Path] = []
    srcdir = os.environ.get("TEST_SRCDIR")
    if srcdir:
        workspace = os.environ.get("TEST_WORKSPACE", "_main")
        roots.append(Path(srcdir, workspace))
        roots.append(Path(srcdir, "_main"))
    roots.extend(Path(__file__).resolve().parents)
    return roots


def _find_template() -> Path:
    for root in _roots():
        candidate = root / _TEMPLATE_REL
        if candidate.is_file():
            return candidate
    raise FileNotFoundError(f"ingress template not found: {_TEMPLATE_REL}")


def _find_helm() -> Path:
    rloc = os.environ.get("FCM_TEST_HELM", "")
    if not rloc:
        raise RuntimeError("FCM_TEST_HELM is not set; the helm binary is a test input")
    rel = rloc.removeprefix("../")
    srcdir = os.environ.get("TEST_SRCDIR", "")
    for candidate in (Path(srcdir, rel), Path(srcdir, "_main", rel), Path(rloc)):
        if candidate.is_file():
            return candidate
    raise FileNotFoundError(f"helm binary not found at {rloc}")


def _render_public_ingress(chart_dir: Path) -> list[dict]:
    helm = _find_helm()
    result = subprocess.run(
        [str(helm), "template", "fcm-web", str(chart_dir), "--namespace", "fcm"],
        capture_output=True,
        text=True,
        check=False,
    )
    assert result.returncode == 0, result.stderr
    docs = [d for d in yaml.safe_load_all(result.stdout) if d]
    return [d for d in docs if d.get("kind") == "Ingress"]


def _ingress_paths(ingresses: list[dict]) -> list[tuple[str, str]]:
    paths: list[tuple[str, str]] = []
    for ingress in ingresses:
        for rule in ingress.get("spec", {}).get("rules", []):
            for entry in rule.get("http", {}).get("paths", []):
                paths.append((entry.get("pathType", ""), entry.get("path", "")))
    return paths


def _prefix_covers(path_type: str, path: str, probe: str) -> bool:
    if path_type == "Exact":
        return probe == path
    if path_type == "Prefix":
        prefix = path.rstrip("/")
        return prefix == "" or probe == prefix or probe.startswith(prefix + "/")
    return False


@pytest.fixture
def rendered_public_ingresses() -> list[dict]:
    with tempfile.TemporaryDirectory() as tmp:
        chart_dir = Path(tmp, "bot-services")
        (chart_dir / "templates").mkdir(parents=True)
        (chart_dir / "Chart.yaml").write_text(_CHART_YAML)
        (chart_dir / "values.yaml").write_text(_VALUES_YAML)
        (chart_dir / "templates" / "ingress.yaml").write_text(
            _find_template().read_text()
        )
        return _render_public_ingress(chart_dir)


def test_rendered_public_ingress_has_a_rule_for_the_web_app(
    rendered_public_ingresses: list[dict],
) -> None:
    # Guards the test itself: an empty render would make the check below vacuous.
    assert _ingress_paths(rendered_public_ingresses), "no ingress rules rendered"


def test_rendered_public_ingress_does_not_route_internal(
    rendered_public_ingresses: list[dict],
) -> None:
    routed = [
        (path_type, path)
        for path_type, path in _ingress_paths(rendered_public_ingresses)
        if _prefix_covers(path_type, path, QUEUE_API_INTERNAL_PATH)
    ]
    assert routed == [], (
        f"public ingress routes {QUEUE_API_INTERNAL_PATH}: {routed}"
    )


def _nginx_regex_matches(path: str, probe: str) -> bool:
    # ingress-nginx emits a regex path as `location ~* "^<path>"`:
    # anchored at the start and case-insensitive.
    return re.match(path, probe, re.IGNORECASE) is not None


def test_rendered_public_ingress_regex_excludes_internal(
    rendered_public_ingresses: list[dict],
) -> None:
    # Prefix checks skip regex paths; match them the way nginx does.
    regex_paths = [
        path
        for path_type, path in _ingress_paths(rendered_public_ingresses)
        if path_type == "ImplementationSpecific"
    ]
    assert regex_paths, "no regex route rendered for the web app"
    for path in regex_paths:
        for probe in (QUEUE_API_INTERNAL_PATH, "/internal", "/INTERNAL/queue/v1/probe"):
            assert not _nginx_regex_matches(path, probe), f"{path} routes {probe}"
        for probe in ("/", "/internalist/page", "/queue/internal/x"):
            assert _nginx_regex_matches(path, probe), f"{path} refuses {probe}"
