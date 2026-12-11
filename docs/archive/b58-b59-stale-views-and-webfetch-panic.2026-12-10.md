# B58/B59 — stale source views, stale diagnostics, and a webfetch panic

**Closed**: 2026-12-10.

| Item | Verdict | Landed |
| --- | --- | --- |
| B59 — `webfetch` panic on an upstream response | reproduced, root cause fixed at the shared clamp | `7aa8f954` |
| B58.1 — stale `gopls` diagnostics presented as current errors | localized, fixed (watched-files channel + freshness labelling) | `127c9df4` |
| B58.2 — reads disagreeing with the worktree | latent ambient-worktree redirect removed; the reported 49-line view is not reproducible from the shipped code path | `8895b61e` |

## B59 — root cause

`renderEntry` (`tools/webfetch.go`) slices `lines[start-1:end]` after `clampLineRange`.
For an empty body `clampLineRange(1, 0, 0, max)` returned `(0, 0)` — it adjusted
`startLine` only *before* the `start > end` clamp — so the slice was `lines[-1:0]`:
`runtime error: slice bounds out of range [-1:]`. `read` guarded `totalLines == 0` at
its own call site; the two webfetch renderers did not. The empty body is also cached
before rendering, so the panic repeated for the whole TTL.

Fixed in `clampLineRange` itself (a start below 1 can no longer escape, so no caller
can slice negatively), plus one shared `bodyView` for both renderers, an explicit
"empty document" note, `max_lines < 1` normalised to the configured default,
`max_lines_hard == 0` treated as unconfigured instead of zeroing the cap, and a
nil-cache guard in the TTL line.

## B58.1 — root cause

Two independent gaps, both verified in code:

1. `client/registerCapability` recorded `id -> method` and dropped the globs, and
   `clientCapabilities()` never advertised `workspace.didChangeWatchedFiles`. gopls
   therefore never registered a watcher, and files written behind the didOpen overlay
   (protoc output, a shell rewrite) stayed invisible to it — it kept analysing
   pre-generation package state.
2. `collectLSPDiagnostics` returned any cached set on a fast path with no notion of age,
   so a publication older than that change was rendered as a current compile error.

Fixed: dynamic registration advertised and honoured (globs recorded, matched, and sent
through `Manager.NotifyWatchedFiles`); `DiagnosticSnapshot.At` records the publication
time; `Manager.DiagnosticFreshness` scans the analysed file's directory subtree
(depth 2, the server's extensions, skipping .git/.goa/node_modules/vendor, with a
bounded file budget) for sources modified after that publication. File tools emit an
`UNVERIFIED: <files> changed on disk...` label naming up to three changed files, keep
showing the entries, point at `go build`/`go test` as authoritative, and feed the
changed paths back to the server so its next report is authoritative.

## B58.2 — what was actually found

The report's three suspects are refuted by the code:

- read dedup is keyed by the SHA-256 of the RENDERED text, and its hint is self-labelling;
- the fuzzy fallback runs only on `ENOENT` — the file existed;
- `ResolvePath` passes absolute paths through untouched.

What does exist is `WorktreeManager.activeWorktree`: ONE process-global string, set by
`Create` and read by every tool via `CurrentWorktree()`. Any session that created a
worktree captured every other session's relative paths — a plain relative `read` could
return a sibling checkout's bytes under the same relative name, exactly the reported
shape. Nothing in the tree calls `Create`, so the shipped binary never set it and the
49-line incident is NOT explained by this path; it was one `Create` away from being.

Removed rather than documented: bindings are per-session
(`SetSessionWorktree`/`SessionWorktree`/`ClearSessionWorktree`), `ResolveToolPath` never
redirects, `ResolveToolPathIn` is the explicit route, and read's lazy cross-tree sync
derives its worktree from the path being read (`WorktreeRootFor`).

Residual: the specific 49-line/1842-byte read in `/Users/muaddib/dev/got-daemon-stats`
remains unexplained — no cached view, fuzzy match, or worktree redirect can produce it in
this build. If it recurs, capture the literal tool input (relative vs absolute) plus
`wc -l`/`shasum` of the file at that moment.

---

Original reports follow, unedited.
## B59 — `webfetch` can panic on an upstream response instead of returning a fetch error

**Priority**: high (a malformed or unexpected web response terminates the tool call with a runtime panic)

### Observed behavior

A `webfetch` request for `https://kb.netgear.com/000065989/How-do-I-enable-Universal-Plug-and-Play-on-my-NETGEAR-router` panicked with `runtime error: slice bounds out of range [-1:]`. The stack included `tools/webfetch.go:406`, `tools/webfetch.go:299`, and `tools/webfetch.go:164`, reached through `internal/agentic/tool_scheduler.go`. Other `webfetch` requests in the same parallel batch completed normally, so the fault is response-dependent rather than a total fetch outage.

### Expected behavior

- Every upstream response, redirect, content type, and empty/malformed document produces either fetched content or a bounded descriptive error.
- A response-dependent slicing failure must never panic the tool process.
- Validation errors must identify the URL and processing stage without exposing response secrets.

### Fix plan and test approach (RED first)

1. Capture or faithfully construct the triggering response metadata/body and add a regression around `webfetch.go:406` that reproduces the negative slice bound before the fix.
2. Add focused cases for absent delimiters, empty content, redirects, and non-HTML responses; make the parser check bounds before slicing and return a normal error.
3. Run the original URL against the corrected tool and verify a successful fetch or graceful error, then run the complete `webfetch` tests and Goa quality gates.

## B58 — Source views and `gopls` diagnostics can disagree with the actual worktree contents

**Priority**: high (stale source views cause incorrect edits and false compile-error reports)

### Observed behavior

During work in `/Users/muaddib/dev/got-daemon-stats`, the tool surface disagreed with real filesystem/compiler checks:

1. `edit` results repeatedly reported `gopls` diagnostics such as `stats.ServedRepositories undefined` and `undefined: gotdv1.ServedRepositoryStatistics` immediately after protobuf generation. The generated declarations existed, and real `go test ./internal/daemon ...` invocations compiled and ran tests using those exact fields and types successfully.
2. A `read` of the absolute path `internal/daemon/cli_remote_test.go` returned a 49-line/1842-byte view containing helper functions, while filesystem checks for that same absolute path reported 285 lines/9215 bytes and showed the expected remote CLI tests. A later `read` returned the full file. This is consistent with a stale or incorrectly keyed source view, but the root cause is not yet localized.
3. These inconsistencies caused repeated speculative edits and made it unsafe to treat editor diagnostics or cached file views as verification. Only direct filesystem reads and real compiler/test output were reliable.

### Expected behavior

- A read by absolute path returns the current bytes of that exact file, regardless of sibling worktrees or files with the same basename.
- Diagnostics attached to an edit reflect the same generated source and package state that `go test` compiles, or are explicitly marked stale/unavailable rather than presented as current errors.
- Tool results never mix content from another worktree or an earlier revision without identifying that fact.

### Suspected areas to discriminate (not established root causes)

- Read/deduplication caching keyed by relative path or basename instead of canonical absolute path plus content identity.
- `gopls` workspace/didOpen/didChange state not invalidated after generated protobuf files change on disk.
- Tool results or diagnostics from an earlier operation being associated with a later edit result.

### Fix plan and test approach (RED first)

1. Add a regression with two sibling worktrees containing the same relative filename but different lengths and tokens. Reads and edits by absolute path must always match `os.ReadFile` for that path; include repeated alternating reads and a deduplication attempt.
2. Add a generated-code regression: change a `.proto`, regenerate the Go file, then edit a referencing file. Diagnostics must not report symbols absent when `go test` compiles them. If diagnostics are asynchronously stale, the tool must omit/label them rather than emit false current errors.
3. Instrument failures with canonical path, content hash, workspace root, and source revision/generation so the wrong cache or workspace association is observable. Do not log file contents or secrets.
4. Localize to the concrete cache/invalidation or diagnostics-attachment code, make the smallest correctness fix, and prove the original cross-worktree and generated-code cases fail before and pass after it.

### Validation steps

- Verify path, byte count, line count, and SHA-256 equality between `read` output and direct filesystem reads across alternating worktrees.
- Verify generated-protobuf diagnostics against real `go test` compilation, including repeated regeneration and immediate edits.
- Run the focused regression repeatedly and under `-race` to expose stale shared state.
- Run `go vet ./...`, `staticcheck ./...`, `gocognit -over 15 .`, `gocyclo -over 12 .`, and `go test -count=1 -race -cover ./...` separately.
- Use the interactive terminal to confirm the corrected tool's actual rendered read/edit/diagnostic output.
