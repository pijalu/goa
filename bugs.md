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
