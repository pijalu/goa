<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Goa Web UI (`goa server`)

`goa server` runs the ordinary interactive Goa session against a virtual
terminal instead of a TTY, and serves the resulting screen to browsers over
HTTP. The conversation is streamed as semantic blocks the page renders as
HTML — scrolling, resize and history are the browser's own — while the input
line and status band stay live terminal cells, so typing behaves exactly like
the TUI and keys reach the agent byte-for-byte as they do in a real terminal.
Input-capturing overlays (including `ask_user_question` option lists, pickers,
`/session`, `/config`, `/orchestrate` selectors) open a compact band window at
the bottom: `#grid` renders only the overlay window (title, `search>` filter,
options/hints) directly above the editor/status chrome band — the last
`chrome` rows (`--chrome` = base chrome + overlay rows) — while rows above
that window are blanked server-side and never materialize mascot or transcript
cells. The mascot and conversation render exactly once, in HTML `#blocks` above
`#grid`. In overlay mode `#grid` flows `position: relative` (non-sticky) after
`#blocks` at that `--chrome` band height, so wheel/scrollbar scrolling moves
into the HTML history above and stays parked across live overlay frames until
you scroll back to the bottom; `#caret` is positioned relative to that bottom
band window. Closing the overlay restores the chrome-only band. The `cells`
plane still renders the whole screen as terminal cells.

```bash
goa server                                   # loopback only, no credentials
goa server --server-auth=token                # reachable beyond this machine
goa server --server-addr 0.0.0.0:7331 --server-auth=token
goa server --server-read-only                 # screen sharing: viewers only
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
   across a hole.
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

* **`blocks`** (the browser's default) — the conversation ships as semantic
  HTML-ready blocks with the input line/status band as live cells. Scrolling
  and resize are the browser's own reflow.
* **`cells`** (what `goa attach` requests) — the whole screen as terminal
  cells: row patches with resolved truecolor, the cursor, and the transcript
  as scrollback batches.

The hub fans every published frame out per plane: one engine frame produces
each plane's document with one shared sequence number, so a browser and an
attached terminal watch the identical conversation through different
documents, and a `hello {since}` resync is answerable on either plane.
`--server-cells` only changes the *default* for clients that name no plane.

---

## 3. URLs

| Path | Purpose |
|------|---------|
| `/` | redirect to the current session view |
| `/s/<id>` | the live page (JS, SSE or plain) |
| `/s/<id>/text` | plain-text mirror of the screen (curl, screen readers) |
| `/login` | token exchange (token mode only) |
| `/assets/…` | embedded page assets, immutable cache |
| `/healthz` | JSON status (session id, attached browsers) |
| `/ws`, `/events` | live transports |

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
  like the page's transcript).
* **Reconnect** — a dropped socket is re-attached with backoff; keystrokes
  typed while offline are held (bounded) and replayed on reconnect.
* **Detach, don't stop** — `Ctrl+]` detaches: the session keeps running on
  the server (type `/quit` inside the session to end it, or stop the server
  from its console). A server-side goodbye ("bye") is reported and attach
  exits; a refused handshake (bad token, unknown session) is an error, not
  a retry.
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

## 8. See also

* `specs/webui.md` — the full design specification (architecture, phase plan).
* `docs/ARCHITECTURE.md` — the virtual terminal as a `tui.Terminal`.
* `docs/HOTKEYS.md` — the keys the browser sends are the terminal's keys.
* `docs/ORCHESTRATOR.md` — orchestration topologies, templates, snapshots, steering.