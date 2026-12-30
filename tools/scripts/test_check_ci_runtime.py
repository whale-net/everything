"""Unit tests for check_ci_runtime.py."""

from __future__ import annotations

from datetime import datetime, timezone
import random
import unittest

from tools.scripts import check_ci_runtime as ccr


def _make_run(
    run_id: int,
    started_at: str,
    updated_at: str,
    conclusion: str = "success",
    title: str = "test commit",
) -> dict:
    return {
        "id": run_id,
        "status": "completed",
        "conclusion": conclusion,
        "created_at": started_at,
        "run_started_at": started_at,
        "updated_at": updated_at,
        "head_sha": f"{run_id:040d}"[:40],
        "display_title": title,
        "html_url": f"https://github.com/whale-net/everything/actions/runs/{run_id}",
    }


def _make_job(name: str, started_at: str, completed_at: str, conclusion: str = "success") -> dict:
    return {
        "name": name,
        "started_at": started_at,
        "completed_at": completed_at,
        "conclusion": conclusion,
    }


class CheckCiRuntimeTest(unittest.TestCase):
    def test_iso_week_title(self) -> None:
        dt = datetime(2026, 12, 30, 9, 0, tzinfo=timezone.utc)
        self.assertEqual(ccr.iso_week_title(dt), "CI Runtime Regressions — 2026-W53")

    def test_percentile_interpolates(self) -> None:
        self.assertAlmostEqual(ccr.percentile([10.0, 20.0], 0.5), 15.0)
        self.assertAlmostEqual(ccr.percentile([10.0], 0.9), 10.0)
        self.assertAlmostEqual(ccr.percentile([0.0, 10.0, 20.0], 0.9), 18.0)

    def test_no_violations_report(self) -> None:
        start = datetime(2026, 12, 29, 9, 0, tzinfo=timezone.utc)
        end = datetime(2026, 12, 30, 9, 0, tzinfo=timezone.utc)
        runs = [
            (
                _make_run(101, "2026-12-30T01:00:00Z", "2026-12-30T01:18:00Z"),
                [
                    _make_job("Test", "2026-12-30T01:00:00Z", "2026-12-30T01:05:00Z"),
                    _make_job("Test Database Integration", "2026-12-30T01:00:00Z", "2026-12-30T01:18:00Z"),
                    _make_job("Build Summary", "2026-12-30T01:18:00Z", "2026-12-30T01:18:05Z"),
                ],
            )
        ]
        report = ccr.analyze_runs("whale-net/everything", "ci.yml", "main", start, end, runs, rng=random.Random(1))
        self.assertFalse(report.has_violations)
        self.assertEqual(report.success_count, 1)
        md = ccr.render_daily_report(report)
        self.assertIn("All metrics stayed within encoded standards.", md)

    def test_violations_include_random_sample_top3_and_stats(self) -> None:
        start = datetime(2026, 12, 29, 9, 0, tzinfo=timezone.utc)
        end = datetime(2026, 12, 30, 9, 0, tzinfo=timezone.utc)
        runs = [
            # 1 normal run
            (
                _make_run(1, "2026-12-30T00:00:00Z", "2026-12-30T00:15:00Z", title="normal run"),
                [_make_job("Test", "2026-12-30T00:00:00Z", "2026-12-30T00:05:00Z")],
            ),
            # 4 Test runs over 8.0m threshold
            (
                _make_run(2, "2026-12-30T01:00:00Z", "2026-12-30T01:10:00Z", title="slow 10m"),
                [_make_job("Test", "2026-12-30T01:00:00Z", "2026-12-30T01:10:00Z")],
            ),
            (
                _make_run(3, "2026-12-30T02:00:00Z", "2026-12-30T02:14:00Z", title="slow 14m"),
                [_make_job("Test", "2026-12-30T02:00:00Z", "2026-12-30T02:14:00Z")],
            ),
            (
                _make_run(4, "2026-12-30T03:00:00Z", "2026-12-30T03:12:00Z", title="slow 12m"),
                [_make_job("Test", "2026-12-30T03:00:00Z", "2026-12-30T03:12:00Z")],
            ),
            (
                _make_run(5, "2026-12-30T04:00:00Z", "2026-12-30T04:16:00Z", title="slow 16m"),
                [_make_job("Test", "2026-12-30T04:00:00Z", "2026-12-30T04:16:00Z")],
            ),
            # 1 failed run (counted in runner minutes & summary, not duration stats)
            (
                _make_run(6, "2026-12-30T05:00:00Z", "2026-12-30T05:20:00Z", conclusion="failure", title="failed run"),
                [_make_job("Test Database Integration", "2026-12-30T05:00:00Z", "2026-12-30T05:20:00Z", conclusion="failure")],
            ),
        ]
        report = ccr.analyze_runs("whale-net/everything", "ci.yml", "main", start, end, runs, rng=random.Random(0))
        self.assertTrue(report.has_violations)
        self.assertEqual(report.success_count, 5)
        self.assertEqual(report.failure_count, 1)
        self.assertAlmostEqual(report.total_runner_minutes_all_runs, 5 + 10 + 14 + 12 + 16 + 20)

        test_metric = next(m for m in report.metrics if m.standard.key == "job:Test")
        self.assertEqual(len(test_metric.exceeding), 4)
        self.assertEqual([s.run_id for s in test_metric.top_offenders], [5, 3, 4])
        self.assertIsNotNone(test_metric.random_sample)
        self.assertIn(test_metric.random_sample.run_id, {2, 3, 4, 5})
        self.assertTrue(test_metric.median_exceeded)

        md = ccr.render_daily_report(report)
        self.assertIn("Random sample exceeding run:", md)
        self.assertIn("Top 3 worst offenders:", md)
        self.assertIn("FAIL (median > std)", md)
        self.assertIn("StdDev", md)

        body = ccr.render_issue_body(report, "CI Runtime Regressions — 2026-W53")
        self.assertIn("2026-12-30 baseline", body)

    def test_should_skip_no_new_commits(self) -> None:
        class FakeClient:
            def __init__(self, last_run, has_commits):
                self._last_run = last_run
                self._has_commits = has_commits
                self.seen_since = None

            def get_latest_successful_run(self, workflow, exclude_run_id=None):
                return self._last_run

            def has_commits_since(self, branch, since):
                self.seen_since = since
                return self._has_commits

        # No prior run -> proceed
        skip, ts = ccr.should_skip_no_new_commits(FakeClient(None, False), "ci-runtime-check.yml", "main")
        self.assertFalse(skip)
        self.assertIsNone(ts)

        # Prior run exists, no commits since -> skip
        last = {"id": 123, "run_started_at": "2026-12-29T09:00:00Z"}
        client = FakeClient(last, False)
        skip, ts = ccr.should_skip_no_new_commits(client, "ci-runtime-check.yml", "main", exclude_run_id=124)
        self.assertTrue(skip)
        self.assertEqual(ts, "2026-12-29T09:00:00Z")
        self.assertEqual(client.seen_since, datetime(2026, 12, 29, 9, 0, tzinfo=timezone.utc))

        # Prior run exists, new commits -> proceed
        skip, ts = ccr.should_skip_no_new_commits(FakeClient(last, True), "ci-runtime-check.yml", "main")
        self.assertFalse(skip)
        self.assertEqual(ts, "2026-12-29T09:00:00Z")


if __name__ == "__main__":
    unittest.main()
