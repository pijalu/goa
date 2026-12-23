// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"strings"
	"testing"

	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

const (
	streamTestEvents       = 300
	streamRenderInterval   = 20
	maxInterleavedAbsBytes = 1 << 20
)

var streamTestRoles = []string{"coder", "reviewer", "executor"}

// streamTestAgentIDs returns the agent IDs for an interleaved scenario.
func streamTestAgentIDs(nAgents int) []string {
	ids := make([]string, nAgents)
	for i := 0; i < nAgents; i++ {
		ids[i] = fmt.Sprintf("agent-%c", 'a'+i)
	}
	return ids
}

// silenceStreamTestLogs discards StatusMsg log output for deterministic unit
// test runs (production log writes are measured honestly in the benchmark).
func silenceStreamTestLogs(t *testing.T) {
	t.Helper()
	prev := log.Writer()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(prev) })
}

func prefillStreamLine(i int) string {
	return fmt.Sprintf("prefill-%03d 系统状态 **ok** \x1b[36m测试\x1b[0m ✅ line content", i)
}

// newStreamUnitFixture builds the production-wired engine/viewport fixture with
// realistic markdown/ANSI/CJK/emoji prefill lines grouped in batches of 50 lines
// (prefillLines total lines) so unit tests stay fast without losing wide-rune or
// ANSI width math coverage.
func newStreamUnitFixture(t *testing.T, w, h, prefillLines int, capture bool) *streamBenchFixture {
	t.Helper()
	silenceStreamTestLogs(t)
	f := newStreamBenchFixture(t, w, h, 0, capture)
	for start := 0; start < prefillLines; start += 50 {
		end := min(start+50, prefillLines)
		lines := make([]string, 0, end-start)
		for i := start; i < end; i++ {
			lines = append(lines, prefillStreamLine(i))
		}
		f.chat.AddSystemMessagePreformatted(strings.Join(lines, "\n"))
	}
	f.engine.RenderNow()
	return f
}

// streamTestChunkText returns one realistic thinking/content delta carrying a
// unique per-agent, per-chunk token ("orch-a-t012") plus prose.
func streamTestChunkText(agentIdx, n int) string {
	return fmt.Sprintf("orch-%c-t%03d planning architecture and checking edge cases now ", 'a'+agentIdx, n)
}

// streamTestToken extracts the fixed 11-char marker from a chunk text.
func streamTestToken(agentIdx, n int) string {
	return fmt.Sprintf("orch-%c-t%03d", 'a'+agentIdx, n)
}

// startStreamAgents registers agents with a delegated task (system start lines
// included) and settles the initial frame so post-initial measurements exclude
// initial draw.
func startStreamAgents(f *streamBenchFixture, ids []string) []string {
	labels := make([]string, len(ids))
	for i, id := range ids {
		f.applyViewEvent(orchpanel.AgentViewEvent{
			Kind:    orchpanel.EvAgentStarted,
			AgentID: id,
			Role:    streamTestRoles[i],
			Task:    fmt.Sprintf("delegated task %d for %s", i, id),
		})
	}
	f.engine.RenderNow()
	for i, id := range ids {
		if st := f.app.subs.agentStreams.get(id); st != nil {
			labels[i] = st.label
		}
	}
	f.engine.RenderNow()
	return labels
}

// postInitialStreamStats summarizes terminal output after initial setup draw.
type postInitialStreamStats struct {
	wipes3J  int
	clears2J int
	bytes    int
}

func measurePostInitialStream(chunks []string, initChunks int) postInitialStreamStats {
	var st postInitialStreamStats
	for _, ch := range chunks[initChunks:] {
		st.wipes3J += bytes.Count([]byte(ch), []byte("\x1b[3J"))
		st.clears2J += bytes.Count([]byte(ch), []byte("\x1b[2J"))
		st.bytes += len(ch)
	}
	return st
}

// emitStreamDelta sends one thinking or content delta for one agent.
func emitStreamDelta(f *streamBenchFixture, kind orchpanel.AgentEventKind, agentID, role, text string) {
	f.applyViewEvent(orchpanel.AgentViewEvent{
		Kind:    kind,
		AgentID: agentID,
		Role:    role,
		Text:    text,
		IsDelta: true,
	})
}

func streamDeltaKind(mode string) orchpanel.AgentEventKind {
	if mode == "content" {
		return orchpanel.EvAgentMessage
	}
	return orchpanel.EvAgentThinking
}

// emitStreamStimulusEvent emits one interleaved event (streaming tool-call
// append every 50 events, otherwise a thinking/content delta for the active
// agent burst). Agents alternate in short bursts of 8 deltas (parallel token
// pacing). Tool appends use partial-JSON deltas with unique CallIDs so widgets
// stay in args-streaming state (not live timer-ticking Pending/Running), keeping
// their rendered heights deterministic without wall-clock sleeps (bugs.md
// <100ms test rule). Complete-args tool add/close is covered by
// TestOrchestratorStream_ToolAppendBetweenSameAgentChunks.
func emitStreamStimulusEvent(f *streamBenchFixture, ids []string, nAgents int, kind orchpanel.AgentEventKind, n int) (int, string, bool) {
	idx := (n / 8) % nAgents
	if n > 0 && n%50 == 0 {
		f.applyViewEvent(orchpanel.AgentViewEvent{
			Kind:      orchpanel.EvAgentToolCall,
			AgentID:   ids[idx],
			Role:      streamTestRoles[idx],
			Tool:      "bash",
			ToolInput: fmt.Sprintf(`{"command":"echo ok-%d`, n),
			CallID:    fmt.Sprintf("tc-%d", n),
			IsDelta:   true,
		})
		return idx, "", false
	}
	text := streamTestChunkText(idx, n)
	emitStreamDelta(f, kind, ids[idx], streamTestRoles[idx], text)
	return idx, text, true
}

// feedInterleavedStimulus drives `count` interleaved events across nAgents
// agents with periodic tool-call widget appends and deterministic synchronous
// frame ticks (bugs.md test approach: drive frame ticks explicitly so tests run
// <100ms without wall-clock sleeps; interval 20 avoids burst-phase resonance).
func feedInterleavedStimulus(f *streamBenchFixture, ids []string, nAgents int, mode string, count int) (map[int]string, map[int][]string, string) {
	want := map[int]string{}
	tokensByAgent := map[int][]string{}
	kind := streamDeltaKind(mode)
	lastToken := ""
	for n := 0; n < count; n++ {
		idx, text, isDelta := emitStreamStimulusEvent(f, ids, nAgents, kind, n)
		if isDelta {
			tok := streamTestToken(idx, n)
			tokensByAgent[idx] = append(tokensByAgent[idx], tok)
			want[idx] += text
			lastToken = tok
		}
		if n%streamRenderInterval == streamRenderInterval-1 {
			f.engine.RenderNow()
		}
	}
	f.engine.RenderNow()
	f.engine.RenderNow()
	return want, tokensByAgent, lastToken
}

// measureSingleStreamBytes measures post-initial terminal bytes for a single
// agent streaming the same number of chunks with identical text bytes, tool
// appends, and frame cadence.
func measureSingleStreamBytes(t *testing.T, w, h int, mode string) int {
	t.Helper()
	f := newStreamUnitFixture(t, w, h, 300, false)
	ids := streamTestAgentIDs(1)
	startStreamAgents(f, ids)
	baseBytes := f.term.bytes.Load()
	kind := streamDeltaKind(mode)
	for n := 0; n < streamTestEvents; n++ {
		emitStreamStimulusEvent(f, ids, 1, kind, n)
		if n%streamRenderInterval == streamRenderInterval-1 {
			f.engine.RenderNow()
		}
	}
	f.engine.RenderNow()
	f.engine.RenderNow()
	return int(f.term.bytes.Load() - baseBytes)
}

func agentTextsByType(snap []tui.MessageData, label string, typ tui.ConsoleItemType) []string {
	var out []string
	for _, d := range snap {
		if d.Meta != nil && d.Meta["agent"] == label && d.Type == typ {
			out = append(out, d.Text)
		}
	}
	return out
}

func firstDiffOffset(got, want string) int {
	n := len(got)
	if len(want) < n {
		n = len(want)
	}
	for i := 0; i < n; i++ {
		if got[i] != want[i] {
			return i
		}
	}
	return n
}

func assertBlocksExactConcat(t *testing.T, label string, blocks []string, want string) {
	t.Helper()
	if len(blocks) < 8 {
		t.Errorf("agent %q: got %d stream blocks, want >= 8 tail-rotated segments (buried updates do not rotate)", label, len(blocks))
	}
	got := strings.Join(blocks, "")
	if got != want {
		off := firstDiffOffset(got, want)
		t.Errorf("agent %q concatenated block text diverges at byte %d (got len %d, want len %d):\ngot  ...%q...\nwant ...%q...",
			label, off, len(got), len(want), sliceAround(got, off), sliceAround(want, off))
	}
}

func sliceAround(s string, off int) string {
	lo := off - 30
	if lo < 0 {
		lo = 0
	}
	hi := off + 30
	if hi > len(s) {
		hi = len(s)
	}
	return s[lo:hi]
}

func assertNoForeignTokens(t *testing.T, label string, blocks []string, foreignPrefixes []string) {
	t.Helper()
	for i, text := range blocks {
		for _, fp := range foreignPrefixes {
			if strings.Contains(text, fp) {
				t.Errorf("agent %q block %d contains foreign agent marker %q: %q", label, i, fp, sliceAround(text, strings.Index(text, fp)))
			}
		}
	}
}

func allVisibleRows(emu *tui.TermEmulator, h int) []string {
	rows := make([]string, h)
	for i := 0; i < h; i++ {
		rows[i] = emu.Visible(i)
	}
	return rows
}

// joinUnwrapped trims right-padding per physical row and concatenates so tokens
// straddling a soft wrap remain contiguous.
func joinUnwrapped(rows []string) string {
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(strings.TrimRight(r, " "))
	}
	return b.String()
}

func assertEmulatorMarkers(t *testing.T, f *streamBenchFixture, tokensByAgent map[int][]string, visibleTokens ...string) {
	t.Helper()
	emu := tui.NewTermEmulator(f.h, f.w)
	for _, ch := range f.term.snapshotChunks() {
		emu.Process(ch)
	}
	retained := joinUnwrapped(append(append([]string(nil), emu.Scrollback()...), allVisibleRows(emu, f.h)...))
	visible := joinUnwrapped(allVisibleRows(emu, f.h))
	if base := emu.ScrollbackBase(); base != 0 {
		t.Errorf("emulator trimmed %d scrollback rows; expected all prefill + stream rows retained (cap=2000)", base)
	}
	for idx, toks := range tokensByAgent {
		if len(toks) == 0 {
			t.Errorf("no tokens recorded for agent %d", idx)
			continue
		}
		for _, tok := range toks {
			if !strings.Contains(retained, tok) {
				t.Errorf("token %q for agent %d missing or corrupted in terminal scrollback/screen", tok, idx)
			}
		}
	}
	for _, tok := range visibleTokens {
		if !strings.Contains(visible, tok) {
			t.Errorf("expected live tail token %q missing from visible terminal screen", tok)
		}
	}
}

type interleavedStreamCase struct {
	name       string
	w, h       int
	nAgent     int
	mode       string
	singleByte int
}

func (c interleavedStreamCase) run(t *testing.T) {
	f := newStreamUnitFixture(t, c.w, c.h, 300, true)
	ids := streamTestAgentIDs(c.nAgent)
	labels := startStreamAgents(f, ids)
	initChunks := len(f.term.snapshotChunks())

	wantIdx, tokensByAgent, lastToken := feedInterleavedStimulus(f, ids, c.nAgent, c.mode, streamTestEvents)
	st := measurePostInitialStream(f.term.snapshotChunks(), initChunks)
	singleBytes := c.singleByte
	if singleBytes <= 0 {
		t.Fatalf("invalid single-stream baseline %d", singleBytes)
	}

	if st.wipes3J != 0 {
		t.Errorf("%dx%d %s agents: %d \\x1b[3J scrollback wipes after initial draw, want 0", c.w, c.h, c.mode, st.wipes3J)
	}
	if st.clears2J != 0 {
		t.Errorf("%dx%d %s agents: %d \\x1b[2J screen clears after initial draw, want 0", c.w, c.h, c.mode, st.clears2J)
	}
	if st.bytes >= 10*singleBytes {
		t.Errorf("%dx%d %s agents: post-initial bytes %d >= 10x single-stream baseline %d", c.w, c.h, c.mode, st.bytes, 10*singleBytes)
	}
	if st.bytes >= maxInterleavedAbsBytes {
		t.Errorf("%dx%d %s agents: post-initial bytes %d >= absolute cap %d (single-stream %d)", c.w, c.h, c.mode, st.bytes, maxInterleavedAbsBytes, singleBytes)
	}
	t.Logf("%dx%d %s (%d agents): post-initial bytes=%d single=%d ratio=%.2fx wipes3J=%d clears2J=%d",
		c.w, c.h, c.mode, c.nAgent, st.bytes, singleBytes, float64(st.bytes)/float64(singleBytes), st.wipes3J, st.clears2J)

	typ := tui.ConsoleThinkingBlock
	if c.mode == "content" {
		typ = tui.ConsoleAgentMessage
	}
	snap := f.chat.Snapshot()
	for idx, label := range labels {
		var foreign []string
		for j := 0; j < c.nAgent; j++ {
			if j != idx {
				foreign = append(foreign, fmt.Sprintf("orch-%c-", 'a'+j))
			}
		}
		blocks := agentTextsByType(snap, label, typ)
		assertBlocksExactConcat(t, label, blocks, wantIdx[idx])
		assertNoForeignTokens(t, label, blocks, foreign)
	}
	assertEmulatorMarkers(t, f, tokensByAgent, lastToken)
}

// TestOrchestratorStream_InterleavedTailOnlyCompositor drives real App handlers,
// ChatViewport and Compositor at 153x45 and 80x24 with 2 and 3 interleaved agents
// plus tool appends, asserting zero scrollback wipes, bounded bytes, exact
// per-agent segment text and uncorrupted terminal emulation.
func TestOrchestratorStream_InterleavedTailOnlyCompositor(t *testing.T) {
	silenceStreamTestLogs(t)
	cases := []interleavedStreamCase{
		{name: "thinking_2_agents_153x45", w: 153, h: 45, nAgent: 2, mode: "thinking"},
		{name: "thinking_2_agents_80x24", w: 80, h: 24, nAgent: 2, mode: "thinking"},
		{name: "thinking_3_agents_153x45", w: 153, h: 45, nAgent: 3, mode: "thinking"},
		{name: "thinking_3_agents_80x24", w: 80, h: 24, nAgent: 3, mode: "thinking"},
		{name: "content_2_agents_153x45", w: 153, h: 45, nAgent: 2, mode: "content"},
		{name: "content_2_agents_80x24", w: 80, h: 24, nAgent: 2, mode: "content"},
		{name: "content_3_agents_153x45", w: 153, h: 45, nAgent: 3, mode: "content"},
		{name: "content_3_agents_80x24", w: 80, h: 24, nAgent: 3, mode: "content"},
	}
	baselines := map[string]int{}
	for i := range cases {
		tc := &cases[i]
		key := fmt.Sprintf("%d-%d-%s", tc.w, tc.h, tc.mode)
		if _, ok := baselines[key]; !ok {
			baselines[key] = measureSingleStreamBytes(t, tc.w, tc.h, tc.mode)
		}
		tc.singleByte = baselines[key]
	}
	for _, tc := range cases {
		t.Run(tc.name, tc.run)
	}
}

func feedSameLabelStimulus(f *streamBenchFixture) (want1, want2 string, toks1, toks2 []string) {
	for n := 0; n < 60; n++ {
		if n%2 == 0 {
			text := fmt.Sprintf("orch-c1-t%02d first coder reasoning segment text ", n/2)
			f.applyViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "coder-1", Role: "coder", Text: text, IsDelta: true})
			want1 += text
			toks1 = append(toks1, fmt.Sprintf("orch-c1-t%02d", n/2))
		} else {
			text := fmt.Sprintf("orch-c2-t%02d second coder reasoning segment text", n/2)
			f.applyViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "coder-2", Role: "coder", Text: text, IsDelta: true})
			want2 += text
			toks2 = append(toks2, fmt.Sprintf("orch-c2-t%02d", n/2))
		}
		if n%5 == 4 {
			f.engine.RenderNow()
		}
	}
	f.engine.RenderNow()
	f.engine.RenderNow()
	return want1, want2, toks1, toks2
}

func partitionSameLabelBlocks(snap []tui.MessageData) (blocks1, blocks2, bad []string) {
	for _, text := range agentTextsByType(snap, "coder", tui.ConsoleThinkingBlock) {
		has1 := strings.Contains(text, "orch-c1-")
		has2 := strings.Contains(text, "orch-c2-")
		if has1 && !has2 {
			blocks1 = append(blocks1, text)
		} else if has2 && !has1 {
			blocks2 = append(blocks2, text)
		} else {
			bad = append(bad, text)
		}
	}
	return blocks1, blocks2, bad
}

// TestOrchestratorStream_ParallelSameLabelAgents verifies entry/view identity
// locates updates even when two concurrent agents share one label string.
func TestOrchestratorStream_ParallelSameLabelAgents(t *testing.T) {
	f := newStreamUnitFixture(t, 120, 35, 40, true)
	f.app.beginAgentStream("coder", "coder-1")
	f.app.beginAgentStream("coder", "coder-2")
	st1 := f.app.subs.agentStreams.get("coder-1")
	st2 := f.app.subs.agentStreams.get("coder-2")
	if st1 == nil || st2 == nil {
		t.Fatal("expected both coder streams registered")
	}
	// Simulate parallel same-role handles sharing one display label.
	st1.label = "coder"
	st2.label = "coder"
	f.engine.RenderNow()
	f.engine.RenderNow()
	initChunks := len(f.term.snapshotChunks())

	want1, want2, toks1, toks2 := feedSameLabelStimulus(f)
	st := measurePostInitialStream(f.term.snapshotChunks(), initChunks)
	if st.wipes3J != 0 || st.clears2J != 0 {
		t.Errorf("same-label interleave emitted wipes3J=%d clears2J=%d, want 0/0", st.wipes3J, st.clears2J)
	}
	blocks1, blocks2, bad := partitionSameLabelBlocks(f.chat.Snapshot())
	for _, b := range bad {
		t.Errorf("block mixes or lacks agent tokens: %q", sliceAround(b, 0))
	}
	assertBlocksExactConcat(t, "coder-1", blocks1, want1)
	assertBlocksExactConcat(t, "coder-2", blocks2, want2)
	assertEmulatorMarkers(t, f, map[int][]string{0: toks1, 1: toks2}, toks1[len(toks1)-1], toks2[len(toks2)-1])
}

func requireZeroStreamResets(t *testing.T, term *streamCountTerminal, initChunks int) {
	t.Helper()
	st := measurePostInitialStream(term.snapshotChunks(), initChunks)
	if st.wipes3J != 0 || st.clears2J != 0 {
		t.Errorf("emitted post-initial resets: wipes3J=%d clears2J=%d bytes=%d, want zero wipes/clears", st.wipes3J, st.clears2J, st.bytes)
	}
}

// TestOrchestratorStream_ToolAppendBetweenSameAgentChunks asserts a tool widget
// append closes the open block so the next chunk starts a fresh tail block.
func TestOrchestratorStream_ToolAppendBetweenSameAgentChunks(t *testing.T) {
	f := newStreamUnitFixture(t, 120, 30, 40, true)
	labels := startStreamAgents(f, []string{"c-1"})
	initChunks := len(f.term.snapshotChunks())

	first := "orch-a-t000 planning before the tool widget is appended to the shared transcript "
	second := "orch-a-t001 planning after the tool widget arrived at the bottom of the transcript "
	emitStreamDelta(f, orchpanel.EvAgentThinking, "c-1", "coder", first)
	f.engine.RenderNow()
	f.applyViewEvent(orchpanel.AgentViewEvent{
		Kind: orchpanel.EvAgentToolCall, AgentID: "c-1", Role: "coder",
		Tool: "bash", ToolInput: `{"command":"echo ok"}`, CallID: "tool-mid-1",
	})
	f.engine.RenderNow()
	emitStreamDelta(f, orchpanel.EvAgentThinking, "c-1", "coder", second)
	f.engine.RenderNow()

	requireZeroStreamResets(t, f.term, initChunks)
	blocks := agentTextsByType(f.chat.Snapshot(), labels[0], tui.ConsoleThinkingBlock)
	if len(blocks) != 2 || blocks[0] != first || blocks[1] != second {
		t.Errorf("expected two exact post/pre-tool thinking blocks, got %q", blocks)
	}
}

// TestOrchestratorStream_ReconcileDivergentBuriedSegment tests divergent
// reconciliation when another agent appended below the reconciled agent.
func TestOrchestratorStream_ReconcileDivergentBuriedSegment(t *testing.T) {
	f := newStreamUnitFixture(t, 120, 30, 40, true)
	labels := startStreamAgents(f, []string{"a-1", "b-1"})
	initChunks := len(f.term.snapshotChunks())

	seg := "orch-a-draft version one with details"
	emitStreamDelta(f, orchpanel.EvAgentMessage, "a-1", "coder", "orch-a-draft version ")
	emitStreamDelta(f, orchpanel.EvAgentMessage, "a-1", "coder", "one with details")
	f.engine.RenderNow()
	emitStreamDelta(f, orchpanel.EvAgentMessage, "b-1", "reviewer", "orch-b-reviewer notes appended below agent A")
	f.engine.RenderNow()

	finalText := "orch-a-answer completely rewritten final wording explaining every step in detail with extra context so the corrected answer spans several terminal rows instead of fitting on one line and preserves all conclusions clearly"
	f.app.apply(func() { f.app.reconcileAgentContent("a-1", finalText) })
	f.engine.RenderNow()
	f.engine.RenderNow()

	requireZeroStreamResets(t, f.term, initChunks)
	snap := f.chat.Snapshot()
	blocksA := agentTextsByType(snap, labels[0], tui.ConsoleAgentMessage)
	origCount := 0
	for _, b := range blocksA {
		if b == seg {
			origCount++
		}
	}
	if origCount != 1 {
		t.Errorf("buried agent A block %q must remain unchanged (count=%d, blocksA=%q)", seg, origCount, blocksA)
	}
	if len(snap) == 0 || snap[len(snap)-1].Type != tui.ConsoleAgentMessage || snap[len(snap)-1].Meta["agent"] != labels[0] || snap[len(snap)-1].Text != finalText {
		t.Errorf("reconciled continuation not appended as last entry for agent A (last=%+v)", snap[len(snap)-1])
	}
}

// TestOrchestratorStream_ReconcileDivergentTailInPlace pins in-place update only
// when the reconciled segment is still the viewport's last entry.
func TestOrchestratorStream_ReconcileDivergentTailInPlace(t *testing.T) {
	f := newStreamUnitFixture(t, 120, 30, 40, true)
	labels := startStreamAgents(f, []string{"a-1"})
	initChunks := len(f.term.snapshotChunks())

	seg := "orch-a-draft"
	emitStreamDelta(f, orchpanel.EvAgentMessage, "a-1", "coder", seg)
	f.engine.RenderNow()

	finalText := "orch-a-final wording that replaces the draft block at the tail"
	f.app.apply(func() { f.app.reconcileAgentContent("a-1", finalText) })
	f.engine.RenderNow()
	f.engine.RenderNow()

	requireZeroStreamResets(t, f.term, initChunks)
	blocksA := agentTextsByType(f.chat.Snapshot(), labels[0], tui.ConsoleAgentMessage)
	if len(blocksA) != 1 || blocksA[0] != finalText {
		t.Errorf("expected single updated tail content block %q, got %q", finalText, blocksA)
	}
}

// TestOrchestratorStream_AskUserBetweenChunksStartsNewTailBlock verifies system
// question lines break open tail segments (narrow forwarder hook).
func TestOrchestratorStream_AskUserBetweenChunksStartsNewTailBlock(t *testing.T) {
	f := newStreamUnitFixture(t, 120, 30, 40, true)
	labels := startStreamAgents(f, []string{"a-1"})
	initChunks := len(f.term.snapshotChunks())

	c1 := "orch-a-t000 thinking before the orchestrator question appears in the shared chat transcript and wraps a couple of rows "
	c2 := "orch-a-t001 thinking after the orchestrator question arrived at the bottom of the transcript and also wraps across rows "
	emitStreamDelta(f, orchpanel.EvAgentThinking, "a-1", "coder", c1)
	f.engine.RenderNow()
	f.applyViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAskUser, Question: "continue or stop?"})
	f.engine.RenderNow()
	emitStreamDelta(f, orchpanel.EvAgentThinking, "a-1", "coder", c2)
	f.engine.RenderNow()
	f.engine.RenderNow()

	requireZeroStreamResets(t, f.term, initChunks)
	snap := f.chat.Snapshot()
	sysCount := 0
	for _, d := range snap {
		if d.Type == tui.ConsoleSystemMessage && d.Text == "[orchestrator asks] continue or stop?" {
			sysCount++
		}
	}
	if sysCount != 1 {
		t.Errorf("expected question line exactly once, got %d", sysCount)
	}
	blocks := agentTextsByType(snap, labels[0], tui.ConsoleThinkingBlock)
	if len(blocks) != 2 || blocks[0] != c1 || blocks[1] != c2 {
		t.Errorf("expected thinking split around question into two exact blocks, got %q", blocks)
	}
}

// TestOrchestratorStream_SecondAgentStartLineBetweenChunks covers a lifecycle
// system line from a different agent appended while agent A streams thinking.
func TestOrchestratorStream_SecondAgentStartLineBetweenChunks(t *testing.T) {
	f := newStreamUnitFixture(t, 120, 30, 40, true)
	labels := startStreamAgents(f, []string{"a-1"})
	initChunks := len(f.term.snapshotChunks())

	c1 := "orch-a-t000 thinking while only agent A has started its work in the shared transcript so its block sits at the bottom "
	c2 := "orch-a-t001 more thinking after agent B's task start line was appended underneath agent A's previous block in chat "
	emitStreamDelta(f, orchpanel.EvAgentThinking, "a-1", "coder", c1)
	f.engine.RenderNow()
	f.applyViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "b-1", Role: "reviewer", Task: "review the patch carefully"})
	f.engine.RenderNow()
	emitStreamDelta(f, orchpanel.EvAgentThinking, "a-1", "coder", c2)
	f.engine.RenderNow()
	f.engine.RenderNow()

	requireZeroStreamResets(t, f.term, initChunks)
	blocks := agentTextsByType(f.chat.Snapshot(), labels[0], tui.ConsoleThinkingBlock)
	if len(blocks) != 2 || blocks[0] != c1 || blocks[1] != c2 {
		t.Errorf("expected thinking split around second agent start line, got %q", blocks)
	}
}

// TestOrchestratorStream_SteeringDrainedBetweenChunksPreservesWave2 pins Wave 2
// steering-drained bubble removal + single user line with tail-only streaming.
func TestOrchestratorStream_SteeringDrainedBetweenChunksPreservesWave2(t *testing.T) {
	f := newStreamUnitFixture(t, 120, 30, 40, true)
	labels := startStreamAgents(f, []string{"a-1"})
	f.app.subs.steeringChrome.Add("adjust scope")
	initChunks := len(f.term.snapshotChunks())

	c1 := "orch-a-t000 thinking before steering is consumed mid-turn by the running agent in the shared conversation view "
	c2 := "orch-a-t001 thinking after steering was consumed and rendered as exactly one user line in the conversation "
	emitStreamDelta(f, orchpanel.EvAgentThinking, "a-1", "coder", c1)
	f.engine.RenderNow()
	f.applyViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentSteeringDrained, AgentID: "a-1", Role: "coder", Text: "adjust scope"})
	f.engine.RenderNow()
	emitStreamDelta(f, orchpanel.EvAgentThinking, "a-1", "coder", c2)
	f.engine.RenderNow()

	requireZeroStreamResets(t, f.term, initChunks)
	snap := f.chat.Snapshot()
	userLines := 0
	for _, d := range snap {
		if d.Type == tui.ConsoleUserMessage && d.Text == "[steer coder] adjust scope" {
			userLines++
		}
	}
	if userLines != 1 {
		t.Errorf("Wave 2 steering line rendered %d times, want exactly 1", userLines)
	}
	blocks := agentTextsByType(snap, labels[0], tui.ConsoleThinkingBlock)
	if len(blocks) != 2 || blocks[0] != c1 || blocks[1] != c2 {
		t.Errorf("expected thinking split around steering drain into two exact blocks, got %q", blocks)
	}
}
