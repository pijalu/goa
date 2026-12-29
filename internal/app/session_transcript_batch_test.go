// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
)

// batchTestTerm is a mutex-guarded Terminal safe with RunLoops renderLoop writes.
type batchTestTerm struct {
	mu      sync.Mutex
	w, h    int
	writes  []string
	onInput func(string)
}

func (t *batchTestTerm) Start(onInput func(string), _ func()) {
	t.mu.Lock()
	t.onInput = onInput
	t.mu.Unlock()
}
func (t *batchTestTerm) Stop() {}
func (t *batchTestTerm) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.writes = append(t.writes, string(p))
	t.mu.Unlock()
	return len(p), nil
}
func (t *batchTestTerm) WriteString(s string) { _, _ = t.Write([]byte(s)) }
func (t *batchTestTerm) Size() (int, int)     { return t.w, t.h }
func (t *batchTestTerm) SetRaw() (func(), error) {
	return func() {}, nil
}
func (t *batchTestTerm) HideCursor()       {}
func (t *batchTestTerm) ShowCursor()       {}
func (t *batchTestTerm) ClearScreen()      {}
func (t *batchTestTerm) SetTitle(_ string) {}

func (t *batchTestTerm) wipeCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, w := range t.writes {
		n += strings.Count(w, "\x1b[3J")
	}
	return n
}

func setupBatchTestApp(t *testing.T) (*App, *tui.TUI, *batchTestTerm) {
	t.Helper()
	term := &batchTestTerm{w: 120, h: 30}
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
	a := New(subs)
	return a, engine, term
}

func syntheticBatchEvents(turns int) []agentic.OutputEvent {
	var evs []agentic.OutputEvent
	for t := 0; t < turns; t++ {
		evs = append(evs, agentic.OutputEvent{
			Type: agentic.EventContent, Role: agentic.User, Text: fmt.Sprintf("USER_PROMPT_%d", t),
		})
		evs = append(evs, agentic.OutputEvent{Type: agentic.EventStateChange, State: agentic.StateThinking})
		for k := 0; k < 15; k++ {
			evs = append(evs, agentic.OutputEvent{
				Type: agentic.EventContent, Role: agentic.Assistant, State: agentic.StateThinking,
				Text: fmt.Sprintf("th-%d-%02d|", t, k),
			})
		}
		evs = append(evs, agentic.OutputEvent{Type: agentic.EventStateChange, State: agentic.StateContent})
		for k := 0; k < 30; k++ {
			evs = append(evs, agentic.OutputEvent{
				Type: agentic.EventContent, Role: agentic.Assistant, State: agentic.StateContent,
				Text: fmt.Sprintf("an-%d-%02d|", t, k),
			})
		}
		id := fmt.Sprintf("tc-%d", t)
		evs = append(evs,
			agentic.OutputEvent{Type: agentic.EventToolCall, ToolCallID: id, ToolName: "bash", ToolInput: "echo hi", IsDelta: false},
			agentic.OutputEvent{Type: agentic.EventToolStart, ToolCallID: id, ToolName: "bash"},
			agentic.OutputEvent{Type: agentic.EventToolProgress, ToolCallID: id, ToolName: "bash", Text: "working"},
			agentic.OutputEvent{Type: agentic.EventToolResult, ToolCallID: id, ToolName: "bash", Text: "ok"},
			agentic.OutputEvent{Type: agentic.EventProgress, Text: "Reconnecting stream..."},
			agentic.OutputEvent{Type: agentic.EventCompactionProgress, Timings: &agentic.TokenTimings{PredictedN: 42, PredictedMs: 1200}},
			*tokenStatsEvent(1000+t*10, 50, false),
		)
		if t == turns/2 {
			evs = append(evs, agentic.OutputEvent{Type: agentic.EventEnd})
		}
	}
	// One orphaned tool call without result: batch end must settle it.
	evs = append(evs, agentic.OutputEvent{Type: agentic.EventToolCall, ToolCallID: "orphan-1", ToolName: "bash", ToolInput: "sleep 99", IsDelta: false})
	return evs
}

func expectedTurnStrings(turns int) (users, thinks, answers []string) {
	for t := 0; t < turns; t++ {
		users = append(users, fmt.Sprintf("USER_PROMPT_%d", t))
		var th, an strings.Builder
		for k := 0; k < 15; k++ {
			fmt.Fprintf(&th, "th-%d-%02d|", t, k)
		}
		for k := 0; k < 30; k++ {
			fmt.Fprintf(&an, "an-%d-%02d|", t, k)
		}
		thinks = append(thinks, th.String())
		answers = append(answers, an.String())
	}
	return users, thinks, answers
}

type chatEntrySnapshot struct {
	kind tui.ConsoleItemType
	text string
}

func snapshotChatEntries(chat *tui.ChatViewport) []chatEntrySnapshot {
	var out []chatEntrySnapshot
	chat.Conversation.ForEach(func(e tui.MessageEntry) {
		out = append(out, chatEntrySnapshot{kind: e.Data.Type, text: e.Data.Text})
	})
	return out
}

func joinEntryText(entries []chatEntrySnapshot) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e.text)
		b.WriteByte('\n')
	}
	return b.String()
}

func countUserTextOrder(entries []chatEntrySnapshot, users []string) (inOrder bool, count int) {
	idx := 0
	for _, e := range entries {
		if e.kind != tui.ConsoleUserMessage {
			continue
		}
		count++
		if idx < len(users) && e.text == users[idx] {
			idx++
		}
	}
	return idx == len(users), count
}

func assertTranscriptComplete(t *testing.T, entries []chatEntrySnapshot, turns int) {
	t.Helper()
	users, thinks, answers := expectedTurnStrings(turns)
	joined := joinEntryText(entries)
	if strings.Contains(joined, "OLD_SESSION_SENTINEL_MESSAGE") {
		t.Error("old session content survived batch replay — chat was not cleared atomically")
	}
	inOrder, userCount := countUserTextOrder(entries, users)
	if !inOrder || userCount != len(users) {
		t.Errorf("user prompts not all present in exact order: inOrder=%v count=%d want %d", inOrder, userCount, len(users))
	}
	prevPos := -1
	for i := 0; i < turns; i++ {
		if !strings.Contains(joined, thinks[i]) {
			t.Errorf("turn %d thinking run missing or fragmented", i)
		}
		pos := strings.Index(joined, answers[i])
		if pos < 0 {
			t.Errorf("turn %d answer run missing or fragmented", i)
			continue
		}
		if pos <= prevPos {
			t.Errorf("turn %d answer appears out of order (pos=%d prev=%d)", i, pos, prevPos)
		}
		prevPos = pos
	}
}

func countUnsettledTools(chat *tui.ChatViewport) int {
	n := 0
	for _, c := range chat.Children() {
		if tc, ok := c.(*tui.ToolExecutionComponent); ok {
			if tc.Status() == tui.ToolPending || tc.Status() == tui.ToolRunning {
				n++
			}
		}
	}
	return n
}

func TestReplayBatchRendersTranscriptInOrderAndClearsStatus(t *testing.T) {
	a, engine, term := setupBatchTestApp(t)
	subs := a.subs

	st := openTestUsageStore(t)
	a.usageStore = st
	a.usageStoreTried = true

	engine.ApplySync(func() {
		subs.chat.AddSystemMessage("OLD_SESSION_SENTINEL_MESSAGE")
		subs.statusMsg.Show("old session spinner")
	})

	events := syntheticBatchEvents(20)
	const turns = 20

	ctx := coreContextForCommand(subs, a)
	br, ok := any(ctx).(interface {
		ReplaySessionTranscript([]agentic.OutputEvent, func()) bool
	})
	if !ok {
		t.Fatal("core.Context does not implement ReplaySessionTranscript batch interface")
	}

	var (
		onDoneEntries []chatEntrySnapshot
		wipesAtDone   int
		statusAtDone  string
	)
	accepted := br.ReplaySessionTranscript(events, func() {
		// Runs inside batch on commandLoop: transcript must already be complete.
		onDoneEntries = snapshotChatEntries(subs.chat)
		wipesAtDone = term.wipeCount()
		statusAtDone = subs.statusMsg.Text()
	})
	if !accepted {
		t.Fatal("ReplaySessionTranscript returned false on TUI host")
	}
	engine.ApplySync(func() {}) // barrier after batch closure on commandLoop

	assertTranscriptComplete(t, onDoneEntries, turns)
	if statusAtDone != "" {
		t.Errorf("status at onDone = %q, want cleared idle status", statusAtDone)
	}
	if wipesAtDone > 1 {
		t.Errorf("scrollback wipes before onDone = %d, want <= 1 (single clean reset, no mid-batch wipe storm)", wipesAtDone)
	}

	var (
		statusText    string
		unsettled     int
		liveShowWorks bool
	)
	engine.ApplySync(func() {
		statusText = subs.statusMsg.Text()
		unsettled = countUnsettledTools(subs.chat)
		subs.statusMsg.Show("live prompt after restore")
		liveShowWorks = subs.statusMsg.Text() == "live prompt after restore" && subs.statusMsg.IsVisible()
		subs.statusMsg.Clear()
	})
	if statusText != "" || !liveShowWorks {
		t.Errorf("post-restore status idle=%v next-live-Show-works=%v", statusText == "", liveShowWorks)
	}
	if unsettled != 0 {
		t.Errorf("post-restore unsettled (pending/running) tool widgets = %d, want 0", unsettled)
	}
	if n := usageTurnCount(t, st); n != 0 {
		t.Errorf("batch replay wrote %d rows to usage.db, want 0", n)
	}
	for i, ev := range events {
		if _, hasReplay := ev.Metadata["replay"]; hasReplay {
			t.Fatalf("caller events[%d] Metadata mutated with replay tag", i)
		}
	}
}

func batchStrPtr(s string) *string { return &s }

func TestConsecutiveBatchRestoresPreserveFirstPrompt(t *testing.T) {
	a, engine, _ := setupBatchTestApp(t)
	subs := a.subs
	subs.chat.SetMaxScrollbackLines(300)

	first := syntheticBatchEvents(40)
	engine.ApplySync(func() { a.runTranscriptBatch(first, nil) })
	engine.RenderNow()
	engine.RenderNow()

	const earlyMarker = "SECOND_RESTORE_FIRST_USER_PROMPT_KEEP"
	second := append([]agentic.OutputEvent{{
		Type: agentic.EventContent, Role: agentic.User, Text: earlyMarker,
	}}, syntheticBatchEvents(40)...)
	engine.ApplySync(func() { a.runTranscriptBatch(second, nil) })
	engine.RenderNow() // first post-clear slow-path render runs scrollback trim

	var joined string
	engine.ApplySync(func() { joined = joinEntryText(snapshotChatEntries(subs.chat)) })
	if !strings.Contains(joined, earlyMarker) {
		t.Errorf("first prompt of second batch restore evicted under previous session's scrollback watermark (entries text len=%d)", len(joined))
	}
}

func TestRunAgentEventReaderPreservesEventAndGoalOrder(t *testing.T) {
	subs := testSubsystems() // nil tuiEngine → a.apply runs inline on reader goroutine
	a := New(subs)
	ch := make(chan event.AgentEvent, 64)
	const n = 64
	for i := 0; i < n; i++ {
		ch <- event.AgentEvent{
			Event: agentic.OutputEvent{
				Type: agentic.EventContent, Role: agentic.User,
				Text:     fmt.Sprintf("reader-ev-%02d", i),
				Metadata: map[string]string{"replay": "true"},
			},
			GoalUpdate: &event.GoalUpdate{
				Snapshot: &goal.GoalSnapshot{Objective: fmt.Sprintf("g-%d", i), TerminalReason: batchStrPtr(fmt.Sprintf("reason-%02d", i))},
				Change:   &goal.GoalChange{Kind: goal.GoalChangeCompletion},
			},
		}
	}
	close(ch)
	done := make(chan struct{})
	defer close(done)
	a.runAgentEventReader(done, ch) // drains buffered ch and returns on closed ch

	var got []string
	subs.chat.Conversation.ForEach(func(e tui.MessageEntry) {
		if e.Data.Type == tui.ConsoleUserMessage {
			got = append(got, e.Data.Text)
		}
	})
	if len(got) != n {
		t.Fatalf("delivered user events = %d, want %d", len(got), n)
	}
	for i, text := range got {
		want := fmt.Sprintf("reader-ev-%02d", i)
		if text != want {
			t.Fatalf("user event %d = %q, want %q (order changed)", i, text, want)
		}
	}
	if a.goalCompletionHandoff == nil || *a.goalCompletionHandoff != "reason-63" {
		t.Errorf("last GoalUpdate not applied: goalCompletionHandoff = %v, want %q", a.goalCompletionHandoff, "reason-63")
	}
}

func writeSessionJSONLAt(t *testing.T, sessionsDir, name string, events []agentic.OutputEvent) {
	t.Helper()
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll sessions: %v", err)
	}
	f, err := os.Create(filepath.Join(sessionsDir, name+".jsonl"))
	if err != nil {
		t.Fatalf("Create session file: %v", err)
	}
	enc := json.NewEncoder(f)
	for _, ev := range events {
		if err := enc.Encode(ev); err != nil {
			_ = f.Close()
			t.Fatalf("encode event: %v", err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close session file: %v", err)
	}
}

func TestSessionRestoreEndToEndKeepsInputResponsiveAndOrder(t *testing.T) {
	dir := t.TempDir()
	ssDir := filepath.Join(dir, ".goa")
	ss := core.NewSessionStore(ssDir)

	events := syntheticBatchEvents(150) // ~10k events on disk
	writeSessionJSONLAt(t, filepath.Join(ssDir, "sessions"), "batch-e2e", events)

	a, engine, term := setupBatchTestApp(t)
	subs := a.subs
	subs.sessionStore = ss
	st := openTestUsageStore(t)
	a.usageStore = st
	a.usageStoreTried = true

	done := make(chan struct{})
	defer close(done)
	go a.runChatEventReader(done, subs.events.Chat)

	engine.ApplySync(func() { subs.chat.AddSystemMessage("OLD_SESSION_SENTINEL_MESSAGE") })

	cmd := &commands.SessionCommand{}
	args := []string{"restore", "batch-e2e"}
	label := core.AsyncHintOf(cmd, args)
	if label == "" {
		t.Fatal("SessionCommand.AsyncHint must opt named restore into async execution")
	}

	ctx := coreContextForCommand(subs, a)
	runReturned := make(chan error, 1)
	go func() {
		runReturned <- cmd.Run(ctx, args)
	}()

	// Keystroke latency probe while restore is running (priority inbox + off-loop load).
	start := time.Now()
	term.mu.Lock()
	onInput := term.onInput
	term.mu.Unlock()
	onInput("k")
	engine.ApplySync(func() {})
	echoMS := time.Since(start).Milliseconds()

	awaitRestoreRun(t, runReturned)
	waitForLoadedSessionFlash(t, engine, subs)

	// Once "Loaded session" flash is visible, ALL transcript must already be rendered
	// (flash is delivered via EventBus.Chat applied after batch on commandLoop).
	var (
		entries   []chatEntrySnapshot
		snapshot  string
		statusTxt string
	)
	engine.ApplySync(func() {
		entries = snapshotChatEntries(subs.chat)
		snapshot = chatSnapshotText(subs.chat)
		statusTxt = subs.statusMsg.Text()
	})

	assertRestoredTranscriptSnapshot(t, snapshot, entries, 150)
	assertRestorePostState(t, statusTxt, echoMS, usageTurnCount(t, st))
}

func awaitRestoreRun(t *testing.T, runReturned <-chan error) {
	t.Helper()
	select {
	case err := <-runReturned:
		if err != nil {
			t.Fatalf("SessionCommand.Run returned error: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("SessionCommand.Run did not return within 15s")
	}
}

func waitForLoadedSessionFlash(t *testing.T, engine *tui.TUI, subs *subsystems) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	foundLoaded := false
	for time.Now().Before(deadline) {
		engine.ApplySync(func() {
			foundLoaded = strings.Contains(chatSnapshotText(subs.chat), "Loaded session: batch-e2e")
		})
		if foundLoaded {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !foundLoaded {
		t.Fatal("never saw 'Loaded session: batch-e2e' flash after restore")
	}
}

func assertRestoredTranscriptSnapshot(t *testing.T, snapshot string, entries []chatEntrySnapshot, turns int) {
	t.Helper()
	if strings.Contains(snapshot, "OLD_SESSION_SENTINEL_MESSAGE") {
		t.Error("old chat content still present after session restore")
	}
	users, _, answers := expectedTurnStrings(turns)
	joined := joinEntryText(entries)
	for turn := 0; turn < turns; turn++ {
		if !strings.Contains(snapshot, users[turn]) {
			t.Fatalf("missing user prompt %d after restore", turn)
		}
		if !strings.Contains(joined, answers[turn]) {
			t.Fatalf("missing full answer run %d after restore", turn)
		}
	}
}

func assertRestorePostState(t *testing.T, statusTxt string, echoMS int64, persistedUsageRows int) {
	t.Helper()
	if statusTxt != "" {
		t.Errorf("post-restore status text = %q, want idle empty", statusTxt)
	}
	if echoMS > 500 {
		t.Errorf("keystroke echo round-trip during restore = %dms, want <500ms (input blocked during restore)", echoMS)
	}
	if persistedUsageRows != 0 {
		t.Errorf("restore wrote %d rows to usage.db, want 0", persistedUsageRows)
	}
}

func contentDeltaRun(role agentic.Role, state agentic.OutputState, prefix string, n int) []agentic.OutputEvent {
	out := make([]agentic.OutputEvent, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, agentic.OutputEvent{
			Type: agentic.EventContent, Role: role, State: state,
			Text: fmt.Sprintf("%s%d|", prefix, i),
		})
	}
	return out
}

func assertSliceBoundsContiguous(t *testing.T, bounds [][2]int, total int) {
	t.Helper()
	prev := 0
	for i, b := range bounds {
		if b[0] != prev || b[1] <= b[0] {
			t.Fatalf("bounds[%d] = %v not contiguous after %d", i, b, prev)
		}
		prev = b[1]
	}
	if prev != total {
		t.Fatalf("bounds end = %d, want total %d", prev, total)
	}
}

func TestTranscriptEventSliceBoundsKeepDeltaRunsWhole(t *testing.T) {
	var events []agentic.OutputEvent
	for i := 0; i < 30; i++ {
		events = append(events, agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: fmt.Sprintf("u%d", i)})
		events = append(events, contentDeltaRun(agentic.Assistant, agentic.StateThinking, "th", 11)...)
		events = append(events, contentDeltaRun(agentic.Assistant, agentic.StateContent, "an", 13)...)
	}
	events = append(events, contentDeltaRun(agentic.Assistant, agentic.StateContent, "big", 1200)...)

	const chunk = 17
	bounds := transcriptEventSliceBounds(events, chunk)
	assertSliceBoundsContiguous(t, bounds, len(events))
	if len(bounds) < 20 {
		t.Fatalf("bounds count = %d, want many slices for %d events at chunk %d", len(bounds), len(events), chunk)
	}
	for _, b := range bounds {
		end := b[1]
		if end >= len(events) || end <= 0 {
			continue
		}
		if sameThinkingDelta(&events[end], events[end-1].State == agentic.StateThinking) {
			t.Fatalf("slice boundary %d splits a coalescible delta run", end)
		}
	}
}

func measureChunkedInputProbes(term *batchTestTerm, engine *tui.TUI, subs *subsystems, count int) (int64, error) {
	term.mu.Lock()
	onInput := term.onInput
	term.mu.Unlock()
	var maxMS int64
	for i := 0; i < count; i++ {
		tok := fmt.Sprintf("z%dq", i)
		start := time.Now()
		for _, r := range tok {
			onInput(string(r))
		}
		var text string
		engine.ApplySync(func() { text = subs.inputEditor.Text() })
		ms := time.Since(start).Milliseconds()
		if !strings.Contains(text, tok) {
			return maxMS, fmt.Errorf("probe %d editor text = %q missing %q", i, text, tok)
		}
		if ms > maxMS {
			maxMS = ms
		}
		for range tok {
			onInput("\x7f")
		}
		engine.ApplySync(func() {})
	}
	return maxMS, nil
}

func TestChunkedReplayFromCommandLoopYieldsInputAndKeepsOneWipe(t *testing.T) {
	a, engine, term := setupBatchTestApp(t)
	subs := a.subs
	const turns = 40
	events := syntheticBatchEvents(turns)

	doneCh := make(chan struct{})
	var (
		onDoneEntries []chatEntrySnapshot
		wipesAtDone   int
		statusAtDone  string
	)
	engine.ApplySync(func() {
		a.replaySessionTranscript(events, func() {
			onDoneEntries = snapshotChatEntries(subs.chat)
			wipesAtDone = term.wipeCount()
			statusAtDone = subs.statusMsg.Text()
			close(doneCh)
		})
	})

	maxProbeMS, probeErr := measureChunkedInputProbes(term, engine, subs, 4)
	select {
	case <-doneCh:
	case <-time.After(10 * time.Second):
		t.Fatal("chunked replay onDone never fired")
	}
	engine.ApplySync(func() {})

	if probeErr != nil {
		t.Error(probeErr)
	}
	if maxProbeMS > 500 {
		t.Errorf("input round-trip during chunked replay = %dms, want <500ms", maxProbeMS)
	}
	assertTranscriptComplete(t, onDoneEntries, turns)
	if statusAtDone != "" {
		t.Errorf("status at onDone = %q, want empty idle status", statusAtDone)
	}
	if wipesAtDone > 1 {
		t.Errorf("scrollback wipes before onDone = %d, want <= 1", wipesAtDone)
	}
	engine.ApplySync(func() {
		if a.replayBatch {
			t.Error("a.replayBatch still true after chunked replay finished")
		}
	})
}
