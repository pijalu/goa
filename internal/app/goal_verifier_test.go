// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

// TestExecCommandVerifier_TimeoutEnforced pins the verify-command bound
// (Bug A: "the goal complete should have a clear timeout"): a command
// that outlives the configured timeout FAILS, is marked timed out, and the
// applied bound travels in the outcome for display.
func TestExecCommandVerifier_TimeoutEnforced(t *testing.T) {
	v := newExecCommandVerifier(t.TempDir(), 100*time.Millisecond)
	start := time.Now()
	outcome := v.Verify(context.Background(), "sleep 5")
	elapsed := time.Since(start)

	if outcome.OK {
		t.Error("command outliving the timeout must fail")
	}
	if !strings.Contains(outcome.Output, "timed out") {
		t.Errorf("output must say the command timed out, got: %q", outcome.Output)
	}
	if outcome.TimeoutMs != 100 {
		t.Errorf("TimeoutMs = %d, want 100", outcome.TimeoutMs)
	}
	if elapsed > 2*time.Second {
		t.Errorf("execution was not bounded by the timeout: %v", elapsed)
	}
}

// TestExecCommandVerifier_DefaultTimeout covers the zero-timeout fallback
// (default 2m) and a passing command's evidence (output, OK, duration).
func TestExecCommandVerifier_DefaultTimeout(t *testing.T) {
	v := newExecCommandVerifier(t.TempDir(), 0)
	outcome := v.Verify(context.Background(), "echo hello")
	if !outcome.OK {
		t.Fatalf("echo must pass, got %+v", outcome)
	}
	if outcome.TimeoutMs != defaultGoalVerifyTimeout.Milliseconds() {
		t.Errorf("TimeoutMs = %d, want default %d", outcome.TimeoutMs, defaultGoalVerifyTimeout.Milliseconds())
	}
	if !strings.Contains(outcome.Output, "hello") {
		t.Errorf("output must contain the command output, got: %q", outcome.Output)
	}
}

// TestExecCommandVerifier_ExitCodePropagates covers non-zero exits (evidence
// for the done-gate failure path).
func TestExecCommandVerifier_ExitCodePropagates(t *testing.T) {
	v := newExecCommandVerifier(t.TempDir(), 5*time.Second)
	outcome := v.Verify(context.Background(), "echo partial && exit 3")
	if outcome.OK {
		t.Error("exit 3 must fail the verification")
	}
	if !strings.Contains(outcome.Output, "partial") {
		t.Errorf("output must be preserved for the failure detail, got: %q", outcome.Output)
	}
}

// TestExecCommandVerifier_SetVerifyTimeout covers the live bound update
// (/config:set goals.verify_timeout): the next Verify runs under the new
// bound; zero/negative restores the default; values above the supported
// ceiling are clamped to it.
func TestExecCommandVerifier_SetVerifyTimeout(t *testing.T) {
	dir := t.TempDir()
	v := newExecCommandVerifier(dir, 50*time.Millisecond)

	// Raise the bound: a command that outlived 50ms now passes.
	v.SetVerifyTimeout(2 * time.Second)
	outcome := v.Verify(context.Background(), "sleep 0.2 && echo done")
	if !outcome.OK {
		t.Errorf("command inside the raised bound must pass, got: %q", outcome.Output)
	}
	if outcome.TimeoutMs != 2000 {
		t.Errorf("TimeoutMs = %d, want 2000 (raised bound)", outcome.TimeoutMs)
	}

	// Clamp above the ceiling.
	v.SetVerifyTimeout(2 * time.Hour)
	outcome = v.Verify(context.Background(), "echo hi")
	if outcome.TimeoutMs != config.MaxGoalVerifyTimeout.Milliseconds() {
		t.Errorf("TimeoutMs = %d, want clamp to %v", outcome.TimeoutMs, config.MaxGoalVerifyTimeout)
	}

	// Zero/negative restores the default.
	v.SetVerifyTimeout(0)
	outcome = v.Verify(context.Background(), "echo hi")
	if outcome.TimeoutMs != defaultGoalVerifyTimeout.Milliseconds() {
		t.Errorf("TimeoutMs = %d, want default %v after zero reset", outcome.TimeoutMs, defaultGoalVerifyTimeout)
	}
}

// TestExecCommandVerifier_BoundedOverridesDefault pins the per-goal outer bound
// (bugs.md: "Expose and permit adjustment of the outer verification-wrapper
// timeout independently of the inner test timeout"). The goal's bound wins over
// the configured default, is reported, and a timeout marks the outcome TimedOut.
func TestExecCommandVerifier_BoundedOverridesDefault(t *testing.T) {
	v := newExecCommandVerifier(t.TempDir(), 30*time.Second)

	outcome := v.VerifyBounded(context.Background(), "echo bounded", 45*time.Second)
	if !outcome.OK {
		t.Fatalf("echo must pass, got %+v", outcome)
	}
	if outcome.TimeoutMs != 45_000 {
		t.Fatalf("TimeoutMs = %d, want the goal bound 45000", outcome.TimeoutMs)
	}

	timedOut := v.VerifyBounded(context.Background(), "sleep 5", 100*time.Millisecond)
	if timedOut.OK || !timedOut.TimedOut {
		t.Fatalf("bound-exceeded run must fail with TimedOut, got %+v", timedOut)
	}
	if timedOut.TimeoutMs != 100 {
		t.Fatalf("TimeoutMs = %d, want 100", timedOut.TimeoutMs)
	}
	if timedOut.DurationMs <= 0 {
		t.Fatalf("elapsed time must be reported, got %d", timedOut.DurationMs)
	}
}

// TestExecCommandVerifier_BoundedFallsBackAndClamps: a zero bound uses the
// configured default, and an over-ceiling bound is clamped to the supported
// maximum (the ceiling is never unbounded).
func TestExecCommandVerifier_BoundedFallsBackAndClamps(t *testing.T) {
	v := newExecCommandVerifier(t.TempDir(), 30*time.Second)
	if got := v.VerifyBounded(context.Background(), "echo x", 0); got.TimeoutMs != 30_000 {
		t.Fatalf("zero bound TimeoutMs = %d, want the default 30000", got.TimeoutMs)
	}
	if got := v.VerifyBounded(context.Background(), "echo x", 100*time.Hour); got.TimeoutMs != config.MaxGoalVerifyTimeout.Milliseconds() {
		t.Fatalf("over-ceiling bound TimeoutMs = %d, want clamp to %d", got.TimeoutMs, config.MaxGoalVerifyTimeout.Milliseconds())
	}
}
