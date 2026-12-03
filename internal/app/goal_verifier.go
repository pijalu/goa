// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"os"
	"os/exec"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/internal/ansi"
)

// defaultGoalVerifyTimeout bounds a single verify-command execution when the
// user has not configured goals.verify_timeout. The context passed by the
// caller (currently context.Background from the goal tool — see ContextTool
// note in docs/GOALS.md) cannot cancel it, so the timeout is the only stop;
// keep it short enough to not stall a turn for ages.
//
// Aliased from config so /config:set goals.verify_timeout and the live sync
// share one source of truth (bugs.md 2026-09-29).
const defaultGoalVerifyTimeout = config.DefaultGoalVerifyTimeout

// goalVerifyOutputCap caps the combined output returned to the model so a
// noisy test suite cannot flood the context.
const goalVerifyOutputCap = 4000

// execCommandVerifier implements goal.CommandVerifier by running the
// recorded verify command through the system shell in the project directory.
// Output is sanitized (raw ESC bytes must never reach the model context or
// the TUI) and capped. The timeout is explicit and configurable
// (goals.verify_timeout, Bug A) and reported in the outcome so the
// UI can display it.
type execCommandVerifier struct {
	dir     string
	timeout time.Duration
}

// newExecCommandVerifier creates a verifier rooted at dir (project root).
// A zero/negative timeout selects defaultGoalVerifyTimeout.
func newExecCommandVerifier(dir string, timeout time.Duration) *execCommandVerifier {
	if timeout <= 0 {
		timeout = defaultGoalVerifyTimeout
	}
	return &execCommandVerifier{dir: dir, timeout: timeout}
}

// SetVerifyTimeout updates the execution bound live (/config:set
// goals.verify_timeout → syncGoalLimits → GoalMode.SetVerifyTimeout).
// Zero/negative selects the default; values above the supported ceiling are
// clamped, matching the config loader's clamp.
func (v *execCommandVerifier) SetVerifyTimeout(d time.Duration) {
	if d <= 0 {
		v.timeout = defaultGoalVerifyTimeout
		return
	}
	if d > config.MaxGoalVerifyTimeout {
		d = config.MaxGoalVerifyTimeout
	}
	v.timeout = d
}

// verifyShell mirrors the bash tool's shell selection ($SHELL, bash fallback)
// so verify commands run in the same environment the model expects.
func verifyShell() string {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/bash"
	}
	return shell
}

// Verify runs the command with the verifier's configured bound.
func (v *execCommandVerifier) Verify(ctx context.Context, command string) goal.VerifyOutcome {
	return v.VerifyBounded(ctx, command, v.timeout)
}

// VerifyBounded implements goal.BoundedVerifier: it runs the command with the
// PER-GOAL bound (the goal's own verifyTimeout), so the OUTER wrapper limit can
// be raised for a long suite without touching any `go test -timeout` inside the
// command. bound <= 0 falls back to the configured default; values above the
// supported ceiling are clamped like the config loader does.
func (v *execCommandVerifier) VerifyBounded(ctx context.Context, command string, bound time.Duration) goal.VerifyOutcome {
	if bound <= 0 {
		bound = v.timeout
	}
	if bound > config.MaxGoalVerifyTimeout {
		bound = config.MaxGoalVerifyTimeout
	}
	start := time.Now()
	outcome := goal.VerifyOutcome{TimeoutMs: bound.Milliseconds()}

	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()

	cmd := exec.CommandContext(ctx, verifyShell(), "-c", command)
	if v.dir != "" {
		cmd.Dir = v.dir
	}
	out, err := cmd.CombinedOutput()
	outcome.DurationMs = time.Since(start).Milliseconds()
	output := ansi.Clean(string(out))
	if len(output) > goalVerifyOutputCap {
		output = output[:goalVerifyOutputCap] + "\n[... output truncated ...]"
	}
	if ctx.Err() == context.DeadlineExceeded {
		outcome.Output = output + "\n[verify command timed out]"
		outcome.TimedOut = true
		return outcome
	}
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			outcome.Output = output
			outcome.OK = exitErr.ExitCode() == 0
			return outcome
		}
		// Failed to start at all (missing binary, permissions): report as
		// failure with the error as output so the model can fix the command.
		if output != "" {
			output += "\n"
		}
		outcome.Output = output + "verify command failed to run: " + err.Error()
		return outcome
	}
	outcome.Output = output
	outcome.OK = true
	return outcome
}
