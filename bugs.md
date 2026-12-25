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
7. Name files, tests, and helpers after the behavior or property they verify — never after milestone/wave/micro-goal codes (e.g. `M13`, `m13`, `M1.3`, `W2`). Examples: `crash_log_preservation_test.go` and `TestProcessTerminalStopConcurrentIdempotent`, not `*_m13_test.go` or `Test...M13`.
! For cognitive and cyclomatic complexity, Pre-existing warnings are acceptable only if they are unrelated to the change and explicitly noted !

At the end of the session - the bug list should be empty, change committed and this file should only contain the guidelines for bug reporting.
If new items are added, restart the process.

Use goals to execute the fix plan - focus on micro tasks goals with new contextto lower context usage - use todos for micro tasks that should share context

Commit at the end of each fix with a clear and descriptive commit message

## Report format
Describe the bug or feature request under `# To fix` below. Keep one section
per item with a short title, the observed behavior, and the expected behavior.

# To fix

## Main-agent thinking-level changes never reach wire reasoning_effort

- Observed: `/thinking <level>`, `/config` thinking selector, keyboard thinking shortcut, and team main-member `thinking_level` (e.g. `pair-simple` / `qa-pair` main member `medium` on `pro-model` configured `high`) update session/config state and `/team:status` (`thinking=medium`), but main-agent OpenAI chat-completions requests still send the model's configured `reasoning_effort` (`"high"`) — and `/thinking off` keeps sending `"high"` instead of omitting `reasoning_effort`. Verified on real PTY TUI and WebUI (`goa server` + headless Chromium) and by wire-body unit tests.
- Expected: changing session thinking level updates the reasoning effort sent on the wire for subsequent turns (`medium` -> `reasoning_effort: "medium"`, `off` -> omitted on OpenAI format), and model switches rebuild `StreamOptions.Reasoning` from the new model without partial `SetStreamOptions` calls wiping it.
- Root cause: `AgentManager.applyPendingThinkingLevel` (`core/agentmanager_modes.go:243`, called before each turn in `core/agentmanager_turns.go:158`) calls `am.activeAgent.SetReasoningEffort(...)`. `Agent.SetReasoningEffort` (`internal/agentic/agent_config.go:118`) only assigns `a.cfg.ReasoningEffort`, which no wire builder reads. `prepareTurn` (`internal/agentic/agent_turn_lifecycle.go:384`) copies `a.cfg.StreamOptions`, and `protocol.applyThinking` reads `opts.Reasoning` (`internal/agentic/provider/protocol/openai_completions_messages.go:161`). `Agent.SetStreamOptions` also overwrites `a.cfg.StreamOptions` wholesale even when `opts.Reasoning` is empty, clearing an applied level on partial option updates.
- Fix plan:
  1. In `Agent.SetReasoningEffort` set `a.cfg.StreamOptions.Reasoning = provider.ThinkingLevel(effort)` alongside `a.cfg.ReasoningEffort` under `a.mu`.
  2. In `Agent.SetStreamOptions` keep the two fields coherent: when `opts.Reasoning != ""` update `a.cfg.ReasoningEffort` from it; when `opts.Reasoning == ""` and `a.cfg.ReasoningEffort != ""` preserve `opts.Reasoning` from `a.cfg.ReasoningEffort`.
- Tests:
  - `internal/agentic/agent_set_reasoning_effort_wire_test.go`: wire request body via `prepareTurn` + `protocol.BuildRequest` after `SetReasoningEffort(medium)` (expects `"medium"`), `SetReasoningEffort(off)` (expects omitted `reasoning_effort`), and `SetStreamOptions` model-switch + partial-update consistency. Confirmed RED on unfixed code (`reasoning_effort: high` after medium/off).
  - `core/agentmanager_thinking_wire_test.go`: `SetSessionThinkingLevel` remains deferred until `applyPendingThinkingLevel`, then updates `activeAgent.StreamOptions().Reasoning` to `"medium"` and `"off"`. Confirmed RED on unfixed code.
- Validation steps: re-run new tests with `-race`, run `./internal/agentic/...` and `./core/...` package suites, rebuild binary and re-run live e2e asserting wire `reasoning_effort` on main requests after `/thinking` and team activation on TUI and WebUI, then run all five gates in `bugs.md` guideline 6 separately.

## /team:remove confirmation message lost after slash command

- Observed: running `/team:remove:<name>` for a non-active team opens `Remove team <name>?`. Cancelling keeps the team. Confirming (`Remove <name>`) deletes the team from home `config.yaml`, but `Team removed: <name>` never appears in chat on TUI or WebUI.
- Expected: after confirming removal, `Team removed: <name>` appears in live chat (and nothing is written to the already-discarded per-command `OutputBuffer`).
- Root cause: selector callbacks execute after `Command.Run` returned and its per-command `OutputBuffer` was echoed/discarded. `teamRemove` (`core/commands/team.go:347`) passes `fromSelector` (false for `/team:remove:<name>`) as `async` to `writeTeamText`, so the callback calls `writeStr` -> `ctx.Writef` into the dead `OutputBuffer` (or stdout) instead of the live event bus. Other async callbacks in `team.go` pass `async=true`.
- Fix plan: pass `true` unconditionally to `writeTeamText` inside `teamRemove`'s `SelectOption` callback so live sessions deliver via `ctx.InterAgent` on `EventBus.Chat` (and headless tests with nil `EventBus` still fall back to `OutputBuffer` via `writeTeamText`).
- Tests:
  - `core/commands/team_remove_async_feedback_test.go`: invokes `teamRemove` with `fromSelector=false`, `EventBus` wired and an `OutputBuffer` reset after `Run` returns, then fires the confirm callback. Asserts team deleted, `OutputBuffer` untouched, and `"Team removed: alpha"` delivered on `bus.Chat`; cancel path asserts team kept and no removal event. Confirm test confirmed RED on unfixed code.
- Validation steps: re-run new tests with `-race`, `go test ./core/commands/`, rebuild binary, and verify `/team:remove:<name>` confirm/cancel feedback live on PTY TUI and WebUI.

## mcp tool is not as complete as agent-mcp (parity issues vs agent-mcp CLI)

Source report: `bugs-mcp.md` (dated 2025-12-25; context: REA MCP server with 295 tools behind the agent-mcp daemon). Two parity gaps vs `agent-mcp` CLI.

### 1. `list_tools`: no compact name+description view, no default limit, and local `limit` has no continuation cursor → oversized middle-elided output

- Observed: goa `mcp` tool `list_tools` action on a schema-heavy server (REA, 295 tools advertising full JSON Schemas) returned **641,139 bytes** with `search: ""` and no `limit`, which Goa's tool-result guard (`internal/agentic/agent_tools.go:332` default limit `50000` bytes, `truncateToolResult` in `internal/agentic/output_policies.go:54`) middle-elided to ~50,000 bytes, losing most tool schemas mid-array and breaking reliable `cursor` handling. Although `limit`, `search`, and `cursor` exist in the schema (`tools/mcp.go:101-109`), `limit` defaults to `0` = unlimited and there is no compact mode omitting `inputSchema` bodies, nor a way to page the *locally* limited slice.
- Expected (agent-mcp CLI parity + model-safe bounds): `agent-mcp list-tools --server rea --search <kw> --limit N` returns a small filtered list of names + short descriptions (`agent-mcp` CLI `internal/cli/text.go` `textRenderers["list-tools"] = discoveryRenderer("tools", "tool", nameDescription)` explicitly renders one name + one-line description per tool, omitting `inputSchema` bodies by default), supports `--cursor` pagination, and supports `--limit` defaulting to 10 on the CLI (`internal/cli/flags.go:157`).
  - Goa `list_tools` must (a) pass through/apply `search` and a sensible non-unbounded `limit` default (matching CLI default or a documented discovery default like 20–50 when `limit` is omitted, while honoring explicit `limit: 0` / `raw: true` only when full output is genuinely small or explicitly requested), (b) default to a compact projection (name + short/one-line description, omitting `inputSchema` bodies) for `list_tools`, with explicit opt-in (`compact: false` or `full: true`) and/or per-tool schema lookup (e.g. `tool: "<exact name>"` or `get_tool_schema`) to fetch complete `inputSchema` for targeted tool(s) only, and (c) expose a working continuation cursor/offset over the *locally filtered/limited* list so paging after local `limit` never drops items `[limit:2*limit]`.
- Root cause (verified in source):
  1. `tools/mcp.go` `AgentMCPTool.run` marshals the full unprojected `result` via `json.MarshalIndent(result, "", "  ")` — every tool's entire `inputSchema` JSON Schema, `description`, annotations, etc. are serialized, unlike the CLI's default `nameDescription` text projection.
  2. `agentMCPParams.Limit` zero value `0` is passed verbatim to `client.Request.Limit` (`request(p, op)`), and in `agent-mcp` `client.FilterDiscovery` (`client/discovery.go`) `Limit == 0` disables limiting (`if f.Limit > 0 && ...`) and `Search == ""` matches everything (`matchesDiscovery` returns `true`).
  3. `agent-mcp` local limit (`filterDiscoveryItems`) only sets `"total"` and `"truncated": true` in the object (`filterDiscoveryObject`) — it does not emit a continuation cursor/offset for items dropped by local `limit`, while `cursor` (`Request.Cursor`) only pages upstream MCP server pages (`ListToolsParams{Cursor: ...}` in `client/invoke.go`). So locally limiting a single large server page loses the remaining matches with no way to page them.
  4. Result exceeds `truncateToolResult` 50,000-byte budget and gets middle-elided into invalid JSON.
- Fix plan:
  1. In `tools/mcp.go` add schema fields: `compact` (default `true` for `list_tools` unless `raw: true`; omits `inputSchema` and keeps `name`, short/one-line `description` (truncate to e.g. 200 runes on single line), `title`), and exact-tool schema selection (`tool` parameter on `list_tools` — or dedicated action `get_tool_schema` — returning full `inputSchema` for one named tool, plus `compact: false` to return full schemas for a filtered/limited page). Accept an offset/cursor parameter for local pagination (e.g. `cursor` passthrough for server pages + `offset` or opaque local continuation cursor encoding `(server_cursor, local_offset)`).
  2. Implement projection and bounded local pagination in goa after `be.Do` (and set `Search`/`Limit` sensibly on `client.Request` when unfiltered, or fetch/filter locally over `FilterDiscovery` + explicit offset slicing on the returned `tools` array) so the model always gets `total` (matched before local limit), returned `count`, `next_offset`/`next_cursor` when more items remain, and never exceeds Goa's 50,000-byte tool output cap for normal discovery calls.
  3. Update `Schema()` descriptions for `search`/`limit`/`cursor`/`compact` and `tools/mcp.short.md`, `tools/mcp.long.md`, `docs/TOOLS.md` `mcp` section so the model learns the workflow: discover compactly with `search` + `limit` (bounded by default), then fetch the specific tool's `inputSchema` via exact `tool` filter or `compact: false` before `call_tool`. Pin schema sizes in `tools/schema_size_test.go` (stay under `maxToolSchemaJSONBytes` 2500 and startup budget ceiling `31500`).
- Tests:
  - New `tools/mcp_list_parity_test.go` with an injected `NewBackend` fake returning e.g. 295 tools with large `inputSchema` bodies (~2KB each) and long descriptions, plus multi-page cursor responses: verify default `list_tools` output is compact (no `inputSchema` bodies), well below 50,000 bytes, bounded item count, includes accurate `total`/`count`/continuation token; paging with returned cursor/offset visits every matching tool exactly once with no duplicates or drops; `search` filters across name/description; exact `tool` lookup / `compact: false` returns full `inputSchema` for the selected tool(s). Confirm RED on current code before implementation.
- Validation steps: unit tests with `-race` in `./tools/`, live e2e on PTY TUI and WebUI against a stub MCP server (or fake-backed scenario via real tool execution) asserting compact discovery + exact schema fetch + `call_tool` works end-to-end, plus startup budget and schema-size tests green.

### 2. `call_tool` args restricted to top-level JSON object (array/string args rejected)

- Observed (`bugs-mcp.md` item 2): `mcp.call_tool.args` is typed `object` in goa's tool schema (`tools/mcp.go:102`), so top-level array or string `args` (e.g. `args: [1, 2]` or `args: "text"`) are rejected before reaching the MCP server. `agent-mcp` CLI accepts `--args '<json>'` (string flag carrying JSON text). Not blocking REA (its tools all take objects), noted for completeness/parity.
- Expected: `call_tool` `args` accepts any valid JSON value that the underlying `mcp.CallToolParams.Arguments` (`any` in `github.com/modelcontextprotocol/go-sdk` `mcp/protocol.go:227`: "It can hold any value that can be marshaled to JSON") supports — object (normal case), and non-object JSON (`array`, `string`, number, bool) when the target MCP server expects non-object top-level arguments (or is passed through without goa's schema rejecting it). At minimum verify against the real `agent-mcp` CLI whether non-object `--args` succeeds end-to-end (`./agent-mcp call-tool --server ... --tool ... --args '[...]'`); if CLI also fails in `client.toolArguments`, document that CLI/library divergence precisely and make goa + client consistent rather than advertising unsupported shapes.
- Root cause (verified in source — TWO layers reject non-object `args`):
  1. Goa schema gate: `tools/mcp.go` `Schema()` declares `"args": map[string]any{"type": "object", ...}`, so goa's tool-input JSON-schema validation rejects array/string `args` before `AgentMCPTool.ExecuteContextWithResult` runs.
  2. `agent-mcp` client library gate (cannot be bypassed by changing goa's `tools/mcp.go` alone!): `AgentMCPTool.request()` puts raw bytes in `client.Request.Args` (`json.RawMessage`), and `client.Client.Do` → `InvokeManager`/`invokeDaemonCallTool` → unexported `toolParams(r)` → `Request.toolArguments()` (`client/request.go:137-146` in pinned `github.com/pijalu/agent-mcp@v0.1.3-0.20261114120759-e1b80165bebf`) unmarshals `r.Args` into `var args map[string]any` via `json.Unmarshal` and returns `fmt.Errorf("%w: --args is not valid JSON: %v", ErrUsage, err)` for arrays/strings/numbers! `mcp.CallToolParams{Arguments: args}` itself accepts `any` (`map[string]any`, `[]any`, `string`, etc.), so the narrowing is purely `toolArguments()`.
- Fix plan:
  1. Fix the narrowing in `github.com/pijalu/agent-mcp` (`client/request.go` `toolArguments()` unmarshal into `any` instead of `map[string]any` and return `any`, with `toolParams()` passing `Arguments: args` through — keep `get-prompt` `promptArguments()` as `map[string]string`) and bump `go.mod` `github.com/pijalu/agent-mcp` to the fixed commit/version. Verify both `InvokeManager` and `InvokeDaemon` paths (`toolParams` is shared, used by both `invoke.go:62` and `invoke.go:152`).
  2. Update `tools/mcp.go` `Schema()` for `args` to allow object OR array OR string (JSON Schema `oneOf` or omit restrictive `"type": "object"` with description `"arguments: JSON value passed to call_tool (object for normal tools, or array/string when required by the MCP tool); string map for get_prompt"` — check goa's tool-schema validator supports the chosen schema construct without rejecting valid objects; pin with schema-validation test). Update `args` description and `tools/mcp.long.md` / `docs/TOOLS.md` accordingly.
  3. If `agent-mcp` upstream cannot be bumped in this branch, record exact blocker and either vendor/replace narrowly or provide a direct backend path that constructs `mcp.CallToolParams` with decoded `any` — do NOT relax `Schema()` while `toolArguments()` still rejects non-objects (that would convert a clean validation error into a confusing runtime usage error).
- Tests:
  - Schema + execution unit tests in `tools/mcp_call_args_test.go` against both a fake `AgentMCPBackend` (asserting raw `Args` `json.RawMessage` for object, array, and string reaches `be.Do` unchanged) and — once `agent-mcp` is fixed — an in-process fake MCP server via the real `client` backend (`NoServer` or test daemon) asserting `tools/call` receives array and string `arguments` without `ErrUsage`. Confirm schema-validation half RED on current code and integration half RED against pinned `agent-mcp`.
  - Live CLI cross-check: build/run pinned vs fixed `agent-mcp call-tool --args` on a test MCP server that accepts non-object arguments to verify parity claim empirically.
- Validation steps: `./tools/...` `-race` tests green; startup context budget + `tools/schema_size_test.go` green; live PTY TUI + WebUI direct `mcp` `call_tool` with object args (regression) and array/string args (parity) on a fixture MCP server; run `go vet`/`staticcheck` and complexity checks per guideline 6.
