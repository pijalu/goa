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

// joinedText returns the concatenated agent_message text per role from the
// event log (the model exchange as recorded on disk).
func joinedText(events []orchestrator.Event, typ orchestrator.EventType, role string) string {
	var b strings.Builder
	for _, ev := range events {
		if ev.Type != typ || ev.Role != role {
			continue
		}
		s, _ := ev.Payload["text"].(string)
		b.WriteString(s)
	}
	return b.String()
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
		label := fmt.Sprintf("%03d %s %s", i, ev.Type, ev.Role)
		film.Capture(label, sc.frame(), sc.app.subs.statusMsg.Text())
	}
	frames := film.Frames()
	if len(frames) < 2 {
		t.Fatal("no frames captured")
	}

	// 1. The chat viewport is present in every frame and no tab bar appears.
	for i, s := range frames {
		if s.Frame.FindNode("ChatViewport") == nil {
			t.Fatalf("frame %d (%s): chat viewport missing", i, s.Label)
		}
		if s.Frame.FindNode("orchestrator.AgentTabBar") != nil {
			t.Fatalf("frame %d (%s): tab bar must never appear", i, s.Label)
		}
	}

	// 2. The spinner is live while agents stream and cleared at the end.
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

	// 3. The transcript (every chat entry, not only the visible window) carries
	// the recorded exchange exactly once per answer.
	final := frames[len(frames)-1].Frame
	chat := final.FindNode("ChatViewport")
	if chat == nil {
		t.Fatal("final chat viewport missing")
	}
	entries := sc.app.subs.chat.Snapshot()
	if len(entries) == 0 {
		t.Fatal("chat transcript empty")
	}
	contentByRole := map[string]string{}
	labelled := map[string]int{}
	for _, e := range entries {
		role := e.Meta["agent"]
		if role != "" {
			labelled[role]++
		}
		// Thinking legitimately quotes other agents' answers and drafts the
		// agent's own; tool widgets legitimately show file contents that an
		// answer may quote too; another agent may quote the same file line.
		// Uniqueness is a rule for ONE role's CONTENT entries.
		if e.Type == tui.ConsoleAgentMessage {
			contentByRole[role] += e.Text + "\n"
		}
	}
	everything := allText(entries)
	roles := map[string]bool{}
	for _, ev := range events {
		if ev.Type == orchestrator.EventAgentStarted {
			roles[ev.Role] = true
		}
	}
	if len(roles) < 2 {
		t.Fatalf("expected a multi-role run, got %v", roles)
	}
	for role := range roles {
		if labelled[role] == 0 {
			t.Errorf("no chat entry is labelled with role %q (labels: %v)", role, labelled)
		}
	}
	// Every agent's LAST answer (its final agent_finished text) must be in the
	// transcript, each line exactly once — this is what catches both a lost
	// answer and the doubled-answer regression on real data.
	for role := range roles {
		answer := lastFinishedText(events, role)
		if answer == "" {
			continue // crashed / no text (acquire failure)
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
	// The delegate tool widget and the delegated task text are visible.
	if !strings.Contains(everything, "delegate") {
		t.Error("delegate tool widget not visible")
	}
	for role := range roles {
		task, _ := lastAgentStarted(events, role)
		if task == "" {
			continue
		}
		probe := firstWords(task, 4)
		if !strings.Contains(everything, probe) {
			t.Errorf("delegated %s task %q not visible", role, probe)
		}
	}
	// 4. Footer stats: every role row with provider/model, view Finished.
	footer := final.FindNode("Footer")
	if footer == nil {
		t.Fatal("footer missing from final frame")
	}
	view := sc.app.subs.agentView
	if view == nil || !view.Finished() {
		t.Fatal("view not finished after run_finished")
	}
	if view.Failed() {
		t.Error("view marked failed although run_finished ok=true")
	}
	rows := view.Rows()
	if len(rows) != len(roles) {
		t.Errorf("stats rows = %d, want one per role (%d): %+v", len(rows), len(roles), rows)
	}
	for _, row := range rows {
		if row.Provider == "" || row.Model == "" {
			t.Errorf("row %s lacks provider/model: %+v", row.Role, row)
		}
		if !strings.Contains(strings.ToLower(footer.Text), strings.ToLower(row.Label)+":") {
			t.Errorf("footer does not list %q: %q", row.Label, footer.Text)
		}
	}
	// Orchestrator turns on screen == turns recorded on disk (persistent handle).
	orchTurns := lastStat(events, "orchestrator", "turns")
	for _, row := range rows {
		if row.Role == "orchestrator" && orchTurns > 0 && row.Turns != orchTurns {
			t.Errorf("orchestrator row turns = %d, want %d (stats table must show the persistent handle's turns)", row.Turns, orchTurns)
		}
	}

	// 5. Artifacts for human review next to the event log.
	dir := filepath.Dir(path)
	if err := os.WriteFile(filepath.Join(dir, "filmstrip.txt"), []byte(film.Render()), 0o644); err != nil {
		t.Fatalf("write filmstrip: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "final-frame.txt"), []byte(final.Dump()), 0o644); err != nil {
		t.Fatalf("write final frame: %v", err)
	}
	t.Logf("filmstrip: %d frames, %d live-status steps → %s", len(frames), live, filepath.Join(dir, "filmstrip.txt"))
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
