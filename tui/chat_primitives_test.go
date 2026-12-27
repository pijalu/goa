// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestClarifyCardSnapshotValues(t *testing.T) {
	card := NewClosedClarifyCard(" Title ", " Sum ", " Pick? ", []string{"a", "b"})
	card.SetProgress(2, 3)
	snap := card.Snapshot()
	if snap.Title != "Title" || snap.Summary != "Sum" || snap.Question != "Pick?" {
		t.Fatalf("unexpected text snapshot: %+v", snap)
	}
	if !snap.Closed || snap.Step != 2 || snap.Total != 3 || !reflect.DeepEqual(snap.Options, []string{"a", "b"}) {
		t.Fatalf("unexpected flags/options: %+v", snap)
	}
	snap.Options[0] = "mutated"
	if card.Options()[0] != "a" {
		t.Fatal("Snapshot Options aliases card options")
	}
	var nilCard *ClarifyCard
	if got := nilCard.Snapshot(); got.Title != "" || len(got.Options) != 0 {
		t.Fatalf("nil card snapshot = %+v, want zero value", got)
	}
}

func TestIsTokenStartExported(t *testing.T) {
	text := `alice@example x @f "p" 'q' =r (s [t` + "\t" + `@u` + "\n" + `@v`
	for _, delim := range []string{" ", "\t", "\n", `"`, `'`, "=", "(", "["} {
		s := delim + "@x"
		if !IsTokenStart(s, len(delim)) {
			t.Errorf("IsTokenStart after %q = false, want true", delim)
		}
	}
	at := strings.Index(text, "@")
	if IsTokenStart(text, at) {
		t.Error("alice@example @ must not be a token start")
	}
	if !IsTokenStart("@start", 0) {
		t.Error("index 0 must be token start")
	}
	if IsTokenStart("abc", 99) {
		t.Error("index > len(text) must be false")
	}
}

func TestAddUserMessageMetaAndRemoveByID(t *testing.T) {
	cv, id3 := seedUserMessagesWithMeta(t)
	cv.Render(80) // populate render caches
	assertSnapshotMetaDefensivelyCopied(t, cv)
	assertRemoveByIDOutcome(t, cv, id3)
	assertRenderKeepsRemainingEntry(t, cv)
	assertNextIDStaysMonotonic(t, cv, id3)

	// Conversation-level RemoveByID also keeps nextID monotonic and compacts cleanly.
	assertConversationRemoveByIDMonotonic(t)
}

// seedUserMessagesWithMeta adds three user messages (the first with Meta copied
// from a map that is then mutated) and requires the ids to advance by one.
func seedUserMessagesWithMeta(t *testing.T) (*ChatViewport, int) {
	t.Helper()
	cv := NewChatViewport()
	meta := map[string]string{"goa_client_request_id": "crid-123"}
	id1 := cv.AddUserMessageMeta("", meta)
	meta["goa_client_request_id"] = "mutated"

	cv.AddUserMessage("second")
	id3 := cv.AddUserMessageMeta("third", nil)
	if id1 <= 0 || id3 != id1+2 {
		t.Fatalf("unexpected ids id1=%d id3=%d", id1, id3)
	}
	return cv, id3
}

// assertSnapshotMetaDefensivelyCopied requires Snapshot to copy Meta and plain
// messages to leave Meta nil.
func assertSnapshotMetaDefensivelyCopied(t *testing.T, cv *ChatViewport) {
	t.Helper()
	snap := cv.Snapshot()
	if len(snap) != 3 || snap[0].Meta["goa_client_request_id"] != "crid-123" {
		t.Fatalf("snapshot meta not defensively copied: %+v", snap)
	}
	if snap[1].Meta != nil {
		t.Fatalf("AddUserMessage should leave Meta nil, got %v", snap[1].Meta)
	}
}

// assertRemoveByIDOutcome requires removing one message, rejecting repeated and
// unknown ids, and shrinking Len accordingly.
func assertRemoveByIDOutcome(t *testing.T, cv *ChatViewport, id3 int) {
	t.Helper()
	if !cv.RemoveByID(id3) {
		t.Fatal("RemoveByID(id3) = false, want true")
	}
	if cv.RemoveByID(id3) {
		t.Fatal("RemoveByID returned true for an already removed ID")
	}
	if cv.RemoveByID(99999) {
		t.Fatal("RemoveByID returned true for an absent ID")
	}
	if cv.Len() != 2 {
		t.Fatalf("Len = %d, want 2", cv.Len())
	}
}

// assertRenderKeepsRemainingEntry requires rendering to keep surviving entries.
func assertRenderKeepsRemainingEntry(t *testing.T, cv *ChatViewport) {
	t.Helper()
	lines := strings.Join(cv.Render(80), "\n")
	if !strings.Contains(lines, "second") {
		t.Fatalf("rendered output lost remaining entry: %q", lines)
	}
}

// assertNextIDStaysMonotonic requires a message added after removal to get a
// fresh id beyond the removed one.
func assertNextIDStaysMonotonic(t *testing.T, cv *ChatViewport, id3 int) {
	t.Helper()
	idNext := cv.AddUserMessageMeta("after-remove", nil)
	if idNext <= id3 {
		t.Fatalf("nextID reused/shrank: idNext=%d after id3=%d", idNext, id3)
	}
}

// assertConversationRemoveByIDMonotonic requires Conversation.RemoveByID to
// compact while keeping ids strictly increasing.
func assertConversationRemoveByIDMonotonic(t *testing.T) {
	t.Helper()
	conv := NewConversation()
	a := conv.Append(MessageEntry{Data: MessageData{Type: ConsoleUserMessage, Text: "a"}})
	b := conv.Append(MessageEntry{Data: MessageData{Type: ConsoleUserMessage, Text: "b"}})
	c := conv.Append(MessageEntry{Data: MessageData{Type: ConsoleUserMessage, Text: "c"}})
	if !conv.RemoveByID(b) || conv.Len() != 2 {
		t.Fatalf("conv.RemoveByID(b) failed: len=%d", conv.Len())
	}
	got := conv.Snapshot()
	if got[0].ID != a || got[1].ID != c {
		t.Fatalf("remaining order wrong: %+v", got)
	}
	d := conv.Append(MessageEntry{Data: MessageData{Type: ConsoleUserMessage, Text: "d"}})
	if d <= c {
		t.Fatalf("id reused after RemoveByID: d=%d c=%d", d, c)
	}
}

func TestToolSnapshotAndEntriesAndExportBlocksAt(t *testing.T) {
	cv := NewChatViewport()
	tc := cv.AddToolExecution("bash", `{"command":"ls"}`)
	tc.SetStatus(ToolRunning)
	tc.SetOutput("partial")
	tc.SetDuration("1.5s")
	tc.SetToolCallID("call-xyz")
	tc.SetStatus(ToolError)

	assertToolSnapshotIdentity(t, cv, tc)
	assertToolSnapshotMetaOverride(t, cv, tc)
	assertToolSnapshotRejectsNonTools(t, cv)
	assertEntriesSnapshotKindTags(t, cv)
	assertEntriesSnapshotMetaCopied(t, cv)
	assertExportBlocksAtNoESC(t, cv)
}

// findEntryView returns the first transcript entry whose View is want.
func findEntryView(cv *ChatViewport, want any) (MessageEntry, bool) {
	var found MessageEntry
	ok := false
	cv.ForEach(func(e MessageEntry) {
		if e.View == want {
			found = e
			ok = true
		}
	})
	return found, ok
}

// assertToolSnapshotIdentity requires the tool entry to snapshot its identity,
// status, output, duration and timing fields.
func assertToolSnapshotIdentity(t *testing.T, cv *ChatViewport, tc *ToolExecutionComponent) {
	t.Helper()
	entry, ok := findEntryView(cv, tc)
	if !ok {
		t.Fatal("ForEach did not yield the tool entry")
	}
	snap, ok := cv.ToolSnapshotForEntry(&entry)
	if !ok {
		t.Fatal("ToolSnapshotForEntry ok = false for tool entry")
	}
	if snap.ToolCallID != "call-xyz" || snap.Name != "bash" || snap.Status != "error" || !snap.IsError {
		t.Fatalf("unexpected identity/status snapshot: %+v", snap)
	}
	if snap.Output != "partial" || snap.DurationMS != 1500 || snap.StartedAt.IsZero() {
		t.Fatalf("unexpected output/duration/start snapshot: %+v", snap)
	}
	if snap.ArgsText == "" {
		t.Fatal("ArgsText empty")
	}
}

// assertToolSnapshotMetaOverride requires the entry Meta tool_call_id and
// exit_code to override the component values.
func assertToolSnapshotMetaOverride(t *testing.T, cv *ChatViewport, tc *ToolExecutionComponent) {
	t.Helper()
	entryWithMeta := MessageEntry{
		Data: MessageData{Meta: map[string]string{"tool_call_id": "meta-id", "exit_code": "7"}},
		View: tc,
	}
	snap2, ok := cv.ToolSnapshotForEntry(&entryWithMeta)
	if !ok || snap2.ToolCallID != "meta-id" || !snap2.HasExitCode || snap2.ExitCode != 7 {
		t.Fatalf("meta override failed: %+v ok=%v", snap2, ok)
	}
}

// assertToolSnapshotRejectsNonTools requires nil and non-tool entries to report ok=false.
func assertToolSnapshotRejectsNonTools(t *testing.T, cv *ChatViewport) {
	t.Helper()
	if _, ok := cv.ToolSnapshotForEntry(nil); ok {
		t.Fatal("nil entry returned ok=true")
	}
	nonTool := &MessageEntry{View: newUserMessage("hi")}
	if _, ok := cv.ToolSnapshotForEntry(nonTool); ok {
		t.Fatal("non-tool view returned ok=true")
	}
}

// assertEntriesSnapshotKindTags requires EntriesSnapshot to tag clarify cards
// and tool entries and to cover every entry.
func assertEntriesSnapshotKindTags(t *testing.T, cv *ChatViewport) {
	t.Helper()
	card := NewClarifyCard("T", "S", "Q?", []string{"one"})
	cv.AddClarifyCard(card)
	cv.AddUserMessageMeta("hello", map[string]string{"k": "v"})
	entries := cv.EntriesSnapshot()
	if len(entries) != cv.Len() {
		t.Fatalf("EntriesSnapshot len = %d, want %d", len(entries), cv.Len())
	}
	foundClarify, foundTool := false, false
	for _, es := range entries {
		switch es.RawKind {
		case "clarify":
			foundClarify = true
			assertClarifyRawSummary(t, es)
		case "tool":
			foundTool = true
			assertToolRawSummary(t, es)
		}
	}
	if !foundClarify || !foundTool {
		t.Fatalf("missing expected RawKind tags: clarify=%v tool=%v", foundClarify, foundTool)
	}
}

// assertClarifyRawSummary requires the clarify entry payload to be a snapshot
// carrying the card question.
func assertClarifyRawSummary(t *testing.T, es EntrySnapshot) {
	t.Helper()
	cs, ok := es.RawSummary.(ClarifyCardSnapshot)
	if !ok || cs.Question != "Q?" {
		t.Fatalf("clarify RawSummary = %#v", es.RawSummary)
	}
}

// assertToolRawSummary requires the tool entry payload to be a snapshot
// carrying the tool call id.
func assertToolRawSummary(t *testing.T, es EntrySnapshot) {
	t.Helper()
	ts, ok := es.RawSummary.(ToolSnapshot)
	if !ok || ts.ToolCallID != "call-xyz" {
		t.Fatalf("tool RawSummary = %#v", es.RawSummary)
	}
}

// assertEntriesSnapshotMetaCopied requires EntriesSnapshot to deep-copy Meta.
func assertEntriesSnapshotMetaCopied(t *testing.T, cv *ChatViewport) {
	t.Helper()
	entries := cv.EntriesSnapshot()
	for i := range entries {
		if entries[i].Data.Meta != nil {
			entries[i].Data.Meta["k"] = "changed"
		}
	}
	if got := cv.EntriesSnapshot(); got[2].Data.Meta["k"] != "v" {
		t.Fatal("EntriesSnapshot Meta aliases model Meta")
	}
}

// assertExportBlocksAtNoESC requires ExportBlocksAt to work before any render,
// default width <= 0 to 80, and never leak ESC bytes.
func assertExportBlocksAtNoESC(t *testing.T, cv *ChatViewport) {
	t.Helper()
	blocks0 := cv.ExportBlocksAt(0)
	blocks120 := cv.ExportBlocksAt(120)
	if len(blocks0) != cv.Len() || len(blocks120) != cv.Len() {
		t.Fatalf("ExportBlocksAt lens = %d, %d, want %d", len(blocks0), len(blocks120), cv.Len())
	}
	for _, b := range blocks0 {
		if strings.ContainsRune(b.Text, 0x1b) {
			t.Fatalf("ExportBlocksAt leaked ESC byte in block %d", b.ID)
		}
	}
}

func TestPluginHotkeyNamesAndInvoke(t *testing.T) {
	tui := NewTUI(&fakeTerminal{w: 80, h: 24})
	names := tui.PluginHotkeyNames()
	if names == nil || len(names) != 0 {
		t.Fatalf("empty PluginHotkeyNames = %#v, want non-nil empty", names)
	}
	if tui.InvokePluginHotkey("ctrl+shift+q") {
		t.Fatal("InvokePluginHotkey on empty registry returned true")
	}

	var firstCalls, secondCalls atomic.Int32
	tui.RegisterPluginHotkey("ctrl+shift+q", func() {
		firstCalls.Add(1)
		// Handler runs with pluginHotkeysMu released: re-registering must not deadlock.
		tui.RegisterPluginHotkey("ctrl+alt+z", func() {})
	})
	tui.RegisterPluginHotkey("ctrl+p", func() { secondCalls.Add(1) })
	tui.RegisterPluginHotkey("ctrl+nil", nil)

	if got := tui.PluginHotkeyNames(); !reflect.DeepEqual(got, []string{"ctrl+shift+q", "ctrl+p"}) {
		t.Fatalf("PluginHotkeyNames = %v, want [ctrl+shift+q ctrl+p]", got)
	}
	if !tui.InvokePluginHotkey("ctrl+shift+q") {
		t.Fatal("InvokePluginHotkey registered key = false")
	}
	if firstCalls.Load() != 1 || secondCalls.Load() != 0 {
		t.Fatalf("calls first=%d second=%d", firstCalls.Load(), secondCalls.Load())
	}
	// Re-registration replaces in place (order preserved, no duplicate entry).
	if got := tui.PluginHotkeyNames(); !reflect.DeepEqual(got, []string{"ctrl+shift+q", "ctrl+p", "ctrl+alt+z"}) {
		t.Fatalf("after handler re-register PluginHotkeyNames = %v", got)
	}
	if tui.InvokePluginHotkey("ctrl+nil") {
		t.Fatal("nil handler reported invoked")
	}
	// Exact canonical match, not alias/case folding.
	if tui.InvokePluginHotkey("Ctrl+Shift+Q") {
		t.Fatal("case-variant key matched non-canonical name")
	}
}

func TestRunCommandLoopAndEnsureRenderLoop(t *testing.T) {
	t.Run("idempotent from commandLoop and off loop with lazy terminal start", assertRenderLoopIdempotentWithLazyStart)
	t.Run("EnsureRenderLoop before RunCommandLoop auto-starts commandLoop safely", assertEnsureRenderLoopBeforeCommandLoop)
}

// assertRenderLoopIdempotentWithLazyStart drives RunCommandLoop twice and then
// an off-loop EnsureRenderLoop that lazily starts terminal + renderLoop.
func assertRenderLoopIdempotentWithLazyStart(t *testing.T) {
	t.Helper()
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	cv := NewChatViewport()
	cv.AddUserMessage("hello actor")
	engine.AddChild(cv)
	defer engine.Stop()

	assertCommandLoopStartsOnce(t, engine)
	assertRenderLoopStillOff(t, engine)
	assertApplyWorksWithoutRenderLoop(t, engine)
	assertEnsureRenderLoopStartsAndRenders(t, engine, term)
	assertEnsureRenderLoopReentrant(t, engine)
	assertRenderLoopPaintsMutation(t, engine, term, cv)

	// After Stop, EnsureRenderLoop is a safe no-op.
	engine.Stop()
	engine.EnsureRenderLoop()
}

// assertCommandLoopStartsOnce requires RunCommandLoop to be idempotent and to
// make ApplySync closures run on the command loop goroutine.
func assertCommandLoopStartsOnce(t *testing.T, engine *TUI) {
	t.Helper()
	engine.RunCommandLoop()
	engine.RunCommandLoop()
	if !engine.LoopsRunning() {
		t.Fatal("loopsRunning false after RunCommandLoop")
	}
	if engine.OnCommandLoop() {
		t.Fatal("caller goroutine reported OnCommandLoop")
	}
	onLoop := false
	engine.ApplySync(func() { onLoop = engine.OnCommandLoop() })
	if !onLoop {
		t.Fatal("ApplySync closure did not run on commandLoop")
	}
}

// assertRenderLoopStillOff requires RunCommandLoop alone not to start the render loop.
func assertRenderLoopStillOff(t *testing.T, engine *TUI) {
	t.Helper()
	if engine.renderLoopStarted {
		t.Fatal("renderLoop started by RunCommandLoop alone")
	}
}

// assertApplyWorksWithoutRenderLoop requires Apply / RequestRender /
// ClearTranscript to work before the render loop exists.
func assertApplyWorksWithoutRenderLoop(t *testing.T, engine *TUI) {
	t.Helper()
	doneApply := make(chan struct{})
	engine.Apply(func() { close(doneApply) })
	select {
	case <-doneApply:
	case <-time.After(2 * time.Second):
		t.Fatal("Apply command did not run on commandLoop-only engine")
	}
	engine.RequestRender()
	engine.ClearTranscript()
	engine.ApplySync(func() {})
}

// assertEnsureRenderLoopStartsAndRenders requires an off-loop EnsureRenderLoop
// to start the render loop and paint the first frame.
func assertEnsureRenderLoopStartsAndRenders(t *testing.T, engine *TUI, term *fakeTerminal) {
	t.Helper()
	engine.EnsureRenderLoop()
	if !engine.renderLoopStarted {
		t.Fatal("renderLoop not started after EnsureRenderLoop")
	}
	if got := strings.Join(term.Writes(), ""); !strings.Contains(got, "hello actor") {
		t.Fatalf("initial EnsureRenderLoop frame did not render transcript; writes=%d", len(term.Writes()))
	}
}

// assertEnsureRenderLoopReentrant requires repeated EnsureRenderLoop calls on
// the command loop not to deadlock or restart the render loop.
func assertEnsureRenderLoopReentrant(t *testing.T, engine *TUI) {
	t.Helper()
	engine.EnsureRenderLoop()
	engine.ApplySync(func() { engine.EnsureRenderLoop() })
	loopDone := make(chan struct{})
	engine.Apply(func() {
		engine.EnsureRenderLoop()
		close(loopDone)
	})
	select {
	case <-loopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("EnsureRenderLoop from commandLoop deadlocked")
	}
}

// assertRenderLoopPaintsMutation requires the lazily started render loop to
// keep painting transcript mutations.
func assertRenderLoopPaintsMutation(t *testing.T, engine *TUI, term *fakeTerminal, cv *ChatViewport) {
	t.Helper()
	before := len(term.Writes())
	engine.Apply(func() { cv.AddSystemMessage("lazy-frame-marker") })
	if !waitFrameRendered(term, "lazy-frame-marker", before, 2*time.Second) {
		t.Fatal("renderLoop did not paint post-EnsureRenderLoop mutation")
	}
}

// waitFrameRendered polls the terminal writes until marker appears after
// beforeWriteCount, or timeout elapses.
func waitFrameRendered(term *fakeTerminal, marker string, beforeWriteCount int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(strings.Join(term.Writes(), ""), marker) && len(term.Writes()) > beforeWriteCount {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// assertEnsureRenderLoopBeforeCommandLoop requires EnsureRenderLoop to
// auto-start the command loop when called before RunLoops.
func assertEnsureRenderLoopBeforeCommandLoop(t *testing.T) {
	t.Helper()
	term := &fakeTerminal{w: 60, h: 20}
	engine := NewTUI(term)
	cv := NewChatViewport()
	cv.AddSystemMessage("auto-loop")
	engine.AddChild(cv)
	engine.EnsureRenderLoop()
	engine.RunLoops() // later RunLoops must not double-start commandLoop or renderLoop
	engine.EnsureRenderLoop()
	if !strings.Contains(strings.Join(term.Writes(), ""), "auto-loop") {
		t.Fatal("transcript missing after EnsureRenderLoop before RunCommandLoop")
	}
	engine.Stop()
}

func TestClearTranscriptBeforeRenderLoop(t *testing.T) {
	term := &fakeTerminal{w: 80, h: 24}
	engine := NewTUI(term)
	cv := NewChatViewport()
	cv.AddUserMessage("to clear")
	engine.AddChild(cv)
	defer engine.Stop()

	engine.RunCommandLoop()
	engine.ClearTranscript()
	engine.ApplySync(func() {})
	cv.Clear()
	engine.SetReplaySuppressed(true)
	engine.SetReplaySuppressed(false)
	engine.RequestRender()
	engine.ApplySync(func() {})
}
