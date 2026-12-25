<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: mcp tool should be on by default

Closed 2026-12-25 on branch `feat/tooling-config-teams-docs`.

## Observed and expected behavior

- Observed: `tools.enabled.mcp` defaulted to `true` and `AgentMCPTool` was
  registered, but `AgentMCPTool.Deferred()` returned `true`, so
  `agentic.PartitionWithheld` (`WithholdThreshold = 2`) moved `mcp` out of the
  wire `tools` array and behind the `tool` proxy (`/tools` listed `mcp` under
  "Withheld from the prompt"). On a clean default cascade the first LLM request
  `tools` array was
  `['ask_user_question', 'bash', 'edit', 'goal', 'read', 'search', 'send_message', 'tool', 'write']`
  — `mcp` absent.
- Expected: on a clean default cascade `mcp` is declared directly in the
  request `tools` array and listed by `/tools` under prompt tools, executing
  via direct tool calls without a `tool` proxy hop. Explicit opt-out
  (`tools.enabled.mcp: false`, `/config:set tools.enabled.mcp false`, or
  `/tools:mcp:off`) still removes it from the direct wire surface and disables
  execution, and `/tools:mcp:on` restores it live.

## Root cause

`AgentMCPTool` implemented `Deferred() bool { return true }` in
`tools/deferred.go`, so whenever at least two deferred-eligible tools were
present (`webfetch`, `lsp`, `mcp`, …) schema withholding hid `mcp` behind the
`tool` proxy despite `tools.enabled.mcp: true`.

## Fix

- Removed `Deferred()` from `AgentMCPTool` (`tools/deferred.go`); `mcp` is now a
  direct non-deferred tool like `agent`, `agent_swarm`, `goa`, and
  `delegate_to`. Its ~2 KB schema stays within the per-tool schema ceiling
  (`maxToolSchemaJSONBytes` 2500, measured 2,008 B) and total default schema
  budget (`maxTotalSchemaJSONBytes` 22,000, measured 16,235 B).
- Updated `config/config_toolenabled.go` comments, `docs/TOOLS.md`, and
  `docs/CONFIGURATION.md` to describe `mcp` as default-on and direct
  (non-deferred), while noting it can also be reached via `tool` proxy when
  invoked there.
- Updated `tools/schema_size_test.go` `defaultToolSet()` to include
  `AgentMCPTool` and raised `internal/app/startup_context_test.go`
  `maxStartupContextBytes` from 26,000 to 31,500 with an itemized measured
  breakdown (total 29,897 B: +2,008 B direct `mcp` schema itemized, +2,008 B in
  `tool:eager-total` summary row, −91 B `system:deferred-tools` from dropping
  the `mcp` listing).

## Tests and validation

- `tools/mcp_default_declared_test.go`
  (`TestAgentMCPToolDeclaredWhenWithholdingActive`): with default config and
  other deferred tools present, `mcp` is registered and lands in `declared`,
  never `withheld`; opt-out removes it from registration. Confirmed RED before
  removing `Deferred()` and GREEN after.
- `internal/app/mcp_default_declared_test.go`
  (`TestMCPOnByDefaultOnLiveWireSurfaceAndToggleOptOut`): live wire surface
  contains `mcp` on default config, omits it after `tools.enabled.mcp: false`
  and restores it on re-enable.
- `go test -race` suites for `./tools/...`, `./internal/agentic/...`,
  `./config/...`, `./core/...` and targeted `./internal/app/` tests (startup
  budget, fresh install) green.
- Live e2e via `run_one.py` harness `batch_mcp.py` against clean rebuilt binary
  on real PTY TUI and WebUI (headless Chromium), isolated `HOME`/`XDG` in `/tmp`
  (real user `~/.goa/config.yaml` sha256 verified unchanged):
  - default TUI: PASS=15 FAIL=0
  - default WebUI: PASS=15 FAIL=0
  - `MCP_BOOT_OFF=1` TUI: PASS=6 FAIL=0
  - `MCP_BOOT_OFF=1` WebUI: PASS=6 FAIL=0
  Checks covered: `mcp` in first wire `tools` array, direct `mcp`
  `list_servers` tool call executed returning a tool result, `/tools` listing
  `mcp` in prompt tools not withheld, `/config:set tools.enabled.mcp false`
  removing `mcp` from wire and rejecting `tool` proxy `exec mcp`,
  `/tools:mcp:on` restoring `mcp` on the wire, and boot opt-out
  `tools.enabled.mcp: false` omitting `mcp` from wire.
