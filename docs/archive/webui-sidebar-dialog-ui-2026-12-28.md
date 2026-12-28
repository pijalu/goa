# WebUI sidebar and dialog UI review — 2026-12-28

## Model details and quota dialog

Added a compact model-details icon beside model selection. Dialog shows provider, model ID, context window, vision capability, context utilization, and quota plugin status. ANSI RGB quota spans are parsed into text-only DOM spans with semantic color tones; dialog title-bar underline reflects quota tone. Added model details and tool approval variant title tests. Confirm/deny buttons remain action-specific.

## Sidebar and composer controls

Session search/list moved into an initially open native `<details>` section with independent bounded vertical scrolling. Reused existing mode selector as “Persona” in composer toolbar and removed obsolete Command button; slash command flow remains. Tools/diagnostics remain compact accessible icon buttons.

## Goal and thinking presentation

Goal todo detail rows now show authoritative status, completed styling, and legacy boolean compatibility. Reasoning disclosure title shortened to “Think” and nested border/background removed so content stays in one message bubble.

## Modal dismissal

Local dialogs now close from the title-bar close icon and backdrop click. Backdrop requests go through the standard close policy, preserving broker `allow_cancel` guards.

## Validation

- `go test -timeout 30s ./internal/webui -count=1` — PASS
- `go test -count=1 -race -cover -timeout 300s ./...` — PASS
- `go vet ./...` — PASS
- `git diff --check` — PASS
