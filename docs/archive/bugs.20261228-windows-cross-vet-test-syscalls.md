# Cross-platform Windows `go vet` fails on unix-only syscalls in untagged test files

**Observed.** Running the CI cross-platform vet check
`GOOS=windows GOARCH=amd64 go vet ./...` (darwin and linux pass) failed with
exit 1 on two untagged `_test.go` files:
`internal/webui/chat/read_attach_routes_test.go:629:20: undefined: syscall.Mkfifo`
and `internal/app/orchestrator_stream_bench_test.go:147:20: undefined:
syscall.Getrusage`. CI (`.github/workflows/build.yml` "Vet (cross-platform)")
vets linux, darwin and windows, so Windows CI failed on HEAD.

**Expected.** `GOOS=windows GOARCH=amd64 go vet ./...` (alongside linux, darwin
and native) passes with exit 0 while preserving FIFO preview coverage on Unix
and compiling and behaving correctly on Windows.

**Review.** `mkfifoOrFatal` called Unix-only `syscall.Mkfifo` directly in
`internal/webui/chat/read_attach_routes_test.go` with no build constraint; it
builds the fixture's `pipe` entry used by the `?path=pipe` case asserting
`403 path_outside_workspace`. The fixture root (`env.root`) is outside the
workspace: `?path=adir` (created with plain `os.Mkdir` in the same directory)
asserts the identical `403 path_outside_workspace`, proving the workspace
boundary check rejects the path before inspecting file type. Likewise
`getProcessCPUSeconds` called Unix-only `syscall.Getrusage` directly in
`internal/app/orchestrator_stream_bench_test.go` (used by stream benchmarks).

**Fix plan.** Split both platform-specific helpers out of the untagged files
into `//go:build unix` and `//go:build windows` test files (all three shipped
GOOS targets: linux, darwin, windows). Keep the exact `syscall.Mkfifo` and
`syscall.Getrusage` implementations on Unix; on Windows create a placeholder
regular file for the outside-workspace `pipe` fixture (same 403 path gate) and
compute process CPU time with `golang.org/x/sys/windows` `GetCurrentProcess` +
`GetProcessTimes` (kernel + user `Filetime` ticks converted from 100 ns units).

**Tests.** No new behavior added; existing package tests and benchmarks cover
both helpers. Cross-platform type-checking of test and benchmark code verified
by `go vet` for `windows`, `linux` and host.

**Validation.** Each command run separately, all exit 0:
`GOOS=windows GOARCH=amd64 go vet ./...`, `GOOS=linux GOARCH=amd64 go vet ./...`,
`go vet ./...`, `go test -count=1 -timeout 120s ./internal/webui/chat -run
'ReadRoutes|FilePreview|Preview'` (`ok` in 0.325s), `go test -count=1
-timeout 120s ./internal/app -run 'OrchestratorStream|StreamBench'` (`ok` in
0.643s), `staticcheck ./internal/app ./internal/webui/chat` (0 warnings).

**Resolution.** Removed `mkfifoOrFatal` and the `syscall` import from
`internal/webui/chat/read_attach_routes_test.go` and added
`read_attach_mkfifo_unix_test.go` (`//go:build unix`, `syscall.Mkfifo(path,
0o600)`) plus `read_attach_mkfifo_windows_test.go` (`//go:build windows`,
`os.WriteFile` placeholder regular file, with a comment explaining the
outside-workspace 403 gate). Removed `getProcessCPUSeconds` and the `syscall`
import from `internal/app/orchestrator_stream_bench_test.go` and added
`internal/app/orchestrator_stream_cpu_unix_test.go` (`//go:build unix`,
original `syscall.Getrusage(syscall.RUSAGE_SELF, ...)` implementation) and
`internal/app/orchestrator_stream_cpu_windows_test.go` (`//go:build windows`,
`windows.GetCurrentProcess()` + `windows.GetProcessTimes()` summing kernel and
user `Filetime` durations via `golang.org/x/sys/windows` v0.47.0, already a
direct dependency — no `go.mod`/`go.sum` changes).

Tests: existing suites verified green:
`internal/webui/chat` (`TestChatReadRoutes` and file-preview suites via
`-run 'ReadRoutes|FilePreview|Preview'`), `internal/app`
(`-run 'OrchestratorStream|StreamBench'`), plus cross-platform compilation of
all tests and benchmarks via `GOOS=windows GOARCH=amd64 go vet ./...` and
`GOOS=linux GOARCH=amd64 go vet ./...`.
