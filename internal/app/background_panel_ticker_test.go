// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tui"
	bgpanel "github.com/pijalu/goa/tui/background"
)

// TestBackgroundPanelTicker_StaysOutOfScrollback reproduces the reported live
// gh-run-watch panel with both production tickers present: the command marquee
// and an off-screen tool's live strip. Check every frame, not only the final one,
// so a transient splice cannot hide behind the next repaint.
func TestBackgroundPanelTicker_StaysOutOfScrollback(t *testing.T) {
	const (
		width  = 100
		height = 9
	)
	sc := newUIScenario(t, width, height)
	sc.engine.ApplySync(func() {
		tool := sc.chat.AddToolExecution("bash", `{"command":"make e2e"}`)
		tool.SetArgsComplete()
		tool.SetStatus(tui.ToolRunning)
		for i := 0; i < 40; i++ {
			sc.chat.AddSystemMessage(fmt.Sprintf("history row %02d", i))
		}
	})

	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	command := "gh run watch 48028092188 --exit-status --interval 30 && " +
		"gh run watch 48028092338 --exit-status --interval 30 && " +
		"gh run watch 48028092344 --exit-status --interval 30"
	panel := bgpanel.NewPanel(func() []bgpanel.Task {
		return []bgpanel.Task{{ID: "proc-12", Command: command, Status: "running", PID: 19574}}
	})
	panel.SetClock(func() time.Time { return now })
	strip := tui.NewToolLiveStrip(sc.chat)
	sc.engine.ApplySync(func() {
		// Match assembleEngine: off-screen tool strip, panel, editor, footer.
		sc.engine.ReplaceChild(sc.editor, strip)
		sc.engine.ReplaceChild(sc.footer, panel)
		sc.engine.AddChild(sc.editor)
		sc.engine.AddChild(sc.footer)
	})
	sc.engine.RenderNow()
	sc.engine.RenderNow()
	if len(strip.Render(width)) != 1 || !panel.Animating() {
		t.Fatal("fixture must include both production tickers")
	}

	replay := &backgroundTickerReplay{emu: tui.NewTermEmulator(height, width), term: sc.term, height: height}
	assertBackgroundTickerFrame(t, replay, panel, width, "initial")
	sc.apply(&agentic.OutputEvent{Type: agentic.EventStateChange, State: agentic.StateContent})
	assertBackgroundTickerFrame(t, replay, panel, width, "status")
	sc.apply(contentDelta("answer before steering\n"))
	sc.engine.ApplySync(func() { sc.app.subs.steeringChrome.Add("review the ticker") })
	sc.engine.RenderNow()
	assertBackgroundTickerFrame(t, replay, panel, width, "steering visible")

	// The reported frame drained steering: chrome shrank while a multiline user
	// message entered the transcript. Keep its text distinct from panel markers.
	now = now.Add(150 * time.Millisecond)
	sc.apply(&agentic.OutputEvent{
		Type: agentic.EventContent, Role: agentic.User, State: agentic.StateContent,
		Text:     "review the ticker\nfirst detail\nsecond detail\nthird detail\nfourth detail",
		Metadata: map[string]string{"steering_drained": "true"},
	})
	assertBackgroundTickerFrame(t, replay, panel, width, "steering drained")
	sc.apply(&agentic.OutputEvent{Type: agentic.EventStateChange, State: agentic.StateIdle})
	assertBackgroundTickerFrame(t, replay, panel, width, "steering idle")
	sc.apply(&agentic.OutputEvent{Type: agentic.EventStateChange, State: agentic.StateContent})
	assertBackgroundTickerFrame(t, replay, panel, width, "stream resumed")
	for tick := 0; tick < 180; tick++ {
		now = now.Add(150 * time.Millisecond)
		sc.engine.RenderNow()
		assertBackgroundTickerFrame(t, replay, panel, width, fmt.Sprintf("tick %d", tick))
		if tick%3 == 0 {
			sc.apply(contentDelta(fmt.Sprintf("stream row %03d\n", tick)))
			assertBackgroundTickerFrame(t, replay, panel, width, fmt.Sprintf("stream %d", tick))
		}
	}

	for _, row := range replay.emu.Scrollback() {
		plain := ansi.Strip(row)
		if strings.Contains(plain, "Background (") || strings.Contains(plain, "proc-12") {
			t.Fatalf("live panel leaked into scrollback: %q", plain)
		}
	}
	assertCompleteBackgroundPanel(t, replay.Screen(), panel.Render(width))
	for i := 0; i < 40; i++ {
		assertTerminalTextOnce(t, replay, fmt.Sprintf("history row %02d", i))
	}
	for tick := 0; tick < 180; tick += 3 {
		assertTerminalTextOnce(t, replay, fmt.Sprintf("stream row %03d", tick))
	}
}

type backgroundTickerReplay struct {
	emu    *tui.TermEmulator
	term   *testTerminal
	next   int
	height int
}

func (r *backgroundTickerReplay) Screen() string {
	for ; r.next < len(r.term.writes); r.next++ {
		r.emu.Process(r.term.writes[r.next])
	}
	visible := make([]string, r.height)
	for row := range visible {
		visible[row] = ansi.Strip(r.emu.Visible(row))
	}
	return strings.Join(visible, "\n")
}

func assertBackgroundTickerFrame(t *testing.T, replay *backgroundTickerReplay, panel *bgpanel.Panel, width int, label string) {
	t.Helper()
	screen := replay.Screen()
	if got := strings.Count(screen, "Background (1)"); got > 1 {
		t.Fatalf("%s: panel title appears %d times:\n%s", label, got, screen)
	}
	wantRow := ansi.Strip(panel.Render(width)[1])
	for row, line := range strings.Split(screen, "\n") {
		if strings.Contains(line, "proc-12") && line != wantRow {
			t.Fatalf("%s: task row %d was spliced with another frame:\n got %q\nwant %q\nscreen:\n%s", label, row+1, line, wantRow, screen)
		}
	}
}

func assertTerminalTextOnce(t *testing.T, replay *backgroundTickerReplay, want string) {
	t.Helper()
	rows := append([]string{}, replay.emu.Scrollback()...)
	for row := 0; row < replay.height; row++ {
		rows = append(rows, replay.emu.Visible(row))
	}
	if got := strings.Count(ansi.Strip(strings.Join(rows, "\n")), want); got != 1 {
		t.Fatalf("transcript text %q appears %d times across terminal, want 1", want, got)
	}
}

func assertCompleteBackgroundPanel(t *testing.T, screen string, lines []string) {
	t.Helper()
	for i, want := range lines {
		if got := strings.Count(screen, ansi.Strip(want)); got != 1 {
			t.Fatalf("panel line %d appears %d times on final screen, want 1:\n%s", i, got, screen)
		}
	}
}
