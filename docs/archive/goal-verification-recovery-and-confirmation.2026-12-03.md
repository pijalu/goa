<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: goal verification recovery, confirmation boundary and duplicate goals

Closed 2026-12-03. Moved from `bugs.md`.

## Reported items

### Goal `verifyCommand` cannot be disabled for evidence-only completion

**Observed behavior:** A goal with the recorded command `make check && go test
-tags e2e ./internal/e2e -count=1 -run 'E2E' -timeout 25m` could not be closed
from already-recorded passing evidence without rerunning the command. Calling
`goal` with `action: "update"` and `verifyCommand: ""` returned
`invalid_verify_command`. Confirming completion with the command still present
executes it after confirmation, even when the user has explicitly authorized
skipping the rerun. There is no exposed operation to clear or disable the
command.

**Expected behavior:** Support an explicit way to clear or disable an existing
`verifyCommand` (for example, an empty value or a dedicated disable operation).
Require explicit user confirmation for that specific goal and mutation before
applying it. After confirmation, completion should then use the recorded
completion evidence without launching verification. User-authorized
evidence-only closure must not be silently converted into another test run.

### Compound `verifyCommand` values accepted at creation cannot be updated

**Observed behavior:** The update rejected the existing compound command above
with: `existing verifyCommand: verifyCommand timeout update requires one simple
go test command without shell operators or expansions`. Thus a command accepted
by goal creation is ineligible for the documented timeout-only update path. In
addition, an outer verification-wrapper timeout rejected a prior completion even
though the recorded final-tree gates had passed (`make check` in 113.56 seconds
and full E2E in 150.534 seconds); the inner `go test -timeout 25m` does not
provide a way to adjust that outer limit.

**Expected behavior:** Any command accepted at creation should have a supported,
scope-preserving update path. Allow compound-command timeout updates, or allow
replacement with an equivalently scoped valid command. Expose and permit
adjustment of the outer verification-wrapper timeout independently of the inner
test timeout, and report the configured limit and elapsed time on rejection.

### Blocked-goal recovery creates duplicate tracker goals instead of reusing state

**Observed behavior:** After verification rejection and blocked-goal recovery,
`goal list` contained duplicate queued tracker implementation and closure goals
(`lucky.wolf` and `cheery.jay`) in addition to the existing tracker work and the
unrelated `snug.cat` goal. Recovery therefore increased redundant tracker-only
queue entries rather than resolving the original goal's verification state.
Retrying completion also repeats the same prohibited command without changing
the blocker.

**Expected behavior:** Recovery should retain and update the original goal
identity, verification state, and queue position. It should not enqueue duplicate
implementation or closure goals for unchanged work, and it should not retry an
unchanged command automatically after the same wrapper limitation has already
caused a rejection.

### Dangerous goal-state changes require explicit user confirmation

**Observed behavior:** The agent-facing goal operations include destructive or
verification-weakening actions such as cancelling goals, replacing an active
goal, and changing verification behavior. Without a dedicated confirmation
boundary, an autonomous agent could discard work or bypass a gate merely to make
a blocked goal disappear. Automatic recovery must not be able to authorize such
a mutation itself.

**Expected behavior:** Require explicit user confirmation immediately before any
dangerous goal-state change, including cancellation, replacement, removal of
queued work, or disabling/changing verification in a way that weakens the gate.
The confirmation should identify the exact goal ID and requested mutation, be
scoped only to that operation, and be recorded so a later completion can cite
it. Once the user has confirmed, the tool must honor that specific operation
rather than rejecting it or substituting a rerun. Non-destructive reads and
scope-preserving timeout adjustments should not require this confirmation.

## Fix plans and outcomes


Order matters: the confirmation boundary (item 4) is infrastructure the other
three reuse, so it lands first; item 1 builds on it, item 2 and item 3 are
independent of each other.

### Plan — Dangerous goal-state changes require explicit user confirmation

Root cause: the agent-facing `goal` tool performs destructive mutations
directly (`handleCancel*`, `create` with `replace`, verify-command rewrites)
with no user boundary; the only approval surface in the codebase is
`ConfirmTool` (permission policy for `bash`/`write`/…), which does not cover
goal semantics.

- `core/goal/confirm.go`: `MutationOp` (`cancel`, `cancel_all`, `cancel_queued`,
  `replace`, `verify_disable`, `verify_change`), `MutationRequest{Op, GoalID,
  Name, Detail}`, `MutationConfirmation{ID, Op, GoalID, Name, Detail,
  ConfirmedAt, Actor}`. New durable event type `goal.confirm` with a
  `Confirmation` payload; `GoalMode.RecordConfirmation` appends it to the log
  and, when it targets the live goal, to the snapshot (`Confirmations`, capped
  at 8) so a later completion can cite it. Replay restores it.
- `tools/goal`: `Confirm MutationConfirmer` port plus `authorize(ctx, op, …)`
  which FAILS CLOSED when no confirmer is wired (headless/autonomous runs can
  never self-authorize). Gate `cancel` (all three scopes) and create-with-
  `replace` behind it; record the confirmation with the exact goal ID.
- `internal/app`: `attachGoalMutator(reg, fn)` injects the TUI confirmer
  (`engine.ShowSelector`: Confirm / Cancel, description naming the exact goal ID
  and mutation). The hook is retained on `subsystems` so a runtime-rebuilt goal
  tool (`/tools:goal:on`) gets the same one; headless leaves it nil.
- Test approach: `core/goal` — confirmation record appended + replayed +
  snapshot-capped; `tools/goal` — each dangerous op refused without a confirmer,
  refused on user reject, applied and recorded on accept, harmless ops
  unaffected; `internal/app` — attach wiring + fail-closed default.
- Validation: separate `go vet ./...`, `staticcheck ./...`, `gocognit -over 15 .`,
  `gocyclo -over 12 .`, `go test -count=1 -race -cover ./...`; plus an
  interactive/filmstrip run that shows the confirmation dialog and a cancel that
  is refused when the user picks Cancel.

### Plan — Goal `verifyCommand` cannot be disabled for evidence-only completion

- `goal` action `update` with `verifyCommand: ""` becomes the disable request
  (instead of the current `invalid_verify_command`). It requires the
  confirmation boundary (`verify_disable`) and the confirmation must name the
  exact goal ID and the command being dropped.
- `GoalMode.ClearVerifyCommand(expectedCommand, confirmation)`: compare-and-swap
  on the recorded command, clear it, reset the failure streak, persist a
  `verifyCommand: ""` patch (so replay distinguishes "never recorded" from
  "disabled by the user"), record the confirmation.
- Snapshot gains `verifyDisabled` + `verifyDisabledBy` (the confirmation), and
  the completion message cites it; completion then runs NO command and uses the
  recorded evidence only — never a silent re-run.
- Test approach: refused without a confirmer, refused on reject, cleared on
  accept with `VerifyCommand == nil`, verifier never called at completion,
  replay keeps it disabled, message cites the confirmation ID.
- Validation: same five gates, separately, plus a `/goal:log` reading showing the
  `goal.confirm` record.

### Plan — Compound `verifyCommand` values accepted at creation cannot be updated

- Replace the single-simple-command validator with `validateVerifyCommandUpdate`:
  shell-AST canonicalization over EVERY statement (still literal/simple — no
  expansions, redirects, assignments), stripping `go test -timeout` from each,
  requiring an identical canonical form (scope preserved) and every new timeout
  positive and within the authorized bound. A compound command such as
  `make check && go test … -timeout 25m` therefore has a supported update path.
- Outer wrapper bound: per-goal `verifyTimeoutMs` (snapshot, queue entry, and a
  `verifyTimeout` update arg like `20m`), bounded by the host limit
  (`VerifyTimeoutLimit`); scope-preserving so it needs no confirmation. The
  verifier gains the optional `BoundedVerifier` capability so a run honours the
  goal's bound independently of the inner `-timeout`.
- Rejection reporting: `VerifyOutcome.TimedOut` and
  `VerifyFailure.TimeoutMs/DurationMs`; the timeout message states the elapsed
  time and the configured limit that stopped it.
- Test approach: compound timeout update accepted; compound scope change
  rejected (and offered as a confirmed replacement instead); per-goal bound
  reaches the verifier; timeout failure prints limit + elapsed; existing
  spec-changed assertions updated.
- Validation: same five gates, separately.

### Plan — Blocked-goal recovery creates duplicate tracker goals

- Queue: add `PromoteToFront(id)` and `SetHandover(id, note)` to
  `GoalQueueStore` and to the tool's `GoalQueue` port so an existing entry keeps
  its ID, name, verification state and position instead of a duplicate copy.
- Unblock flow: when the blocked goal is ALREADY queued, move that entry to the
  front and refresh its handover with the block context (identity + verification
  state preserved); only prepend when it is genuinely absent.
- Investigation contract (`buildUnblockObjective`, `unblockCompletionCriterion`):
  the blocked goal is already queued in front — do NOT create a duplicate
  implementation/closure goal for unchanged work; the solution goes into the
  completion reason, which the tool appends to the queued goal's handover when
  an unblock goal completes, so the resumed goal inherits the findings.
- No unchanged retry: the gate refuses to re-run a verify command that already
  failed by timeout at the same bound, returning "change the command or raise
  the goal verify timeout" instead of repeating the prohibited run.
- Test approach: block → recover → re-block keeps exactly one queue entry for
  the blocked goal; an investigation completion seeds the successor handover; a
  repeated completion with the unchanged timed-out command is refused without a
  second verifier run.
- Validation: same five gates, separately.

## Outcome

All four items fixed and committed:

- `0d8eedf3` — explicit user confirmation for dangerous goal mutations
  (cancel active/all/queued, replace, verify disable/re-scope), recorded durably
  and cited by later completions.
- `21df41fe` — `verifyCommand: ""` clears verification through that
  confirmation boundary, so a user-authorized evidence-only closure no longer
  re-runs the command.
- `3ca0d59d` — compound `verifyCommand` values have a scope-preserving timeout
  update path; goals carry their own outer wrapper `verifyTimeout`, and timeout
  rejections report the configured limit and elapsed time.
- `0c102aac` — blocked-goal recovery reuses the queued entry (identity,
  verification state, position) and hands the investigation's findings to it;
  an unchanged command that already timed out at the same bound is not re-run.

Validation per fix: `go vet ./...`, `staticcheck ./...`, `gocognit -over 15 .`,
`gocyclo -over 12 .`, `go test -count=1 -race -cover ./...` (all clean; the
remaining gocognit warnings are pre-existing and unrelated — `initGoalSystem`,
provider/mcp/orchestrate code, and unrelated tests). A virtual-terminal
filmstrip test asserts the rendered confirmation prompt
(`TestFilmstrip_GoalMutationConfirmPromptRenders`).
