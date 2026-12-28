# goa `mcp` tool — parity issues vs agent-mcp CLI

## 1. list_tools: no search/limit/cursor filtering → oversized truncated output

**Date:** 2025-12-25
**Context:** REA MCP server (295 tools) behind agent-mcp daemon.

**Observed:** goa `mcp` tool `list_tools` action has no `search`/`limit` semantics that filter
tool *descriptions*: response returned **641,139 bytes** and was truncated to ~50,000 bytes by the
goa system ("middle elided"), losing most tool schemas. The `search` arg (set to `""`) appears to
filter server-side only when non-empty; there is no way to fetch a compact, targeted subset of
tool schemas by name/keyword.

**agent-mcp CLI parity:** `agent-mcp list-tools --server rea --search <kw> --limit N` returns a
small filtered list (names + short descriptions). CLI also supports `--cursor` pagination.

**Impact:** With schema-heavy servers (REA advertises complete JSON Schemas; even with
`compact/off` schema profiles some tools have long descriptions), the goa wrapper's unfiltered
`list_tools` is unusable — schemas get elided mid-array, and cursor cannot be applied reliably.

**Request:** `list_tools` should (a) pass through/offer `search` and `limit` for tool-schema
lists like the CLI, (b) respect a compact mode that omits `inputSchema` bodies (names + one-line
descriptions), and/or (c) expose the daemon cursor for paging.

## 2. call_tool args typed as object only

**Date:** 2025-12-25

**Observed:** `mcp.call_tool.args` is typed `object` (JSON object). The `config_add` flow also
accepts `argv` (array) — fine — but `call_tool` rejects array/string args. agent-mcp CLI accepts
`--args '<json>'` for any JSON shape. Some MCP tools legitimately take array or string params at
the top level (rare but exists). Parity: allow `args` to be object **or** array **or** string.

Not blocking for REA (its tools all take objects), noted for completeness.
