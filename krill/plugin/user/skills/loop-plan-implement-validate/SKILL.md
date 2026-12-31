---
name: loop-plan-implement-validate
description: Drives a signed-off krill design all the way to a set of merged PRs unattended — dispatches /krill:plan, /krill:implement, and /krill:validate each to their own fresh subagent, looping implement→validate again whenever validate routes findings back to Implementation, until validate reports a clean merge. Finishes with an independent final-verification subagent. Use for "run this plan end to end", "loop plan/implement/validate until done", or "get this whole plan merged without me babysitting each phase".
---

# loop-plan-implement-validate

Chains `/krill:plan` → `/krill:implement` → `/krill:validate`
to completion, re-looping `implement`→`validate` whenever `validate`
produces follow-up findings, until every task PR is merged into `main`.
Each phase runs in its own fresh subagent that re-enters that phase's skill
via the `Skill` tool, so this session never runs a phase's `gh`/`git` steps
itself and only relays each subagent's short summary. Those phase
subagents dispatch their own personas (`plan` → `planner`; `implement` →
`worker`/`validator`/`mergepush`; `validate` → `system-validator`/
`planner`); this orchestrator never talks to a persona directly. It is a
convenience wrapper: it adds no git hygiene of its own.

Starts from a krill FeatureSet/design-session id (once signed off) and a
krill Milestone id. **`<milestone-id>` is required** — with none, stop and
report the "Milestone required" hard stop in CONVENTIONS.md (cut the
milestone first via `/krill:product`/`/krill:design`). Hand
each phase's subagent the Milestone id and the manifest's task ids and
dependency edges only — never task bodies; the subagent reads each task with
`get_task {id}` (CONVENTIONS.md "Subagent dispatch: ids, not bodies"). A
subagent missing the ids can recover the task set with `list_tasks
{milestone_id}`.

Every `worker`/`validator`/`system-validator` dispatch inside
`implement`/`validate` has a working task-lifecycle tool surface. A
`forbidden` from one of those tools is a real regression: report it and
stop.

## Usage

```
/krill:loop-plan-implement-validate <feature-set-id> --milestone-id <milestone-id>
/krill:loop-plan-implement-validate <feature-set-id> --milestone-id <milestone-id> --max-subagents 2 --with-strong-models
/krill:loop-plan-implement-validate <feature-set-id> --milestone-id <milestone-id> --max-iterations 8
```

- `--max-subagents <N>` — forwarded verbatim to `/krill:implement` on
  every iteration. Defaults to 4.
- `--planner-model <model>` — forwarded to `/krill:plan`, first
  iteration only. Defaults to `opus`.
- `--with-strong-models` — forwarded to `/krill:validate`, whose
  system-validator then runs at `opus` (its pre-lowering model); the other
  phases dispatch personas with unchanged models.
- `--max-iterations <N>` — safety cap on `implement`↔`validate` cycles
  before stopping and reporting the plan stuck. Defaults to 3; a
  well-scoped plan converges in 1-2, so hitting the cap points at
  recurring findings rather than a slow plan.

## Context discipline

Keep this session and every subagent cheap — context is re-read on every
turn:

- Do not read `references/CONVENTIONS.md` or persona files into this
  session. The subagent gets the persona file path and the ids, and reads
  only its own persona file (for mechanics, grep CONVENTIONS.md for the
  heading then `sed -n a,bp` that section).
- krill MCP through codemode returns only projected fields — never the raw
  `structuredContent` from list/get payloads.
- Dispatch in the background and end the turn; the completion notification
  is the wait — no polling turns. Resume an interrupted subagent instead of
  dispatching a fresh one. This session orchestrates only and never runs a
  phase's shell/git/PR commands inline.
- Every subagent prompt ends with: "Reply with ≤10 lines: ids, verdicts, PR
  links. No raw command output or entity bodies."

## Steps

1. **Confirm root state.** Check the design session (or FeatureSet slice)
   ended in `signoff`/`approved` — the same check `krill:plan` step 1
   does; if not, point the user to `/krill:design`,
   `/krill:review`, or `/krill:loop-design-panel` and stop.
   Note whether tasks already exist (`list_tasks {milestone_id}`, plus each
   milepebble's per CONVENTIONS.md "Milestone given: check its milepebbles
   first").

2. **Plan phase (subagent), only if no tasks exist yet.** Dispatch a fresh
   `general-purpose` subagent with a self-contained prompt: invoke `Skill`
   with `skill: "krill:plan"`, args the FeatureSet id (plus
   `--milestone-id`, and `--planner-model` if given), let it finish, then
   report back *only* the task manifest (ids, titles, starting lanes,
   dependency edges). No raw `gh`/`git` output should reach this
   session. If tasks already exist, skip the dispatch and carry the
   manifest forward.

3. **Implement phase (subagent).** Dispatch a fresh `general-purpose`
   subagent: invoke `Skill` with `skill: "krill:implement"`, args
   `<milestone-id>` (plus `--max-subagents <N>` if given), let it finish, then report
   back *only* whether every task reached `Done` and, per task, its id,
   branch, and PR number/URL (the milestone ledger's rows). Keep this
   `{task → branch → PR}` list for step 6. Never dispatch a second
   `implement` subagent while one is still running or may be (a retry
   after a usage-limit kill included): confirm the earlier one is stopped
   first, then the new one resumes from the milestone's on-disk ledger
   (CONVENTIONS.md "Integration state on disk"). If its report has a
   `BLOCKING` list (a `Done` task with no PR, or an unmerged one), treat
   the phase as unfinished: re-dispatch `implement` to drain it, and
   surface it to the user if the same task is still listed after that.
   If tasks remain blocked (not
   `Done`, not merely waiting on a dependency that will clear next pass),
   surface it to the user and stop — a stuck task is a condition for a
   human.

4. **Validate phase (subagent).** Dispatch a fresh `general-purpose`
   subagent: invoke `Skill` with `skill: "krill:validate"`, args
   `<milestone-id>` (plus `--with-strong-models` if given), let it finish, then report back *only*:
   - **Clean pass:** the final task list (branch → PR
     number/URL, all merged).
   - **Findings:** the new follow-up task ids `validate` had `planner`
     create.

5. **Loop control.** Clean pass → step 6. Findings → increment the
   iteration counter; if it has reached `--max-iterations`, stop and report
   the plan stuck, listing the outstanding findings and pointing to
   `/krill:implement <milestone-id>` to continue manually. Otherwise return to
   step 3 — the next `implement` picks up the new follow-up tasks.

6. **Final verification (subagent).** Dispatch one more fresh
   `general-purpose` subagent, never inline. Hand it *only* the
   `{task → branch → PR number/URL}` list from steps 3-4 as its worklist.
   Ask it to confirm independently:
   - every listed PR is `MERGED` (`gh pr view <branch-or-number> --json
     state,mergedAt`),
   - no PR belonging to this plan is still open,
   - `main` contains every task's work (e.g. `git log --oneline
     origin/main` grep per task).

   It reports back a short pass/fail plus any discrepancy — nothing else.

7. **Report.** Give the user the final merged PR list (numbers + URLs) and
   step 6's verdict. If step 6 found a discrepancy, surface it plainly
   rather than declaring the plan done.
