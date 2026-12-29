<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Goa Web UI (`goa server`)

`goa server` runs the ordinary interactive Goa session against a virtual
terminal instead of a TTY and serves it to browsers over HTTP. Browsers get the
**Native Chat** UI (Goa Chat) by default: a semantic chat surface with a native
composer, Markdown messages, tool/thinking cards and modal forms
([§8](#8-native-chat-goa-chat)). The two console planes stay one flag away.
With `--server-ui blocks` the conversation is streamed as semantic blocks the
page renders as HTML — scrolling, resize and history are the browser's own —
while the input line and status band stay live terminal cells, so typing
behaves exactly like the TUI and keys reach the agent byte-for-byte as they do
in a real terminal. Input-capturing overlays (including `ask_user_question`
option lists, pickers, `/session`, `/config`, `/orchestrate` selectors) open a
compact band window at the bottom: `#grid` renders only the overlay window
(title, `search>` filter, options/hints) directly above the editor/status
chrome band — the last `chrome` rows (`--chrome` = base chrome + overlay rows)
— while rows above that window are blanked server-side and never materialize
mascot or transcript cells. The mascot and conversation render exactly once, in
HTML `#blocks` above `#grid`. In overlay mode `#grid` flows
`position: relative` (non-sticky) after `#blocks` at that `--chrome` band
height, so wheel/scrollbar scrolling moves into the HTML history above and
stays parked across live overlay frames until you scroll back to the bottom;
`#caret` is positioned relative to that bottom band window. Closing the overlay
restores the chrome-only band. The `cells` plane still renders the whole screen
as terminal cells.

```bash
goa server                                   # loopback only, no credentials
goa server --server-auth=token                # reachable beyond this machine
goa server --server-addr 0.0.0.0:7331 --server-auth=token
goa server --server-read-only                 # screen sharing: viewers only
goa server --server-ui blocks                 # HTML blocks console + live cell band
goa server --server-cells                     # legacy: the whole screen as terminal cells
```

---

## 1. Security model

The web UI is a remote control: keystrokes reach a live session, uploads write
files, and the screen shows whatever the agent is doing. Three rules follow.

### 1.1 No auth means loopback

`--server-addr` defaults to `127.0.0.1:8080`. Binding anything else — `0.0.0.0`,
a LAN address — **without** credentials is refused at startup:

```
$ goa server --server-addr 0.0.0.0:7331
Error: refusing to serve 0.0.0.0:7331 without authentication: set --server-auth
(basic|token), or pass --insecure-no-auth to accept that anyone who can reach
this address can drive the agent
```

The unsafe choice is the one that has to be typed: `--insecure-no-auth` is an
explicit, self-describing acceptance, and nothing else implies it.

### 1.2 Auth modes

| Mode | Flag | Credential |
|------|------|------------|
| `none` | `--server-auth=none` (default) | — loopback only |
| `basic` | `--server-auth=basic` | `--server-auth-user` + `GOA_SERVER_AUTH_PASSWORD` |
| `token` | `--server-auth=token` | `GOA_SERVER_AUTH_TOKEN` |

Secrets prefer the environment variable over the flag: a command line is
readable by every other process on the machine and lands in shell history.

In `token` mode a browser exchanges the token once at `/login` for an
`HttpOnly; SameSite=Strict` cookie (`Secure` whenever the request itself is
TLS). The page never holds the secret again. Scripts can skip the form and send
`Authorization: Bearer <token>`. A token in the query string is **not**
accepted — query strings end up in logs and in the `Referer` header.

Credentials are compared with `crypto/subtle.ConstantTimeCompare` over SHA-256
digests, so neither the length of the secret nor the position of the first
differing byte leaks through timing.

### 1.3 Brute force costs time

Failed credentials are counted per client address (five failures by default).
The attempt that trips the limit gets `429` with `Retry-After`; while the window
is open even the *correct* token is refused, because the lockout belongs to the
client, not to the guess. A successful login clears the count, so a typo is
never one mistake away from a lockout, and one noisy client cannot lock out the
rest of the machine.

### 1.4 Cross-origin writes are refused

Every unsafe method (POST) carrying an `Origin` header that does not match the
`Host` is answered `403` before any handler runs. A request without an `Origin`
is a native client (curl, an SSH tunnel, a test), not a browser that another
page can steer, so it passes. The same rule is the WebSocket upgrade's
`CheckOrigin`.

### 1.5 Response hardening

* **CSP** — `default-src 'none'; script-src 'self' 'nonce-…'; style-src 'self'
  'nonce-…'; img-src 'self' data:; connect-src 'self'; base-uri 'none';
  form-action 'self'; frame-ancestors 'none'; object-src 'none'`. No
  `'unsafe-inline'`, no CDN: the page's own theme block and bootstrap line carry
  a fresh per-response nonce from `crypto/rand`, so an injected `<script>` has
  nothing to borrow.
* **No CORS** — no response ever carries an `access-control-*` header; the
  middleware strips any that a future handler might add.
* **Body limits** — `http.MaxBytesReader` caps every request body
  (16 MiB, the upload ceiling); the upload handler additionally sniffs the
  content so the on-disk extension always comes from the bytes.
* **Sniffing/framing** — `X-Content-Type-Options: nosniff`, `X-Frame-Options:
  DENY`, `Referrer-Policy: no-referrer`, `Cross-Origin-Opener-Policy:
  same-origin`, `Cross-Origin-Resource-Policy: same-origin`.
* **Redirect hygiene** — the login form's `next` target accepts local absolute
  paths only, so it cannot become an open redirect.

---

## 2. Transports

All three speak the same frame codec, so the browser degrades without a second
rendering code path:

1. **WebSocket** (`/ws`) — primary; output frames and key events, with resume
   by sequence number (`hello {since}`) so a reconnect never paints a delta
   across a hole. Each client has ONE bounded FIFO (`wsQueue` = 64 payloads)
   carrying `*Payload` with `Data` (frame) and `Scrollback` (transcript batch)
   together: `writeFrame` writes `Scrollback` immediately before `Data` on the
   wire. Delta frames are never silently dropped or reordered — a full queue
   makes `Send` return `false` and the hub closes that client with a
   `slow_client` bye so it reconnects for a clean full snapshot.

   Attaching and resyncing clients get a **non-mutating** full snapshot
   (`VirtualTerminal.FullFrame`: `CellGrid.SnapshotPatches` +
   `SnapshotScrollback`, never touching `g.prev`, `stateDirty`,
   `sentScrollback` or `replacePending` for already-connected clients). The
   snapshot carries `sbr:true` (`ScrollbackReplace=true`, emitted even with 0
   rows) with absolute transcript `Row` indices right before its `Full` frame,
   and is enqueued to the client BEFORE hub fan-out registration — all under
   the terminal publish lock and hub fan-out lock, so the first frame a client
   sees is its snapshot and subsequent deltas follow in sequence order.
2. **SSE + POST** (`/events`, `/input`, `/key`, `/resize`, `/upload`) — used
   automatically when the socket cannot be established (proxy, extension,
   downgrade). Detected by a handshake watchdog; a live drop retries the socket.
3. **No-JS page** (`/s/<id>/page`, or `?mode=plain`) — a server-rendered form
   with `<meta refresh>` polling, for a browser with scripting disabled.

`--server-read-only` makes every attached browser a viewer: keystrokes and
uploads are refused with an explicit notice rather than silently ignored.

### Rendering planes

The plane is what a client asks to be *shipped*, and it is a per-client
property of the session, not a server-wide mode:

* **`blocks`** (console plane: `--server-ui blocks`) — the
  conversation ships as semantic
  HTML-ready blocks with the input line/status band as live cells. Scrolling
  and resize are the browser's own reflow.
* **`cells`** (what `goa attach` requests) — the whole screen as terminal
  cells: row patches with resolved truecolor, the cursor, and the transcript
  as scrollback batches.
* **`chat`** (`plane=chat`, Native Chat / Goa Chat) — a separate semantic chat
  stream (`chat.hello`, `chat.hello_ack`, `chat.snapshot`, `chat.events`,
  `chat.ack`, `chat.ctrl`, `session.rotated`) served by
  `internal/webui/chat/` over `/ws?plane=chat` or `/events?plane=chat` plus
  `/chat/*` REST routes. It is never sent to `VirtualTerminal` sinks and never
  triggers cell-grid or block-frame encoding on its own.

The hub fans `cells` and `blocks` engine frames out per plane: one engine frame
produces each console plane's document with one shared sequence number, so a
console browser and an attached terminal watch the identical conversation
through different documents, and a `hello {since}` resync is answerable on
either. `chat` clients attach to the same Hub (sharing the 8-driver / 16-total
caps across planes) but receive semantic `chat.*` envelopes from the chat
projector instead of terminal frames.

`--server-cells` only changes the *default* for clients that name no plane.
The HTML **page** a browser gets is chosen once at server start by
`--server-ui` / `server.ui` / `GOA_SERVER_UI` (`blocks`, `chat`, or `cells`); it
is not switchable afterwards — see [§8 Native Chat](#8-native-chat-goa-chat)
for the full precedence rules and parity matrix.

---

## 3. URLs

| Path | Purpose |
|------|---------|
| `/` | redirect to the current session view |
| `/s/<id>` | the live page (JS, SSE or plain) for the server's start-time surface; a `?ui=` query is ignored |
| `/s/<id>?mode=plain`, `/s/<id>/page` | no-JS plain page (wins over the surface) |
| `/s/<id>/text` | plain-text mirror of the screen (curl, screen readers) |
| `/login` | token exchange (token mode only) |
| `/assets/…` | embedded page assets, immutable cache (`chat.html` is template-only and never served) |
| `/healthz` | JSON status (session id, attached browsers) |
| `/ws`, `/events` | live transports (`?plane=blocks\|cells\|chat`; `plane=chat` uses the `chat.*` protocol) |
| `/chat/…` | Native Chat REST routes (see [§8.9](#89-chat-rest-routes)) |

Multi-project mode (`--server-projects-root`) adds:

| Path | Purpose |
|------|---------|
| `/` | session index: live project sessions + an "open project directory" form |
| `/connect` | `POST {path}` → opens (or reuses) that project's session, returns `{session}`; the browser form gets a redirect to `/s/<id>` |
| `/sessions` | JSON list of live project sessions |
| `/s/<id>`, `/ws?s=<id>`, `/input`, `/key`, `/resize`, `/upload` | proxied to the child session that owns the id (current **or** rotated-away) |

---

## 4. Operational notes

* `gzip` is negotiated for text responses; the event stream is deliberately
  **not** compressed (a compressor would buffer the flushes SSE depends on),
  and the WebSocket negotiates `permessage-deflate` per connection instead.
* The default bind address is also the default printed in the URL; the CLI
  prints the resolved address after the listener is up.
* Without a session id yet (before the first agent message), the page is still
  reachable at `/s/` and the plain-text mirror at `/s/text`.

---

## 5. Attaching a terminal (`goa attach`)

The browser is the terminal — so a real terminal can be the browser.
`goa attach` connects to a running `goa server` over the same WebSocket,
renders the session's cell frames locally (truecolor SGR, OSC-8 links, the
server's cursor as the local caret), and forwards your keyboard verbatim:
the bytes your terminal produces are exactly what a local session would
read, so editing, chords and paste behave identically.

```bash
goa attach --server 127.0.0.1:8080                 # attach to the live session
goa attach --server 127.0.0.1:8080 --session <id>  # a specific session
goa attach --server 127.0.0.1:8080 --path ~/repos/foo   # multi-project servers
goa attach --server host:7331 --server-auth-token $T
```

What to expect:

* **Native scrollback** — rows the session scrolls off are pushed into the
  terminal's own scrollback (transcript replacements wipe it first, exactly
  like the page's transcript). Each `scrollback` batch is held briefly and
  paired by `seq` with its own `frame` so `Screen.Frame(f, batch)` stamps the
  batch rows into native scrollback and repaints the live model in one atomic
  update — a batch never arrives late and shifts an already-painted frame.
  Transcript rows are deduplicated by their absolute `Row` index (a high-water
  mark reset by `sbr`/full-snapshot re-baseline) so snapshot/batch overlap
  never prints a line twice. The browser's `app.js` `onScrollback` applies the
  same absolute-`Row` high-water rule on the `cells` plane.
* **Reconnect** — a dropped socket is re-attached with backoff; keystrokes
  typed while offline are held (bounded) and replayed on reconnect. On each
  new socket the client's `lastSeq` starts fresh from the server's initial
  `AttachFrame` snapshot (no connect-time `hello`); afterwards non-full frames
  with `seq <= lastSeq` are ignored and a delta seq gap sends a throttled
  `hello{since:lastSeq}` (~100 ms) and skips gapped deltas until a full
  snapshot heals the base. A slow client closed with `slow_client` reconnects
  the same way for a clean snapshot.
* **Detach, don't stop** — `Ctrl+C` or `Ctrl+]` detaches: `goa attach` exits
locally with code 0 and restores the terminal, while the session and server
keep running. Stopping is explicit: type `/quit` inside the session to end it,
or run `goa server stop` / press Ctrl+C on the server's own console. A
server-side goodbye ("bye") is reported and attach exits; a refused handshake
(bad token, unknown session) is an error, not a retry.
* **Plane** — attach requests the `cells` plane (whole screen as cells).
  Per-client planes are a session property: a browser on the blocks plane
  and an attached terminal on the cells plane can share one session.

## 6. Multi-project serving (`--server-projects-root`)

One `goa server` can front many projects:

```bash
goa server --server-projects-root ~/repos --server-addr 127.0.0.1:8080
```

The supervisor process hosts no session of its own. Each project directory
gets its own child `goa server` — an ordinary single-project session with
that project's config, plugins and skills — bound to a private Unix socket
inside a `0700` directory and speaking a per-child random bearer token.
Requests map to children by session id (`/s/<id>`, `/ws?s=<id>`), so a
browser page and an attached terminal share one child exactly as they
would share a standalone server.

Sessions are opened on demand:

* **Browser** — `http://host:8080/` is a session index with an
  "open project directory" form; opening `/some/path` redirects to its
  session page.
* **Terminal** — `goa attach --server host:8080 --path ~/repos/foo`
  resolves the path through the same handshake before attaching.

The handshake itself is one call, shared by both clients:

```
POST /connect  {"path": "/repos/foo"}          Authorization: <server credentials>
→ 200 {"session": "1791398430_dd8s6twg", "path": "/repos/foo"}
→ 400 {"error": "path outside the projects root"}
```

A plain (single-project) server has no `/connect`; `goa attach` detects that
(404) and falls back to `/healthz`, which names the live session. A supervisor
that *answers* with an error owns the reason the user sees — the fallback
never masks it.

Boundaries and lifecycle:

* **Path policy** — a session's directory must be absolute, exist, be a
  directory, and resolve (symlinks included) under the projects root.
  Everything else is refused before a child is spawned. The parent's
  exposure rule is unchanged: no auth means loopback only.
* **Caps and reaping** — `--server-max-sessions` bounds live children
  (default 8); a session no client has touched for `--server-session-idle`
  (default 30m, negative = keep until shutdown) is stopped, its transcript
  remaining on disk in the project, resumable like any session.
* **Rotation** — a `/new` inside a child rotates its session id; the
  supervisor follows the rotation, and a client presenting the old id is
  still routed to the child that owned it.

## 7. Orchestration and templates in WebUI

A `goa server` session runs the **same TUI engine and `/orchestrate` command
handler** as the terminal app, so multi-agent orchestration and orchestration
templates work in the browser through the same colon commands and interactive
overlays — there is no separate web-only template syntax.

* **Slash commands**: submit `/orchestrate` commands in the page's input line just
  like terminal commands (the browser sends key descriptors and the server
  session runs the command):
  * `/orchestrate` (or `/orchestrator`) — bare interactive direct flow: opens the
    `Orchestration template:` picker, then prompts for the objective in the page
    input, then starts the run on the active session model for `model: main` roles.
    There is no intermediate action menu.
  * `/orchestrate:manage` — opens `Orchestrate manage:` (new, templates, roles,
    entry_role, resume, list, delete, browser, steer) as an overlay. Use the colon
    form: space-only `/orchestrate manage` is not resolved by the slash router.
  * `/orchestrate:new` — opens the `Orchestration template:` picker (interactive
    host: `goa server` provides selector and input prompts)
  * `/orchestrate:template:<id>` or `/orchestrate :template:<id>` or
    `/orchestrate:new:template=<id>,objective=<text>` — start with an explicit
    template (skips the picker, prompts for `objective` if omitted). Free-form
    template IDs (`ValidateOrchestratorTemplateID`: 1–64 runes, no leading or
    trailing whitespace, first rune Unicode letter or digit, remaining runes
    letters, digits, ASCII space, `.`, `_`, or `-`; case-sensitive) work inline:
    `/orchestrate:template:My orchestrator`,
    `/orchestrate:template:My orchestrator,topology=fanout`,
    `/orchestrate:template=My orchestrator`, and
    `/orchestrate:new:template=My orchestrator,topology=pipeline`
  * `/orchestrate:resume:id=<run-id>`, `/orchestrate:list`,
    `/orchestrate:steer:id=all,message=<text>`, `/orchestrate:delete:id=<id>,confirm=true`
  Space-only forms (`/orchestrate new hub ...`, `/orchestrate list`) fail because
  the router splits on `:` only (keep the `:` before the template token for
  spaced IDs). Tab completions in the page offer clean `template:<id>` entries
  only (no `::` or placeholder rows) and cross spaces when a real completion
  candidate still matches the whole command prefix up to the cursor:
  `/orchestrate:template:My ` then typing `orche` and pressing `Tab` yields
  `/orchestrate:template:My orchestrator` once, while
  `/orchestrate:new:objective=Fix race condition` completes only `condition`.
  Built-in template `default` (`orchestrator`, `executor`, `reviewer` on
  `model: main`, adapted prompts, `entry_role: orchestrator`, read-only reviewer
  tools) is included unless a user `default` template overrides it.
* **Picker and wizard overlays**: `Orchestration template:` and the roles-first
  template draft wizard (`Template ID:`, then `Template roles (<id>):` with a
  `Continue` row, then `Template topology:`, then the `New template <id>:` hub
  with `Save template` and `Cancel`) render as capturing overlays in the page
  (in the `blocks` plane they appear in the live grid/overlay area; `goa attach`
  shows the same cells). Page keys (`press` / typing characters, `Enter`,
  `Escape`, `Ctrl+C`) drive them exactly like terminal keys — see
  [HOTKEYS.md](HOTKEYS.md). Printable `+`, `-`, and `e` act as hotkeys only when
  the selector filter is empty (otherwise they type into the filter): `+` opens
  creation in template pickers/lists, the global role add flow in `Orchestrator
  roles:`, and the known-role dropdown in `Template roles (<id>):`. `-` (with
  empty filter) or `Delete` (works with any filter text) on a user template asks
  `Delete template <id>?` and on a global role asks `Remove role <name>?`, while
  on draft role rows removes the role from the in-memory draft immediately.
  `e` on a role row (`Editable`) opens `Edit role <name>:` (global) or
  `Role <name>:` (draft); `Backspace` only edits the filter. Non-deletable rows
  (built-in non-overridden `default`, action rows, `+ Add role`, `Continue`/`Done`,
  legacy row) ignore `-`/`Delete`.
* **Roles-first creation and role editing in WebUI**: picking `+ New template` or
  pressing `+` (empty filter) in the picker, or opening `/config` → `Orchestrator`
  → `Templates`, uses the shared draft editor. `Template ID:` is validated by
  `ValidateOrchestratorTemplateID` (and must not already exist in
  `Orchestrator.Templates`; invalid input flashes and re-prompts). `Template
  roles (<id>):` (`roleListItems`) lists draft role rows plus `NonDeletable`
  `+ Add role` and `Continue` (during initial creation) or `Done` (from the hub
  `Roles` row). `+` (or `+ Add role`) opens the known-role dropdown `Add role
  (<id>):`:
  * `orchestrator`, `reviewer`, `executor` entries (labels = keys, descriptions =
    associated preset prompt previews), omitting preset keys already in the draft
    (case-insensitive match);
  * configured global roles not already in the draft (description shows their
    model binding and prompt summary);
  * `Custom role name…`, which first asks `Role name:` (`ValidateOrchestratorRoleName`:
    no whitespace or `:/\`, canonicalized lowercase).
  Adding any role buffers `Role model (<name>):` → `Role thinking level
  (<name>):` → `Role prompt (<role>):` and commits to `draft.Roles` only on the
  final step; cancelling any sub-step returns to `Template roles (<id>):` with
  nothing added. Selecting a role row or pressing `e` opens `Role <name>:` with
  `Model & provider`, `Thinking level`, `Instructions / prompt`, `Allowed tools`,
  `Context window`, `Max tokens`, `Remove role` (confirmed), and `Back to roles
  list`. Nothing is written until `Save template`.
* **Model & provider and prompt presets in WebUI**: `Model & provider` uses the
  shared atomic picker (`Role model (<name>):`) against the **server's**
  configured `models:` plus `main`: `main (same as default — active session
  model)` first, then catalog models, then `— other model —` (provider picker →
  provider model list or custom model input). `resolveCatalogRoleModel` accepts
  only `main` (from the `main` row, provider cleared to `""`) or a `models[].id`
  from the server's `models:` list and never upserts into `models:`; an unknown model ID flashes an
  error on the server session and leaves the role unchanged. There is no
  separate free-text Provider row. `Role prompt (<role>):` offers `orchestration`
  (preset key `orchestrator`), `reviewer`, and `executor` presets — rendered with
  the actual role name and reusing the built-in role prompt plus reviewer
  checklist / coding-posture sections (preset templates overridable under the
  server host's `<prompts.dir>/orchestrate/`) — plus `Keep current prompt` (when
  non-empty), `Custom prompt…` (`Custom role prompt (<role>):` text input), and
  `(no extra prompt)`. Choosing a preset on a new role with empty `allowed_tools`
  suggests read-only tools for `reviewer`.
* **Saving templates**: A save writes `$GOA_HOME/.goa/config.yaml` (or
  `~/.goa/config.yaml` on the **server host**) only on explicit `Save template`
  confirmation (one validated candidate orchestrator write) and returns to the
  picker preselecting the new template **without** starting a run. Cancel or
  `Escape` on `Template ID:`, `Template roles (<id>):` (initial creation), or
  `Template topology:` aborts creation and writes nothing; `Cancel`/Esc on the
  hub discards draft edits and returns to the opener without saving. Non-`main`
  template roles require `model` (a `models[].id`) and matching `provider`, and
  `fanout`/`pipeline` require at least one role other than `orchestrator`.
* **Default template and `customized` model wizard in WebUI**: opening `/config`
  → `Orchestrator` → `Templates` and picking `Default template` on `Orchestrator
  templates:` opens `Default template:` with sorted effective template IDs,
  `customized`, and `(none)`. Picking an ID or `(none)` writes `default_template`
  once via `setDefaultOrchestratorTemplateByID` (home config on the **server
  host**). Picking `customized` opens a model-customization wizard on base =
  `default_template` when valid in effective templates, else built-in `default`:
  `Customize models (<baseID>):` (per-role rows commit `Role model (<name>):` and
  `Role thinking level (<name>):` together; `same as default for all roles` sets
  every role to `main` with empty provider in the wizard draft; `Review & save…`
  and `Cancel`), then a multiline `Review & save models (<baseID>):` summary with
  `Save as <baseID> user override & set default`, `Save as new template & set
  default`, `Save as new template only`, `Back to bindings`, and `Cancel`. New
  template IDs are validated and must not exist in
  `EffectiveOrchestratorTemplates`. Each save is one `saveOrchestratorTemplateDraft`
  write on the server host; failure stays on Review, success returns back, and a
  higher-precedence project/local override flashes a warning and reopens
  `Default template:`. Cancel/`Escape` reopens `Default template:` without
  touching `m.history`. Customizing models never changes the browser session's
  `active_model` or `active_provider`.
* **Template runs**: non-`main` template roles use their own configured provider,
  model, and thinking level; `model: main` roles resolve to the session's active
  model at run start on a cloned run configuration. Selecting a template never
  changes the session's `active_model` or `active_provider`. On `run_started`,
  provenance and `resolved_config` are persisted under
  `<project>/.goa/orchestrator/<run-id>/events.jsonl`; later template edits or
  deletion do not affect resumed runs.
* **Run view, footer, browser, and Escape in the page**:
  * The main chat streams labelled agent blocks and the footer keeps line 1
    (workdir/git branch left, mode badge right) plus per-role rows (work spinner
    next to busy role label, right-aligned `(provider) model • level` and
    per-provider quota from the server host's provider-quota plugin).
  * Pressing `Escape` in the page sends key `Escape` (`\x1b`) to the server TUI.
    Even when the completion popup is open, `Escape` closes the popup **and**
    stops running models (main turn, orchestration runtime, foreground
    orchestrator), flashing `⏹ orchestration stop requested (Esc)` and reporting
    cancelled runs/agents as `cancelled` (not `crashed`).
  * `/orchestrate:browser` (or `browser` in `Orchestrate manage:`) renders a
    centered, exact-width two-pane box with aligned borders and its `loaded …`
    footer inside the box. Use `↑`/`↓` to select a run; press `q`, `Escape`, or
    `Ctrl+C` to close it.
  * `/orchestrate` non-interactive guard: bare `/orchestrate` in a host without
    picker/input prompts prints usage; `goa server` sessions are interactive and
    provide both prompts.
* **CLI resume**: `goa --orchestrate <run-id>` runs in a separate headless
  process on the server host (it is not a browser command) and only resumes
  existing runs.
* **Read-only servers**: with `--server-read-only`, browser keystrokes are
  refused, so pickers, wizards, and orchestration commands cannot be driven from
  that client.

For full selection rules, config merge semantics, and template validation, see
[ORCHESTRATOR.md](ORCHESTRATOR.md) and
[CONFIGURATION.md](CONFIGURATION.md#orchestrator-and-named-templates).

## 8. Native Chat (Goa Chat)

Native Chat (`ui="chat"`, wire plane `PlaneChat` / `"chat"`) is the default,
clean-room semantic chat surface for `goa server`. A plain `goa server` serves
it; the console planes are chosen at start with `--server-ui blocks`,
`--server-ui cells`, `GOA_SERVER_UI=blocks`, or YAML `server.ui: blocks`.
The surface is a start-time parameter: no query or in-UI control switches it.

```bash
goa server --server-ui chat
goa server --server-ui chat --server-auth token   # non-loopback still requires auth
GOA_SERVER_UI=chat goa server
goa server --server-ui blocks                      # console (blocks) surface instead of chat
```

### 8.1 Enablement and precedence

Resolution runs once, at `goa server` startup:

1. `--server-ui blocks|chat|cells` (explicit flag). Combining `--server-ui chat`
   or `--server-ui blocks` with legacy `--server-cells` is a **startup error**
   (`cannot combine --server-cells with --server-ui ...`): the process refuses
   to start before binding a socket. `--server-cells --server-ui cells` agree.
2. Legacy `--server-cells` alone → `cells` (beats `GOA_SERVER_UI` and YAML
   `server.ui`, preserving existing operator scripts).
3. Config cascade for `server.ui`: embedded default → home
   `~/.goa/config.yaml` → project `.goa/config.yaml` → local
   `.goa/config.local.yaml` → env `GOA_SERVER_UI` (`blocks`, `chat`, or `cells`;
   case-normalized). An invalid `--server-ui` or YAML `server.ui` value fails
   validation — values are never silently coerced.
4. Fallback when unset: `chat`.

Setting `server.ui` via `/config:set server.ui chat` (or `goa config set
server.ui chat`) applies to **future `goa server` starts**. Already-open tabs
and running servers do not switch mid-stream.

**No runtime override.** The surface is fixed for the life of the server:

* `?ui=chat`, `?ui=blocks`, `?ui=cells` on `/s/<id>` are ignored — the page
  follows the start-time surface only. `--server-ui blocks` or `--server-ui
  cells` is how you serve a console surface; there is no per-URL switch and no
  in-UI surface navigation (no header tabs, no composer/modal surface links, no
  Back to Chat link).
* `mode=plain`, `/s/<id>/page`, and `/s/<id>/text` are orthogonal and always
  win (`?mode=plain` serves the plain page).
* `goa server` always runs `commandLoop`. The terminal `renderLoop` is **lazy**
  (`EnsureRenderLoop`): a `chat`-default server does not run `renderLoop`
  until a `blocks`/`cells` surface is served or a `goa attach` (`plane=cells`)
  client connects. Chat-only tabs never cause `CellGrid` renders.

### 8.2 Parity matrix: TUI, `blocks`, `cells`, and `chat`

| Capability | TUI (terminal) | `blocks` console | `cells` console | Native Chat (`chat`) |
|---|---|---|---|---|
| Default shell | Terminal TUI | `data-plane="blocks"` HTML blocks + live cell band | `data-plane="cells"` terminal grid | `data-plane="chat"` semantic shell (`chat.html`) — the `goa server` default |
| Page URL | — | `/s/<id>` on a `--server-ui blocks` server | `/s/<id>` on a `--server-ui cells` server | `/s/<id>` (the `goa server` default) |
| Surface navigation | — | none (surface fixed at start) | none (surface fixed at start) | none: no surface strip, no composer/modal surface links, no new-tab anchors |
| Wire transport | TTY bytes | `/ws` or `/events` `plane=blocks` + `/input` | `/ws` `plane=cells` + `/input` | `/ws?plane=chat` (WS primary) or `/events?plane=chat` (SSE `fetch` stream) + `/chat/*` REST |
| Envelope protocol | Terminal ANSI/CSI | Frame codec (`BlockOp` frames, `seq` resume) | Frame codec (row patches, `seq` resume) | `v=1` JSON `chat.hello`/`hello_ack`/`snapshot`/`events`/`action`/`ack`/`ctrl`/`session.rotated` (`ops[]`, `seq` on `events`/`snapshot` only) |
| Prompt input | TUI editor | Terminal editor cells | Terminal grid cells | `<textarea>` composer (Enter send, Shift+Enter newline), attachment chips |
| Status bar / model line | Footer modeline `(provider) model • level [quota]` + usage stats + context meter | Terminal status bar | Terminal status bar | Single nowrap row `#gchat-status-bar` above the composer: flat `#gchat-model-summary` button whose one child `#gchat-model-line` holds model provider/name/level/quota, `#gchat-usage-line` stats, and inline `#gchat-context-indicator` (`<progress>` meter + `%`) |
| Streaming & Markdown | TUI stream render | Server-rendered blocks | Terminal screen cells | Semantic `ChatItem` stream: DOM-only Markdown (`textContent` fragments), thinking `<details>`, keyed `<li data-item-id>` reconcile |
| Message timestamps | TUI transcript time | — | — | Semantic `<time class="gchat-msg-time">` in user/assistant headers: local `HH:MM`, UTC ISO `datetime`, full local `title`; first-seen provenance, no placeholder for invalid values |
| Reading order | Chronological transcript | Chronological blocks | Terminal cells | Response-first within a turn: featured primary assistant response leads, then ONE merged thinking card (`gchat-turn-activity`), then non-primary tools/assistant items in canonical relative order; optimistic bubbles prune by 1-to-1 multiset match and otherwise sort by `created_at_ms`; canonical `state.items` untouched |
| Reasoning visibility | `/reasoning` on/off | Terminal text | Terminal cells | **Show reasoning** local toggle in the title-bar Settings cog menu (`#gchat-show-reasoning`, `goa.chat.showThinking`) + item-keyed disclosures (`Think…` → `Think`); host-side redaction stays authoritative |
| Code blocks & Copy | TUI rendering | Browser rendering | Terminal text | Language label + Copy + Wrap toggle + collapse on long fences; message Copy button (`navigator.clipboard`) |
| Tool cards | TUI tool blocks | Blocks | Terminal cells | Collapsible `<details>` cards, inline output preview, paged full output (`/chat/items/<id>/output`), inline approve/deny on pending confirms |
| Tools palette | `/tools`, `/tools:<name>:on\|off` | Terminal text | Terminal text | Header **Tools** modal over the shared configurable-tool catalog: search, per-row switch, availability/gate/restart reason, read-only locked, cross-tab `tools.changed` convergence |
| Selectors / prompts / confirms | TUI selectors & prompts | Band overlay in terminal cells | Terminal cells | Native `<dialog>` modals bridged to the session broker; cross-tab `interaction.resolved` once-only; fail-closed on session change |
| `ask_user_question` | TUI clarify modal | Band overlay | Terminal cells | Clarify `<dialog>` radios + free text + digits `1`–`6` select; drafts in `sessionStorage` for non-sensitive only |
| Steering & followups | TUI steering queue | Terminal queue | Terminal queue | Steering and followup strips with Send now / Edit / Remove, busy mode selector (`auto`/`steer`/`queue`), `turn.cancel` restore |
| Slash & `@file` completion | TUI completion | Terminal popup | Terminal popup | Anchored popover using UTF-16 `replace_from`/`replace_to` spans (`/chat/complete`, stale `client_seq` drop, `Ctrl+.` manual trigger) |
| Image upload | `/image` / paste per TUI | `/upload` to terminal | `/upload` to terminal | Magic-byte-sniffed upload to `/chat/attachments` returning opaque D9 `attachment_id`s; image refs never load external URLs |
| Sessions | `/new`, `/session` | `/session` in terminal | `/session` in terminal | Sidebar catalog + read-only preview drawer + New Session / Resume with `expected_session_id` guard and `session.rotated` epoch rotation |
| Themes | TUI palette | Server palette CSS | Server palette CSS | Server palette tokens in `#gchat-theme` (`--gchat-*`) plus a **Theme** select in the title-bar Settings cog menu (`#gchat-theme-select`): System / Light / Dark (`goa.chat.theme`, default **System**) |
| Keyboard model | Goa keymap | Terminal key encoder | Terminal key encoder | Dedicated DOM shortcuts (no `Cmd` chords; `Ctrl`/`Alt` chords only — see [HOTKEYS.md](HOTKEYS.md)) |
| `goa attach` | — | Works (`plane=cells`) | Works (`plane=cells`) | Works unchanged (`plane=cells` via lazy `renderLoop`; `Ctrl+C` / `Ctrl+]` local detach) |

### 8.3 Parity details and non-goals

* **Image upload format and limits:** `POST /chat/attachments` accepts
  `multipart/form-data` part `file` up to **16 MiB** (`MaxUploadBytes`),
  validates `Content-Type` boundary and sniffs magic bytes
  (`internal.SniffImageExt`) **before** creating the file on disk. Non-images
  get `415` (`ErrNotImage` / media-type) and count in
  `attachments_total{result="rejected"}`. Stored references are opaque 32-hex
  `attachment_id` strings with same-origin URLs `/chat/attachments/<id>?s=…`.
  Uploads require a valid `X-Goa-Client-Token` for a live driver connection,
  `!read_only`, and `?s=` equal to the live session.
* **D9 image references:** uploaded images appear on committed user items as
  `attachments[]` (`attachment_id`, `url`, `name`, `mime`, `size_bytes`);
  prompt submission passes only `attachment_ids` (at most 10, combined size
  ≤ 32 MiB). Forged or unreadable IDs fail validation with
  `invalid_attachment`/`attachment_not_found` and never commit a bubble.

### 8.4 Chat controls and reading order

* **No surface navigation.** The surface is chosen at server start
  (`--server-ui` / `server.ui`); the chat shell ships no surface switch — no
  header strip, no composer Console link, no pager/PTY modal surface link, no
  `from=chat` / **← Back to Chat** return link, and no anchor that opens a new
  browser tab for another surface. Only external targets (Markdown links,
  citations) keep their hardened `target="_blank"` +
  `rel="noopener noreferrer"`.
* **Model summary and model picker.** The status-bar model summary button
  (`#gchat-model-summary`, accessible name `Model, effort and usage — open
  model picker`) opens the model picker dialog (`M.openModelPicker`). The
  picker lists **every** model the server is configured with — every
  non-ephemeral `server.models[]` entry, labelled from its `name` (falling back
  to the model id) with its `provider` on `#gchat-picker-list .gchat-picker-item`
  (`data-model`, `data-provider`) — not just the active session model, with a
  search filter (`#gchat-picker-search`) and an effort slider. The catalogue
  rides on every `model.changed` op as `available_models` (`modelChangedOpData`)
  as well as on the `snapshot` and the rotation seed, so the list rebuilds from
  any of them (and live updates while the picker is open); it degrades to the
  single active model only when the server sent no catalogue (`availableModels`
  empty) or the catalogue omits it. Clicking a row **stages** it (`is-active`)
  without sending an action; **✓ confirm** (`.gchat-picker-confirm`) sends
  `model.select {model, provider}` (and `thinking.set` when the staged effort
  changed) and closes the dialog, while **✕ cancel** (`.gchat-picker-cancel`)
  discards the staged pick. Read-only viewers can open the picker but cannot
  stage rows.
* **Single-line model detail with inline usage bar.** `#gchat-model-summary`
  is a flat transparent button (`flex-direction: row`, `flex-wrap: nowrap`,
  `white-space: nowrap`, no card border or background, no `420px` squeeze) with
  exactly one child `#gchat-model-line` (`display: inline-flex`, row nowrap).
  All six parts sit inline inside `#gchat-model-line`:
  `#gchat-model-line-provider`, `#gchat-model-line-name`,
  `#gchat-model-line-level`, `#gchat-model-line-quota`, `#gchat-usage-line`
  (TUI `↑in ↓out tok/s CH:avg▸last TC:n pct%/max c:m-n $cost` figures), and
  `#gchat-context-indicator` (`<progress id="gchat-context-progress"
  class="gchat-context-meter">` + `#gchat-context-text` percentage). No
  `#gchat-context-chat-slot` row floats above `#gchat-scroll`, and neither the
  summary nor the context indicator lives in `#gchat-topbar`. Thinking level
  `off` (or empty) omits the ` • level` suffix like TUI `orchThinkingSuffix`
  (`summaryLevel.hidden = true`, empty text), and re-setting a non-`off` level
  unhides it. `progress.gchat-context-meter` itself is styled (`64px × 6px`,
  `accent-color: var(--gchat-accent)`, themed track/fill via
  `::-webkit-progress-bar`/`::-webkit-progress-value`/`::-moz-progress-bar`)
  and sets `data-tone` on the `<progress>` for TUI `formatContextUsage` tones:
  `normal` (≤70%), `warn` (>70%, `--gchat-warning`), `critical` (>90%,
  `--gchat-error`). When `context_max_tokens` is unknown (`0`), the bar stays
  empty (`value=0`) and the text reads `?` (TUI `formatContextUsage` parity)
  with an unknown-window `aria-label` and token-count tooltip. No inline
  `style` attributes are used anywhere.
* **Busy spinner status line.** Directly above the input box
    (`#gchat-composer`), `#gchat-composer-region` holds a fixed-height
    (`20px` height/min-height, muted mono, `nowrap`) `#gchat-spinner-line`
    immediately after `#gchat-status-bar` (which stays `region.children[0]`)
    and immediately before `#gchat-composer`. It contains
    `#gchat-status-spinner` (the server's exact `spinner.changed` frame while
    `state.spinner.active`, `''` when idle, on a shared clock interval) and
    sibling `#gchat-spinner-text` (`status.command_busy_label` from TUI
    `StatusMsg.Text()` while active/busy, `Stopping…` while stopping, `''`
    when idle). Like TUI `StatusMsg.Render`, the row keeps its reserved height
    when idle so the input box never jumps across turn boundaries. Neither the
    spinner nor an `Idle`/`Busy` status pill lives in `#gchat-sidebar` or
    `#gchat-topbar`.
* **Icon-first header controls.** The title bar controls are inline **SVG
  icons**, never bare text labels: on the left the sidebar toggle
  (`#gchat-sidebar-toggle`, accessible name + tooltip `Toggle sidebar`) and
  brand wordmark; then `#gchat-readonly-badge` (`span`, shown only in read-only
  sessions) and `.gchat-topbar-spacer`; and on the right-aligned
  `.gchat-topbar-group.gchat-topbar-actions` the Tools control
  (`#gchat-tools-btn`, `Configure tools`), Diagnostics
  (`#gchat-diagnostics-btn`, `Open diagnostics`), the Display options menu
  trigger (`#gchat-display-menu-btn`, `Display options`) and the settings cog
  (`#gchat-config-btn`, `Settings`). Each icon button is a native `<button
  type="button">` with an `aria-label`, a matching `title` tooltip and a
  decorative `aria-hidden` icon
  built locally via `createElementNS` — no remote asset, no inline `style` or
  event attribute, so the strict nonce CSP stays unchanged. The enabled tool
  count is a numeric badge (`#gchat-tools-btn .gchat-tool-count`, `aria-hidden`)
  and the tooltip spells it out (`Configure tools — N enabled`); the accessible
  name never changes with the count. `#gchat-topbar` never contains a `<select>`.
* **Settings cog menu and sessions-only sidebar.** `#gchat-config-btn` carries
  `aria-haspopup="true"`, `aria-expanded` (`false` when closed) and
  `aria-controls="gchat-config-menu"`. The menu `#gchat-config-menu` is a sibling
  outside `#gchat-topbar` (appended to `.gchat-main`, positioned by CSS class
  `position: absolute` below the title bar's right edge; never inline `style`),
  toggled by cog click via `hidden` and `aria-expanded`. Escape closes it and
  returns focus to the cog (never cancelling an active turn), outside
  `pointerdown` closes it without stealing focus from the clicked target, and
  pointerdown inside the menu leaves it open; global keydown/pointerdown
  listeners are bound once in `init` and never multiply across re-renders. Menu
  contents: (1) `#gchat-config-open-cmd` (`/config` label + `Configuration`
  hint), which closes the menu once and calls
  `sendAction("command.run", { command: "/config", args: "" }, null)` directly
  (never `submitSlashCommand`/`submitComposer`, so composer draft text and
  prompt history are untouched) — the server runs `/config` with no subcommand
  and opens its broker `selector` Settings dialog rendered by `chat-modal.js`;
  (2) the `Show reasoning` `<label for="gchat-show-reasoning" class="gchat-toggle">`
  wrapping `#gchat-show-reasoning` (`type="checkbox"`, `aria-label="Show
  reasoning"`); (3) `Theme` label + `#gchat-theme-select` (`aria-label="Theme"`,
  options `system`/`light`/`dark` labelled `System`/`Light`/`Dark`, its own
  `.hidden` always `false`). `#gchat-sidebar` is sessions-only (session header
  actions, sessions details, branches panel — no `.gchat-sidebar-controls-section`
  and no spinner/theme/reasoning/tools/diagnostics controls). Non-quota plugin
  segments (`#gchat-plugin-segments`) render inline inside `#gchat-status-bar`
  (quota segments stay in `#gchat-model-line-quota` inside the model summary).
* **Display options collapse menu.** `#gchat-display-menu-btn` lives in the
  right-hand `.gchat-topbar-actions` icon group with `aria-haspopup="true"`,
  `aria-expanded` and `aria-controls="gchat-display-menu"`. The dropdown
  `#gchat-display-menu` mounts under `.gchat-main` outside `#gchat-topbar`
  (because it contains `<select>` controls), toggles on trigger click, and
  closes on Escape (restoring focus to the trigger, never cancelling a turn),
  on outside `pointerdown`, or when the settings cog is opened. Contents:
  an All cards row with the existing `#gchat-disclosure-toggle` icon button
  (same `expand`/`collapse` SVG icon, `Expand all cards and disclosures` /
  `Collapse all cards and disclosures` accessible name and
  `setDisclosuresExpanded` toggle behavior), explicit **Expand all** and
  **Collapse all** buttons, `#gchat-tool-state-select` and
  `#gchat-thinking-state-select` (each with options `Expanded` / `Collapsed`,
  values `expanded` / `collapsed`). Selecting a scope calls
  `setDisclosureScopeOpen("all" | "tool" | "thinking", open)`: it updates
  matching `disclosureState` entries (`<id>:tool` vs `<id>:reasoning` and
  `<id>:activity`) and flips existing `details.gchat-tool` /
  `details.gchat-thinking` `open` flags in place without rebuilding stream
  `<li>` nodes, and stores a per-scope default (`toolDefaultOpen` /
  `thinkingDefaultOpen`) for future items. Explicit per-card overrides win for
  already-known items; an explicit scope default suppresses streaming-settle
  auto-collapse for that scope. Manual `<summary>` clicks and `toggle` events
  update `disclosureState` and sync both select values (`expanded` when all
  matching cards are open, `collapsed` when all are closed, scope default when
  mixed).
* **Collapsed disclosure previews and streaming ticker.** Both tool and
  thinking `<summary>` rows carry a `.gchat-preview` span (the thinking title
  label lives in `.gchat-thinking-label` alongside `Think` / `Think…`). Pure CSS
  hides `.gchat-preview` when `details[open]` (`details[open] > summary
  .gchat-preview { display: none; }`) and hides the legacy
  `.gchat-tool-summary-text` while a tool card is collapsed (kept in DOM for
  compatibility, so collapsed titles never print duplicate text).
  `G.ui.toolPreviewText(tool)` renders the command beginning (~72 chars with
  `…`, whitespace-collapsed and `cleanPlain`-stripped) for bash/shell/terminal
  (name match or `args.command`), file path plus `+adds/-dels` from `tool.diff`
  (`kind` `add`/`del`) or content byte-size fallback for edit/write
  (`path`/`file_path`/`file`/`filename`), and `toolCallDetail`/`tool.summary` for
  other tools. `G.ui.thinkingPreviewText(item)` renders ~80 chars of the
  collapsed thinking beginning. When Show reasoning is off, thinking previews
  stay inside the `hidden` `<details>` and never run the ticker. While a
  disclosure is both collapsed and streaming (thinking `item.streaming`, tool
  `status` `running` or `pending`), a single shared ticker on `G._clock.setTimeout`
  (~350 ms) slides a 56-char window through the latest content, updating only
  `.gchat-preview.textContent` (never `details.open`). Its lifecycle is keyed by
  the sorted active disclosure-key signature, so ordinary renders do not reset
  or multiply timers, and the timer is `clearTimeout`-cleared as soon as no
  collapsed streaming item remains (expanded, settled or hidden).
* **Sidebar session rows.** A row's label is the session's conversation
  preview (a trimmed, whitespace-collapsed `first_message`, cut at 80 chars),
  falling back to the session file stem only when the session has no preview
  text. Hovering shows a multi-line tooltip with the session name, a longer
  preview (400 chars), the date (`Date: YYYY-MM-DD HH:MM:SS`), `Events: N ·
  Tokens: M` and `Models: a, b` — the model list rides on `SessionEntryMeta`
  (`models[]`), folded out of the session stream's `model_selected` markers in
  first-use order. The sidebar filter matches name, preview and models alike.
* **Tools palette.** A **Tools** button in the header (accessible name
  `Configure tools`, numeric badge `N` of enabled tools) opens a native modal titled **Tools**
  over the shared configurable-tool catalog — the same list `/tools` and
  `/config → Tools` read (`tools.ConfigurableTools`), so always-on tools such as
  `bash` are not listed. Each row shows the humanized label (plus the raw name
  when it differs), the short description, an enabled switch
  (`role="switch"`, `aria-checked`), effective availability, and any gate or
  restart-required reason. The focused `Filter tools` input filters
  case-insensitively over name and description, with a live `N tools` /
  `K of N tools` count and a `No tools match` row; filtering never sends an
  action.
* **Tool mutation is authoritative.** Flipping a switch sends
  `tool.set {name, enabled}` and marks only that row `aria-busy` until the next
  authoritative `tools.changed` — no optimistic success. The server validates
  the name against the canonical catalog, applies the toggle on `commandLoop`,
  and republishes the complete catalog, so every tab (and the TUI `/tools` path)
  converges. Enabled-but-gated tools report the real gate reason. Read-only
  viewers can open and filter the palette; their switches are `disabled` with
  the standard read-only reason. Palette rows update in place on `tool.set` acks
  and `tools.changed` without rebuilding stream, session list or palette rows
  (see modal-only rendering below).
* **Modal-only rendering and in-place selector updates.** Modal-scoped updates —
  envelopes containing only `interaction.requested`, `interaction.updated`,
  `interaction.resolved`, `ui.modal` or `tools.changed` ops (with no non-modal
  state/intent effects; mixed batches keep full `requestRender()`), plus
  `interaction.respond` acks, handled `tool.set` acks, queuing
  `interaction.respond`/`tool.set` actions, minimizing to dock and closing a
  dialog — call `G.ui.renderModals(ctx)` via `requestModalRender()` instead of
  full `G.ui.render` (`reconcileStream`, `stickToBottom`, session/topbar or
  composer rebuilds). On `interaction.resolved` draft restoration only
  `#gchat-input` and composer metrics update. Palette `li.gchat-tool-row` rows
  and selector `.gchat-option-row` rows are reconciled in place: tool rows are
  keyed by tool name (membership-only insert/remove; switches/labels/disabled/
  `aria-checked`/`aria-busy` update on existing nodes; filtered-out slot nodes
  are detached and reused), and selector option rows are reused keyed by
  `data-option-value` (disambiguating duplicate values by occurrence) with
  labels, descriptions, `disabled` and `data-checked` updated on existing
  buttons. Both preserve list `scrollTop` and `document.activeElement`
  (including filter input focus and text caret); removing a focused row's
  option moves focus to a sensible in-dialog control rather than `body`.
  Selector ArrowUp/ArrowDown highlight moves use a highlight-only update that
  toggles `is-active`, `aria-selected` and `aria-activedescendant` and calls
  `scrollIntoView({block: "nearest"})` on the active row without rebuilding rows.
  `updateSelectorInPlace` also syncs `.gchat-modal-title`, option-count meta and
  the selector hint/description (`description`/`hint`/`body` on the interaction)
  and Add/Done toolbar buttons on page changes. Non-modal batches (e.g. tool-toggle
  stream notices carrying `message.upsert`/`status.changed`) still run full
  `requestRender()`.
* **Message timestamps.** User and assistant headers carry a semantic
  `<time class="gchat-msg-time">` showing local `HH:MM`, a UTC ISO `datetime`,
  and a full local `title` with seconds. The value is the server's
  first-observed/created millisecond stamp (`created_at_ms`), captured once for
  an optimistic bubble and reused across retries and streaming appends — never
  completion time and never the browser clock. Missing, zero, negative or
  non-finite values render no `<time>` element at all (no `Invalid Date`,
  `NaN`, or 1970 fallback). Legacy restored messages have no persisted original
  timestamp, so theirs is the first-seen approximation. Tool cards and thinking
  rows carry no timestamp.
* **Response-first turn presentation.** Within a turn group that has an
  assistant response, the featured primary response is the lead card
  (`activity: false`), followed by the single merged thinking card (when the
  turn has non-blank thinking segments), then the remaining non-thinking
  group entries (tools, earlier non-primary assistant bubbles) as
  `gchat-turn-activity` in their canonical relative order — earlier assistant
  bubbles are never relocated below newer tools or thinking cards. The lead
  is the latest assistant item in the turn with non-whitespace markdown (or
  the streaming assistant item while it is still empty). Grouping is
  presentation-only: canonical `state.items`, provider history, pagination and
  Copy-Markdown content are unchanged, `data-item-id` nodes are reused across
  deltas, and a late response moves into the lead position at most once per
  turn. Entries with an empty `turn_id` (legacy data) stay in canonical order
  (with adjacent standalone thinking items coalesced into one card), and
  turns are never merged across user boundaries.
* **Thinking segment coalescing.** `presentationItems` merges all
  `kind: "thinking"` items in a contiguous turn group into ONE view record:
  `id` = first non-blank thinking segment's item id (keeps `data-item-id` and
  `<id>:activity` `data-disclosure-key` live in `pruneDisclosures`),
  `thinking` = non-blank trimmed segment texts joined by `"\n\n"`,
  `streaming` = true iff any member has `streaming === true`, `turn_id` = group
  turn id, emitted with `activity: true` at the front of the activity stack
  (before non-thinking activity items). Adjacent standalone (`turn_id === ""`)
  thinking items coalesce the same way with `activity: false`. When all
  segments are blank the merged thinking record is omitted (no empty
  `<details>`). Canonical `state.items` is never spliced or mutated. Assistant
  `item.thinking` reasoning disclosures (`<id>:reasoning`) are unchanged — one
  per assistant message carrying its own reasoning field. A disclosure that
  transitions from settled to streaming under the same key re-opens for
  streaming (and collapses on settle) unless a global expand/collapse-all or
  thinking/tool scope default is active.
* **Optimistic prompt convergence and placement.** Optimistic prompt bubbles
  carry `created_at_ms` from `G._clock.now()` at send time (preserved across
  retry). Reconciliation on snapshot, `message.upsert`, and `history.reset`
  prunes 1-to-1 as a multiset: first by `client_request_id`, then remaining
  optimistic prompts by trimmed text against unconsumed canonical `user`
  items whose `created_at_ms` is unknown or not older than the optimistic
  send minus 15s clock skew (>= `created_at_ms - 15000`); each canonical item
  is consumed at most once per pass so identical prompts never cross-cancel.
  `delivered_as` values other than `new_turn` (`steer`, `followup_queued`)
  also prune immediately because the steering/follow-up strips take over.
  Still-pending or failed optimistic items are placed by `created_at_ms`
  among the canonical view records (stable tiebreak after canonical items at
  the same timestamp; records with unknown timestamp inherit the preceding
  known timestamp), never pinned after newer assistant or tool output. Keyed
  `opt_<crid>` `<li>` nodes are moved via `insertBefore` rather than recreated.
* **Reasoning visibility.** The **Show reasoning** checkbox in the title-bar **Settings** cog menu (`#gchat-show-reasoning` in `#gchat-config-menu`) controls only
  the *local* visibility of `thinking` content the host already sent. It is a
  display preference (`localStorage` `goa.chat.showThinking`, `"1"`/`"0"`,
  default shown) and is separate from the **Thinking level** select, which
  mutates the model setting through `thinking.set`. While reasoning streams, the
  disclosure is open with summary label `Think…`; once settled the label
  reads `Think`
  and collapses. Disclosure state is keyed by item id (`data-disclosure-key`),
  so cards stay independent across prepends, reorders and streaming, and
  turning Show reasoning off and on restores each card's prior state. Off sets
  `hidden` on the region (no focusable descendants; no text is deleted from
  state or Copy) and no empty `<details>` is created when no reasoning was
  supplied — host-side transparency remains authoritative. The `Think` / `Think…`
  label lives in `.gchat-thinking-label` and the collapsed preview in
  `.gchat-preview` (hidden via CSS whenever `details[open]`).

### 8.5 Multi-project supervisor (`--server-projects-root`)

Native Chat works through `goa server --server-projects-root <root>`:

* Passing `--server-ui chat` (or `--server-read-only`) on the supervisor forwards
  those flags to every child `goa server` (`supervisorServerArgs`). Per-project
  `.goa/config.yaml` `server.ui` applies when the supervisor flag is not set.
* Children listen on private Unix sockets inside a `0700` directory with their
  own random per-child bearer token. Supervisor `Proxy` rewrites `Host` to
  `goa-child`, sets `X-Forwarded-Host` to the supervisor host, and overwrites
  `Authorization` with the child's token (client tokens never reach children
  as credentials).
* Browser login uses the same token exchange as single-project servers
  (`POST /login` sets `goa_auth` cookie, `HttpOnly`, `SameSite=Strict`, 303
  redirect). Opening a project is `POST /connect` (JSON `{"path":"…"}` for API
  clients, form post for the index page); paths must resolve inside
  `--server-projects-root` (anything outside returns `400`).
* The supervisor serves the five static chat assets directly from its shared
  allowlist: `/assets/chat.css`, `/assets/chat-md.js`,
  `/assets/chat-modal.js`, `/assets/chat-ui.js`, `/assets/chat.js`.
  `/assets/chat.html` returns `404` — the chat shell is only rendered from the
  template.
* Routing by session id: `/s/<id>`, `/ws?s=<id>`, `/events?s=<id>`, and
  `/chat/*?s=<id>` all proxy to the child that owns `<id>` (or its retired id
  after rotation). Include `?s=<id>` on REST calls in multi-project mode.
  Proxied HTML carries **exactly one** `Content-Security-Policy` header with
  the child's nonce (`handleProxy` drops the supervisor's CSP before
  reverse-proxying; `ModifyResponse` only adds a fallback CSP if the child
  omitted one).
* **Idle reaping protects attached chat tabs:** the supervisor reaper runs every
  30 s and stops children idle longer than `--server-session-idle` (default
  30m). Before reaping a candidate, `reapIfIdle` refreshes child `/healthz`
  and skips any child reporting attached clients (`Clients() > 0`), so a tab
  sitting idle on WebSocket/SSE without issuing HTTP requests is **not** killed.

### 8.6 Theming, storage whitelist, and `client_token` hygiene

* **Theme:** server palette tokens are rendered inline into
  `<style id="gchat-theme" nonce="…">` at page render and never rewritten at
  runtime. The page's own `html[data-theme="dark"]` / `html[data-theme="light"]`
  palettes win over that `:root` block, so a theme change never depends on a
  round trip to the server. Preference is `system` (default), `light`, or
  `dark`; `Alt+D` toggles explicit `light`/`dark`.
* **Theme control:** a **Theme** select in the title-bar **Settings** cog menu (`#gchat-theme-select` in `#gchat-config-menu`, outside `#gchat-topbar`; accessible name `Theme`)
  offers exactly **System**, **Light**, **Dark** (values `system`, `light`,
  `dark`), persisted to `goa.chat.theme`. *System* — the default when nothing is
  stored — tracks the OS preference through `prefers-color-scheme` and a single
  `matchMedia` listener that exists only while selected; *Light* and *Dark* are
  fixed local overrides. A stored `server` value (the retired preference) or
  any unrecognised value migrates to `system`, both in `goa.chat.theme` and in
  the reloaded page's `data-theme-pref`. Server `theme.changed` payloads are
  still carried in the protocol and client state but never override the local
  preference. The select reflects the effective preference after bootstrap and
  after external changes, and stays operable in read-only mode and at narrow
  widths.
* **Strict browser storage whitelist** (wrapped in `try/catch` fallback for
  blocked storage): only these keys are ever written:
  * `localStorage`: `goa.chat.theme`, `goa.chat.sidebarCollapsed`, `goa.chat.compact`,
    `goa.chat.showThinking` (the local **Show reasoning** preference, `"1"`/`"0"`,
    default `"1"`).
  * `sessionStorage`: `goa.chat.clientId`, `goa.chat.dismissedModals`, and
    `goa.chat.draft.<request_id>` (non-sensitive prompt drafts only, bounded
    to 16 entries × 16 KiB; all `goa.chat.draft.*` keys are cleared on
    `session.rotated`).
* **Never persisted or placed in DOM/URL:** `client_token` and `sensitive`
  prompt values (`type="password"`, `data-sensitive="true"`, never drafted).
  `client_token` is 64 lowercase hex chars minted by the server, returned only
  in that connection's `chat.hello_ack`, kept only in JS memory
  (`state.clientToken`), and sent only in the `X-Goa-Client-Token` HTTP header
  (never a query param, cookie, or localStorage/sessionStorage value).
* **`client_token` lifecycle:** rotates on every new WS or SSE transport
  connection's `hello_ack` (an old connection's token stops resolving once
  that connection is gone); **survives `session.rotated`** on the same
  transport connection (`c.token` is scoped to the connection, not the epoch).
  A reconnecting WS tab automatically adopts the fresh token from its new
  `hello_ack`.

### 8.7 Native Chat keyboard shortcuts

Native Chat implements its own DOM shortcuts and never binds `Cmd`/`metaKey`
chords, `Ctrl+W/Q/R/L/T`, `F5`, or `Ctrl+Shift+P` (browser-owned chords stay
with the browser). Full table in [HOTKEYS.md](HOTKEYS.md#native-chat-keys-ui-chat-or-serverui-chat):

| Key | Where | Action |
|---|---|---|
| `Enter` / `Shift+Enter` | Composer | Send / newline |
| `Ctrl+Enter` | Prompt modal | Submit modal prompt |
| `Escape` | Modal / popup / composer | Close modal per `allowCancel` / close completion popup / cancel running turn when composer focused and busy |
| `ArrowUp` / `ArrowDown` | Completion popup | Move highlight (wraps) |
| `Tab` (popup open) | Completion popup | Accept highlighted completion (never trapped when popup closed) |
| `/` | Page (not editing text) | Focus composer, insert `/`, open slash completion |
| `?` | Page (not editing text) | Open keyboard-shortcuts help dialog |
| `Ctrl+.` (or `Ctrl+Space`) | Composer | Trigger manual completion immediately |
| `Alt+K` | Page | Open command palette (`Run command…`) |
| `Ctrl+\` | Page | Toggle sidebar collapsed |
| `Ctrl+Shift+O` | Page | New session (confirm dialog if busy) |
| `Alt+C` / `Alt+Shift+C` | Page | Copy last assistant message / last code block |
| `Alt+D` | Page | Toggle explicit dark / light theme (same `goa.chat.theme` the Theme select edits) |
| `Alt+ArrowUp` / `Alt+ArrowDown` | Composer | Recall older / newer prompt history |
| `1`–`6` | Selector / clarify modal (filter not focused) | Select numbered option (`+`/`-` toolbar accelerators where supported) |

### 8.8 Security, limits, and transport behaviour

* **Strict Origin on WS, SSE, and `/chat/*`:** requests with a mismatched
  `Origin`, `Origin: null`, multiple `Origin` headers, comma-joined origins,
  malformed origin URLs, or `Sec-Fetch-Site: cross-site` are refused with HTTP
  `403` **before** WebSocket upgrade or handler dispatch. Two layers apply:
  the outer `Guard` refuses unsafe cross-origin / `null` origins with its plain
  `403 cross-origin request refused` response, and `chat.Server`'s own
  `StrictOrigin` returns JSON `403 origin_rejected` (including on `GET /chat/*`
  and for `Sec-Fetch-Site: cross-site` or duplicate `Origin` headers). Clients
  handle `403` with or without a JSON body (`Forbidden (check origin/auth)`).
  Missing `Origin` (non-browser CLI) is allowed on `none` auth loopback; auth
  still applies.
  Every response strips `Access-Control-Allow-*` headers.
* **CSP and XSS posture:** every response carries exactly one
  `Content-Security-Policy` header:
  `default-src 'none'; script-src 'self' 'nonce-…'; style-src 'self' 'nonce-…'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; object-src 'none'`
  (no `unsafe-inline`, no `unsafe-eval`). Inline `<script nonce>` and
  `<style nonce>` match the header; external scripts load only from `'self'`.
  Markdown is built with DOM APIs and `textContent` only (no `innerHTML`);
  links reject `javascript:`, `data:`, userinfo (`user:pass@`), and
  protocol-relative `//` URLs; image Markdown renders as a non-loading
  `.gchat-image-ref` text chip, never a remote `<img>`.
* **DOM safety and CSP regression gates:** static templates and scripts carry no
  inline event handlers or `style=` attributes, no `innerHTML`/`eval`-like
  sinks, and every `target="_blank"` link carries both `noopener` and
  `noreferrer`. A Go test pins the exact CSP header shape, the hardening headers
  and the nonce agreement on the chat URL and every touched legacy URL. Hostile
  tool name/description/gate text, invalid timestamps, crafted item and turn
  ids, and hostile Markdown/thinking render as literal text (no element
  creation, no script execution, no network request), and the headless e2e
  suite asserts zero CSP reports, zero console errors and loopback-only traffic
  while changing theme, filtering and toggling tools, streaming and expanding
  reasoning, reordering a turn, and opening terminal tabs.
* **Read-only and Hub caps:**
  * `effectiveReadOnly()` is true when `serverReadOnly` (`--server-read-only` or
    session read-only status), connection `read_only` (`hello_ack`/`connReadOnly`),
    or `role !== "driver"` (`viewer`). Client `sendAction` refuses mutating kinds
    locally, composer is disabled with banner reason (`"Server is read-only"` or
    `"Viewer mode — a driver tab is controlling this session"`), and the server
    independently rejects tampered requests with `read_only`.
  * Hub driver cap (`--server-max-clients`, built-in default **8**) spans all
    planes (`blocks`, `cells`, `chat` drivers count together). Extra attachments
    become `viewer` until total Hub attachments reaches **2 × maxDrivers**
    (**16** by default). Beyond that, chat WS/SSE upgrades are refused
    pre-upgrade with HTTP `503`, `Retry-After: 5`, and JSON code
    `viewer_limit_reached`.
* **WS resume, delta vs snapshot catch-up, and session rotation:**
  * Reconnecting WS sends `chat.hello {client_id, since, epoch, force_snapshot}`.
    If `epoch` matches current epoch and `since` is inside the bounded event log
    (2048 entries / 32 MiB), the server replies `hello_ack{resumed:true}` plus
    contiguous `chat.events` deltas — **no full snapshot**.
  * Cross-epoch reconnect (a tab on a pre-rotation session id within the 8
    retired-id window, or mismatched epoch) receives
    `hello_ack{resumed:false}` with the new `session_id`, `epoch`, and fresh
    `client_token`, followed immediately by an authoritative `chat.snapshot`.
    Retired session ids pass `KnownSession` so a tab that missed
    `session.rotated` heals instead of 404ing forever.
  * Explicit resync: `chat.resync` on WS pushes catch-up on that socket with no
    `chat.ack`; on HTTP (`POST /chat/actions` with `t:"chat.resync"`) it requires
    an **SSE** connection's `client_token` (a WS token gets `400 invalid_action`),
    returns `202 chat.ack{ok:true, result:{accepted:true}}`, and pushes the
    snapshot/delta on that SSE stream.
  * Client gap buffering holds out-of-order `chat.events` (up to 64) and sends a
    throttled `chat.resync` (`force_snapshot` after repeated retries); a gap
    that never heals triggers a full page reload.
* **Session preview / new / load:** `POST /chat/session-preview {name, limit:50}`
  is a pure read (basename-validated, uniform `404 session_not_found` on bad
  names) and never switches the live session until the user confirms
  `session.load`. `session.new` and `session.load` require `confirm:true` and
  `expected_session_id` matching the live session (`409 stale_session`
  otherwise, with `current_session_id` in `result`). `session.rotated` clears
  session drafts, resets items/`lastSeq`, keeps the connection's
  `client_token`, and updates URL `pathname` to `/s/<new_session_id>` via
  `history.replaceState` (dropping any `mode=`/`ui=` query).
* **Slow consumer isolation:** each connection has a bounded data queue `q`
  (8 MiB / 512 items — overflow collapses pending deltas to a snapshot marker
  rebuilt as one consistent snapshot) and a separate control queue `ctrlQ`
  (**64 items / 1 MiB**). A socket whose writer is blocked (`writeTimeout` 10 s)
  and whose `ctrlQ` overflows is detached with reason `slow_client`
  (incrementing `slow_clients_dropped_total` and
  `disconnects_total{reason="slow_client"}`), without affecting fast WS or SSE
  tabs.
* **Rate limits and payload caps:**
  * WS: max frame `1 MiB` (`MaxFrameBytes`, close `1009 payload_too_large`);
    `chat.hello` deadline 5 s (timeout close `1008`); global inbound token
    bucket burst 120 refill 60/s; per-connection `actionSem` 32 and global
    `wsWorkers` 64 (overflow returns `chat.ack` `rate_limited` with
    `retry_after_ms: 250`); malformed-frame budget 10 per 10 s window → close
    `1008 protocol_violation`. `ping` runs inline on the read loop and skips
    `actionSem` and per-kind buckets.
  * Per-kind action buckets (burst / refill per second, keyed by `clientID`):
    `prompt.submit` 10/2, `command.run` 10/5, `interaction.respond` 20/10,
    `model.select`/`thinking.set`/`mode.set` 10/2,
    `steering.*`/`followup.*`/`turn.cancel`/`orchestration.cancel`/`plugin.hotkey`
    20/10, `session.new`/`session.load` 3/0.5, `session.delete` 5/1.
  * HTTP: global bucket burst 240 refill 120/s; `MaxChatActionBytes` 1 MiB with
    trailing-data rejection; `Content-Type: application/json` required (`415`
    otherwise); pre-envelope failures return REST JSON `{"error":{"code":…}}`
    with HTTP status (`400 invalid_action_id`, `400 bad_message`,
    `400 unsupported_version`, `403 origin_rejected`, `429 rate_limited` +
    `Retry-After`); once `chat.action` envelope and `id` are valid, `/chat/actions`
    returns a **`chat.ack` envelope body** with HTTP status mapped from `code`
    (`200` on `ok:true`, `401` `client_token_required`/`client_token_invalid`,
    `403` `read_only`, `409` `stale_session`, `429` `rate_limited`). `ping` over
    HTTP needs no token; all mutating kinds require `X-Goa-Client-Token` and
    live `?s=`. Read-only `GET` routes (`/output`, `/chat/history`,
    `/file-preview`, `/chat/metrics`, `/chat/session-preview`) allow viewers.
  * Prompt text cap: **256 KiB** (`MaxPromptTextBytes`); interaction response
    text cap **64 KiB**; `chat.hello`/`chat.action` over HTTP `?s=` must equal
    live session on mutating kinds.

### 8.9 `/chat/*` REST routes

All routes reject non-`/chat/` paths, `//`, and `.`/`..` segments without
301/405 redirects (explicit route table). `?s=` routes to the target session
on multi-project supervisors.

| Method & path | Token required | Purpose |
|---|---|---|
| `POST /chat/actions` | `X-Goa-Client-Token` for non-`ping` actions and SSE `chat.resync` | Dispatch `chat.action` (`chat.ack` response) or `chat.resync` (`202` + SSE push) |
| `POST /chat/attachments` | Yes (`X-Goa-Client-Token`) | Multipart image upload (`file` part) → `AttachmentRef` |
| `GET /chat/attachments/<id>` | No (session-scoped URL) | Fetch stored uploaded image by opaque ID |
| `POST /chat/complete` | No (viewers allowed) | Slash / `@file` completion (`text`, `cursor_utf16`, `client_seq`) |
| `POST /chat/history` | No (viewers allowed) | Older history pages before `oldest_cursor` |
| `GET /chat/items/<id>/output` | No (viewers allowed) | Page large tool output (`offset`, `limit` default 64 KiB, max 256 KiB, UTF-8-safe boundaries) |
| `GET /chat/file-preview` | No (viewers allowed) | Bounded workspace file preview (containment-checked) |
| `POST /chat/session-preview` | No (viewers allowed) | Read-only transcript preview of saved session `{name, limit}` |
| `GET /chat/pager/<id>` | No (viewers allowed) | Page cached pager modal text |
| `GET /chat/metrics` | No (`Authorization` or `goa_auth` cookie required when server auth enabled) | Prometheus text exposition of `goa_webui_chat_*` metrics |

### 8.10 Large tool output paging

Tool `ChatItem`s carry `tool.output` (inline preview), `tool.output_truncated`
(bool), and `tool.output_total_bytes`. When output is truncated the card shows
an inline preview plus a **Load full output** button that pages
`GET /chat/items/<id>/output?offset=…&limit=…` until the full byte total is
loaded (deduplicated per item ID), then renders the complete output in
`textContent` and hides the button. Automated or API clients can page with any
`limit` in `1…262144` — responses carry `next_offset`, `total_bytes`, and
UTF-8-safe chunk boundaries (never splits a multi-byte rune).

### 8.11 Metrics and operator runbook

`GET /chat/metrics` exposes 14 families under prefix `goa_webui_chat_` in
Prometheus text format (`Content-Type: text/plain; version=0.0.4`,
`Cache-Control: no-store`), sorted alphabetically with `# HELP` and `# TYPE`:

* **Gauges:** `active_connections` (registered live chat WS/SSE connections),
  `active_drivers` (live driver connections), `pending_interactions` (open
  broker requests).
* **Traffic & lifecycle counters:**
  `connections_total{outcome="driver|viewer|refused"}`,
  `disconnects_total{reason=…}` (15 normalized reasons incl. `transport_closed`,
  `slow_client`, `payload_too_large`, `protocol_violation`, `session_ended`,
  `read_timeout`, `viewer_limit_reached`),
  `snapshots_total{reason="initial|queue_overflow|resync|session_rotated"}`,
  `attachments_total{result="ok|rejected"}`.
* **Health / backpressure counters:** `slow_clients_dropped_total`,
  `inbound_rate_limited_total{transport="ws|http"}`,
  `resync_requests_total{result="accepted|throttled"}`, `bad_frames_total`,
  `projector_fallback_items_total`.
* **Action latency & outcomes:** `actions_total{kind,result="ok|error"}` and
  `action_duration_seconds{kind}` histogram (buckets 1 ms to 10 s). `chat.resync`
  and pre-`Execute` semaphore rejections are not counted in `actions_total`.

Runbook quick checks:

* **"Browser shows Viewer mode / Server is read-only"** — check banner text:
  `Server is read-only` means server or session read-only policy;
  `Viewer mode` means more than 8 driver attachments are connected. Close an
  idle driver tab or check `active_connections` vs `active_drivers` on
  `/chat/metrics` (remember `blocks`/`cells`/`attach` clients also occupy Hub
  driver slots). The **Reconnect stream** button or a page reload re-attaches.
* **Rising `slow_clients_dropped_total` or `disconnects_total{reason="slow_client"}`**
  — one or more clients stopped reading fast enough to fill `ctrlQ` (64 items)
  while the socket writer stalled. Fast tabs are intentionally unaffected;
  investigate the slow client's network or a backgrounded throttled tab.
* **Rising `snapshots_total{reason="queue_overflow"}`** — clients' data queues
  exceeded 8 MiB / 512 items between reads and are recovering via compacted
  snapshots (expected on very bursty turns on slow links).
* **Rising `resync_requests_total{result="throttled"}` or `inbound_rate_limited_total`**
  — a client or script is hammering resyncs or actions past token-bucket
  limits; back off on `Retry-After` / `retry_after_ms`.
* **`403 origin_rejected` from curl/scripts** — do not send a spoofed
  `Origin` header, or set `Origin: http://<host:port>` matching the server's
  `Host` (and never `Sec-Fetch-Site: cross-site`).
* **401 on HTTP actions from SSE tabs** — every new transport connection gets a
  fresh `client_token` in `hello_ack`; use the current connection's token in
  `X-Goa-Client-Token`, not a token from a previous connection.

### 8.12 Clean-room provenance (nominative reference notes)

Native Chat was written from scratch in Go (`internal/webui/chat/`,
`internal/app/chat_*.go`) and framework-free ES2018 JavaScript
(`internal/webui/assets/chat.html`, `chat.css`, `chat-md.js`, `chat-modal.js`,
`chat-ui.js`, `chat.js`). No Open WebUI source, Svelte components, Tailwind
classes, TipTap/ProseMirror editor, `marked`, `dompurify`, `socket.io`,
`focus-trap`, i18n catalogs, or font binaries are included or copied. The UX
interaction model was studied against a checkout of Open WebUI (revision
`8f8ff29b4c6e869049ccc915b2d73ab5ff3f03d4`, itself carrying local extensions
such as `machines`, `teams`, `tabs` that Goa does not adopt). Nominative
references to that checkout (paths relative to its repository root; Open WebUI
is a project of its respective owners and is referenced nominatively only to
describe UX inspiration):

| Open WebUI path (reference only) | Pattern studied | What Goa Native Chat adopts | What Goa rejects or changes |
|---|---|---|---|
| `src/lib/components/chat/Chat.svelte` | Central conversation container, stream lifecycle, interaction resolution | Single state tree, explicit event reducer, single outbox, once-only cancel/resolve flow | A ~7,500-line monolith; Goa splits `chat.js` (reducer/transport), `chat-ui.js` (shell), `chat-modal.js` (modals), `chat-md.js` (Markdown) |
| `src/lib/components/layout/Sidebar.svelte`, `Sidebar/ChatItem.svelte` | Left rail with search, sections, session rows, collapse/drawer | Collapsible ~272px rail, narrow-viewport drawer + backdrop, session list + preview drawer | Folders, pinned models/chats, workspace nav, swipe gesture handling |
| `src/lib/components/chat/MessageInput.svelte`, `src/lib/components/common/MessageComposerShell.svelte`, `src/lib/components/chat/MessageInput/CommandSuggestionList.svelte` | Sticky rounded composer, queued item rows, anchored `/` and `@` suggestion popover | Auto-growing plain `<textarea>`, steering/followup strips, completion popup with UTF-16 server spans | TipTap/ProseMirror rich-text editor (plain `<textarea>` keeps exact UTF-16 offsets and native undo/IME), voice recording overlay |
| `src/lib/components/chat/AskUserCard.svelte`, `ElicitationDialog.svelte`, `src/lib/components/common/Modal.svelte`, `ConfirmDialog.svelte`, `InputModal.svelte` | Step/option cards, confirm/input modals, focus return, backdrop guard | Native `<dialog>` `showModal()` modals with focus trap/return, `aria-label` from title, once-only broker resolution across tabs/TUI | `focus-trap` npm dependency, JSON-schema MCP elicitation forms in v1 |
| `src/lib/components/common/ToolCallDisplay.svelte` | Tool header/status/expandable output and inline approve/deny | `<details>` tool cards, `textContent` output, paged full output loading, inline broker confirm buttons | Embedded xterm/PTY live stream inside tool cards (use `blocks`/`cells` or `goa attach` for live PTY views) |
| `src/lib/components/chat/Messages.svelte`, `Message.svelte`, `Markdown.svelte`, `CodeBlock.svelte` | Message bubbles/toolbar, Markdown blocks, code Copy/Wrap affordances | Readable centered stream, Copy message / Copy code / Wrap, `<details>` thinking | `parentId`/`childrenIds` DAG sibling pager (Goa uses explicit `/fork` branches), KaTeX, code Run/Preview JS execution, external image loading |
| `src/lib/shortcuts.ts`, `src/app.css` | Static shortcut table + `?` help dialog, root dark/light theme variables | Fixed shortcut table with `?` help, `--gchat-*` CSS variables from server TUI palette, system font stacks | User keybinding editor, downloadable web font binaries or hotlinked fonts, Open WebUI color palette files |

## 9. See also

* `specs/webui.md` — the full design specification (architecture, phase plan).
* `specs/webui-openwebui-ui.md` and `specs/webui-chat-implementation-plan.md` —
  Native Chat protocol, UI and implementation specification.
* `docs/ARCHITECTURE.md` — the virtual terminal as a `tui.Terminal`.
* `docs/HOTKEYS.md` — terminal keys on console pages and Native Chat DOM keys.
* `docs/CONFIGURATION.md` — `server.ui` configuration key.
* `docs/ORCHESTRATOR.md` — orchestration topologies, templates, snapshots, steering.