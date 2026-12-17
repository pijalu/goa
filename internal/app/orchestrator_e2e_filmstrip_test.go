// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

// loadOrchEventLog parses a real run's events.jsonl (the on-disk source of
// truth written by core/orchestrator's durable sink).
func loadOrchEventLog(t *testing.T, path string) []orchestrator.Event {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open event log: %v", err)
	}
	defer f.Close()
	var events []orchestrator.Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1024*1024), 16*1024*1024)
	for sc.Scan() {
		var ev orchestrator.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("parse event: %v", err)
		}
		events = append(events, ev)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("read event log: %v", err)
	}
	return events
}

// TestOrchestratorE2E_FilmstripReplay replays a REAL orchestration run's
// event log (GOA_ORCH_EVENTS=<run>/events.jsonl, skipped when unset) through
// the production TUI handler (translateOrchEvent → handleOrchViewEvent on the
// command loop) and records one Filmstrip frame per event. It asserts the
// messages the user actually sees match the recorded exchange:
//   - every role's streamed answer is rendered under its role label;
//   - the orchestrator's final answer and the reviewer's verdict are visible;
//   - the delegate tool widget and the delegated task are visible;
//   - the footer stats table lists every role with its provider/model;
//   - the status spinner is live mid-run and cleared after run_finished;
//   - no per-chunk duplicate lines, no tab bar, the view ends Finished (not
//     Failed) with the orchestrator's turn count equal to its turns on disk.
//
// It also writes filmstrip.txt (ANSI-free transcript of every step) and
// final-frame.txt next to the event log for human review.
func TestOrchestratorE2E_FilmstripReplay(t *testing.T) {
	path := os.Getenv("GOA_ORCH_EVENTS")
	if path == "" {
		t.Skip("GOA_ORCH_EVENTS not set — point it at a real run's events.jsonl")
	}
	events := loadOrchEventLog(t, path)
	if len(events) < 3 {
		t.Fatalf("event log too short (%d events)", len(events))
	}

	sc, film := replayOrchFilmstrip(t, events)
	frames := film.Frames()
	assertFilmstripFrames(t, frames)
	live := assertFilmstripSpinner(t, film)

	roles := startedRoles(events)
	if len(roles) < 2 {
		t.Fatalf("expected a multi-role run, got %v", roles)
	}
	final := frames[len(frames)-1].Frame
	assertTranscriptMatchesLog(t, events, roles, sc.app.subs.chat.Snapshot(), final)
	assertFooterAndViewState(t, events, roles, sc, final)

	// Artifacts for human review next to the event log.
	dir := filepath.Dir(path)
	if err := os.WriteFile(filepath.Join(dir, "filmstrip.txt"), []byte(film.Render()), 0o644); err != nil {
		t.Fatalf("write filmstrip: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "final-frame.txt"), []byte(final.Dump()), 0o644); err != nil {
		t.Fatalf("write final frame: %v", err)
	}
	t.Logf("filmstrip: %d frames, %d live-status steps → %s", len(frames), live, filepath.Join(dir, "filmstrip.txt"))
}

// replayOrchFilmstrip drives the production handler with every event of the
// log on the command loop and captures one frame per event.
func replayOrchFilmstrip(t *testing.T, events []orchestrator.Event) (*orchViewScenario, *tui.Filmstrip) {
	t.Helper()
	sc := newOrchViewScenario(t, 140, 45)
	sc.app.attachOrchView(newFakeOrchSource())
	sc.flush()

	film := tui.NewFilmstrip()
	film.Capture("pre-run", sc.frame(), "")
	for i, ev := range events {
		ne, ok := translateOrchEvent(ev)
		if !ok {
			continue
		}
		nev := ne
		sc.engine.ApplySync(func() {
			sc.app.handleOrchViewEvent(nev)
			sc.app.updateOrchInputPrompt()
			sc.app.updateOrchFooterStats()
		})
		film.Capture(fmt.Sprintf("%03d %s %s", i, ev.Type, ev.Role), sc.frame(), sc.app.subs.statusMsg.Text())
	}
	return sc, film
}

// assertFilmstripFrames: the chat viewport is present in every frame and no
// tab bar ever appears.
func assertFilmstripFrames(t *testing.T, frames []tui.Snapshot) {
	t.Helper()
	if len(frames) < 2 {
		t.Fatal("no frames captured")
	}
	for i, s := range frames {
		if s.Frame.FindNode("ChatViewport") == nil {
			t.Fatalf("frame %d (%s): chat viewport missing", i, s.Label)
		}
		if s.Frame.FindNode("orchestrator.AgentTabBar") != nil {
			t.Fatalf("frame %d (%s): tab bar must never appear", i, s.Label)
		}
	}
}

// assertFilmstripSpinner: the status spinner is live while agents stream and
// cleared after run_finished. Returns the number of live-status steps.
func assertFilmstripSpinner(t *testing.T, film *tui.Filmstrip) int {
	t.Helper()
	trace := film.StatusTrace()
	live := 0
	for _, s := range trace {
		if s != "" {
			live++
		}
	}
	if live == 0 {
		t.Error("status spinner never shown during the run")
	}
	if last := trace[len(trace)-1]; last != "" {
		t.Errorf("spinner not cleared after run_finished: %q", last)
	}
	return live
}

// assertTranscriptMatchesLog: every role is labelled in the transcript, each
// role's final answer is rendered exactly once, the delegate widget and the
// delegated tasks are visible, and the orchestrator's final answer is inside
// the visible window of the final frame.
func assertTranscriptMatchesLog(t *testing.T, events []orchestrator.Event, roles map[string]bool, entries []tui.MessageData, final tui.AgentFrame) {
	t.Helper()
	chat := final.FindNode("ChatViewport")
	if chat == nil {
		t.Fatal("final chat viewport missing")
	}
	if len(entries) == 0 {
		t.Fatal("chat transcript empty")
	}
	contentByRole, labelled := contentByRole(entries)
	everything := allText(entries)
	for role := range roles {
		if labelled[role] == 0 {
			t.Errorf("no chat entry is labelled with role %q (labels: %v)", role, labelled)
		}
		assertAnswerRenderedOnce(t, events, roles, contentByRole, chat, role)
		assertTaskVisible(t, events, everything, role)
	}
	if !strings.Contains(everything, "delegate") {
		t.Error("delegate tool widget not visible")
	}
}

// contentByRole indexes the transcript: the concatenated CONTENT (agent
// message) text per role, and the number of labelled entries per role.
// Thinking legitimately quotes other agents' answers and drafts the agent's
// own; tool widgets legitimately show file contents that an answer may quote
// too; another agent may quote the same file line. Uniqueness is therefore a
// rule for ONE role's content entries only.
func contentByRole(entries []tui.MessageData) (content map[string]string, labelled map[string]int) {
	content, labelled = map[string]string{}, map[string]int{}
	for _, e := range entries {
		if role := e.Meta["agent"]; role != "" {
			labelled[role]++
		}
		if e.Type == tui.ConsoleAgentMessage {
			content[e.Meta["agent"]] += e.Text + "\n"
		}
	}
	return content, labelled
}

// assertAnswerRenderedOnce: the role's LAST answer (its final agent_finished
// text) is in the transcript with every substantive line exactly once — this
// catches both a lost answer and the doubled-answer regression on real data.
func assertAnswerRenderedOnce(t *testing.T, events []orchestrator.Event, roles map[string]bool, contentByRole map[string]string, chat *tui.AgentNode, role string) {
	t.Helper()
	answer := lastFinishedText(events, role)
	if answer == "" {
		return // crashed / no text (acquire failure)
	}
	lines := substantiveLines(answer)
	if len(lines) == 0 {
		t.Fatalf("role %s finished text has no content: %q", role, answer)
	}
	for _, line := range lines {
		if n := strings.Count(contentByRole[role], line); n != 1 {
			t.Errorf("role %s answer line %q appears %d times in its content entries, want 1", role, line, n)
		}
	}
	// The orchestrator's final answer is the last thing rendered: its first
	// line must be inside the visible window, not scrolled away. The chat
	// renders markdown inline code, so compare with backticks stripped.
	if role == "orchestrator" && !strings.Contains(strings.ReplaceAll(chat.Text, "`", ""), strings.ReplaceAll(lines[0], "`", "")) {
		t.Errorf("orchestrator final answer %q not visible in the final frame window", lines[0])
	}
}

func assertTaskVisible(t *testing.T, events []orchestrator.Event, everything, role string) {
	t.Helper()
	task, _ := lastAgentStarted(events, role)
	if task == "" {
		return
	}
	if probe := firstWords(task, 4); !strings.Contains(everything, probe) {
		t.Errorf("delegated %s task %q not visible", role, probe)
	}
}

// assertFooterAndViewState: the footer stats table lists every role with its
// provider/model, the view ends Finished (not Failed), and the orchestrator's
// turn count on screen equals its turns on disk (persistent handle).
func assertFooterAndViewState(t *testing.T, events []orchestrator.Event, roles map[string]bool, sc *orchViewScenario, final tui.AgentFrame) {
	t.Helper()
	footer := final.FindNode("Footer")
	if footer == nil {
		t.Fatal("footer missing from final frame")
	}
	assertViewFinishedOK(t, sc)
	rows := sc.app.subs.agentView.Rows()
	if len(rows) != len(roles) {
		t.Errorf("stats rows = %d, want one per role (%d): %+v", len(rows), len(roles), rows)
	}
	assertFooterRows(t, rows, footer.Text)
	assertOrchestratorTurns(t, events, rows)
}

func assertViewFinishedOK(t *testing.T, sc *orchViewScenario) {
	t.Helper()
	view := sc.app.subs.agentView
	if view == nil || !view.Finished() {
		t.Fatal("view not finished after run_finished")
	}
	if view.Failed() {
		t.Error("view marked failed although run_finished ok=true")
	}
}

// assertFooterRows: every stats row carries its provider/model and is listed
// in the footer (labels compare case-insensitively: the footer capitalises).
func assertFooterRows(t *testing.T, rows []orchpanel.AgentEnhancedRow, footerText string) {
	t.Helper()
	for _, row := range rows {
		if row.Provider == "" || row.Model == "" {
			t.Errorf("row %s lacks provider/model: %+v", row.Role, row)
		}
		if !strings.Contains(strings.ToLower(footerText), strings.ToLower(row.Label)+":") {
			t.Errorf("footer does not list %q: %q", row.Label, footerText)
		}
	}
}

// assertOrchestratorTurns: the orchestrator row shows the persistent handle's
// turn count, equal to the turns recorded on disk.
func assertOrchestratorTurns(t *testing.T, events []orchestrator.Event, rows []orchpanel.AgentEnhancedRow) {
	t.Helper()
	orchTurns := lastStat(events, "orchestrator", "turns")
	if orchTurns == 0 {
		return
	}
	for _, row := range rows {
		if row.Role == "orchestrator" && row.Turns != orchTurns {
			t.Errorf("orchestrator row turns = %d, want %d (stats table must show the persistent handle's turns)", row.Turns, orchTurns)
		}
	}
}

func startedRoles(events []orchestrator.Event) map[string]bool {
	roles := map[string]bool{}
	for _, ev := range events {
		if ev.Type == orchestrator.EventAgentStarted {
			roles[ev.Role] = true
		}
	}
	return roles
}

// allText concatenates every transcript entry (thinking, tools, content) for
// presence probes that are not subject to the content-uniqueness rule.
func allText(entries []tui.MessageData) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

// lastFinishedText returns the last agent_finished text recorded for role
// (the role's final answer; empty when the role crashed).
func lastFinishedText(events []orchestrator.Event, role string) string {
	text := ""
	for _, ev := range events {
		if ev.Type == orchestrator.EventAgentFinished && ev.Role == role {
			text, _ = ev.Payload["text"].(string)
		}
	}
	return text
}

// substantiveLines returns the non-empty, non-fenced lines of s that are long
// enough to be distinctive probes.
func substantiveLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if len(line) < 12 || strings.HasPrefix(line, "```") {
			continue
		}
		out = append(out, line)
	}
	return out
}

func lastAgentStarted(events []orchestrator.Event, role string) (string, string) {
	id, task := "", ""
	for _, ev := range events {
		if ev.Type == orchestrator.EventAgentStarted && ev.Role == role {
			id = ev.AgentID
			task, _ = ev.Payload["task"].(string)
		}
	}
	return task, id
}

func lastStat(events []orchestrator.Event, role, key string) int {
	n := 0
	for _, ev := range events {
		if ev.Type == orchestrator.EventAgentStats && ev.Role == role {
			switch v := ev.Payload[key].(type) {
			case float64:
				n = int(v)
			case int:
				n = v
			}
		}
	}
	return n
}

func firstWords(s string, n int) string {
	fields := strings.Fields(s)
	if len(fields) > n {
		fields = fields[:n]
	}
	return strings.Join(fields, " ")
}
