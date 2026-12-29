// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"
)

func buildLongSessionEngine(b *testing.B, entryCount int) (*TUI, *ChatViewport) {
	b.Helper()
	term := &fakeTerminal{w: 160, h: 48}
	engine := NewTUI(term)
	cv := NewChatViewport()
	engine.AddChild(NewHeader("goa", "bench"))
	engine.AddChild(cv)
	ed := NewEditor()
	ed.SetTUI(engine)
	ed.SetFocused(true)
	engine.AddChild(ed)
	engine.AddChild(NewFooter())
	engine.SetFocus(ed)
	if err := engine.Start(); err != nil {
		b.Fatalf("Start: %v", err)
	}
	b.Cleanup(engine.Stop)

	mdSample := "**Result** of step:\n\n- point one with `code` and **bold**\n- point two\n\n```go\nfunc example() int { return 42 }\n```\n\nSome explanation paragraph with more text to wrap across lines."
	outSample := strings.Repeat("line of tool output with various characters and symbols 0123456789 abcdefghijklmnop\n", 40)
	argJSON := `{"path":"core/commands/config_teams.go"}`
	for i := 0; i < entryCount; i++ {
		switch i % 4 {
		case 0:
			cv.AddUserMessage(fmt.Sprintf("user request number %d: please inspect and update the configuration handling", i))
		case 1:
			tc := cv.AddToolExecution("read", argJSON)
			tc.SetArgsComplete()
			tc.SetStatus(ToolSuccess)
			tc.SetDuration("0.12s")
			tc.SetOutput(outSample)
		case 2:
			cv.AddThinkingBlock("reasoning about the next step and checking invariants", false)
		case 3:
			cv.AddAssistantMessage(mdSample)
		}
	}
	// Warm up caches at the terminal width.
	for i := 0; i < 3; i++ {
		cv.Render(160)
		engine.buildSnapshot()
	}
	return engine, cv
}

// BenchmarkLongSessionStreamingSnapshots measures commandLoop snapshot builds
// during active token streaming on a long (20k-entry) conversation.
func BenchmarkLongSessionStreamingSnapshots(b *testing.B) {
	engine, cv := buildLongSessionEngine(b, 20000)
	prefix := "streaming assistant response with **markdown** and code\n"
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		text := prefix + strings.Repeat("token ", (i%50)+1)
		cv.UpdateLast([]ConsoleItemType{ConsoleAssistantMessage}, func(e *MessageEntry) {
			setViewText(e.View, text)
			e.Data.Text = text
		})
		_ = engine.buildSnapshot()
	}
}

// BenchmarkLongSessionLiveToolTicks measures 100ms live ticker frames while a
// single tool widget is running in a long conversation.
func BenchmarkLongSessionLiveToolTicks(b *testing.B) {
	engine, cv := buildLongSessionEngine(b, 20000)
	live := cv.AddToolExecution("bash", `{"command":"sleep 100"}`)
	live.SetArgsComplete()
	live.SetStatus(ToolRunning)
	cv.Render(160)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		cv.InvalidateRunningToolWidgets()
		_ = cv.Render(160)
		_ = engine.buildSnapshot()
	}
}

// BenchmarkLongSessionSteadyRender measures Render() on the fast path (no
// generation change) on a long conversation.
func BenchmarkLongSessionSteadyRender(b *testing.B) {
	_, cv := buildLongSessionEngine(b, 20000)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = cv.Render(160)
	}
}

// BenchmarkLongSessionSteadySceneSnapshot measures buildSnapshot() when nothing
// in the transcript changed (chrome/status updates still build scenes).
func BenchmarkLongSessionSteadySceneSnapshot(b *testing.B) {
	engine, _ := buildLongSessionEngine(b, 20000)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = engine.buildSnapshot()
	}
}

// BenchmarkLongSessionAppendAfterInvalidate measures appending entries while
// the frame cache is invalidated (session restore / replay path).
func BenchmarkLongSessionAppendAfterInvalidate(b *testing.B) {
	_, cv := buildLongSessionEngine(b, 4000)
	cv.SetMaxScrollbackLines(0)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		cv.Invalidate()
		for j := 0; j < 100; j++ {
			cv.AddInfoMessage("restored notice line")
		}
	}
}
