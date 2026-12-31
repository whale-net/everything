---
name: krill-implement
description: Runs the swimlane execution phase of a krill plan — orchestrates worker and validator personas in parallel batches, via per-task branches created in dedicated worktrees, over ready krill Tasks from planner's manifest until every task reaches Done, then hands each batch's push/PR integration and continuous trunk-merge off to a mergepush subagent. Requires a krill Milestone with the tasks /krill-plan created; with none, it stops and says to cut the milestone first.
---

# krill-implement

An orchestrator, not a worker: it gives each task its own branch and
worktree, dispatches `krill-worker`/`krill-validator` subagents concurrently against
them, then dispatches `krill-mergepush` once per batch to push, open/refresh PRs,
and merge into `main` whatever is `Done` and safe to land. The pipeline is
**merge-as-you-go**: a task starts only after every dependency's PR has
merged, always from fresh `origin/main`, so no branch ever carries a copy
of another task's commits. Git mechanics (branch naming, worktree creation,
PR shape, the on-disk ledger and lock) are in
`references/CONVENTIONS.md` § "Git hygiene".

**Responsibilities.** The orchestrator creates every branch and its
worktree itself. Workers/validators only edit and commit inside the
worktree they're handed; they never push, merge, or open PRs. Neither does
the orchestrator — `krill-mergepush` runs all of that, dispatched once per batch
and waited on before the next scan, so `git`/`gh` output stays out of this
session. `krill-mergepush` resolves additive-list conflicts itself; one it
reports as `conflict` is semantic and comes back here (inline for a small
one, or an ad-hoc subagent scoped to that one merge —
never hand a worker an unresolved conflict).

**One integrator at a time.** Never have two agents pushing/merging this
milestone's PRs at once: don't dispatch `krill-mergepush` (or a conflict-resolving
subagent) while an earlier one hasn't returned, and don't retry a stalled
one until it has been stopped. `krill-mergepush` enforces this with a lock; if it
reports `locked`, find out who holds it — remove the lock (`rmdir
<state>/mergepush.lock`) only after confirming that agent is dead.

## Usage

```
/krill-implement <milestone-id>
/krill-implement <milestone-id> --max-subagents 2
```

`<milestone-id>` is required. With no krill Milestone (or no tasks under it),
stop and report the "Milestone required" hard stop in `CONVENTIONS.md`: cut the
milestone first (`/krill-product`/`/krill-design`), then run `/krill-plan`.

`--max-subagents <N>` — workers/validators run concurrently per batch;
defaults to 4.

## Subagent setup

Call `get_skill_resources` for `["references/CONVENTIONS.md", "references/agents/worker.md", "references/agents/validator.md", "references/agents/mergepush.md"]`.
Define once per conversation via `define_subagent`:
- `krill-worker`: `system_prompt` from `references/agents/worker.md`, `enable_mcp_tools: true`, `enable_write_tools: true`.
- `krill-validator`: `system_prompt` from `references/agents/validator.md`, `enable_mcp_tools: true`, `enable_write_tools: false` (Wait: `validator` runs `bazel build`/`bazel test` via `run_command`, so set `enable_write_tools: true` while its prompt enforces read-only!).
- `krill-mergepush`: `system_prompt` from `references/agents/mergepush.md`, `enable_mcp_tools: true`, `enable_write_tools: true`.

In Pi, dispatch these through the `Agent` tool without a `model:` argument
(`subagent-model-policy` pins the model from the session model), and put
`CONVENTIONS.md` § "Context discipline" in every dispatch prompt: projected
krill fields, narrow shell reads, logs to a file, ≤10-line report.

## Steps

0. **Prerequisites:** `init_session {}` once and keep `session_id` as
   `<krill-session-id>` for every dispatch below (mint a fresh one if a call
   rejects it as unknown or expired); `git config rerere.enabled true`,
   `git config remote.pushDefault origin`, `git fetch origin main`. Set
   `<state>` to `$(git rev-parse --path-format=absolute
   --git-common-dir)/krill/<milestone-id>` and `mkdir -p` it.
   **Resume from it:** if `<state>/ledger.tsv` exists, its last line per
   task (`task`, `branch`, `worktree`, `PR`, `state`, time) is where a
   previous run left off — read it instead of rebuilding from `gh`, then
   reconcile once with `gh pr list --state all --limit 500 --json
   number,url,headRefName,state --jq '.[] | select(.headRefName |
   test("^pm[0-9]*-<milestone-id>/"))'` and `git worktree list`.
1. **Discovery**: use the task manifest `/krill-plan`
   reported (every task id, title, starting lane, and dependency edges) if
   you have it. If you don't, call `list_tasks {milestone_id}`
   (CONVENTIONS.md "Work axis") for the task ids — and on each milepebble
   from `list_milepebbles`, whose tasks never list under the parent
   (CONVENTIONS.md "Milestone given: check its milepebbles first") — then `get_task {id}` on
   each for its dependency edges — `list_tasks` itself doesn't carry
   dependencies, only id/title/`current_lane`/attempt count/live-claim.
2. A task is **ready** only when every dependency is `Done` **and its PR
   is merged** (ledger state `merged`) — call `get_task {id}` on each to
   confirm current state rather than trusting the manifest's snapshot. A
   dependency that is `Done` but unmerged is not a fork point: go to step 5
   and get it merged first. Before preparing a batch, check free disk
   (`df --output=avail -BG .`); under 30G, stop dispatching, let step 4's
   teardown and the `disk-cleanup` skill free space, and report it if
   that isn't enough. Take up to `max-subagents` ready tasks (lanes can mix
   in one batch), prepare each one's branch/worktree, then dispatch in
   parallel (all entries in a single `invoke_subagent` call with `Model: "inherit"`,
   `Workspace: "inherit"`):
   - **Branch/worktree:** branch `pm[<attempt>]-<milestone>/<task>-<slug>`.
     If the task already has a worktree (ledger, `git worktree list`),
     reuse it as-is. Else look for an existing
     `pm*-<milestone>/<task>-*` branch (local, then remote) and `git
     worktree add .claude/worktrees/<task> <branch>`. Otherwise `git fetch
     origin main` and `git worktree add .claude/worktrees/<task> -b
     <branch> origin/main` — always the freshly fetched `origin/main`,
     never local `main`, a dependency's branch, or a merge of several.
   - **Bazel cap:** in every new worktree, before anything runs Bazel
     there (a running server ignores a later idle-time change), write
     `.bazelrc.local` (the repo's `.bazelrc` imports it) so the limit holds
     whatever a worker types:
     ```sh
     printf 'startup --max_idle_secs=120\nbuild --jobs=%d\n' \
       "$(( $(nproc) / <max-subagents> > 2 ? $(nproc) / <max-subagents> : 2 ))" \
       > .claude/worktrees/<task>/.bazelrc.local
     ```
     Then append a ledger line with state `worktree`
     (`references/agents/mergepush.md` "Ledger" has the format).
   - **Dispatch:** `krill-worker` (Scaffold/Implementation/Testing) or
     `krill-validator` (Validation) with `<krill-session-id>`,
     `<task-id>`, `<worktree-path>`, and — for a `krill-worker` —
     `<sibling-task-ids>`: every other task in this batch plus every task
     whose PR is still unmerged. Ids only, not titles/bodies; they read
     those via `get_task` (CONVENTIONS.md "Subagent dispatch: ids, not
     bodies").
3. Once the whole batch returns, re-read each task via `get_task {id}` to
   see the lane krill itself moved it to (`complete_task`'s pass/fail
   delta) — that decides the next dispatch, not a field you set yourself.
4. Dispatch `krill-mergepush` once for the batch with `<milestone-id>` as root,
   the `<task-id>`, `<branch-name>`, `<worktree-path>` tuple for every
   task with a live worktree (this batch plus any earlier unmerged one) in
   dependency order, and `<done-task-ids>` — every such task whose
   `current_lane` is now `Done`. It pushes, opens/refreshes PRs, merges
   ready tasks (merging nothing is not a failure), tears down each merged
   task's worktree and Bazel output base, and returns per-task PR URLs,
   merge results, and the list of `Done` tasks still unmerged. A task it
   reports as `conflict` or as a failed check is resolved by you (inline or
   via an ad-hoc subagent) before it's eligible again; `main-red`
   is not a task failure — stop and report that `main` is broken.
5. **Drain before moving on.** If no task is ready but some `Done` task is
   unmerged, dispatch `krill-mergepush` again with the same tuples plus `wait`,
   so it sits on the pending checks instead of returning. Repeat until
   those PRs merge or one comes back as a failure to resolve.
6. Re-scan and repeat from step 1 until every task is `Done` and merged, or
   a full pass finds no ready work and nothing left to drain.
7. **Exit check, then report.** Before returning, every `Done` task must
   have a PR that is merged or open on the remote. Re-run step 0's single `gh pr list` call (not one `gh pr view` per
   branch) and compare it against the task list. Report
   each task's PR URL and merge state, and put any task that is `Done` but
   **not pushed / has no PR**, or `Done` but unmerged, under a `BLOCKING`
   heading at the top with the reason — never fold it into a summary line.
   Only when that list is empty and every task is `Done`, point to
   `/krill-validate <milestone-id>`; report anything blocked on a
   dependency clearly.

Every `krill-worker`/`krill-validator` dispatch has a working
`claim_task`/`complete_task` surface — see `references/agents/worker.md`. A
`forbidden` from either is a real regression; don't route around it,
surface it in your report as-is.
