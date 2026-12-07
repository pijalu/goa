<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: toolset notice wedged between tool call and result (HTTP 400, session bricked)

Closed 2026-12-07. Moved from `bugs.md`. Source: `goa-export-20261207-142848`
(provider kimi-code / k3.1-pro, OpenAI-compatible `/coding/v1/chat/completions`).

## Reported item

### Toggling tools in `/config` while a tool call is running breaks every later turn

**Observed behavior:** With a long `bash` call in flight (157 s, polling GitHub
Pages), the user enabled then disabled `bg_exec` / `schedule_*` in the tool
configuration dialog. Each toggle appended a user-role `[goa-tools] Toolset
changed.` notice to history immediately, so the next request carried

```
assistant(tool_calls: bash)   ← tool_rgfJ…
user  "[goa-tools] Toolset changed. Enabled: bg_exec"
user  … (6 more notices)
tool  (tool_call_id: tool_rgfJ…)
```

The provider rejected it:

```
400 an assistant message with 'tool_calls' must be followed by tool messages
responding to each 'tool_call_id'. The following tool_call_ids did not have
response messages: bash:157
```

The error is classified non-retryable, and the wedged history is resent on
every later turn, so the session is bricked until compacted. Persisted event
order replayed the same wedge (`EventsToHistory` flushes the pending assistant
message when the user notice arrives), so a restart did not help either.

**Expected behavior:** Host-injected messages (toolset notices, mode switches,
goal/sandbox notices — every `InjectUserMessage` / `InjectSystemMessage`
caller) never land between an assistant tool_calls message and its results.
They are delivered right after the results instead, in arrival order, in
history, on the wire and in the persisted event order. Sessions already
carrying the wedge keep working.

## Root cause

`AgentManager.SetTools` → `Agent.InjectUserMessage` appended at the history
tail unconditionally. Between `appendAssistantToolCallMessage` and
`appendToolResults` the tail is an assistant message awaiting results, so any
other role appended there violates the pairing strict OpenAI-compatible
providers enforce. `InjectSystemMessage` (downgraded to user-role on the wire
by `buildProviderHistory`) had the same hazard. `migrateMessages` only repaired
orphan *results*, never a wedged *call*.

## Fix

1. **Prevent** (`internal/agentic`): `toolRoundOpen` is set with the assistant
   append and cleared after the last result; `injectHostMessage` parks
   injections in `pendingInjections` while it is open, and `closeToolRound`
   flushes them (append + emit) at the tail right after the results. Emission
   is deferred with the append so the persisted event order stays identical to
   history. Append-only throughout (Hard Rule 7): the message lands later,
   never anywhere but the tail. `SetHistory` resets the round; `prepareTurn`
   closes any stray round as a safety net.
2. **Repair** (`repairToolResultAdjacency` in `migrateMessages`): a history
   that already carries the wedge is repaired on the wire — results pulled
   adjacent to their call, foreign messages pushed after them. Pure function
   of the snapshot, so consecutive requests remain prefix-extensions of each
   other. Existing orphan-drop and elision behaviour preserved.

## Tests

- `internal/agentic/agent_injection_test.go`: user and system injections
  during a gating tool call are deferred (history, round-2 wire request,
  `EventsToHistory` replay), arrival order preserved, idle injection unchanged;
  `migrateMessages` repair table (single/multi/two rounds/elided/orphan,
  no-op when adjacent); real export replay (`GOA_WEDGE_EVENTS=…/events.jsonl`):
  72119 events, 1 wedged pair before repair, 0 after, 45 calls / 45 results.
- `core/agentmanager_toolnotice_test.go`: `SetTools` during a tool round
  through the real `AgentManager` → notice follows the result.
- Both fail with the fix disabled (exact export shape
  `[system user assistant user tool assistant]`).
- Gates: `go vet ./...`, `go test -count=1 -race -cover ./...` (94 packages),
  `staticcheck`, `gocognit -over 15` / `gocyclo -over 12` on changed packages
  (pre-existing unrelated `projectAnyOf` = 16 in `provider/tool_projection.go`
  noted, untouched).

## Residual

- The chat notice now appears when the tool round closes (the toggle UI
  reflects the new state immediately regardless). Accepted: a notice that is
  minutes late is better than a session that cannot talk to its provider.
