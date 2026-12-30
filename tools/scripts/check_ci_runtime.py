#!/usr/bin/env python3
"""Check daily main-branch CI runtimes against encoded standards and report regressions."""

from __future__ import annotations

import argparse
from dataclasses import dataclass
from datetime import datetime, timedelta, timezone
import json
import os
import random
import statistics
import sys
from typing import Any
import urllib.error
import urllib.parse
import urllib.request

DEFAULT_WORKFLOW = "ci.yml"
DEFAULT_CHECK_WORKFLOW = "ci-runtime-check.yml"
DEFAULT_BRANCH = "main"
DEFAULT_LOOKBACK_HOURS = 24
ISSUE_TITLE_PREFIX = "CI Runtime Regressions — "
ISSUE_LABELS = ("devops", "chore")


@dataclass(frozen=True)
class Standard:
    key: str
    label: str
    threshold_minutes: float
    rationale: str


# One-time baseline review (2026-12-30) after recent CI improvements:
# - PR #1860/#1865: PRs scope Test and Test Database Integration to affected targets; main runs full suites.
# - PR #3148: parallel test execution and pre-pulled DB images in Test Database Integration.
# - PR #3521/#3539: download prebuilt release tools instead of building from source.
# - PR #3870: merge-base diffing, manual-tag exclusion, skipped full query on PRs, split leaflab/api perf tests.
# - PR #3868/#3869/#3872: Python bytecode precompile, OCI layer splitting, lazy CLI imports.
#
# Measured successful push-to-main runs on ci.yml (2026-12-29..30, n=33 runs / n=20 job-level):
#   run_wall_clock:                      med 19.77m, avg 19.67m, sd 3.13m, p90 23.60m, max 27.75m
#   total_runner_minutes:                med 25.27m, avg 26.06m, sd 3.52m, max 35.22m
#   Test:                                med  5.42m, avg  5.36m, sd 1.61m, p90  7.00m, post-#3870: 4.10m
#   Test Database Integration:           med 18.57m, avg 18.94m, sd 3.03m, p90 23.32m, post-#3870: 19.65m
#   Test Container Architecture:         med  1.39m, avg  1.45m, sd 0.23m, p90  1.78m, max  1.90m
#   Reconcile apps/charts in App Registry: med 0.28m, avg 0.27m, sd 0.09m, p90 0.38m, max  0.40m
#   Build Summary:                       med  0.05m, avg  0.05m, sd 0.02m, p90 0.08m, max  0.08m
# Earlier comparison (2026-12-15, n=25 runs / n=15 job-level):
#   run_wall_clock med 18.37m; Test med 6.58m; Test Database Integration med 18.48m.
#
# Thresholds are set ~1.0-1.6 sigma above recent medians to catch real regressions without daily noise
# while keeping free GitHub-hosted runner minutes under active stewardship.
STANDARDS: tuple[Standard, ...] = (
    Standard(
        key="run_wall_clock",
        label="Run wall-clock (end-to-end)",
        threshold_minutes=23.0,
        rationale="Baseline med 19.8m (p90 23.6m, sd 3.1m); 23m catches slow critical-path runs.",
    ),
    Standard(
        key="total_runner_minutes",
        label="Total runner-minutes per run",
        threshold_minutes=30.0,
        rationale="Baseline med 25.3m (avg 26.1m, sd 3.5m); caps total free runner-minute spend per push.",
    ),
    Standard(
        key="job:Test",
        label="Job: Test",
        threshold_minutes=8.0,
        rationale="Baseline med 5.4m (sd 1.6m, post-#3870 4.1m); ~1.6 sigma headroom.",
    ),
    Standard(
        key="job:Test Database Integration",
        label="Job: Test Database Integration",
        threshold_minutes=22.0,
        rationale="Baseline med 18.6m (sd 3.0m, post-#3870 19.7m); guards the main CI bottleneck.",
    ),
    Standard(
        key="job:Test Container Architecture",
        label="Job: Test Container Architecture",
        threshold_minutes=3.0,
        rationale="Baseline med 1.4m (max 1.9m); catches wheel/image verification blowups.",
    ),
    Standard(
        key="job:Reconcile apps/charts in App Registry",
        label="Job: Reconcile apps/charts in App Registry",
        threshold_minutes=2.0,
        rationale="Baseline med 0.3m (max 0.4m); should stay fast using prebuilt release tools.",
    ),
    Standard(
        key="job:Build Summary",
        label="Job: Build Summary",
        threshold_minutes=1.0,
        rationale="Baseline med 0.05m (max 0.08m); pure status aggregation job.",
    ),
)

STANDARDS_BY_KEY = {s.key: s for s in STANDARDS}


@dataclass(frozen=True)
class Sample:
    run_id: int
    run_url: str
    commit_sha: str
    commit_url: str
    commit_title: str
    created_at: str
    minutes: float


@dataclass(frozen=True)
class MetricSummary:
    standard: Standard
    samples: list[Sample]
    exceeding: list[Sample]
    random_sample: Sample | None
    top_offenders: list[Sample]
    avg: float
    median: float
    stddev: float
    p90: float
    min_val: float
    max_val: float

    @property
    def is_violation(self) -> bool:
        return bool(self.exceeding)

    @property
    def median_exceeded(self) -> bool:
        return self.median > self.standard.threshold_minutes


@dataclass(frozen=True)
class WindowReport:
    repo: str
    workflow: str
    branch: str
    window_start: datetime
    window_end: datetime
    total_completed: int
    success_count: int
    failure_count: int
    cancelled_count: int
    other_count: int
    total_runner_minutes_all_runs: float
    metrics: list[MetricSummary]

    @property
    def violations(self) -> list[MetricSummary]:
        return [m for m in self.metrics if m.is_violation]

    @property
    def has_violations(self) -> bool:
        return bool(self.violations)


def parse_iso(ts: str) -> datetime:
    return datetime.fromisoformat(ts.replace("Z", "+00:00"))


def percentile(sorted_values: list[float], pct: float) -> float:
    if not sorted_values:
        return 0.0
    if len(sorted_values) == 1:
        return sorted_values[0]
    rank = pct * (len(sorted_values) - 1)
    lo = int(rank)
    hi = min(lo + 1, len(sorted_values) - 1)
    frac = rank - lo
    return sorted_values[lo] * (1.0 - frac) + sorted_values[hi] * frac


def iso_week_title(dt: datetime) -> str:
    iso = dt.isocalendar()
    return f"{ISSUE_TITLE_PREFIX}{iso.year}-W{iso.week:02d}"


def build_metric_summary(
    standard: Standard,
    samples: list[Sample],
    rng: random.Random,
) -> MetricSummary | None:
    if not samples:
        return None
    values = sorted(s.minutes for s in samples)
    exceeding = [s for s in samples if s.minutes > standard.threshold_minutes]
    top_offenders = sorted(exceeding, key=lambda s: s.minutes, reverse=True)[:3]
    random_sample = rng.choice(exceeding) if exceeding else None
    return MetricSummary(
        standard=standard,
        samples=samples,
        exceeding=exceeding,
        random_sample=random_sample,
        top_offenders=top_offenders,
        avg=statistics.mean(values),
        median=statistics.median(values),
        stddev=statistics.stdev(values) if len(values) > 1 else 0.0,
        p90=percentile(values, 0.90),
        min_val=values[0],
        max_val=values[-1],
    )


def analyze_runs(
    repo: str,
    workflow: str,
    branch: str,
    window_start: datetime,
    window_end: datetime,
    runs_with_jobs: list[tuple[dict[str, Any], list[dict[str, Any]]]],
    rng: random.Random | None = None,
) -> WindowReport:
    if rng is None:
        rng = random.Random()

    success_count = 0
    failure_count = 0
    cancelled_count = 0
    other_count = 0
    total_runner_minutes_all = 0.0
    metric_samples: dict[str, list[Sample]] = {s.key: [] for s in STANDARDS}

    for run, jobs in runs_with_jobs:
        if run.get("status") != "completed":
            continue
        conclusion = run.get("conclusion")
        if conclusion == "success":
            success_count += 1
        elif conclusion == "failure":
            failure_count += 1
        elif conclusion == "cancelled":
            cancelled_count += 1
        else:
            other_count += 1

        job_durations: dict[str, float] = {}
        run_job_minutes = 0.0
        latest_job_end: datetime | None = None
        for job in jobs:
            if job.get("conclusion") in ("skipped", None):
                continue
            started = job.get("started_at")
            completed = job.get("completed_at")
            if not started or not completed:
                continue
            t0 = parse_iso(started)
            t1 = parse_iso(completed)
            dur_min = max(0.0, (t1 - t0).total_seconds() / 60.0)
            run_job_minutes += dur_min
            job_durations[job["name"]] = job_durations.get(job["name"], 0.0) + dur_min
            if latest_job_end is None or t1 > latest_job_end:
                latest_job_end = t1

        total_runner_minutes_all += run_job_minutes
        if conclusion != "success":
            continue

        run_id = int(run["id"])
        run_url = run.get("html_url") or f"https://github.com/{repo}/actions/runs/{run_id}"
        sha = str(run.get("head_sha") or "")
        commit_url = f"https://github.com/{repo}/commit/{sha}" if sha else run_url
        title = str(run.get("display_title") or "").splitlines()[0][:100]
        created_at = str(run.get("created_at") or "")

        def make_sample(minutes: float) -> Sample:
            return Sample(
                run_id=run_id,
                run_url=run_url,
                commit_sha=sha,
                commit_url=commit_url,
                commit_title=title,
                created_at=created_at,
                minutes=minutes,
            )

        run_start_str = run.get("run_started_at") or run.get("created_at")
        if run_start_str:
            t_start = parse_iso(run_start_str)
            t_end = latest_job_end or parse_iso(run["updated_at"])
            wall_min = max(0.0, (t_end - t_start).total_seconds() / 60.0)
            metric_samples["run_wall_clock"].append(make_sample(wall_min))

        if jobs:
            metric_samples["total_runner_minutes"].append(make_sample(run_job_minutes))

        for name, dur_min in job_durations.items():
            key = f"job:{name}"
            if key in metric_samples:
                metric_samples[key].append(make_sample(dur_min))

    metrics: list[MetricSummary] = []
    for std in STANDARDS:
        summary = build_metric_summary(std, metric_samples[std.key], rng)
        if summary is not None:
            metrics.append(summary)

    total_completed = success_count + failure_count + cancelled_count + other_count
    return WindowReport(
        repo=repo,
        workflow=workflow,
        branch=branch,
        window_start=window_start,
        window_end=window_end,
        total_completed=total_completed,
        success_count=success_count,
        failure_count=failure_count,
        cancelled_count=cancelled_count,
        other_count=other_count,
        total_runner_minutes_all_runs=total_runner_minutes_all,
        metrics=metrics,
    )


def format_sample_line(sample: Sample, threshold: float) -> str:
    delta = sample.minutes - threshold
    short_sha = sample.commit_sha[:9] if sample.commit_sha else "unknown"
    ts = sample.created_at.replace("T", " ").replace("Z", " UTC")
    title = sample.commit_title or "(no title)"
    return (
        f"[run #{sample.run_id}]({sample.run_url}) — "
        f"**{sample.minutes:.2f}m** (+{delta:.2f}m over {threshold:.1f}m) — "
        f"{ts} — [`{short_sha}`]({sample.commit_url}) {title}"
    )


def format_stats_table(metrics: list[MetricSummary]) -> list[str]:
    lines = [
        "| Metric | n | Standard | Avg | Median | StdDev | P90 | Min | Max | Over Std | Status |",
        "|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|",
    ]
    for m in metrics:
        if m.median_exceeded:
            status = "FAIL (median > std)"
        elif m.is_violation:
            status = "WARN (outliers)"
        else:
            status = "OK"
        lines.append(
            f"| {m.standard.label} | {len(m.samples)} | {m.standard.threshold_minutes:.1f}m | "
            f"{m.avg:.2f}m | {m.median:.2f}m | {m.stddev:.2f}m | {m.p90:.2f}m | "
            f"{m.min_val:.2f}m | {m.max_val:.2f}m | {len(m.exceeding)}/{len(m.samples)} | {status} |"
        )
    return lines


def format_standards_details() -> list[str]:
    lines = [
        "<details>",
        "<summary>Encoded CI runtime standards &amp; reasoning (2026-12-30 baseline)</summary>",
        "",
        "Standards live in `tools/scripts/check_ci_runtime.py` and run daily via `.github/workflows/ci-runtime-check.yml`.",
        "Thresholds were set after PR #1860/#1865 (PR scoping), PR #3148 (parallel DB tests & image pre-pull),",
        "PR #3521/#3539 (prebuilt release tools), PR #3870 (`merge-base` diff, manual-tag exclusion, split `leaflab/api` perf suites),",
        "and PR #3868/#3869/#3872 (Python/OCI speedups).",
        "",
        "| Metric | Standard | Rationale |",
        "|---|---:|---|",
    ]
    for std in STANDARDS:
        lines.append(f"| {std.label} | {std.threshold_minutes:.1f}m | {std.rationale} |")
    lines.extend(["", "</details>"])
    return lines


def render_daily_report(report: WindowReport) -> str:
    start_s = report.window_start.strftime("%Y-%m-%d %H:%M UTC")
    end_s = report.window_end.strftime("%Y-%m-%d %H:%M UTC")
    lines = [
        f"## Daily CI Runtime Check — {report.window_end.strftime('%Y-%m-%d')}",
        "",
        f"Window: `{start_s}` → `{end_s}` (`{report.workflow}` on `{report.branch}`, `push` events)",
        "",
        (
            f"Completed runs: **{report.total_completed}** "
            f"({report.success_count} success, {report.failure_count} failure, "
            f"{report.cancelled_count} cancelled"
            + (f", {report.other_count} other" if report.other_count else "")
            + f") — **{report.total_runner_minutes_all_runs:.1f} total runner-minutes** burned in window."
        ),
        "",
    ]

    if not report.metrics:
        lines.append("No successful `main` push runs found in this window.")
        return "\n".join(lines) + "\n"

    lines.extend(format_stats_table(report.metrics))
    lines.append("")

    if not report.violations:
        lines.append("All metrics stayed within encoded standards.")
        return "\n".join(lines) + "\n"

    lines.append("### Violations")
    lines.append("")
    for m in report.violations:
        lines.append(
            f"#### {m.standard.label} (standard: **{m.standard.threshold_minutes:.1f}m**, "
            f"{len(m.exceeding)}/{len(m.samples)} runs over)"
        )
        if m.random_sample is not None:
            lines.append(
                f"- **Random sample exceeding run:** {format_sample_line(m.random_sample, m.standard.threshold_minutes)}"
            )
        lines.append("- **Top 3 worst offenders:**")
        for idx, s in enumerate(m.top_offenders, start=1):
            lines.append(f"  {idx}. {format_sample_line(s, m.standard.threshold_minutes)}")
        lines.append("")

    return "\n".join(lines).rstrip() + "\n"


def render_issue_body(report: WindowReport, week_title: str) -> str:
    lines = [
        f"# {week_title}",
        "",
        "Automated stewardship tracking for `main` CI runtimes on free GitHub-hosted runners.",
        "Daily comments are appended whenever one or more metrics exceed the encoded standard.",
        "",
        f"Latest violation report updated: **{report.window_end.strftime('%Y-%m-%d %H:%M UTC')}**",
        "",
        *format_stats_table(report.metrics),
        "",
        *format_standards_details(),
    ]
    return "\n".join(lines).rstrip() + "\n"


class GitHubClient:
    def __init__(self, repo: str, token: str) -> None:
        self.repo = repo
        self.token = token
        self.base_url = "https://api.github.com"

    def request(
        self,
        method: str,
        path: str,
        params: dict[str, str | int] | None = None,
        payload: dict[str, Any] | None = None,
    ) -> Any:
        url = f"{self.base_url}{path}"
        if params:
            url = f"{url}?{urllib.parse.urlencode(params)}"
        headers = {
            "Accept": "application/vnd.github+json",
            "Authorization": f"Bearer {self.token}",
            "X-GitHub-Api-Version": "2022-11-28",
            "User-Agent": "ci-runtime-check",
        }
        data = None
        if payload is not None:
            data = json.dumps(payload).encode("utf-8")
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(url, data=data, headers=headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=30) as resp:
                raw = resp.read().decode("utf-8")
                return json.loads(raw) if raw else {}
        except urllib.error.HTTPError as exc:
            body = exc.read().decode("utf-8", errors="replace")
            raise RuntimeError(f"GitHub API {method} {path} failed ({exc.code}): {body}") from exc

    def list_completed_runs(
        self,
        workflow: str,
        branch: str,
        since: datetime,
        until: datetime,
    ) -> list[dict[str, Any]]:
        created_filter = f"{since.strftime('%Y-%m-%dT%H:%M:%SZ')}..{until.strftime('%Y-%m-%dT%H:%M:%SZ')}"
        runs: list[dict[str, Any]] = []
        page = 1
        while True:
            resp = self.request(
                "GET",
                f"/repos/{self.repo}/actions/workflows/{workflow}/runs",
                params={
                    "branch": branch,
                    "event": "push",
                    "status": "completed",
                    "created": created_filter,
                    "per_page": 100,
                    "page": page,
                },
            )
            batch = resp.get("workflow_runs", [])
            runs.extend(batch)
            if len(batch) < 100 or page >= 5:
                break
            page += 1
        return runs

    def list_run_jobs(self, run_id: int) -> list[dict[str, Any]]:
        resp = self.request(
            "GET",
            f"/repos/{self.repo}/actions/runs/{run_id}/jobs",
            params={"per_page": 100},
        )
        return resp.get("jobs", [])

    def get_latest_successful_run(
        self,
        workflow: str,
        exclude_run_id: int | None = None,
    ) -> dict[str, Any] | None:
        resp = self.request(
            "GET",
            f"/repos/{self.repo}/actions/workflows/{workflow}/runs",
            params={
                "status": "success",
                "per_page": 10,
            },
        )
        for run in resp.get("workflow_runs", []):
            if exclude_run_id is not None and int(run["id"]) == exclude_run_id:
                continue
            return run
        return None

    def has_commits_since(self, branch: str, since: datetime) -> bool:
        resp = self.request(
            "GET",
            f"/repos/{self.repo}/commits",
            params={
                "sha": branch,
                "since": since.strftime("%Y-%m-%dT%H:%M:%SZ"),
                "per_page": 1,
            },
        )
        return bool(resp)

    def find_issue_by_title(self, title: str) -> dict[str, Any] | None:
        query = f'repo:{self.repo} is:issue in:title "{title}"'
        resp = self.request("GET", "/search/issues", params={"q": query, "per_page": 20})
        for item in resp.get("items", []):
            if item.get("title") == title and "pull_request" not in item:
                return item
        return None

    def create_issue(self, title: str, body: str, labels: tuple[str, ...]) -> dict[str, Any]:
        return self.request(
            "POST",
            f"/repos/{self.repo}/issues",
            payload={"title": title, "body": body, "labels": list(labels)},
        )

    def update_issue(self, issue_number: int, body: str) -> dict[str, Any]:
        return self.request(
            "PATCH",
            f"/repos/{self.repo}/issues/{issue_number}",
            payload={"body": body},
        )

    def add_comment(self, issue_number: int, body: str) -> dict[str, Any]:
        return self.request(
            "POST",
            f"/repos/{self.repo}/issues/{issue_number}/comments",
            payload={"body": body},
        )


def should_skip_no_new_commits(
    client: GitHubClient,
    check_workflow: str,
    branch: str,
    exclude_run_id: int | None = None,
) -> tuple[bool, str | None]:
    last_run = client.get_latest_successful_run(check_workflow, exclude_run_id=exclude_run_id)
    if last_run is None:
        return False, None
    ts = last_run.get("run_started_at") or last_run.get("created_at")
    if not ts:
        return False, None
    since = parse_iso(str(ts))
    if client.has_commits_since(branch, since):
        return False, str(ts)
    return True, str(ts)


def write_step_summary(text: str) -> None:
    summary_path = os.environ.get("GITHUB_STEP_SUMMARY")
    if not summary_path:
        return
    with open(summary_path, "a", encoding="utf-8") as fh:
        fh.write(text)
        if not text.endswith("\n"):
            fh.write("\n")


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", default=os.environ.get("GITHUB_REPOSITORY", "whale-net/everything"))
    parser.add_argument("--workflow", default=DEFAULT_WORKFLOW)
    parser.add_argument("--check-workflow", default=DEFAULT_CHECK_WORKFLOW)
    parser.add_argument("--branch", default=DEFAULT_BRANCH)
    parser.add_argument("--lookback-hours", type=int, default=DEFAULT_LOOKBACK_HOURS)
    parser.add_argument(
        "--skip-if-no-commits",
        action="store_true",
        help="Skip the check if no new commits landed on --branch since the last successful --check-workflow run.",
    )
    parser.add_argument("--dry-run", action="store_true", help="Print report without creating/updating issues.")
    return parser.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    args = parse_args(argv)
    token = os.environ.get("GITHUB_TOKEN") or os.environ.get("GH_TOKEN")
    if not token:
        print("GITHUB_TOKEN or GH_TOKEN must be set.", file=sys.stderr)
        return 2

    client = GitHubClient(args.repo, token)

    if args.skip_if_no_commits:
        current_run_id = int(os.environ["GITHUB_RUN_ID"]) if os.environ.get("GITHUB_RUN_ID") else None
        skip, last_ts = should_skip_no_new_commits(
            client,
            check_workflow=args.check_workflow,
            branch=args.branch,
            exclude_run_id=current_run_id,
        )
        if skip:
            msg = f"No new commits on `{args.branch}` since last successful `{args.check_workflow}` run ({last_ts}); skipping.\n"
            print(msg, end="")
            write_step_summary(msg)
            return 0

    now = datetime.now(timezone.utc)
    since = now - timedelta(hours=args.lookback_hours)

    runs = client.list_completed_runs(args.workflow, args.branch, since, now)
    runs_with_jobs = [(run, client.list_run_jobs(int(run["id"]))) for run in runs]
    report = analyze_runs(
        repo=args.repo,
        workflow=args.workflow,
        branch=args.branch,
        window_start=since,
        window_end=now,
        runs_with_jobs=runs_with_jobs,
    )

    comment_body = render_daily_report(report)
    print(comment_body)
    write_step_summary(comment_body)

    if not report.has_violations:
        print("No CI runtime violations detected; skipping issue update.")
        return 0

    week_title = iso_week_title(now)
    issue_body = render_issue_body(report, week_title)

    if args.dry_run:
        print(f"[dry-run] Would create/update weekly issue: {week_title}")
        return 0

    existing = client.find_issue_by_title(week_title)
    if existing is None:
        created = client.create_issue(week_title, issue_body, ISSUE_LABELS)
        issue_num = int(created["number"])
        client.add_comment(issue_num, comment_body)
        print(f"Created issue #{issue_num} ({week_title}) and posted daily report.")
    else:
        issue_num = int(existing["number"])
        client.update_issue(issue_num, issue_body)
        client.add_comment(issue_num, comment_body)
        print(f"Updated issue #{issue_num} ({week_title}) and posted daily report.")

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
