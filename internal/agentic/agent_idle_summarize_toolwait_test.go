// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
)

const (
	twToolName    = "ask_user_question"
	twToolCallID  = "tc-q1"
	twToolAnswer  = "USER-ANSWER-42"
	twSummaryMark = "SUMMARY-BEFORE-TOOL"
	twPreToolMark = "EARLY-QUESTION"
	twFinalAnswer = "FINAL-ANSWER"
)

type toolWaitRecordedRequest struct {
	purpose       provider.Purpose
	promptCacheID string
	ctx           provider.Context
	text          string
}

// toolWaitProbeProvider emits one ask_user_question-style tool call on the
// first conversation request and a text answer on subsequent ones. Summarize
// requests return summaryReply immediately, or block until their context is
// cancelled when blockSummary is set (to simulate a slow summarize still in
// flight when the tool finally finishes).
type toolWaitProbeProvider struct {
	api                 provider.Api
	blockSummary        bool
	failSummary         error
	overflowOnceSummary atomic.Bool

	mu                 sync.Mutex
	requests           []toolWaitRecordedRequest
	summaryStarted     chan struct{}
	summarizeInFlight  atomic.Int32
	summaryOverlapNext atomic.Int32
}

func (p *toolWaitProbeProvider) API() provider.Api { return p.api }

func (p *toolWaitProbeProvider) Stream(_ provider.Model, ctx provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	text := twContextText(ctx)
	p.mu.Lock()
	call := len(p.requests)
	p.requests = append(p.requests, toolWaitRecordedRequest{
		purpose: opts.Purpose, promptCacheID: opts.PromptCacheKey, ctx: ctx, text: text,
	})
	p.mu.Unlock()

	if opts.Purpose == provider.PurposeCompaction {
		return p.openSummaryStream(ctx.Context), nil
	}
	if call > 0 && p.summarizeInFlight.Load() != 0 {
		p.summaryOverlapNext.Add(1)
	}
	result := provider.NewAssistantMessageEventStream(64)
	go func() { pushToolWaitConversationReply(result, call) }()
	return result, nil
}

func (p *toolWaitProbeProvider) openSummaryStream(ctx context.Context) *provider.AssistantMessageEventStream {
	result := provider.NewAssistantMessageEventStream(64)
	p.summarizeInFlight.Add(1)
	if p.summaryStarted != nil {
		select {
		case p.summaryStarted <- struct{}{}:
		default:
		}
	}
	go func() {
		defer p.summarizeInFlight.Add(-1)
		switch {
		case p.failSummary != nil:
			result.CloseWithError(p.failSummary)
		case p.overflowOnceSummary.CompareAndSwap(true, false):
			result.CloseWithError(errors.New("context length exceeded: maximum context window"))
		case p.blockSummary:
			<-ctx.Done()
			result.CloseWithError(ctx.Err())
		default:
			pushToolWaitText(result, twSummaryMark)
		}
	}()
	return result
}

func pushToolWaitConversationReply(result *provider.AssistantMessageEventStream, call int) {
	if call != 0 {
		pushToolWaitText(result, twFinalAnswer)
		return
	}
	tc := &provider.ContentBlock{
		Type: provider.ContentBlockToolCall, ToolCallID: twToolCallID,
		ToolName: twToolName, ToolArguments: `{"question":"continue?"}`,
	}
	result.Push(provider.AssistantMessageEvent{Type: provider.EventToolCallEnd, ContentIndex: 0, ToolCall: tc})
	result.End(&provider.AssistantMessage{
		Content:    []provider.ContentBlock{*tc},
		StopReason: provider.StopReasonEndTurn,
	})
}

func pushToolWaitText(result *provider.AssistantMessageEventStream, text string) {
	result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
	result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: text})
	result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
	result.End(&provider.AssistantMessage{
		Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: text}},
		StopReason: provider.StopReasonEndTurn,
	})
}

func (p *toolWaitProbeProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.BuildSimpleOptions(model, opts))
}

func (p *toolWaitProbeProvider) snapshot() []toolWaitRecordedRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]toolWaitRecordedRequest(nil), p.requests...)
}

func (p *toolWaitProbeProvider) summarizeCount() int {
	n := 0
	for _, r := range p.snapshot() {
		if r.purpose == provider.PurposeCompaction {
			n++
		}
	}
	return n
}

func (p *toolWaitProbeProvider) conversationRequests() []toolWaitRecordedRequest {
	var out []toolWaitRecordedRequest
	for _, r := range p.snapshot() {
		if r.purpose != provider.PurposeCompaction {
			out = append(out, r)
		}
	}
	return out
}

func twContextText(ctx provider.Context) string {
	var b strings.Builder
	for _, m := range ctx.Messages {
		for _, c := range m.Content {
			b.WriteString(c.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// toolWaitBlockingTool simulates ask_user_question / a permission prompt /
// a slow tool: it blocks until release is closed (or ctx is cancelled).
type toolWaitBlockingTool struct {
	started     chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
	reply       string
}

func (t *toolWaitBlockingTool) releaseNow() {
	t.releaseOnce.Do(func() { close(t.release) })
}

func (t *toolWaitBlockingTool) Schema() ToolSchema {
	return ToolSchema{Name: twToolName, Description: "Ask the user a question"}
}

func (t *toolWaitBlockingTool) Execute(input string) (string, error) {
	return t.ExecuteContext(context.Background(), input)
}

func (t *toolWaitBlockingTool) ExecuteContext(ctx context.Context, _ string) (string, error) {
	if t.started != nil {
		select {
		case t.started <- struct{}{}:
		default:
		}
	}
	if t.release == nil {
		return t.reply, nil
	}
	select {
	case <-t.release:
		return t.reply, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (t *toolWaitBlockingTool) IsRetryable(error) bool { return false }

type toolWaitFixture struct {
	t     *testing.T
	agent *Agent
	prov  *toolWaitProbeProvider
	tool  *toolWaitBlockingTool
	clock *idleTestClock
	obs   *mockEventObserver
}

func newToolWaitFixture(t *testing.T, idle IdleSummarizeConfig, blockSummary bool) *toolWaitFixture {
	t.Helper()
	p := &toolWaitProbeProvider{
		api:          provider.Api(fmt.Sprintf("idle-toolwait-%d", testProviderCounter.Add(1))),
		blockSummary: blockSummary,
	}
	if blockSummary {
		p.summaryStarted = make(chan struct{}, 4)
	}
	provider.RegisterApiProvider(p)
	model := testModel(p.API())
	model.ContextWindow = 8000

	tool := &toolWaitBlockingTool{
		started: make(chan struct{}, 4),
		release: make(chan struct{}),
		reply:   twToolAnswer,
	}
	agent := NewAgent(Config{
		Model: model, SystemPrompt: "You are helpful", Logger: NewLogger(Error),
		Tools:              []Tool{tool},
		ContextCompression: ContextCompressionConfig{IdleSummarize: idle},
	})
	agent.SetContextWindow(8000)
	agent.SetHistory([]Message{
		{Type: Content, Role: System, Content: "You are helpful"},
		{Type: Content, Role: User, Content: twPreToolMark + " " + strings.Repeat("old-context-payload ", 40)},
		{Type: Content, Role: Assistant, Content: "EARLY-ANSWER " + strings.Repeat("old-reply-payload ", 40)},
	})
	obs := &mockEventObserver{}
	agent.AddObserver(obs)
	go func() {
		for range agent.Output {
		}
	}()

	clock := newIdleTestClock()
	installIdleSummarizeTestClock(agent, clock, idle)
	t.Cleanup(func() {
		tool.releaseNow()
		agent.Stop()
		agent.idleSummarize.Close()
	})

	return &toolWaitFixture{t: t, agent: agent, prov: p, tool: tool, clock: clock, obs: obs}
}

func (f *toolWaitFixture) startRun(t *testing.T) <-chan error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	runErr := make(chan error, 1)
	go func() { runErr <- f.agent.Run(ctx, "PLEASE-CHECK-NOW") }()
	select {
	case <-f.tool.started:
	case <-time.After(3 * time.Second):
		t.Fatal("tool did not start")
	}
	return runErr
}

func waitForCondition(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !cond() {
		t.Fatalf("condition not met within timeout: %s", what)
	}
}

// checkpointPlusOpenCall reports whether history currently holds a landed
// checkpoint immediately followed by the still-pending tool call request.
func checkpointPlusOpenCall(h []Message) bool {
	return len(h) == 2 &&
		h[0].Role == User && strings.Contains(h[0].Content, twSummaryMark) &&
		h[1].Role == Assistant && len(h[1].ToolCalls) == 1 && h[1].ToolCalls[0].ID == twToolCallID
}

func TestIdleSummarizeToolWait_CompressesBeforeToolCallAndAppendsTail(t *testing.T) {
	f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 0, Delay: 4 * time.Minute}, false)
	runErr := f.startRun(t)

	if _, armed := f.agent.IdleSummarizeState(); !armed {
		t.Fatal("idle summarize timer must be armed while a tool call runs past expected delay")
	}
	genBefore := idleSummarizeCacheGeneration(f.agent)
	f.clock.fire()

	// While the tool is STILL blocked (user has not answered / tool not done),
	// the conversation BEFORE the tool call must be compressed, with the open
	// tool call request appended right after the checkpoint.
	waitForCondition(t, "pre-tool checkpoint + open tool call request landed", func() bool {
		return checkpointPlusOpenCall(f.agent.GetHistory())
	})
	if got := idleSummarizeCacheGeneration(f.agent); got != genBefore+1 {
		t.Errorf("cacheGeneration = %d, want %d (rotated on compaction)", got, genBefore+1)
	}

	assertPreToolSummarizeRequest(t, f.prov.snapshot())
	f.assertTailAndReplayAfterToolFinishes(runErr)
}

func assertPreToolSummarizeRequest(t *testing.T, reqs []toolWaitRecordedRequest) {
	t.Helper()
	sum := lastSummarizeRequest(reqs)
	if sum == nil {
		t.Fatal("no summarize request sent")
	}
	// Pre-tool history has 3 non-system messages (seed user, seed assistant,
	// current-turn user "PLEASE-CHECK-NOW"); the summarize request must carry
	// exactly those plus the instruction — NOT the open tool call or a
	// synthetic tool result.
	msgs := sum.ctx.Messages
	if len(msgs) != 4 {
		t.Fatalf("summarize request messages = %d, want 4 (3 pre-tool messages + instruction)", len(msgs))
	}
	if msgs[0].Role != provider.RoleUser || !strings.Contains(sum.text, twPreToolMark) {
		t.Errorf("summarize request did not start with pre-tool user history: %s", sum.text)
	}
	if msgs[1].Role != provider.RoleAssistant {
		t.Errorf("summarize request second message role = %v, want assistant", msgs[1].Role)
	}
	if msgs[2].Role != provider.RoleUser || !strings.Contains(msgs[2].Content[0].Text, "PLEASE-CHECK-NOW") {
		t.Errorf("summarize request third message must be current pre-tool user input, got role=%v", msgs[2].Role)
	}
	if !twIsInstructionMessage(msgs[3]) {
		t.Errorf("summarize request last message must be summarize instruction, got role=%v", msgs[3].Role)
	}
	assertNoToolBlocks(t, msgs)
}

func lastSummarizeRequest(reqs []toolWaitRecordedRequest) *toolWaitRecordedRequest {
	var sum *toolWaitRecordedRequest
	for i := range reqs {
		if reqs[i].purpose == provider.PurposeCompaction {
			sum = &reqs[i]
		}
	}
	return sum
}

func twIsInstructionMessage(m provider.Message) bool {
	return m.Role == provider.RoleUser && len(m.Content) > 0 &&
		strings.Contains(m.Content[0].Text, compactSummaryInstruction[:40])
}

func assertNoToolBlocks(t *testing.T, msgs []provider.Message) {
	t.Helper()
	for i, m := range msgs {
		for _, b := range m.Content {
			if b.Type == provider.ContentBlockToolCall || b.Type == provider.ContentBlockToolResult {
				t.Errorf("unexpected open tool call/result block in summarize request (msg %d, type %s)", i, b.Type)
			}
		}
	}
}

func (f *toolWaitFixture) assertTailAndReplayAfterToolFinishes(runErr <-chan error) {
	f.tool.releaseNow()
	select {
	case err := <-runErr:
		if err != nil {
			f.t.Fatalf("Run failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		f.t.Fatal("Run did not finish after tool release")
	}
	assertToolCallReplyOrderInHistory(f.t, f.agent.GetHistory())

	conv := f.prov.conversationRequests()
	if len(conv) != 2 {
		f.t.Fatalf("conversation requests = %d, want 2", len(conv))
	}
	next := conv[1]
	// Next request after delay must be compact (checkpoint + exact tool
	// request/reply), never the full pre-delay transcript re-sent cold.
	if strings.Contains(next.text, twPreToolMark) {
		f.t.Errorf("next request still carried full pre-tool transcript (cache-miss blowup):\n%s", next.text)
	}
	assertToolCallReplyOrderInProviderMessages(f.t, next.ctx.Messages)
	if conv[0].promptCacheID != "" && next.promptCacheID == conv[0].promptCacheID {
		f.t.Errorf("promptCacheKey did not rotate after compaction: %q", next.promptCacheID)
	}
	f.assertCompactionProvenanceAndReplay()
}

func assertToolCallReplyOrderInHistory(t *testing.T, h []Message) {
	t.Helper()
	for i := 0; i+2 < len(h); i++ {
		if h[i].Role == User && strings.Contains(h[i].Content, twSummaryMark) {
			okCall := h[i+1].Role == Assistant && len(h[i+1].ToolCalls) == 1 && h[i+1].ToolCalls[0].ID == twToolCallID
			okRes := h[i+2].Role == ToolRole && h[i+2].ToolCallID == twToolCallID && strings.Contains(h[i+2].Content, twToolAnswer)
			if okCall && okRes {
				return
			}
		}
	}
	t.Fatalf("history lacks [checkpoint, assistant tool_call %s, tool reply %s] sequence: %+v", twToolCallID, twToolAnswer, summarizeRoles(h))
}

func summarizeRoles(h []Message) []string {
	out := make([]string, len(h))
	for i, m := range h {
		out[i] = fmt.Sprintf("%s(tc=%d,id=%s)", m.Role, len(m.ToolCalls), m.ToolCallID)
	}
	return out
}

func assertToolCallReplyOrderInProviderMessages(t *testing.T, msgs []provider.Message) {
	t.Helper()
	if len(msgs) < 3 {
		t.Fatalf("provider messages = %d, want >= 3", len(msgs))
	}
	if msgs[0].Role != provider.RoleUser || len(msgs[0].Content) == 0 || !strings.Contains(msgs[0].Content[0].Text, twSummaryMark) {
		t.Fatalf("first provider message must be checkpoint, got role=%v", msgs[0].Role)
	}
	if msgs[1].Role != provider.RoleAssistant || !twHasBlock(msgs[1], provider.ContentBlockToolCall, "") {
		t.Fatalf("second provider message must be assistant tool call %s, got role=%v", twToolCallID, msgs[1].Role)
	}
	if msgs[2].Role != provider.RoleToolResult || !twHasBlock(msgs[2], provider.ContentBlockToolResult, twToolAnswer) {
		t.Fatalf("third provider message must be tool result %s, got role=%v", twToolCallID, msgs[2].Role)
	}
}

func twHasBlock(m provider.Message, typ provider.ContentBlockType, textSubstr string) bool {
	for _, b := range m.Content {
		if b.Type != typ || b.ToolCallID != twToolCallID {
			continue
		}
		if textSubstr == "" || strings.Contains(b.Text, textSubstr) {
			return true
		}
	}
	return false
}

func (f *toolWaitFixture) assertCompactionProvenanceAndReplay() {
	t := f.t
	t.Helper()
	events := f.obs.Events()
	if !hasSummarizeCompactEvent(events) {
		t.Fatal("expected summarize EventCompact so cache-bust baseline marks intentional reset")
	}
	sumEv := lastCompactionSummaryEvent(events)
	if sumEv == nil {
		t.Fatal("missing EventCompactionSummary")
	}
	tx := sumEv.CompactionTx
	assertSummarizeTxShape(t, tx)

	replayed := EventsToHistory(buildToolWaitReplayEvents(*sumEv))
	live := f.agent.GetHistory()
	if len(replayed) != 4 || len(live) < len(replayed) {
		t.Fatalf("replayed len = %d, live len = %d; want replayed == 4", len(replayed), len(live))
	}
	liveTail := live[len(live)-len(replayed):]
	for i := range replayed {
		r, l := replayed[i], liveTail[i]
		if r.Role != l.Role || r.ToolCallID != l.ToolCallID || len(r.ToolCalls) != len(l.ToolCalls) {
			t.Errorf("replay[%d] mismatch: role=%s/%s toolCallID=%s/%s", i, r.Role, l.Role, r.ToolCallID, l.ToolCallID)
		}
	}
	if !strings.Contains(replayed[0].Content, tx.Summary) || !strings.Contains(replayed[2].Content, twToolAnswer) {
		t.Errorf("replay lost summary or tool answer: %q / %q", replayed[0].Content, replayed[2].Content)
	}
}

func hasSummarizeCompactEvent(events []OutputEvent) bool {
	for _, ev := range events {
		if ev.Type == EventCompact && ev.Compaction != nil && ev.Compaction.Strategy == string(CompressionSummarize) {
			return true
		}
	}
	return false
}

func lastCompactionSummaryEvent(events []OutputEvent) *OutputEvent {
	var out *OutputEvent
	for _, ev := range events {
		if ev.Type == EventCompactionSummary && ev.CompactionTx != nil {
			e := ev
			out = &e
		}
	}
	return out
}

func assertSummarizeTxShape(t *testing.T, tx *CompactionTx) {
	t.Helper()
	if tx.Summary == "" || tx.ShadowedStart != 0 || tx.ShadowedEnd == 0 || tx.ShadowedCount != tx.ShadowedEnd {
		t.Errorf("unexpected compaction provenance range: %+v", tx)
	}
	if len(tx.Tail) != 1 || len(tx.Tail[0].ToolCalls) != 1 || tx.Tail[0].ToolCalls[0].ID != twToolCallID {
		t.Fatalf("tx.Tail must preserve the open tool call request, got %+v", tx.Tail)
	}
}

func buildToolWaitReplayEvents(sumEv OutputEvent) []OutputEvent {
	return []OutputEvent{
		{Type: EventContent, Role: User, Text: "earlier user"},
		{Type: EventToolCall, ToolName: twToolName, ToolInput: `{"question":"continue?"}`, ToolCallID: twToolCallID},
		sumEv,
		{Type: EventToolResult, ToolResult: twToolAnswer, ToolCallID: twToolCallID, ToolName: twToolName},
		{Type: EventContent, Role: Assistant, Text: twFinalAnswer},
		{Type: EventEnd},
	}
}

func TestIdleSummarizeToolWait_ToolFinishesBeforeDelaySkipsCompress(t *testing.T) {
	f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 0, Delay: 4 * time.Minute}, false)
	runErr := f.startRun(t)

	if _, armed := f.agent.IdleSummarizeState(); !armed {
		t.Fatal("idle timer should be armed during tool execution")
	}
	f.clock.mu.Lock()
	staleTimer := f.clock.timer
	f.clock.mu.Unlock()

	// Tool finishes BEFORE delay arrives.
	f.tool.releaseNow()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not finish")
	}
	if n := f.prov.summarizeCount(); n != 0 {
		t.Fatalf("summarize calls = %d, want 0 when tool finished before delay", n)
	}
	// Firing the STALE tool-wait timer callback after completion must be a
	// no-op (generation invalidated), never compacting the next window.
	if staleTimer != nil {
		staleTimer.Reset(0)
	}
	time.Sleep(50 * time.Millisecond)
	if n := f.prov.summarizeCount(); n != 0 {
		t.Fatalf("stale tool-wait timer triggered %d summarize calls", n)
	}
}

func TestIdleSummarizeToolWait_ToolFinishesDuringInFlightSummarize(t *testing.T) {
	f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 0, Delay: 4 * time.Minute}, true)
	runErr := f.startRun(t)
	f.clock.fire()

	select {
	case <-f.prov.summaryStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("in-flight summarize did not start")
	}

	// Tool completes while summarize is still streaming. The agent must
	// cancel and wait for summarize unwind BEFORE appending results and
	// opening the next round, without clobbering the tool exchange.
	f.tool.releaseNow()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("Run returned error after cancelling tool-wait summarize: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run deadlocked waiting for cancelled summarize")
	}

	if got := f.prov.summaryOverlapNext.Load(); got != 0 {
		t.Errorf("next conversation stream opened while %d summarize streams were still unwinding", got)
	}
	conv := f.prov.conversationRequests()
	if len(conv) != 2 {
		t.Fatalf("conversation requests = %d, want 2", len(conv))
	}
	// Cancelled summarize must NOT land a partial checkpoint: original
	// pre-tool context plus the exact tool call/reply continue.
	if !strings.Contains(conv[1].text, twPreToolMark) || !strings.Contains(conv[1].text, twToolAnswer) {
		t.Fatalf("next request lost history or tool answer after cancelled summarize:\n%s", conv[1].text)
	}
	assertAssistantCallBeforeToolResult(t, conv[1].ctx.Messages)
}

func assertAssistantCallBeforeToolResult(t *testing.T, msgs []provider.Message) {
	t.Helper()
	callIdx, resIdx := -1, -1
	for i, m := range msgs {
		for _, b := range m.Content {
			if b.Type == provider.ContentBlockToolCall && b.ToolCallID == twToolCallID {
				callIdx = i
			}
			if b.Type == provider.ContentBlockToolResult && b.ToolCallID == twToolCallID {
				resIdx = i
			}
		}
	}
	if callIdx < 0 || resIdx <= callIdx {
		t.Fatalf("tool call/result pairing broken: callIdx=%d resIdx=%d", callIdx, resIdx)
	}
}

func TestIdleSummarizeToolWait_SummarizeFailureKeepsToolPairing(t *testing.T) {
	f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 0, Delay: 4 * time.Minute}, false)
	f.prov.failSummary = errors.New("400 simulated summarize rejection")
	runErr := f.startRun(t)
	f.clock.fire()

	waitForCondition(t, "failed compaction transaction closed", func() bool {
		for _, ev := range f.obs.Events() {
			if ev.Type == EventCompactionEnd && ev.CompactionTx != nil && ev.CompactionTx.Error != "" {
				return true
			}
		}
		return false
	})
	// Host notice arriving while tool is still running must park cleanly.
	f.agent.InjectUserMessage("TOOLSET-NOTICE-DURING-WAIT")
	f.tool.releaseNow()
	if err := <-runErr; err != nil {
		t.Fatalf("Run must succeed despite summarize failure: %v", err)
	}

	h := f.agent.GetHistory()
	for _, m := range h {
		if strings.Contains(m.Content, twSummaryMark) && strings.HasPrefix(m.Content, compactSummaryPreamble) {
			t.Fatal("failed summarize must not land a checkpoint")
		}
	}
	assertHistoryPairingThenHostTail(t, h)
}

func assertHistoryPairingThenHostTail(t *testing.T, h []Message) {
	t.Helper()
	callIdx := -1
	for i, m := range h {
		if m.Role == Assistant && len(m.ToolCalls) == 1 && m.ToolCalls[0].ID == twToolCallID {
			callIdx = i
		}
	}
	if callIdx < 0 || callIdx+1 >= len(h) {
		t.Fatalf("assistant tool call %s missing from history", twToolCallID)
	}
	res := h[callIdx+1]
	if res.Role != ToolRole || res.ToolCallID != twToolCallID || !strings.Contains(res.Content, twToolAnswer) {
		t.Fatalf("tool result not immediately after assistant tool_calls: %+v", summarizeRoles(h))
	}
	assertParkedNoticeAfterResults(t, h[callIdx+2:])
}

func assertParkedNoticeAfterResults(t *testing.T, after []Message) {
	t.Helper()
	joined := ""
	for _, m := range after {
		if m.Role == ToolRole {
			t.Errorf("unexpected late tool result after non-tool message: %+v", summarizeRoles(after))
		}
		joined += m.Content + "\n"
	}
	if !strings.Contains(joined, "TOOLSET-NOTICE-DURING-WAIT") {
		t.Errorf("host notice parked during tool wait was lost: %+v", summarizeRoles(after))
	}
}

func TestIdleSummarizeToolWait_HostInjectionsAfterLandingSurvive(t *testing.T) {
	f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 0, Delay: 4 * time.Minute}, false)
	runErr := f.startRun(t)
	f.clock.fire()
	waitForCondition(t, "pre-tool checkpoint + open tool call landed", func() bool {
		return checkpointPlusOpenCall(f.agent.GetHistory())
	})

	// Tool round is still open (assistant tool_call appended after checkpoint,
	// results pending). Host injections must park, then flush after results.
	f.agent.InjectUserMessage("INJECTED-USER-AFTER-LANDING")
	f.agent.InjectSystemMessage("INJECTED-SYS-AFTER-LANDING")
	if h := f.agent.GetHistory(); !checkpointPlusOpenCall(h) {
		t.Fatalf("host injection broke open tool round tail: %+v", summarizeRoles(h))
	}

	f.tool.releaseNow()
	if err := <-runErr; err != nil {
		t.Fatalf("Run: %v", err)
	}
	h := f.agent.GetHistory()
	if len(h) < 5 || h[2].Role != ToolRole || h[2].ToolCallID != twToolCallID {
		t.Fatalf("unexpected post-tool history shape: %+v", summarizeRoles(h))
	}
	if !strings.Contains(h[3].Content, "INJECTED-USER-AFTER-LANDING") || !strings.Contains(h[4].Content, "INJECTED-SYS-AFTER-LANDING") {
		t.Fatalf("parked injections not flushed in arrival order after tool results: %+v", h[3:5])
	}
}

func TestIdleSummarizeToolWait_ShrinkHistorySliceToBudget(t *testing.T) {
	hist := []Message{
		{Role: System, Content: "sys"},
		{Role: User, Content: strings.Repeat("a", 4000)},
		{Role: Assistant, Content: "", ToolCalls: []ToolCallInfo{{ID: "c1", Name: "bash", Arguments: `{}`}}},
		{Role: ToolRole, ToolCallID: "c1", Content: strings.Repeat("b", 4000)},
		{Role: User, Content: "latest request"},
		{Role: Assistant, Content: "latest reply"},
	}
	origLen := len(hist)
	// Tiny budget: must keep index 0, keep the last user turn, and never split
	// an assistant tool_calls + tool-result chain (lastUserMessageIndex widens
	// backwards over adjacent tool chains, matching dropOldestToFitLocked).
	shrunk := shrinkHistorySliceToBudget(hist, 20)
	if len(shrunk) < 3 || len(shrunk) >= len(hist) || shrunk[0].Role != System {
		t.Fatalf("shrunk = %+v: want shorter slice keeping index 0", summarizeRoles(shrunk))
	}
	assertChainSafeAndKeepsLastUser(t, shrunk)
	if len(hist) != origLen || !strings.HasPrefix(hist[1].Content, strings.Repeat("a", 100)) {
		t.Fatal("input slice was mutated")
	}
	if got := shrinkHistorySliceToBudget(hist, 1_000_000); len(got) != len(hist) {
		t.Fatalf("fitting history must be unchanged, got %d", len(got))
	}
}

func assertChainSafeAndKeepsLastUser(t *testing.T, shrunk []Message) {
	t.Helper()
	keptLastUser := false
	seenCalls := map[string]bool{}
	for _, m := range shrunk {
		if m.Content == "latest request" {
			keptLastUser = true
		}
		for _, tc := range m.ToolCalls {
			seenCalls[tc.ID] = true
		}
		if m.Role == ToolRole && !seenCalls[m.ToolCallID] {
			t.Fatalf("orphaned tool result %s in shrunk slice: %+v", m.ToolCallID, summarizeRoles(shrunk))
		}
	}
	if !keptLastUser {
		t.Fatalf("last user turn dropped by shrink: %+v", summarizeRoles(shrunk))
	}
}

func TestIdleSummarizeToolWait_SummarizeOverflowShrinksInputAndRetries(t *testing.T) {
	f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 0, Delay: 4 * time.Minute}, false)
	// Make pre-tool history larger than summarizeInputBudget (~5900 tokens) so
	// the overflow shrink has to cut older messages to fit the budget.
	f.agent.mu.Lock()
	f.agent.history = append([]Message{
		{Type: Content, Role: System, Content: "You are helpful"},
		{Type: Content, Role: User, Content: "old big question " + strings.Repeat("z", 40000)},
		{Type: Content, Role: Assistant, Content: strings.Repeat("y", 40000)},
	}, f.agent.history[1:]...)
	f.agent.mu.Unlock()
	f.prov.overflowOnceSummary.Store(true)

	before := f.agent.GetHistory()
	preTool := append([]Message(nil), before[:len(before)]...)
	summary, _, err := f.agent.summarizeForToolWait(context.Background(), preTool)
	if err != nil || !strings.Contains(summary, twSummaryMark) {
		t.Fatalf("summarizeForToolWait = (%q, %v), want summary", summary, err)
	}
	reqs := f.prov.snapshot()
	if len(reqs) != 2 {
		t.Fatalf("provider calls = %d, want 2 (overflow then shrunk retry)", len(reqs))
	}
	if len(reqs[1].ctx.Messages) >= len(reqs[0].ctx.Messages) {
		t.Fatalf("retry input not shrunk: first=%d messages, retry=%d messages", len(reqs[0].ctx.Messages), len(reqs[1].ctx.Messages))
	}
	// Live history must never be touched by snapshot summarize + shrink.
	if got := f.agent.GetHistory(); len(got) != len(before) {
		t.Fatalf("live history mutated during snapshot summarize: %d -> %d", len(before), len(got))
	}
}

func TestIdleSummarizeToolWait_RunGuardsAndCancelledLanding(t *testing.T) {
	t.Run("cancelled context exits immediately", func(t *testing.T) { testToolWaitGuardCancelledCtx(t) })
	t.Run("no open tool round is no-op", func(t *testing.T) { testToolWaitGuardNoOpenRound(t) })
	t.Run("only system closes tx without landing", func(t *testing.T) { testToolWaitNothingToSummarize(t) })
	t.Run("stale generation never lands", func(t *testing.T) { testToolWaitStaleGenerationNoLand(t) })
}

func testToolWaitGuardCancelledCtx(t *testing.T) {
	f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 0, Delay: 4 * time.Minute}, false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := f.agent.runIdleSummarize(withIdleToolWaitCtx(ctx, 0)); err == nil {
		t.Fatal("expected context.Canceled for already-cancelled ctx")
	}
	if n := f.prov.summarizeCount(); n != 0 {
		t.Fatalf("summarize calls = %d, want 0", n)
	}
}

func testToolWaitGuardNoOpenRound(t *testing.T) {
	f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 0, Delay: 4 * time.Minute}, false)
	f.agent.mu.Lock()
	f.agent.processing = true
	f.agent.toolRoundOpen = false
	f.agent.mu.Unlock()
	if err := f.agent.runToolWaitIdleSummarize(withIdleToolWaitCtx(context.Background(), 0)); err != nil {
		t.Fatalf("runToolWaitIdleSummarize = %v, want nil", err)
	}
	if n := f.prov.summarizeCount(); n != 0 {
		t.Fatalf("summarize calls = %d, want 0", n)
	}
}

func testToolWaitNothingToSummarize(t *testing.T) {
	f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 0, Delay: 4 * time.Minute}, false)
	f.agent.mu.Lock()
	f.agent.history = []Message{
		{Type: Content, Role: System, Content: "sys"},
		{Type: Content, Role: Assistant, ToolCalls: []ToolCallInfo{{ID: twToolCallID, Name: twToolName, Arguments: `{}`}}},
	}
	f.agent.processing = true
	f.agent.toolRoundOpen = true
	f.agent.toolRoundStartIdx = 1
	f.agent.mu.Unlock()

	if err := f.agent.runToolWaitIdleSummarize(withIdleToolWaitCtx(context.Background(), 0)); err != nil {
		t.Fatalf("runToolWaitIdleSummarize = %v, want nil for errNothingToSummarize", err)
	}
	if n := f.prov.summarizeCount(); n != 0 {
		t.Fatalf("summarize calls = %d, want 0", n)
	}
	assertTxClosedWithoutSummary(t, f.obs.Events())
}

func testToolWaitStaleGenerationNoLand(t *testing.T) {
	f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 0, Delay: 4 * time.Minute}, false)
	runErr := f.startRun(t)
	before := f.agent.GetHistory()

	// Valid non-cancelled ctx, but generation does not match scheduler:
	// summarize completes, then landing guard rejects it.
	s := f.agent.idleSummarize
	s.mu.Lock()
	staleGen := s.generation - 1
	s.mu.Unlock()
	if err := f.agent.runToolWaitIdleSummarize(withIdleToolWaitCtx(context.Background(), staleGen)); err != nil {
		t.Fatalf("runToolWaitIdleSummarize = %v", err)
	}
	if got := f.agent.GetHistory(); len(got) != len(before) {
		t.Fatalf("stale generation overwrote live history: got %d messages, want %d", len(got), len(before))
	}
	assertTxClosedWithoutSummary(t, f.obs.Events())
	f.tool.releaseNow()
	if err := <-runErr; err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func withIdleToolWaitCtx(ctx context.Context, gen uint64) context.Context {
	ctx = context.WithValue(ctx, idleToolWaitContextKey{}, true)
	return context.WithValue(ctx, idleGenerationContextKey{}, gen)
}

func assertTxClosedWithoutSummary(t *testing.T, events []OutputEvent) {
	t.Helper()
	starts, ends, summaries := 0, 0, 0
	for _, ev := range events {
		switch ev.Type {
		case EventCompactionStart:
			starts++
		case EventCompactionEnd:
			ends++
		case EventCompactionSummary:
			summaries++
		}
	}
	if starts == 0 || starts != ends || summaries != 0 {
		t.Fatalf("tx events starts=%d ends=%d summaries=%d, want N>0 N 0", starts, ends, summaries)
	}
}

func TestIdleSummarizeToolWait_ConfigAndThresholdGates(t *testing.T) {
	t.Run("zero delay disables timer during tool", func(t *testing.T) {
		f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 0, Delay: 0}, false)
		runErr := f.startRun(t)
		if _, armed := f.agent.IdleSummarizeState(); armed {
			t.Fatal("timer must not arm during tool execution when idle delay is 0")
		}
		f.tool.releaseNow()
		if err := <-runErr; err != nil {
			t.Fatalf("Run: %v", err)
		}
		if n := f.prov.summarizeCount(); n != 0 {
			t.Fatalf("summarize calls = %d, want 0", n)
		}
	})

	t.Run("trigger percent not met skips summarize", func(t *testing.T) {
		f := newToolWaitFixture(t, IdleSummarizeConfig{TriggerPercent: 99, Delay: 4 * time.Minute}, false)
		runErr := f.startRun(t)
		f.clock.fire()

		waitForCondition(t, "tool-wait timer attempt consumed", func() bool {
			f.agent.idleSummarize.mu.Lock()
			defer f.agent.idleSummarize.mu.Unlock()
			return f.agent.idleSummarize.attempted
		})
		time.Sleep(30 * time.Millisecond) // allow the attempt's runFn to return
		if n := f.prov.summarizeCount(); n != 0 {
			t.Fatalf("summarize calls = %d, want 0 below trigger percent", n)
		}
		f.tool.releaseNow()
		if err := <-runErr; err != nil {
			t.Fatalf("Run: %v", err)
		}
	})
}
