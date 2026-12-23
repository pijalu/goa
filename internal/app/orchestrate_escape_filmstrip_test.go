// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/tui"
)

// escapeFilmstripTermRows replays the raw ANSI byte stream emitted to the
// terminal through tui.TermEmulator and returns the visible terminal rows —
// what a real user's terminal actually displays (including overlays).
func escapeFilmstripTermRows(sc *uiScenario, h, w int) []string {
	emu := tui.NewTermEmulator(h, w)
	for _, wr := range sc.term.writes {
		emu.Process(wr)
	}
	rows := make([]string, 0, h)
	for r := 0; r < h; r++ {
		rows = append(rows, emu.Visible(r))
	}
	return rows
}

func linesContain(rows []string, substr string) bool {
	for _, row := range rows {
		if strings.Contains(row, substr) {
			return true
		}
	}
	return false
}

func trimNonEmptyLines(rows []string) []string {
	var out []string
	for _, row := range rows {
		if s := strings.TrimRight(row, " "); strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

type escapeEventSummary struct {
	sawRunCancelled   bool
	sawAgentCancelled bool
	sawAgentCrashed   bool
	runOK             bool
}

// drainEscapeRunEvents reads rt.Events() after rt.Done() has closed (Run closes
// the bus before closeDone, so draining is non-blocking and deterministic).
func drainEscapeRunEvents(rt *orchestrator.Runtime) escapeEventSummary {
	var s escapeEventSummary
	for ev := range rt.Events() {
		switch ev.Type {
		case orchestrator.EventAgentFinished:
			outcome, _ := ev.Payload["outcome"].(string)
			if outcome == "cancelled" {
				s.sawAgentCancelled = true
			}
			if outcome == "crashed" {
				s.sawAgentCrashed = true
			}
		case orchestrator.EventRunFinished:
			okFlag, _ := ev.Payload["ok"].(bool)
			s.runOK = okFlag
			if c, _ := ev.Payload["cancelled"].(bool); c {
				s.sawRunCancelled = true
			}
		}
	}
	return s
}

func assertEscapeFilmstripBefore(t *testing.T, f1 tui.AgentFrame, termRows []string) {
	t.Helper()
	if !frameContains(f1, "/orchestrate") {
		t.Errorf("AgentFrame before Esc missing completion popup /orchestrate:\n%s", f1.Dump())
	}
	if frameContains(f1, "orchestration stop requested (Esc)") {
		t.Errorf("stop flash appeared before Esc was pressed:\n%s", f1.Dump())
	}
	if !linesContain(termRows, "/orchestrate") {
		t.Errorf("terminal emulator before Esc missing completion popup /orchestrate:\n%s", strings.Join(termRows, "\n"))
	}
}

func assertEscapeFilmstripAfter(t *testing.T, sc *uiScenario, f2 tui.AgentFrame, termRows []string, topology string) {
	t.Helper()
	if sc.editor.AutoCompActive() {
		t.Errorf("completion popup still active after Esc")
	}
	if sc.editor.Text() != "/" {
		t.Errorf("editor draft = %q after Esc, want preserved %q", sc.editor.Text(), "/")
	}
	joinedFrame := strings.Join(f2.Visible, "\n")
	if !strings.Contains(joinedFrame, "orchestration stop requested (Esc)") {
		t.Errorf("AgentFrame after Esc missing stop flash '⏹ orchestration stop requested (Esc)':\n%s", f2.Dump())
	}
	if strings.Contains(joinedFrame, "crashed") {
		t.Errorf("AgentFrame after Esc mentions 'crashed' for cancelled run:\n%s", f2.Dump())
	}
	joinedTerm := strings.Join(termRows, "\n")
	if !strings.Contains(joinedTerm, "orchestration stop requested (Esc)") {
		t.Errorf("terminal emulator after Esc missing stop flash:\n%s", joinedTerm)
	}
	if strings.Contains(joinedTerm, "/orchestrate:manage") {
		t.Errorf("terminal emulator after Esc still shows completion popup row:\n%s", joinedTerm)
	}
	if strings.Contains(joinedTerm, "crashed") {
		t.Errorf("terminal emulator after Esc shows 'crashed' for %s cancel:\n%s", topology, joinedTerm)
	}
}

func assertEscapeCancelledOutcomes(t *testing.T, rt *orchestrator.Runtime, topology string) {
	t.Helper()
	s := drainEscapeRunEvents(rt)
	if !s.sawRunCancelled || s.runOK {
		t.Errorf("EventRunFinished for %s cancel: sawRunCancelled=%v ok=%v, want cancelled=true ok=false",
			topology, s.sawRunCancelled, s.runOK)
	}
	if !s.sawAgentCancelled || s.sawAgentCrashed {
		t.Errorf("EventAgentFinished for %s cancel: sawAgentCancelled=%v sawAgentCrashed=%v, want cancelled=true crashed=false",
			topology, s.sawAgentCancelled, s.sawAgentCrashed)
	}
	for _, role := range []string{"orchestrator", "executor"} {
		if msg := rt.MessageFor(role); strings.Contains(msg, "DELEGATION FAILED") {
			t.Errorf("role %s recorded DELEGATION FAILED on Esc cancel: %q", role, msg)
		}
	}
}

func runEscapeFilmstripCase(t *testing.T, topology string, width, height int) {
	t.Helper()
	sc := newUIScenario(t, width, height)
	film := sc.filmstrip()
	sc.app.subs.orchActive = orchestrator.NewActiveRuntime()
	sc.editor.OnEscape = func() { sc.app.handleEscape() }
	sc.editor.SetCompleter(escapeProbeCompleter{})
	sc.chat.AddUserMessage(fmt.Sprintf("Run %s orchestration for objective X", topology))

	rt := startBlockingEscapeRun(t, topology)
	t.Cleanup(rt.Cancel)
	sc.app.subs.orchActive.Set(rt)

	sc.engine.SendKey("/")
	if !sc.editor.AutoCompActive() {
		t.Fatalf("setup: expected completion popup active after typing /")
	}
	f1 := captureStage(film, sc, "before-esc-popup-open")
	termBefore := escapeFilmstripTermRows(sc, height, width)
	assertEscapeFilmstripBefore(t, f1, termBefore)

	sc.engine.SendKey("escape")
	select {
	case <-rt.Done():
	case <-time.After(2 * time.Second):
		t.Fatalf("Esc did NOT stop %s orchestration run within 2s", topology)
	}
	sc.engine.ApplySync(func() {})
	f2 := captureStage(film, sc, "after-esc-stopped")
	termAfter := escapeFilmstripTermRows(sc, height, width)
	assertEscapeFilmstripAfter(t, sc, f2, termAfter, topology)
	assertEscapeCancelledOutcomes(t, rt, topology)

	t.Logf("topology=%s width=%d — BEFORE ESC (AgentFrame.Visible, popup open):\n%s",
		topology, width, strings.Join(trimNonEmptyLines(f1.Visible), "\n"))
	t.Logf("AFTER ESC (AgentFrame.Visible, popup closed, stop flash):\n%s",
		strings.Join(trimNonEmptyLines(f2.Visible), "\n"))
	t.Logf("AFTER ESC (TermEmulator replay of real terminal bytes):\n%s",
		strings.Join(trimNonEmptyLines(termAfter), "\n"))
	t.Logf("Filmstrip diffs:\n%s", film.Render())
}

// TestOrchestrateEscapeStopsRun_Filmstrip verifies on real terminal output and
// filmstrip frames that pressing Esc while the completion popup is open closes
// the popup, stops the running orchestration models across topologies, flashes
// the stop notice, preserves the editor draft, and reports cancelled (not
// crashed) agent/run outcomes.
func TestOrchestrateEscapeStopsRun_Filmstrip(t *testing.T) {
	cases := []struct {
		topology      string
		width, height int
	}{
		{topology: "hub", width: 80, height: 30},
		{topology: "hub", width: 153, height: 30},
		{topology: "fanout", width: 80, height: 30},
		{topology: "pipeline", width: 100, height: 30},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s-%dcols", tc.topology, tc.width), func(t *testing.T) {
			runEscapeFilmstripCase(t, tc.topology, tc.width, tc.height)
		})
	}
}
