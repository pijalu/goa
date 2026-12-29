<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: mcp tool is not as complete as agent-mcp (parity issues vs agent-mcp CLI)

Closed 2026-12-25 on branch `feat/tooling-config-teams-docs` (Part A `mcp` default-on landed separately in commit `44f31a97`, archived in `docs/archive/mcp-default-on.2026-12-25.md`).

Source report: `bugs-mcp.md` (context: REA MCP server with 295 schema-heavy tools behind the `agent-mcp` daemon). Two parity gaps vs `agent-mcp` CLI were tracked in `bugs.md` under `## mcp tool is not as complete as agent-mcp (parity issues vs agent-mcp CLI)`. Both are fixed end-to-end.

## Gap 1: `list_tools` had no compact view, no bounded default limit, and local `limit` dropped items without continuation

### Observed behavior
Goa `mcp` `list_tools` serialized every tool's full `inputSchema` and long description with `json.MarshalIndent` and passed `limit: 0` (unlimited) to `agent-mcp` `client.Request.Limit`. Against 295 tools (~2 KB schemas each) the result was ~641 KB and hit Goa's 50,000-byte tool-result guard (`truncateToolResult`), which middle-elided the JSON and destroyed tool entries and cursor handling. Even with an explicit small `limit`, `agent-mcp` `client.FilterDiscovery` truncated locally inside `Do` with `total`/`truncated` only and no continuation cursor for the locally dropped items. Exact-tool schema lookup and `compact: false` did not exist.

### Expected behavior
Match `agent-mcp` CLI's discovery ergonomics (`nameDescription` compact rendering, bounded default page, search + pagination) while giving models reliable full-schema lookup:
- Default `list_tools` returns compact `{name, title?, description?}` items (single-line description capped at 200 runes with `…`, title capped at 120 runes), omitting `inputSchema`.
- Default `limit` is 20 when omitted (`limit: 0` means unlimited count, still bounded by output byte budget). Byte budget is 44,000 bytes (safely below Goa's 50,000-byte middle-elision threshold) and always keeps at least 1 item so paging cannot stall.
- Bounded pages emit `total` (matched count before local limit), `count` (returned count), and, when more items remain, `truncated: true`, `next_offset`, and opaque local `next_cursor` (`goa-mcp-off:<base64url>` encoding offset plus base upstream cursor) so paging over a single large upstream page never drops items.
- `search` filters case-insensitively across name and description (using `agent-mcp` `client.FilterDiscoveryItems` semantics) across all upstream pages before local offset/limit slicing.
- `tool: "<exact name>"` returns full schemas (`inputSchema` included) for exact name matches by default (`compact` defaults to `false` on exact lookup unless explicitly supplied).
- `compact: false` returns full schemas for a bounded page with continuation tokens, never silently middle-elided.
- `raw: true` preserves the original unprojected `agent-mcp` response path (`be.Do` with caller params).
- Non-local upstream `cursor` values (not prefixed `goa-mcp-off:`) still pass through to the upstream server; local `goa-mcp-off:` cursors decode locally, and malformed `goa-mcp-off:` cursors fail cleanly with `invalid_params` `ToolError`.

### Root cause
1. `tools/mcp.go` `AgentMCPTool.run` marshaled the raw unprojected result (`json.MarshalIndent`) including every `inputSchema`.
2. `agentMCPParams.Limit` was a plain `int` whose zero value `0` meant unlimited, so omitted and explicit `limit: 0` were indistinguishable; `limit: 0` reached `client.FilterDiscovery` which disables limiting at `Limit <= 0`.
3. `agent-mcp` local `FilterDiscovery` limit drops items beyond `Limit` locally without emitting a continuation cursor, and `Request.Cursor` only pages upstream `tools/list` pages.

### Fix implemented
- `tools/mcp.go`:
  - `agentMCPParams` now has `Limit *int`, `Offset int`, and `Compact *bool` plus `limitOr(def int)` helper so omitted `limit` (default 20 for `list_tools`, 0 for other actions that used 0) differs from explicit `limit: 0`. `list_servers` and generic `request()` use `p.limitOr(0)` preserving prior behavior.
  - Added `offset` (`integer`) and `compact` (`boolean`) to `Schema()` and clarified `tool`, `cursor`, and `limit` descriptions.
  - Non-raw `list_tools` routes to `t.listTools(ctx, be, p)` in `tools/mcp_list.go`; `raw: true` keeps the original `t.run` path. Plain injected fake backends without `ListToolsPage` keep the prior `be.Do` request path (`TestAgentMCPListToolsCarriesParams` unchanged and green).
- `tools/mcp_list.go` (new):
  - Real client backend (`listToolsPageBackend`, implemented by `backendAdapter.ListToolsPage`) requests upstream pages with `client.Request{Op: OpListTools, Raw: true, Limit: 0, Search: ""}` so `agent-mcp` `FilterDiscovery` does not drop items locally.
  - `collectUpstreamTools` collects upstream pages following `nextCursor` (up to 50 pages, with repeated-cursor loop guard).
  - Applies `client.FilterDiscoveryItems` (`Search`, `Limit: 0`) and, when `tool` is set, exact `name == tool` filtering.
  - Projects compact items (`compactItem`: `name`, bounded one-line `description`, bounded `title`, never `inputSchema`) or full schemas (`compact == false` or exact `tool` default), then slices by decoded local cursor or `offset` and effective `limit` under the 44,000-byte budget (`selectListWindow`, `renderListToolsPage`).
  - Encodes/decodes local continuation cursors as `goa-mcp-off:` + base64url(`<offset>:<baseUpstreamCursor>`); non-prefixed cursors pass upstream via `Cursor`.
- Docs updated so models learn the discover-compactly → fetch-exact-schema → `call_tool` workflow: `tools/mcp.short.md`, `tools/mcp.long.md` (new `## Discovering tools safely on schema-heavy servers` section), `docs/TOOLS.md` (`mcp` section, all required doc markers retained and `TestToolsDoc_MCPSectionSupportsAutonomousWork` green), `docs/MCP.md` (`Agent-driven connects`).

### Tests (RED → GREEN)
- `tools/mcp_list_parity_test.go` (13 tests, all matching `TestMCPListTools`):
  - Confirmed RED on unfixed `tools/mcp.go` before implementation: default output included full `inputSchema` bodies and lacked bounded `count`/`total`/local continuation envelope; cursor/offset paging, `compact`, and exact-`tool` lookup parameters were unrecognized or ineffective.
  - After implementation (all GREEN, including under `-race`):
    - `TestMCPListToolsDefaultCompactOmitsSchemasAndBoundsCount`
    - `TestMCPListToolsCursorPagingVisitsAllItemsExactlyOnce`
    - `TestMCPListToolsOffsetPagingVisitsAllItemsExactlyOnce`
    - `TestMCPListToolsSearchFiltersCaseInsensitivelyWithContinuation`
    - `TestMCPListToolsExplicitLimitPagination`
    - `TestMCPListToolsExplicitLimitZeroWithContinuationReachesAll`
    - `TestMCPListToolsExactToolLookupReturnsFullSchema`
    - `TestMCPListToolsCompactFalseReturnsBoundedFullSchemas`
    - `TestMCPListToolsRawPreservesFullPayload`
    - `TestMCPListToolsMultiPageUpstreamContinuation`
    - `TestMCPListToolsNonLocalUpstreamCursorPassthroughAndContinuation`
    - `TestMCPListToolsRejectsMalformedLocalCursorAsInvalidParams`
    - `TestMCPListToolsLiveBackendCompactPaging` (real `backendAdapter` over `client.NewSessionManager` + `client.NewWithManager` + `mcp.NewInMemoryTransports()` against an in-memory MCP server exposing 95 tools with 1.5 KB schema descriptions across 3 upstream pages of 33; asserts `total == 95` and cursor paging visits all 95 names in order with no elision markers).

## Gap 2: `call_tool` `args` rejected non-object JSON at both Goa schema and `agent-mcp` client layers

### Observed behavior
`mcp.call_tool` with `args: [1, 2]` or `args: "text"` was rejected twice:
1. Goa tool-input schema gate: `tools/mcp.go` `Schema()` declared `"args": {"type": "object", ...}` and Goa validates tool inputs with `agentic.Validate` (`gojsonschema`) before `ExecuteContextWithResult`.
2. `agent-mcp` client library gate: `client.Request.toolArguments()` in pinned `github.com/pijalu/agent-mcp@v0.1.3-0.20261114120759-e1b80165bebf` unmarshaled `r.Args` into `var args map[string]any`, returning `ErrUsage` (`--args is not valid JSON: json: cannot unmarshal array into Go value of type map[string]interface {}`) for arrays/strings/numbers/bools. Both `InvokeManager` and `InvokeDaemon` call the shared `toolParams(r)` helper.

### Expected behavior
`call_tool` `args` accepts any valid JSON value supported by `mcp.CallToolParams.Arguments` (`any` in `modelcontextprotocol/go-sdk`), i.e. object (normal), array, string, number, bool, and null/omitted, passed unchanged through goa and `agent-mcp` to the MCP server's `tools/call` `params.arguments`. `get_prompt` keeps requiring a `map[string]string` argument map.

### Fix implemented
1. Upstream fix in `github.com/pijalu/agent-mcp` (repo `/Users/muaddib/dev/agent-mcp`):
   - Branch: `fix/call-tool-json-args`, commit `2a066ae9631be22ed662c2eafd1313ae95c5dfd2` (`2a066ae`), pushed to `git@github.com:pijalu/agent-mcp.git` (`origin/fix/call-tool-json-args`).
   - `client/request.go`: `toolArguments()` now returns `(any, error)` unmarshaling into `var args any` (returns `nil, nil` for empty `Args`; invalid JSON returns `ErrUsage`-wrapped error); `Request.Args` doc updated. `get-prompt` `promptArguments()` (`map[string]string`) is unchanged.
   - `internal/cli/help.md`: `call-tool` `--args` help documents any JSON value (`get-prompt` string-map rule untouched).
2. Goa `go.mod` / `go.sum`:
   - Bumped via `go get github.com/pijalu/agent-mcp@2a066ae9631be22ed662c2eafd1313ae95c5dfd2` + `go mod tidy` to `github.com/pijalu/agent-mcp v0.1.3-0.20261225110010-2a066ae9631b`.
   - No `replace` directives in `go.mod` (no local path replace).
3. Goa `tools/mcp.go` `Schema()`:
   - `args` omits restrictive `"type": "object"` and uses `{"description": "call_tool: JSON arguments (object or any JSON value); get_prompt: string map"}`, which standard JSON Schema (`gojsonschema`) accepts for any JSON value while remaining provider-schema valid (`hooks.sanitizeSchema` and `convertTools` pass it through cleanly).
   - Updated `tools/mcp.long.md` and `docs/TOOLS.md` `mcp` section to document non-object JSON `args` for `call_tool` and string-map `args` for `get_prompt`.

### Tests and empirical CLI cross-check (RED → GREEN)
- Upstream `agent-mcp` tests (new `client/call_args_test.go` and `internal/cli/call_args_test.go`):
  - Confirmed RED on pre-fix commit `e1b8016` (non-object `--args` rejected with `ErrUsage`).
  - `TestCallToolJSONArgsAcceptsObjectArrayStringAndScalars`, `TestCallToolJSONArgsRejectsInvalidJSON`, `TestGetPromptArgsStillRequiresStringMap`, and `TestCLICallToolAcceptsNonObjectArgsJSON` all GREEN after fix.
  - `go test -count=1 -race -timeout 120s ./client/... ./internal/cli/...` PASS; `go vet ./...` exit 0 in `/Users/muaddib/dev/agent-mcp`.
  - Note on `null` / empty string `Args`: `CallToolParams.Arguments` has `json:"arguments,omitempty"` and `ClientSession.CallTool` normalizes `nil` to `{}` on the wire, so tests assert `params.Arguments == nil` at the `toolArguments()` boundary for omitted/null inputs and exact decoded non-nil values for object/array/string/number/bool.
- Goa `tools/mcp_call_args_test.go` (3 tests):
  - `TestMCPCallArgsSchemaAcceptsAnyJSONValue`: schema gate accepts object, array, string, number, bool, null. Confirmed RED on unfixed `tools/mcp.go` (`args` `type: object` rejected non-objects with `Invalid type. Expected: object`).
  - `TestMCPCallArgsNonObjectReachesBackendUnchanged`: fake `AgentMCPBackend` receives exact raw `Args` `json.RawMessage` for object/array/string unchanged.
  - `TestMCPCallArgsNonObjectThroughRealClient`: real `client` backend over in-memory MCP transport (`srv.AddTool` raw handler reading `req.Params.Arguments`) round-trips object, array, string, number, and bool in subtests (`t.Run`) with exact equality, no `ErrUsage`, and `t.Cleanup` closing sessions.
- Empirical real `agent-mcp` CLI binary cross-check against newline-delimited stdio MCP fixture `/tmp/mcp_nonobj_server.py` (tool `nonobj_echo` echoes `ARGS_TYPE=<go type> ARGS_JSON=<compact json>`):
  - Pinned pre-fix CLI (`e1b8016`): `--args '[1,2]'` exited 2 with `usage error: --args is not valid JSON: json: cannot unmarshal array into Go value of type map[string]interface {}`.
  - Fixed CLI built from `2a066ae` (`/tmp/agent-mcp-fixed`) on a real isolated stdio server:
    - `--args '{"text":"hi"}'` → exit 0, `ARGS_TYPE=map[string]interface {}` with exact JSON `{"text":"hi"}`.
    - `--args '[1,2]'` → exit 0, `ARGS_TYPE=[]interface {}` with exact JSON `[1,2]`.
    - `--args '"hello cli"'` → exit 0, `ARGS_TYPE=string` with exact `ARGS_JSON="hello cli"`.
    - `--args '42'` → exit 0, `ARGS_TYPE=float64` with `ARGS_JSON=42`.
    - `--args 'true'` → exit 0, `ARGS_TYPE=bool` with `ARGS_JSON=true`.
    - `--args '{bad'` → exit 2 (`ErrUsage` invalid JSON) as expected.

## Schema and startup-context budgets
- `mcp` schema JSON size: 2,292 bytes (budget `maxToolSchemaJSONBytes` = 2,500 bytes in `tools/schema_size_test.go`, green).
- Total wire tool schemas: 16,519 bytes (budget 22,000 bytes, green).
- `TestStartupContextBudget` (`internal/app/startup_context_test.go`): measured total 30,465 bytes vs existing ceiling 31,500 bytes (ceiling NOT raised; comment appended documenting `mcp` schema 2,008 → 2,292 B delta and measured total).

## Quality gates (each run separately, no `;` or `&&` chaining)
Run on the final working tree in `/Users/muaddib/dev/goa`:
- `go vet ./...` → exit 0 (no output).
- `staticcheck ./...` → exit 0 (no output).
- `gocognit -over 15 .` and `gocyclo -over 12 .`:
  - **Zero findings** in every touched/new mcp file: `tools/mcp.go`, `tools/mcp_list.go`, `tools/mcp_list_parity_test.go`, `tools/mcp_call_args_test.go`, `internal/app/mcp_default_declared_test.go`, `internal/app/startup_context_test.go` (verified directly by running `gocognit -over 15` and `gocyclo -over 12` on those files — 0 lines).
  - Pre-existing unrelated findings explicitly noted per `bugs.md` guideline (`! For cognitive and cyclomatic complexity, Pre-existing warnings are acceptable only if they are unrelated to the change and explicitly noted !`):
    - gocognit reported 31 functions: 30 pre-session baseline findings (orchestrator/commands/config/tui/app doctor helpers — identical set to pre-mcp baseline `/tmp/gate3-now.txt`) plus 1 finding from pre-existing branch commit `f09ff4f3` (`fix(commands): deliver /team:remove confirmation to live chat after command returns`), `TestTeamRemoveConfirmDeliversConfirmationToLiveChatAfterCommandReturns` in `core/commands/team_remove_async_feedback_test.go:15:1` (gocognit 18), unrelated to mcp and intentionally not modified by this mcp work.
    - gocyclo reported 27 functions: 26 pre-session baseline findings (identical set to `/tmp/gate4-now.txt`) plus the same pre-existing `f09ff4f3` test `TestTeamRemoveConfirmDeliversConfirmationToLiveChatAfterCommandReturns` (gocyclo 13), unrelated to mcp and left untouched.
- `go test -count=1 -race -timeout 180s ./tools/... ./config/... ./core/... ./internal/agentic/...` → PASS (all packages `ok`, wall ~21.7 s).
- `go test -count=1 -race -timeout 240s ./internal/app/ -run 'TestMCP|TestStartupContext|TestFreshInstall'` → PASS (`ok github.com/pijalu/goa/internal/app 2.440s`).

## Live verification on real PTY TUI and WebUI (clean rebuilt binary)
Binary rebuilt cleanly from the final tree into `/tmp/goa-branch-e2e/bin/goa` (`go build -trimpath -o /tmp/goa-branch-e2e/bin/goa ./cmd/goa`). Harness `/tmp/goa-branch-e2e/harness/run_one.py` runs:
- `tui`: real PTY via `pty.openpty()`.
- `webui`: `goa server` plus headless Chromium via `agent-browser` (default headless mode; `chrome_was_headless` check green).
- Fully isolated `HOME` (`fx["os_home"]`), `GOA_HOME` (`fx["home"]`), `XDG_*`, and `TMPDIR` inside per-run fixture directories under `/tmp`; agent-mcp config resolves to `<fx.os_home>/.agent-mcp/config.toml`.
- Mock LLM server serving rules on `user_contains` with `not_user_contains` exclusions (accounting for goa's appended `[goal]` user message on the wire).
- Every run checked `real_user_config_untouched` (`~/.goa/config.yaml` sha256 == `1c8383ebbac1545d8d561142bea0be8960d32cf5c1487f70ae3d7ba05702825c`) → PASS in all runs.

`batch_mcp.py` (default-on and `MCP_BOOT_OFF=1` boot opt-out behavior, live `mcp` tool toggle removing/restoring direct wire schema, proxy rejection while disabled) and `batch_mcp_parity.py` (parity batch against a real isolated stdio MCP fixture `mcp_stdio_fixture.py` — 120 `tool_XXX` tools + `nonobj_echo` = 121 tools with ~1.8 KB schemas each, configured as server `parity` in fixture `.agent-mcp/config.toml`, reached through the real agent-mcp daemon on `127.0.0.1:7474`, driven via mock direct `mcp` wire tool calls across 13 turns):
- `batch_mcp_parity.py` covers:
  1. Default compact `list_tools` omits `inputSchema`, returns `total=121`, bounded `count`, and continuation tokens without `[goa-system]` truncation / middle-elision markers.
  2. `next_cursor` continuation paging across compact pages visits all 121 tools exactly once with no duplicates or drops.
  3. `offset` / `next_offset` paging visits all 121 tools exactly once with no duplicates or drops.
  4. `search` filtering + continuation finds only matching tools with bounded pages.
  5. Exact `tool` lookup returns full `inputSchema` for that tool without 50 KB middle-elision.
  6. `compact: false` returns full schemas with bounded pages and no middle-elision.
  7. `call_tool` with object `args` (regression) and array, string, number, and boolean `args` reaches the real stdio MCP server and returns exact echoed `content[].text` (`ARGS_TYPE=... ARGS_JSON=...`), asserting decoded text equality rather than raw escaped substrings.
  8. `raw: true` and clean shutdown via `mcp` `shutdown` action.

All runs executed sequentially (port `7474` shared daemon discipline). Final results on the final rebuilt binary:

| Module | Surface | Mode / env | Label | Result |
| --- | --- | --- | --- | --- |
| `batch_mcp` | `tui` | default (`mcp` on) | `final2-mcp-tui-default` | PASS=15 FAIL=0 |
| `batch_mcp` | `webui` | default (`mcp` on) | `final2-mcp-webui-default` | PASS=15 FAIL=0 |
| `batch_mcp` | `tui` | `MCP_BOOT_OFF=1` | `final2-mcp-tui-bootoff` | PASS=6 FAIL=0 |
| `batch_mcp` | `webui` | `MCP_BOOT_OFF=1` | `final2-mcp-webui-bootoff` | PASS=6 FAIL=0 |
| `batch_mcp_parity` | `tui` | default | `final2-parity-tui` | PASS=95 FAIL=0 |
| `batch_mcp_parity` | `webui` | default | `final2-parity-webui` | PASS=95 FAIL=0 |

## Cleanup and environment safety
- Each parity run calls `mcp` `shutdown` and, in `finally`, `/tmp/agent-mcp-fixed server shutdown --connect 127.0.0.1:7474` fallback; `run_one.py` closes the TUI/WebUI session, terminates and reaps `goa server` / PTY child and mock server, and closes headless Chromium (`webui_server_process_reaped_and_port_free` and `mock_server_stopped` checks green).
- Post-run checks after the final 6 runs:
  - `lsof -nP -iTCP:7474 -sTCP:LISTEN` → empty (port 7474 free, no agent-mcp daemon left running).
  - `pgrep -fl 'mcp_nonobj_server|mcp_stdio_fixture|goa server|agent-browser-chrome|/tmp/goa-branch-e2e/bin/goa'` → no matches (no leftover fixture stdio servers, `goa server` processes, test goa processes, or headless Chrome instances).
  - Real user config `~/.goa/config.yaml` sha256 unchanged: `1c8383ebbac1545d8d561142bea0be8960d32cf5c1487f70ae3d7ba05702825c`.
  - `internal/agentic/provider/models/api.json` untouched/clean; untracked `tmpdocdump/` and `bugs-mcp.md` left untracked and uncommitted.
