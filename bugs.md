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

### Why this is a regression, not a never-worked feature (`0c6bc364`)

`0c6bc364` ("fix(deferral): a tool_search load must not touch the wire tool surface", 2026-12-08)
moved the loaded schema out of the request tool array to stop the measured cache bust. Before it,
the schema *was* declared, so `select:` worked end to end. The commit's own rationale — "the schema
the model acts on travels in the tool_search reply, which is a cache-safe append to the message
history" — holds for the cache and fails for callability: a reply is not a declaration, and the wire
tool array is the model's entire function-name vocabulary.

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

### Fix: a core `tool` primitive — name in the arguments channel, not the function-name channel

Replace `tool_search` with one always-eager `tool` tool taking an `operation`:

- `tool{operation:"search", query:...}` — catalog / `select:` / keyword resolution, reusing today's
  resolver (`tools/tool_search.go`) verbatim.
- `tool{operation:"exec", name:"python", args:{...}}` — execute any registered tool by name,
  args validated against that tool's own schema.

The inner tool name becomes a plain string property, so the outer function is always `tool`, always
declared, always callable. The wire array is byte-identical forever — "the schema must not change"
holds permanently instead of per-load.

A small **core set** stays declared by default (`read`, `write`, `edit`, `search`, `bash`, `tool`,
…), because those are the hot path and direct calls are cheaper than a proxy hop. Everything else —
deferred tools, MCP servers, plugin tools, anything registered at runtime — is reachable through
`tool`, and `search` is the discovery surface for it.

Two consequences beyond callability:

1. **Runtime extension no longer costs a cache.** Connecting an MCP server or registering plugin
   tools mid-session changes the tool array and kills the prefix (the same shape as the round-17
   anomaly that `toolListHashLocked`'s comment describes: "a tool-set re-registration busts the
   prefix cache"). Through the proxy, dynamically registered tools never enter the wire array at
   all — they surface in `search` and run through `exec`. The wire surface then changes only when
   the *core* set changes, which is a startup decision.
2. **The catalog stops needing to be live.** `tools/tool_search.go:32-36` recomputes the name list
   on every `Schema()` call because hot toggles went stale. `tool`'s schema is now constant and
   freshness moves into the `search` result, where it is free.

It reuses existing machinery, not new plumbing:

- `agentic.ToolDispatcher` (`internal/agentic/tool_dispatch.go:15`) re-enters
  `executeToolWithResult → runTool`, so `exec` inherits guard policy, solo policy, confirmation,
  jail, hooks, registry lookup, and execution.
- `tools/run_code.go:286` already dispatches by name+args for sub-calls (with `runID:sub:N` call
  IDs and a durable dispatch log) — the model to copy.
- Self-recursion is already refused at the agent boundary (`agent_tools.go:531-537`).
- Arg validation exists: `agentic.Validate` + structured `ValidationError` field paths
  (`internal/agentic/schema.go`).

### What collapses (net deletion)

`DeferredStatus`, `LoadDeferred`, `LoadedDeferred`, `loadedSet`/`loadedOrder`/`loadedSchemas`,
`MetaLoadTools`, `applyToolLoadRequests` (`agent_budget.go:537`), `CallableSchemas` and the
heal-path gating (`registeredToolName`), the deferred redirect in `runTool:494`, the frozen-surface
contract comments, the four tests pinning them, and `tool_search` itself. Provider-native deferral
(Anthropic `tool_reference` etc.) also becomes unnecessary: one static schema serves every provider.

### Costs the refactor must pay

1. **Observability.** Per-tool renderers (`tools/*_renderer.go`, `tui/register_renderers.go`),
   approvals, and `EventToolCall` are keyed by tool name; every call would render as `tool{...}`.
   Project the inner name for display (pattern already exists: `ToolCallDecision.ToolName` in
   `dispatchHealedCall`). History keeps the call as emitted — the result must match its
   `tool_call_id` (append-only, Hard Rule 7); projection is display-only.
2. **Double-firing.** `tool` and the inner tool both traverse `executeToolWithResult`, so
   `tool-call:pre/post` hooks and `confirmToolIfNeeded` fire twice. Mark the proxy call transparent:
   suppress its own hook/confirm/render layer, keep the inner one.
3. **Loop hints key on the outer name.** `hintFor(name)` (`toolloopcontroller.go:98`) would read
   hints for `tool`, so `OneShot` tools reached via `exec` lose one-shot semantics. Resolve hints on
   the inner name.
4. **Depth limit.** `tool exec run_code` → sub-call → `tool exec …`; the self-name guard only blocks
   direct recursion. Add an explicit chain-depth cap.
5. **Duplicate/loop detection.** `canonicalToolCallKey(name, args)` includes full args, so distinct
   inner calls stay distinct; verify `duplicateNoopLimit` does not force a final answer early on
   repeated identical inner calls.
6. **Description budget.** `tool`'s description carries the compact catalog under the caps enforced
   by `tools/schema_size_test.go` (`maxToolSearchDescriptionChars`, `catalogBudget = 512`). The name
   `tool` is free (no registered tool; `run_code.go:254` "tools" is a Python binding).
7. **Model reliability.** Accept `args` as object or JSON string; return `ValidationError` with field
   paths so one repair step suffices.
8. **Precedent.** MCP `tools/call` and OpenAI Responses tool search ship the same shape, so model
   compliance is a known quantity.

### Test approach (RED first)

1. Wire tool array and `prompt_cache_key` byte-identical across `search` and `exec` (pins "the schema
   must not change").
2. Registering a tool at runtime (MCP connect / plugin / `/tools` toggle) leaves the wire array and
   the cache key unchanged, and the tool is reachable via `search` → `exec`.
3. `exec` with an unknown name → error listing the catalog, nothing executed.
4. `exec` with args violating the inner tool's schema → `ValidationError` with the failing field
   path, tool not executed.
5. `exec` traverses the whole pipeline: guard denial, jail denial, confirmation, and hooks fire
   exactly **once**, on the inner name.
6. `exec` cannot recurse into `tool`; the chain-depth cap is enforced (direct and via `run_code`).
7. Event/renderer projection: the TUI row shows the inner tool name and args.
8. History records the outer `tool` call and the result matches its `tool_call_id`.
9. Several `exec` calls in one round; repeated identical inner calls behave sanely.
10. Core tools (`read`/`write`/`edit`/`bash`/`search`) remain directly callable (no regression).

### Migration surface

`internal/app/prompt.go:168` (`<deferred_tools>` block), `core/commands/docs.go` ("🔍 via
tool_search"), `docs/TOOLS.md`, `e2e/t5_imagegen.sh`, `tools/deferred.go` comments, and skill
sub-agents (must register `tool`, or skills lose access to deferred tools).

### Validation steps

- `go vet ./...`
- `staticcheck ./...`
- `gocognit -over 15 .`
- `gocyclo -over 12 .`
- `go test -count=1 -race -cover ./...`
- Live check: new session, ask for a task needing `python`; confirm the tool call executes on
  the first round after the `select:` (previously impossible).

### Progress — stage 1 landed (2026-12-08, `tools/tool.go`)

The primitive exists and is wired; the collapse of the old machinery is NOT done yet.

Landed:

- `tools/tool.go` — `ToolMetaTool` (name `tool`): `operation: search|exec`. `search` reuses the
  shared resolver (`searchCatalog`, also behind `tool_search`) and carries **no load state** — no
  `Meta[MetaLoadTools]`, nothing becomes callable. `exec` dispatches `name`+`args` through
  `agentic.ToolDispatcher`, so guard policy, solo policy, confirmation, jail, hooks and registry
  lookup all run exactly as for a direct call; args are normalised (object or JSON string) and
  validated with `agentic.Validate` against the INNER schema (violations execute nothing and carry
  the field path). Output is wrapped with the inner tool name; inner `Meta` is dropped, `Images`
  and `StopTurn` are forwarded.
- Recursion guards: the proxy refuses `exec tool`, and `agentic.WithToolDepth` /
  `agentic.ToolDepthFrom` / `agentic.CheckToolDepth` (`internal/agentic/tool_dispatch.go`) enforce a
  ctx-carried chain cap that survives `tool exec run_code` → sub-call → `tool exec` (the depth rides
  the ctx that `dispatchSubCalls` forwards). Cap is configurable: `tools.tool.max_chain_depth`
  (default 4, `agentic.DefaultToolDepth`), including cascade merge.
- Fix-tool-calls channel: `agentic.ToolRegistry.ExecutableSchemas` + `Agent.healCallableSchemas`
  widen the healed-call gate to every registered tool when auto-heal is on, so a model that writes
  a searchable tool's call as text executes it directly instead of needing a `tool exec` hop. The
  deferred redirect in `runTool` now exempts the two sanctioned channels (nested proxy dispatch,
  auto-heal) and keeps rejecting everything else.
- Hooks/gating: the proxy hop is TRANSPARENT at the agent boundary (`agentic.ToolProxy`,
  stage 2 below). `tools.ToolMetaTool` still does not special-case hooks — the transparency lives
  in the agent, so any future proxy gets the same treatment.
- Presentation/doc: `tools/tool_renderer.go` projects the inner name+args on the call line;
  `ToolMetaTool` implements `common.Documentable`; `/tools` and `<deferred_tools>` now name the
  proxy as the second route.
- Gates: `tools/schema_size_test.go` total ceiling 22000→23500 and
  `internal/app/startup_context_test.go` 26000→27600, both interim (the loader still ships
  alongside); they return to the old values when `tool_search` is deleted.

Still open (stage 3): delete `DeferredStatus`, `LoadDeferred`, `LoadedDeferred`, `MetaLoadTools`,
`applyToolLoadRequests`, `CallableSchemas`, the heal-path load gating, the deferred redirect, the
frozen-surface comments, the four tests pinning them, and `tool_search` itself; widen `search` from
"deferred tools" to "every tool not in the core set"; return the two ceilings above.

### Progress — stage 2: proxy transparency at the agent boundary (2026-12-08)

A proxy dispatch previously ran the whole per-tool machinery twice (outer `tool` + inner tool).
It now runs once, for the tool that actually executes:

- `agentic.ToolProxy` (`internal/agentic/tool_proxy.go`) — `ProxyTarget(name, input)` reports the
  inner tool name + arguments, or `ok=false` for a non-dispatch call (a `search`).
  `tools.ToolMetaTool` implements it.
- `executeToolWithResult` classifies the hop (`toolHop{transparent}`): a transparent hop skips the
  plugin seams (`tool-call:pre/post`), the shell `beforeTool`/`afterTool` hooks, and — in `runTool`
  — guard policy, solo policy and confirmation. The inner call re-enters the same entry point under
  its own name and fires each exactly once. Tool-output progress events report under the inner name.
- Loop controller: `NewToolLoopController` takes a `ToolCallProjector` (the agent passes
  `a.proxyTarget`), so hints, OneShot bookkeeping, the status line and the duplicate-call key
  resolve on the INNER name; `ToolCallDecision.EffectiveName` carries the resolved name while
  `ToolName` stays the emitted one. The disabled-tools check still reads the emitted name (the
  declared vocabulary is what the request offers).
- Events: `EventToolCall` is projected via `Agent.projectToolCallEvent` at every final emission
  site (native buffer, healed call, direct message emit), so observers render the inner name+args
  under the outer `ToolCallID`. `OutputEvent.EmittedToolName`/`EmittedToolInput` preserve the
  emitted call and `EventsToHistory` prefers them, so a restored transcript keeps the outer call
  and its result still matches the outer id (Hard Rule 7).
- Chain depth helper renamed to the documented shape: `WithToolDepth` / `ToolDepthFrom` /
  `CheckToolDepth` + `DefaultToolDepth` (`tools.tool.max_chain_depth` unchanged).
- Tests (`internal/agentic/tool_proxy_test.go`, `tools/tool_proxy_target_test.go`): hooks fire once
  on the inner name (RED-verified: 2×2 before the fix), confirmation resolves the inner name once,
  the projected event vs. emitted history pair, OneShot hints on the inner tool (with a
  no-projector counterfactual), and the depth cap refusing through a `run_code`-shaped nested hop.

### Progress — stage 3: the loader is gone (2026-12-08)

`tool_search` no longer exists: no type, no registration, no reference in the tree.

Deleted (net −1,872 lines in the stage-3 diff):

- `tools/tool_search.go` + `tools/tool_search_test.go`; its resolver (`searchCatalog`) lives on
  inside `tools/tool.go`, behind the proxy's `search` operation, now over **every** registered tool
  except the proxy itself (declared and withheld alike — the catalog answers "what can I run").
- `agentic.DeferredToolLoader`, the loader leg of the partition (`PartitionDeferred` →
  `PartitionWithheld`, `DeferralThreshold` → `WithholdThreshold`), `LoadDeferred`,
  `LoadedDeferred`, `DeferredStatus`, `CallableSchemas` → `ExecutableSchemas`, `loadedSet` /
  `loadedOrder` / `loadedSchemas`, `MetaLoadTools`, `applyToolLoadRequests`,
  `directDeferredCallAllowed`, the `runTool` deferred redirect, the `ExecutableCatalog` /
  `healCallableSchemas` hop (the heal gate now reads `ExecutableSchemas` directly), and
  `AgentManager.{DeferredStatus,LoadedDeferred,LoadDeferredTools}`.
- `internal/agentic/deferral_test.go` and the four assertions that pinned the frozen-surface /
  "executable but undeclared" behaviour (they encoded the bug).

Constant schema: `ToolMetaTool.Schema()` no longer derives a name catalog from the live registry —
description and parameters are fixed, so the wire tool array is byte-identical for the life of the
process. Freshness moved into the `search` RESULT (`catalogBudget` 1024 B).

Bug found and fixed while rewriting the registry tests: `PartitionWithheld` returned the
below-threshold set in map-iteration order, so a tool set smaller than the threshold produced a
NON-DETERMINISTIC wire surface — a silent prompt-prefix cache buster. The declared list is now
sorted in both branches (`TestToolRegistry_Schemas_Ordered`, 3 attempts).

Migration surface, all moved: `/tools` list + detail wording (`Withheld from the prompt`,
`🔍 via `tool``), the `<deferred_tools>` prompt block (proxy instruction only), the startup-context
accounting note, `docs/TOOLS.md` (new "Withheld tools and the `tool` proxy" section, `### `tool``
reference, per-tool deferred notes), `docs/LIMITS.md`, `e2e/t5_imagegen.sh` (scripts
`tool search` → `tool exec generate_image`), `e2e/README.md`, and the regenerated `web/*.html`.

Ceilings restored: `tools/schema_size_test.go` total 23,500 → **22,000** — and honestly, since the
test now measures the DECLARED payload (`agentic.ToolRegistry.Schemas()`), which is what a request
ships: 13,279 B. `internal/app/startup_context_test.go` 27,600 → **26,000**, measured 25,788 B.

Tests rewritten rather than deleted: proxy visibility + wire-surface stability for a
plugin-registered tool (`internal/app/plugins_tool_proxy_test.go`), the runtime-toggle property
that withheld tools survive a re-push (`core/commands/tool_lifecycle_runtime_test.go`), heal-path
callability of a withheld tool with its wire-surface counterfactual
(`internal/agentic/heal_direct_test.go`), and the schema-constant-across-registrations pin
(`tools/tool_test.go`).

Gates: `go build ./...`, `go vet ./...`, `staticcheck ./...`, `gocognit -over 15`, `gocyclo -over
12` clean; `go test -count=1 -race ./...` green.
