# Bug and feature Tracking

## Guideline
1. Create a detailed fix plan for each bug - the plan must contain test approach and validation steps - execute the plan and validate the fix when all elements are in place.
2. Any issues found must be fixed and the fix plan must be updated accordingly.
3. Issues found during testing must be fixed and the fix plan must be updated accordingly.
4. Each bug should be moved to docs/archive when tested and closed as the associated plan.
5. Use interactive shell/filmstrip to validate the output of the tool - you must verify the actual terminal output.
6. Check code quality with each tool run separately (do not chain them with `;` or `&&`):
- `go vet ./...`
- `staticcheck ./...`
- `gocognit -over 15 .`
- `gocyclo -over 12 .`
- `go test -count=1 -race -cover ./...`
Fix any issues.
! For cognitive and cyclomatic complexity, Pre-existing warnings are acceptable only if they are unrelated to the change and explicitly noted !

At the end of the session - the bug list should be empty, change committed and this file should only contain the guidelines for bug reporting.
If new items are added, restart the process.

Use goals to execute the fix plan - focus on micro tasks goals with new contextto lower context usage - use todos for micro tasks that should share context

Commit at the end of each fix with a clear and descriptive commit message

## Report format
Describe the bug or feature request under `# To fix` below. Keep one section
per item with a short title, the observed behavior, and the expected behavior.

# To fix

## B57 — `tool_search` `select:` loads a schema the model cannot call (deferred tools unreachable on native function-calling providers)

**Priority**: high (the whole P1 deferred-tool feature is inert on the providers it was built for)

### Observed behavior

Session transcript (this repo, current HEAD, live agent):

1. The system prompt lists the deferred tools in `<deferred_tools>` and declares only `tool_search`.
2. `tool_search` is called with `select:python,webfetch` → the tool result contains the full
   `python` and `webfetch` JSON schemas (correct, `tools/tool_search.go:127-149`).
3. The model then cannot call `python`. It is not in the provider request's tool array, so a
   function-calling model has no legal way to emit that call. Every attempt degrades into a
   re-call of `tool_search` or of an eager tool (`bash`).
4. `internal/agentic/agent_tools.go:494` (the deferred gate) only fires *after* a call for
   `python` arrives — it can never arrive, so it never fires.

Net effect: `select:` returns schemas as inert text. The tool stays uncallable for the rest of
the session unless the model happens to re-emit the call as recognised XML/DSML markup and
`auto_heal_tool_calls` is on (the only path where a loaded name is accepted —
`internal/agentic/agent_stream_heal.go:52,182-189`).

### Expected behavior

After a successful `select:python`, `python` is callable by name in the next round: the
provider's request tool array contains its schema, and a native tool call for `python`
executes.

### Root cause

The wire tool surface is frozen by design and never extended on load:

- `internal/agentic/tool_registry.go:58-65, 169-191` — `Schemas()` is the wire surface,
  documented as "never changes for the life of the registry"; `CallableSchemas()` (the
  execution-side view that *does* grow) is deliberately kept away from the payload.
- `internal/agentic/agent_turn_lifecycle.go:422` — the request is built with
  `Tools: migrateSchemas(a.reg.Schemas(), a.cfg.Model)`. Loaded schemas are therefore never
  declared.
- `internal/agentic/agent_budget.go:537-560` — `applyToolLoadRequests` calls
  `reg.LoadDeferred(names)` and nothing else: no tool-array update, and no injected note
  telling the model that a new tool became callable.
- `tools/tool_search.go:145-148` — the `select:` result is the bare schema JSON array with no
  call-protocol instruction, so even a text-healing model is not told how to invoke it.

The stated rationale (comment at `tool_registry.go:178-184`) is prompt-cache preservation: the
tool array precedes the conversation, so appending a schema invalidates the whole prefix. That
rationale is real, but the chosen alternative — text-only delivery — cannot work for
schema-constrained (native function-calling) providers, because the model's output vocabulary
*is* the declared tool array. Cache safety was bought by disabling the feature.

### Existing behavior is pinned by tests — the fix must move them

Four green assertions encode exactly the broken behavior and will fail (correctly) once the fix
lands. They are not accidental: they encode the cache-stability contract.

- `internal/agentic/deferral_test.go:187` `TestDeferralLoadLeavesWireSurfaceIntact` — asserts the
  wire surface is byte-identical after a load and calls the load a "reply-only operation".
- `internal/agentic/deferral_test.go:216` `TestDeferralLoadedToolExecutableButUndeclared` — asserts
  the loaded tool is executable *and* undeclared. "Executable in principle" is the defect.
- `internal/agentic/deferral_test.go:235` `TestDeferralHealPathAllowsLoadedTool` — the heal path is
  the only channel that accepts a loaded name.
- `tools/tool_search_test.go:360-372` — the assertion message "python leaked into the wire tool
  surface" names the fix a leak.

### Why the surface was frozen (do not naively revert)

The comment at `internal/agentic/deferral_test.go:180-186` cites a measured regression, export
`goa-export-20261208-204715`: 4 unexpected cache misses, the R17 bust caused by a
`tool_search select:bg_exec` load. Appending to the tool array really does invalidate the whole
prefix. So "just use `CallableSchemas()` on the wire" is not free — it trades a measured cache
cost for correctness. The fix must make that trade explicit and bounded, not silent.

### Fix plan

Two variants, chosen per provider capability. Both keep the tool executable as today; they differ
in how the schema reaches the model's call vocabulary.

**A. Providers with native deferred-tool loading** (Anthropic `defer_loading`/`tool_reference`,
OpenAI Responses tool search): declare the deferred tools with the provider's own deferral marker
in round 1 and let the `tool_search` call return a provider-native tool reference. No prefix
churn, no text round-trip. Correct end state where supported.

**B. Providers without it** (OpenAI-compatible function calling — the common local-model case):
`buildProviderContext` (`agent_turn_lifecycle.go:422`) must declare the callable surface —
`migrateSchemas(a.reg.CallableSchemas(), ...)` — because the declared array *is* the model's
output vocabulary.

1. Ordering stays deterministic: eager block (alpha) + `tool_search` loader + loaded tail in load
   order — byte-identical between loads and across every request within a round.
2. Rotate the cache identity on the round the tail grows (`CacheSeqID` / `prompt_cache_key`,
   `agent_turn_lifecycle.go:402-411`, `provider/cache_forensics.go`), so the single per-load miss
   is *attributed* instead of surfacing as an unexplained miss — root AGENTS.md Hard Rule 7: a
   grown tool array is a divergence, not a byte-exact append.
3. Rewrite the four pinned tests to the new contract: declared on the wire after load, stable
   afterwards, exactly one cache rotation per load.

**C. Immediate low-risk step** (works on today's frozen surface, zero cache cost): the `select:`
result (`tools/tool_search.go:145-148`) returns a bare schema JSON array with no call protocol.
Prepend a one-line instruction naming the tool and stating it may now be invoked, and mirror the
rule in the `<deferred_tools>` prompt block (`internal/app/prompt.go:168`). This does not make
native calls legal; it makes the markup path the model's obvious choice instead of an accident,
which is precisely what the observed session failed to convey.

Recommendation: land **C** first (testable without touching the cache contract), then **A + B**.

### Test approach (RED first)

1. `internal/agentic/deferral_test.go` — capture the request context handed to an in-process
   provider: round 1 tool array has no `python`; after a scripted `tool_search select:python`
   result plus `applyToolLoadRequests`, round 2's tool array **contains** `python`. Fails today.
2. Stability: rounds 3..n byte-identical to round 2 (no re-append, no reorder).
3. Cache: exactly one key/seq rotation across the load; the miss is attributed in
   `cache_forensics` output (guards the `goa-export-20261208-204715` regression class).
4. Execution: fake provider emits a native `python` call in round 2 → it executes; assert no
   `unknown tool` / `deferred and not yet loaded` error text.
5. Regression guard: `select:` on an unknown name must not grow the tool array or rotate the key.
6. Variant C: `select:` output carries the load notice; `TestPythonToolIsDeferred`
   (`tools/tool_search_test.go:345`) stays green unchanged.
7. Rewrite (never delete) the four pinned tests as part of the fix — a deleted test is a lost
   regression guard.

### Validation steps

- `go vet ./...`
- `staticcheck ./...`
- `gocognit -over 15 .`
- `gocyclo -over 12 .`
- `go test -count=1 -race -cover ./...`
- Live check: new session, ask for a task needing `python`; confirm the tool call executes on
  the first round after the `select:` (previously impossible).
