# Archived bug — ProviderManager.Active data race with SetActive/SetConfig during background quota refresh

- Logged in `bugs.md` `# To fix`: 2026-12-27
- Closed & moved to `docs/archive/` (`bugs.md` guideline 4): 2026-12-27
- Discovered while: running `-race` validation for the Kimi monthly quota fix ([`docs/kimi-monthly-quota-review.2026-12-26.md`](../kimi-monthly-quota-review.2026-12-26.md))

## Observed behavior

Under `go test -race`, background quota-plugin scheduler ticks calling `goa.config()` → `sessionModelSelection` (`internal/app/models.go:125`) → `sessionProviderID` (`internal/app/models.go:31`) → `providerMgr.Active()` raced with `ProviderManager.SetActive` (`/model`, `/provider`, team switching) and `SetConfig` (hot reload):

- Writers `SetActive` (`provider/manager.go:180`, `selMu` held) and `SetConfig` (`provider/manager.go:123`, `selMu` held) call `applySelectionLocked` (`provider/manager.go:82`), which writes `cfg.ActiveProvider` (line 84 after edit) and `cfg.ActiveModel` in place on the shared `cfg` struct.
- Reader `ProviderManager.Active()` (`provider/manager.go:145` pre-fix) read `cfg.ActiveProvider` and called `resolveModelName` → `ResolveModelName` (`provider/manager_connect.go:81` pre-fix) reading `ActiveModel` **without acquiring `pm.selMu`**.

## Expected behavior

`Active()` and `SetActive`/`SetConfig` synchronize on the same mutex (`pm.selMu`) so reading the active provider/model from background goroutines (plugin scheduler, renderers) is data-race free under Go's memory model.

## Fix executed

`provider/manager.go` `ProviderManager.Active()` now acquires `pm.selMu.Lock()` (`defer pm.selMu.Unlock()`) before loading `cfg` and holds it across `cfg.GetProviderByID(cfg.ActiveProvider)` and `pm.resolveModelName(*provider)`.

Deadlock check: `selMu` is a non-reentrant `sync.Mutex` taken only by `SetConfig` (`:124`), `SetActive` (`:181`), `SessionSelection` (`:207`), and now `Active()` (`:152`). None of `SetConfig`, `SetActive`, `SessionSelection`, `resolveModelName`, or `ResolveModelName` calls `Active()` or re-locks `selMu`. Complexity of `Active()` unchanged (no new branches).

## Test approach and validation evidence

1. **TDD RED (`-race`)** — `provider/active_selection_concurrency_test.go` `TestProviderManagerActiveIsRaceFreeDuringConcurrentSetActive` runs 4 concurrent `Active()` reader goroutines against `SetActive` + `SetConfig` writer goroutines. Run before fix: `go test -count=1 -race -timeout 60s ./provider -run TestProviderManagerActiveIsRaceFreeDuringConcurrentSetActive` **FAILED** (`DATA RACE`: write at `applySelectionLocked` `provider/manager.go:85` from `SetConfig` vs read at `resolveModelName` `provider/manager_connect.go:81` from `Active` `provider/manager.go:158`, and write `manager.go:82` vs read `manager.go:151`; captured in `/tmp/kimi_provider_race_red.log`).
2. **GREEN (`-race`)**:
   - `go test -count=1 -race -cover -timeout 300s ./provider` → `ok github.com/pijalu/goa/provider` (coverage 84.6%).
   - `go test -count=1 -race -timeout 300s ./internal/app` → `ok github.com/pijalu/goa/internal/app` (51.4s, includes the full TUI quota filmstrip tests).
3. **Static analysis & complexity** — `go vet ./...` exit 0; `staticcheck ./provider ./plugins ./internal/app` exit 0; `gocognit -over 15` and `gocyclo -over 12` on touched/new Go files → 0 new findings.
