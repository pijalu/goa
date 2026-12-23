// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAgentHandle_RunTurnPanicReturnsTurnPanicError(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"string_panic_returns_turn_panic_error", testM12RunTurnStringPanic},
		{"error_panic_unwraps_and_matches_errors_is", testM12RunTurnErrorPanicUnwrap},
		{"panic_after_ctx_cancel_is_still_turn_panic", testM12RunTurnPanicAfterCancel},
		{"plain_context_canceled_is_not_turn_panic", testM12RunTurnPlainCanceled},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func TestAgentHandle_RunTurnPanicReturnsError(t *testing.T) {
	h := NewAgentHandle("executor-1", "executor", "m")
	h.Run = func(context.Context, string) error { panic("kaboom") }

	err := h.RunTurn(context.Background(), "base")
	var panErr *TurnPanicError
	if !errors.As(err, &panErr) || !strings.Contains(err.Error(), "kaboom") {
		t.Fatalf("RunTurn err = %v, want *TurnPanicError containing kaboom", err)
	}
}

func testM12RunTurnStringPanic(t *testing.T) {
	h := NewAgentHandle("coder-7", "coder", "m")
	h.Run = func(context.Context, string) error { panic("kaboom") }

	err := h.RunTurn(context.Background(), "base")
	var panErr *TurnPanicError
	if !errors.As(err, &panErr) {
		t.Fatalf("RunTurn err = %v (%T), want *TurnPanicError", err, err)
	}
	if panErr.Value != "kaboom" {
		t.Errorf("TurnPanicError.Value = %v, want kaboom", panErr.Value)
	}
	if !strings.Contains(err.Error(), "kaboom") || !strings.Contains(err.Error(), "coder") {
		t.Errorf("TurnPanicError.Error() = %q, want rec message and role/id", err.Error())
	}
	if strings.Contains(err.Error(), "goroutine ") {
		t.Errorf("TurnPanicError.Error() must stay concise (no stack dump): %q", err.Error())
	}
	if len(panErr.Stack) == 0 {
		t.Error("TurnPanicError.Stack is empty, want captured debug.Stack()")
	}
}

func testM12RunTurnErrorPanicUnwrap(t *testing.T) {
	sentinel := errors.New("provider exploded")
	h := NewAgentHandle("reviewer-2", "reviewer", "m")
	h.Run = func(context.Context, string) error { panic(sentinel) }

	err := h.RunTurn(context.Background(), "base")
	var panErr *TurnPanicError
	if !errors.As(err, &panErr) {
		t.Fatalf("RunTurn err = %v (%T), want *TurnPanicError", err, err)
	}
	if !errors.Is(err, sentinel) || panErr.Unwrap() != sentinel {
		t.Errorf("TurnPanicError must Unwrap to panicked error: Unwrap=%v", panErr.Unwrap())
	}
}

func testM12RunTurnPanicAfterCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h := NewAgentHandle("executor-9", "executor", "m")
	h.Run = func(context.Context, string) error { panic("late boom") }

	err := h.RunTurn(ctx, "base")
	var panErr *TurnPanicError
	if !errors.As(err, &panErr) || panErr.Value != "late boom" {
		t.Fatalf("RunTurn err = %v, want *TurnPanicError(late boom)", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Errorf("string panic must not match context.Canceled: %v", err)
	}
}

func testM12RunTurnPlainCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h := NewAgentHandle("executor-10", "executor", "m")
	h.Run = func(ctx context.Context, _ string) error { return ctx.Err() }

	err := h.RunTurn(ctx, "base")
	var panErr *TurnPanicError
	if errors.As(err, &panErr) {
		t.Errorf("normal context.Canceled must not be wrapped in TurnPanicError: %v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("RunTurn err = %v, want context.Canceled", err)
	}
}
