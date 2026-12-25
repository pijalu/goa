// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"
	"time"

	"github.com/pijalu/goa/tui"
)

type scrollbackTerm struct {
	base     *batchTestTerm
	consumes bool
}

func (t *scrollbackTerm) Start(onInput func(string), onResize func()) {
	t.base.Start(onInput, onResize)
}
func (t *scrollbackTerm) Stop() { t.base.Stop() }
func (t *scrollbackTerm) Write(p []byte) (int, error) {
	t.base.mu.Lock()
	defer t.base.mu.Unlock()
	t.base.writes = append(t.base.writes, string(p))
	return len(p), nil
}
func (t *scrollbackTerm) WriteString(s string) { _, _ = t.Write([]byte(s)) }
func (t *scrollbackTerm) Size() (int, int)     { return t.base.w, t.base.h }
func (t *scrollbackTerm) SetRaw() (func(), error) {
	return t.base.SetRaw()
}
func (t *scrollbackTerm) HideCursor()       {}
func (t *scrollbackTerm) ShowCursor()       {}
func (t *scrollbackTerm) ClearScreen()      {}
func (t *scrollbackTerm) SetTitle(_ string) {}
func (t *scrollbackTerm) ConsumesScrollback() bool {
	return t.consumes
}

func setupScrollbackApp(t *testing.T, consumes bool) (*App, *tui.TUI) {
	t.Helper()
	term := &scrollbackTerm{base: &batchTestTerm{w: 120, h: 30}, consumes: consumes}
	engine := tui.NewTUI(term)
	chat := tui.NewChatViewport()
	inp := tui.NewEditor()
	inp.SetTUI(engine)
	statusMsg := tui.NewStatusMsg()
	statusMsg.SetTUI(engine)
	footer := tui.NewFooter()

	engine.AddChild(chat)
	engine.AddChild(inp)
	engine.SetFocus(inp)
	if err := engine.Start(); err != nil {
		t.Fatalf("engine Start: %v", err)
	}
	engine.RunLoops()
	t.Cleanup(engine.Stop)

	subs := testSubsystems()
	subs.tuiEngine = engine
	subs.chat = chat
	subs.statusMsg = statusMsg
	subs.footer = footer
	subs.inputEditor = inp
	return New(subs), engine
}

func TestChunkedReplayDefersWarmUntilAfterOnDoneForBlocksTerminal(t *testing.T) {
	cases := []struct {
		name           string
		consumes       bool
		wantWarmAtDone bool
	}{
		{"scrollback consumer warms before onDone", true, true},
		{"non-scrollback blocks terminal warms after onDone", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, engine := setupScrollbackApp(t, tc.consumes)
			events := syntheticBatchEvents(60)

			warmDoneAtOnDone := false
			entriesAtOnDone := 0
			doneCh := make(chan struct{})
			go func() {
				defer close(doneCh)
				a.replaySessionTranscript(events, func() {
					warmDoneAtOnDone = a.subs.chat.TotalHeight() > 0
					entriesAtOnDone = a.subs.chat.Len()
				})
			}()
			select {
			case <-doneCh:
			case <-time.After(15 * time.Second):
				t.Fatal("replaySessionTranscript did not finish within 15s")
			}
			finalHeight := 0
			engine.ApplySync(func() { finalHeight = a.subs.chat.TotalHeight() })
			if entriesAtOnDone < 60 {
				t.Fatalf("entries at onDone = %d, want >= 60", entriesAtOnDone)
			}
			if warmDoneAtOnDone != tc.wantWarmAtDone {
				t.Fatalf("warm cache built at onDone = %v, want %v", warmDoneAtOnDone, tc.wantWarmAtDone)
			}
			if finalHeight == 0 {
				t.Fatal("post-replay warm cache was not completed")
			}
		})
	}
}

func TestApplySyncWorkExcludesCommandLoopQueueWait(t *testing.T) {
	_, engine := setupScrollbackApp(t, true)
	started := make(chan struct{})
	slowDone := make(chan struct{})
	go func() {
		engine.ApplySync(func() {
			close(started)
			time.Sleep(120 * time.Millisecond)
		})
		close(slowDone)
	}()
	<-started
	work := applySyncWork(engine, func() { time.Sleep(2 * time.Millisecond) })
	<-slowDone
	if work > 40*time.Millisecond {
		t.Fatalf("applySyncWork measured %v (includes queue wait), want < 40ms", work)
	}
	if work < 2*time.Millisecond {
		t.Fatalf("applySyncWork measured %v, want >= closure execution (2ms)", work)
	}
}
