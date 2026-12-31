---
name: loop-design-panel
description: Drives a feature (or milestone) through the full krill design pipeline unattended — dispatches /krill:design with --stakeholder-meeting, then a reviewer subagent that stands in for whatever would otherwise need a human, until a signoff revision event with signoff_status approved lands. Same agent architecture as /krill:loop-plan-implement-validate: every phase runs in its own fresh subagent so this session's context never absorbs revision-event traffic. Use for "design this without me", "let the panel settle this", "auto-approve this design", or when no human reviewer is available right now.
---

# loop-design-panel

Chains `/krill:design --stakeholder-meeting` with a `reviewer`
subagent that stands in for the human at every point the pipeline would
otherwise stop and ask one, until a `signoff` revision event lands.

**No separate agent-approval marker is needed.** Every
`RevisionEvent`'s `acting`/`on_behalf_of` `Subject` records whether the
caller was a human (`kind: human`, via auth) or an agent (`kind:
service`, via whagent-net) — provenance is structural. A `signoff` event
appended by this skill's `reviewer` dispatch is indistinguishable in
*mechanics* from a human's, but its `acting.kind` on the stored event tells
you it wasn't one — `status` and `get_design_session` both surface this.

## Usage

```
/krill:loop-design-panel "short feature description"
/krill:loop-design-panel <design-session-id>
/krill:loop-design-panel <product-id> --milestone M2
/krill:loop-design-panel <design-session-id> --personas "Operator,Release engineer" --max-panel-rounds 2
```

- `--milestone M<n>` — forwarded to the initial `/krill:design`
  dispatch (the positional argument becomes a product id).
- `--personas "<a,b>"` — forwarded to the stakeholder meeting, both in the
  initial `design` dispatch and in every panel round this skill runs
  directly. Defaults to every persona named in the spec.
- `--stakeholder-rounds <n>` — forwarded to the initial `design`
  dispatch's own cap (default 2 there); *not* this skill's cap.
- `--max-panel-rounds <n>` — this skill's own cap, applied separately to
  stakeholder-disagreement rulings and agent-review changes-requested
  rounds. Defaults to 3. Hitting it means a disagreement `reviewer`
  genuinely can't settle; the loop stops and hands it to the user rather
  than manufacturing a ruling.
- `--with-strong-models` — run the `reviewer` at `opus` (its pre-lowering
  model); forwarded to the initial `design` dispatch and each stakeholder
  meeting.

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

1. **Resolve the starting point.**
   - Given a design-session id: `get_design_session {id}`. If the last event
     is already `signoff` with `approved`, stop and point the user to
     `/krill:plan <feature-set-id> --milestone-id <id>` — there's nothing left to do.
   - Given a bare description or nothing: proceed straight to step 2.

2. **Design phase (subagent).** Dispatch a fresh `general-purpose` subagent:
   invoke `Skill` with `skill: "krill:design"`, forwarding the target,
   `--milestone`, `--stakeholder-meeting` (always included), and
   `--stakeholder-rounds`/`--personas`/`--with-strong-models` if given. Add one explicit
   unattended-run instruction: if intake is still needed, apply
   `agents/producer.md` Mode 0's "thinner input, note the assumptions"
   allowance immediately instead of pausing for live back-and-forth — the
   description given is all the input there is. Let it run to completion,
   then report back *only*:
   - the design-session id,
   - one of: **ready for hand-off**, **blocked: stakeholder disagreement**
     (round number + the standing `SB-` ids), or **blocked: architect
     stalled**,
   - and, if `--milestone` was given, the milestone id.

3. **Route on the design phase's report.**
   - **Ready for hand-off** → step 5.
   - **Blocked: architect stalled** → stop, report to the user — a real spec
     conflict, not something a `reviewer` ruling can settle.
   - **Blocked: stakeholder disagreement** → step 4.

4. **Panel round.** Track a panel-round counter, starting at 1.
   a. Dispatch `krill:reviewer` (model `sonnet`) with Mode: Ruling — the
      design-session id and the round number. It appends a `ruling` revision
      event (sustained `SB-` questions stay open with the required change;
      overruled ones resolve, each with an `SR-` rationale question) and
      returns the sustained/overruled counts.
   b. Dispatch `krill:producer` (Mode 2) with the design-session id
      and round number (it reads the ruling's open questions itself —
      CONVENTIONS.md "Subagent dispatch: ids, not bodies"), instructing it
      to fold in every **sustained** item via an `answer` event (and a
      follow-up entity create or `amend_*` call if a Requirement needs to change)
      and resolve the overruled items' `SR-` questions.
   c. Dispatch `krill:architect` for a fresh `reconciliation`. Loop
      producer↔architect exactly as `design` steps 5-6 do until sign-off
      (cap 5 rounds).
   d. Once clear, invoke `/krill:stakeholder-meeting
      <design-session-id>` directly for the next round, passing
      `--with-strong-models` if given.
   e. **Cleared** → step 5. **Blocked again** → increment the panel-round
      counter; at `--max-panel-rounds`, stop and report the standing
      disagreement (including `reviewer`'s prior rulings) to the user.
      Otherwise repeat from 4a.

5. **Agent review (subagent).** Dispatch `krill:reviewer` (model
   `sonnet`) with Mode: Agent review — the design-session id. It appends a
   `signoff` revision event (`approved` or `changes_requested`) with its
   reasoning in the dispatch response.

6. **Route on the review decision.** Track a separate review-round counter.
   - **Approved** → step 7.
   - **Changes requested** → dispatch `krill:producer` (Mode 2) and
     `krill:architect` for another round, then repeat step 5.
     Increment the counter each time; stop at `--max-panel-rounds`.

7. **Report.** If this is a milestone-scoped design, call
   `set_milestone_status {milestone_id, status: "designed"}` then
   `{status: "planned", note: "design session <design-session-id> signed
   off"}` (CONVENTIONS.md) — the edge table puts `designed` between
   `in design` and `planned`, so both calls are required. There is no
   separate "publish" dispatch — the
   `signoff` event from step 5 already made the proposed entities the
   approved plan.

8. **Report to the user.** The design-session id, that its final event is a
   `signoff` with `acting.kind: service` (i.e. not a human), how many panel
   rulings (if any) were made and their outcome, and that
   `/krill:plan <feature-set-id> --milestone-id <id>` is next (a
   Milestone is required — CONVENTIONS.md "Milestone required"). State
   plainly that no human reviewed this design.
