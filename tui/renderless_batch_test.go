// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"testing"
)

type renderlessScrollbackTerm struct {
	w int
	h int
}

func (t *renderlessScrollbackTerm) Start(func(string), func())  {}
func (t *renderlessScrollbackTerm) Stop()                       {}
func (t *renderlessScrollbackTerm) Write(p []byte) (int, error) { return len(p), nil }
func (t *renderlessScrollbackTerm) WriteString(s string)        {}
func (t *renderlessScrollbackTerm) Size() (int, int) {
	if t.w == 0 {
		return 80, 24
	}
	return t.w, t.h
}
func (t *renderlessScrollbackTerm) SetRaw() (func(), error)  { return func() {}, nil }
func (t *renderlessScrollbackTerm) HideCursor()              {}
func (t *renderlessScrollbackTerm) ShowCursor()              {}
func (t *renderlessScrollbackTerm) ClearScreen()             {}
func (t *renderlessScrollbackTerm) SetTitle(string)          {}
func (t *renderlessScrollbackTerm) ConsumesScrollback() bool { return false }

func TestRenderlessBatchDrainDoesNotLingerInDrainMode(t *testing.T) {
	engine := NewTUI(&renderlessScrollbackTerm{w: 80, h: 24})
	cv := NewChatViewport()
	engine.AddChild(cv)
	engine.RunCommandLoop()
	defer engine.Stop()

	// With only commandLoop running (native render-less chat), no renderLoop
	// exists to service batch preview/drain frames.
	if engine.DefersTranscriptWarm() {
		t.Fatal("DefersTranscriptWarm must be false while renderLoop is not running")
	}
	engine.SetBatchPreviewMode(true)
	engine.StartBatchDrain()
	if got := engine.batchFrameMode.Load(); got != batchModeNormal {
		t.Fatalf("batchFrameMode after StartBatchDrain without renderLoop = %v, want batchModeNormal", got)
	}

	// Once renderLoop is actually running, deferred warm semantics resume.
	engine.EnsureRenderLoop()
	if !engine.DefersTranscriptWarm() {
		t.Fatal("DefersTranscriptWarm should be true on non-scrollback terminal once renderLoop runs")
	}
}
