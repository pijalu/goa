# Spinner missing after auto-summarize

Observed: after an auto-summarize completes, the spinner is not shown even though the agent is active. It only reappears on the next tool call / block.

Root cause: `clearSummarizeProgress` unconditionally cleared the global status spinner on compaction_end — including when the turn was still running (tool-wait auto-summarize while a tool call such as ask_user_question executes; threshold compaction mid-turn). Nothing re-showed a label until the next tool call or stream block. Post-stop idle summarize was unaffected (the turn had already ended).

Resolution: compaction end now hands the line back on a live turn. The pre-clear status text is captured in the EventCompactionEnd handler; while the turn is still active (`turnInProgress()` reads `sessionActive` under `statsMu`), a newer non-summarize label is re-asserted verbatim, otherwise `setStreamingStatus()` restores the live in-turn label (tool-call progress for an open batch, "Answering..." otherwise). Idle compaction ends keep the spinner off; the EventClear path stays clear-only.

Fix commits: 4c5b5d15 (restore logic + regression tests), filmstrip validation follow-up (spinner_thinking_filmstrip_test.go).

Tests: `spinner_restore_after_summarize_test.go` (mid-turn restores "Answering...", mid-batch restores "Tool calling (X/Y)", no stomp of newer labels, idle stays off, EventClear stays cleared) and `TestFilmstrip_ToolWaitSummarizeEndRestoresSpinnerRow` (real terminal frame keeps a live status row).

Validation: `go test -count=1 -race ./internal/app/` passed; five quality gates (go vet, staticcheck, gocognit, gocyclo, full race+cover suite) run separately, all exit 0.
