# Bugs closed — export goa-export-20261231-174109 (2026-12-31)

Plan: `docs/plans/2026-12-31-export-20261231-fixes.md`. Branch `fix/bugs-20261231`.

## B1 — Thinking block split across a tool call

Observed (export `session.md`, Rendered Chat): one reasoning round rendered as
several thinking blocks whose text was a fragment of the stream, with the
leftovers *below* the tool widget:

```
  ▾ thinking...
  ▏used in editor.                 ← tail of round 1 reasoning
  ▾ thinking...
  ▏Check killWordBack in editor_input.go for exact
 ✓ search func \(e \*Editor\) killWordBack …
  ▾ thinking...
  ▏semantics.                      ← tail of round 2 reasoning
```

Root cause: `handleToolCall` ended the streaming segment on *every* tool-call
event, including the live-only argument delta (`OutputEvent.IsDelta`), which is
emitted while the model is still writing reasoning. A reasoning delta arriving
after the first args delta opened a second thinking block, appended at the chat
tail — below the tool widget. Evidence: `logs/agent.log` shows two
`handleToolCall` lines per round, both with `oldText="Thinking..."`, i.e. a
thinking delta landed between two args deltas of the same call. The deltas are
absent from `session/events.jsonl` (`core/sessionstore.go` drops them from the
durable log), which is why replaying the event log alone renders correctly.

Fix: a segment boundary is only a *completed* call (`!ev.IsDelta`).

Test: `internal/app` `TestHandleToolCallDelta_KeepsThinkingBlockOpen` (RED on the
old code — it reproduced the export's two-block layout).

## B2 — Windows paths lost their backslashes in the answer

Observed: `C:\Users\asicalug\goa\tui\keys.go` rendered as
`C:Usersasicaluggoatuikeys.go`.

Root cause: `renderInlineEscapes` (`tui/markdown_inline.go`) stripped a
backslash before *any* byte. CommonMark only escapes ASCII punctuation.

Fix: escape only `\` + ASCII punctuation (`isASCIIPunct`); the reference
pipeline in `tui/markdown_inline_alloc_test.go` mirrors the contract.

Test: `tui/markdown_escape_test.go`.

## B3 — Fixes stranded on `backup/main-pre-remotesync-20261231`

Both commits were cherry-picked onto `main` and adapted:

- `fix(auth,config): reject non-key credentials; model selection pins its
  provider` — `/login` no longer stores a slash command as a provider API key,
  `--model <configured model>` pins that model's provider
  (`config.ProviderIDForModel`), and `internal/testenv.Home` isolates `$HOME`
  so the config suite stops running against the developer's real `~/.goa`.
  Conflicts resolved: `config/tools_default_mirror_test.go` (kept both import
  sets), `internal/app/orchestrator_stream_bench_test.go` (main already splits
  the CPU helper into `orchestrator_stream_cpu_{unix,windows}_test.go`, so the
  cherry-picked `…_rusage_*_test.go` duplicates were dropped).
- `fix(login): store the inline API key verbatim` — no adaptation needed.

Follow-up found while making the suite green on Windows:

- `fix(config)`: `DefaultThemeYAML` joined the embedded-FS path with
  `filepath.Join`, so on Windows it asked for `configs\themes\dark.yaml` and
  *every* theme read as missing. Now `path.Join`.
- `test(config)`: `TestResolvePlanFilePath_*` compared literal `/` separators and
  used `/tmp/...` as an absolute path (not absolute on Windows);
  `TestDefaultSkillDirs` asserted a `/tmp/...` literal. Both now use
  `filepath.Join`/`t.TempDir()`.

Validation: `go test ./config ./internal/auth ./core/commands` — config and auth
green; `core/commands` failures are the pre-existing Windows ones (git/orchestrate/
session-restore), a strict subset of `main`'s failures.

## B4 — Stray diagnostics garbled the TUI

Observed: error/warning lines appearing over the TUI.

Root cause: several call sites wrote straight to `os.Stderr` instead of the
session log — the protocol `max_tokens` note (`provider/protocol`), models.dev
catalog warnings (`provider/models`), the profile-load warning
(`provider/schema`), the TUI input-handler panic recovery (`tui/terminal.go`)
and the app's minor-mode restore warnings (`internal/app`).

Fix: `internal/diag` owns one process-wide sink. Headless/CLI keeps stderr; the
session log file takes it as soon as one is configured
(`buildAgentLogger` → `diag.SetOutput`), and TUI startup discards it otherwise
(`diag.SetOutputUnlessSet`, so a configured log file always wins). All listed
sites go through `diag.Logf`.

Test: `internal/diag` (sink routing, nil sink, line termination) and
`internal/app` `TestBuildAgentLogger_RoutesDiagnosticsToLogFile`.

Also fixed the pre-existing Windows cleanup bug in the same test area: the agent
logger keeps its file open, so `t.TempDir`'s `RemoveAll` failed
`TestBuildAgentLogger_CreatesFileAndLogs`.
