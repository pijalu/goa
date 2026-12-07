// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestBashTool_TimeoutReturnsWhileChildHoldsPipe is the regression test for
// "the timeout fires but the tool call keeps running": a command whose shell
// exits immediately while a backgrounded child keeps the stdout pipe open used
// to block Wait — and therefore the tool call and the turn's elapsed timer —
// until that child exited. The 120s-timeout-ran-for-1000s report is this shape.
func TestBashTool_TimeoutReturnsWhileChildHoldsPipe(t *testing.T) {
	t.Parallel()
	tool := &BashTool{}
	start := time.Now()
	_, err := tool.ExecuteContext(context.Background(), `{"command": "(sleep 8 &); echo started", "timeout": 30}`)
	elapsed := time.Since(start)
	if elapsed > 6*time.Second {
		t.Fatalf("tool call blocked %v on a backgrounded child holding the pipe, want it bounded by the wait delay", elapsed)
	}
	// The command itself succeeded; a leftover descendant must not be reported
	// as a failure.
	if err != nil && !strings.Contains(err.Error(), "started") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// TestBashTool_TimeoutKillsPromptly pins that a killed command returns close to
// its timeout instead of waiting for the process to finish naturally.
func TestBashTool_TimeoutKillsPromptly(t *testing.T) {
	t.Parallel()
	tool := &BashTool{}
	start := time.Now()
	_, err := tool.ExecuteContext(context.Background(), `{"command": "sleep 20", "timeout": 2}`)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v, want a timeout error", err)
	}
	// 2s timeout + process kill + wait delay must stay far below the 20s runtime.
	if elapsed > 8*time.Second {
		t.Fatalf("timeout took %v for a 2s budget, want prompt return after the kill", elapsed)
	}
}

// TestBashTool_WaitDelayIsNotAnError pins the ErrWaitDelay normalization: a
// command that exits 0 while a descendant keeps the pipe open must not surface
// as a non-zero-exit failure (that would turn every `cmd &` into a spurious
// error).
func TestBashTool_WaitDelayIsNotAnError(t *testing.T) {
	t.Parallel()
	tool := &BashTool{}
	out, err := tool.ExecuteContext(context.Background(), `{"command": "(sleep 5 &); echo survives", "timeout": 30}`)
	if err != nil {
		t.Fatalf("backgrounded child must not turn the call into an error: %v", err)
	}
	if !strings.Contains(out, "survives") {
		t.Fatalf("output %q missing the command's stdout", out)
	}
}
