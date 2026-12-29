# mcp

Drive MCP (Model Context Protocol) servers through the [agent-mcp](https://github.com/pijalu/agent-mcp)
client library, which is compiled into goa. All operations run against the
shared daemon, so sessions and MCP child processes stay warm across goa runs
and are shared with other agent-mcp clients. Goa auto-starts the daemon
itself; installing the `agent-mcp` executable is not required.

## When to use

- The project relies on MCP servers in the agent-mcp TOML config (self-register
  one with `config_add` — see "Connecting a server automatically").
- You need an MCP tool call, resource, or prompt that goa's native MCP
  integration (`internal/mcp`) does not expose as a `mcp__server__tool`.
- You need to discover what an MCP server offers before calling it.

## Actions

| action | required params | notes |
|---|---|---|
| `list_servers` | — | answers from the agent-mcp config; never spawns a daemon |
| `list_tools` | `server` | compact name + one-line description by default; page with `cursor` or `offset`; `tool` or `compact:false` fetch `inputSchema` |
| `call_tool` | `server`, `tool` | `args` is any JSON value (object in normal cases; array/string/scalar also supported); tool-reported errors surface as tool errors |
| `list_resources` | `server` | paginated |
| `read_resource` | `server`, `uri` | returns the resource body |
| `list_prompts` | `server` | paginated |
| `get_prompt` | `server`, `prompt` | `args` is a JSON string map |
| `config_add` | `name` + `command` or `url` | upserts into the agent-mcp config; reports added/updated + next step |
| `shutdown` | — | stops the shared daemon; idempotent when absent |

## Connecting a server automatically

You do not need to know the config layout — `config_add` is the whole flow:

1. Upsert the server: `{"action":"config_add","name":"docs","command":"npx",
   "argv":["-y","@modelcontextprotocol/server-docs"]}` for a stdio server, or
   `{"action":"config_add","name":"api","url":"https://mcp.example.com/mcp"}`
   (optionally `"transport":"sse"|"streamable"`, `"headers":{...}`) for a
   remote one.
2. The result reports `added` vs `updated`, the config path written, and the
   next step: verify with `{"action":"list_tools","server":"<name>"}`.
3. Call it: `{"action":"call_tool","server":"<name>","tool":T,"args":{...}}`.

The daemon picks up the new entry on its next client call — no restart, no
manual TOML editing.

## Binary content (screenshots, audio, resource blobs)

MCP results carrying binary content never arrive as base64 text: images are
saved to a temp file and attached to the result as native images for vision
models (text-only models see an omission notice), and every other binary
(audio, video, PDF, octet-stream, resource `blob`) is saved and replaced in
the JSON by a short marker naming the file:

    [binary: image/png → /tmp/goa-mcp-binaries-…/part-01.png (212.0 KiB)]

Read artifacts back with `read_media` (images/video) or the shell; files are
removed when goa closes the tool.

## Discovering tools safely on schema-heavy servers

Schema-heavy MCP servers (hundreds of tools with multi-KB JSON Schemas) must
be discovered in two steps so tool results never hit goa's 50,000-byte output
guard:

1. **Compact discovery (default)** — `{"action":"list_tools","server":"S"}`
   returns `tools` with only `name`, `title` (when present), and a one-line
   `description` (whitespace collapsed, capped at 200 runes), **omitting
   `inputSchema` bodies**. Default `limit` is **20** when `limit` is omitted
   (pass explicit `limit: 0` for all items — still byte-budgeted with
   continuation). `search` filters case-insensitively across
   name/title/description/URI (`agent-mcp` discovery semantics).
2. **Fetch only the schema you need** — pass `"tool":"<exact name>"` to
   `list_tools` to get that tool's complete `inputSchema`, or
   `"compact":false` with a small `limit`/`search` to get full `inputSchema`
   for a filtered page. Both still respect the byte budget (44 KB) and emit
   continuation tokens when trimmed — full schemas are never middle-elided
   silently.

**Local continuation (nothing beyond `limit` is ever dropped):**
The result always reports `total` (all matches before local limit), `count`
(returned items), and — when more items remain — `next_offset` (integer) and
`next_cursor` (opaque `goa-mcp-off:...` local continuation cursor).
Continue by passing either `"cursor": <next_cursor>` or
`"offset": <next_offset>` back to `list_tools`. A non-`goa-mcp-off:` `cursor`
is treated as an upstream MCP pagination cursor and passed to the server.

`list_resources` and `list_prompts` follow the agent-mcp discovery behavior
(`limit: 0` = all when omitted, `total` and `truncated` reported, upstream
`nextCursor` passthrough). For any discovery list, `raw: true` bypasses
compact projection and returns the untouched upstream MCP payload.

## Errors

Errors carry the agent-mcp taxonomy: bad parameters (`invalid_params`),
MCP-level failures (`mcp_error` — unreachable servers, tool-reported
errors), unexpected failures (`internal_error`). Unknown server or tool
names are parameter mistakes: run `list_servers` or `list_tools` first.

## Lifecycle notes

The first daemon-backed call auto-starts the daemon (stderr hint is
appended to the result); the daemon outlives the goa process by design.
Use `shutdown` when you want it gone. A daemon serving a different config
file than this client's is rejected with a config-mismatch error rather
than silently answered from the wrong servers.
