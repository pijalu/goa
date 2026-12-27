package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// fakeClock is a mutex-guarded deterministic Clock supporting Now, After, and
// Advance with no time.Sleep anywhere in tests.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []fakeClockTimer
}

type fakeClockTimer struct {
	at time.Time
	ch chan time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.UnixMilli(1_700_000_000_000)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	at := c.now.Add(d)
	if d <= 0 || !at.After(c.now) {
		ch <- c.now
		return ch
	}
	c.timers = append(c.timers, fakeClockTimer{at: at, ch: ch})
	return ch
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	var due []fakeClockTimer
	var keep []fakeClockTimer
	for _, t := range c.timers {
		if !t.at.After(now) {
			due = append(due, t)
		} else {
			keep = append(keep, t)
		}
	}
	c.timers = keep
	c.mu.Unlock()
	for _, t := range due {
		select {
		case t.ch <- now:
		default:
		}
	}
}

func (c *fakeClock) pendingTimers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

// inlineRunner runs callbacks synchronously (after caller releases its locks).
type inlineRunner struct{}

func (inlineRunner) Apply(fn func())     { fn() }
func (inlineRunner) ApplySync(fn func()) { fn() }

// queueRunner queues Apply closures until Drain is called (simulates commandLoop).
type queueRunner struct {
	mu     sync.Mutex
	queued []func()
}

func (r *queueRunner) Apply(fn func()) {
	r.mu.Lock()
	r.queued = append(r.queued, fn)
	r.mu.Unlock()
}

func (r *queueRunner) ApplySync(fn func()) { fn() }

func (r *queueRunner) queuedLen() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.queued)
}

func (r *queueRunner) Drain() {
	for {
		r.mu.Lock()
		if len(r.queued) == 0 {
			r.mu.Unlock()
			return
		}
		fn := r.queued[0]
		r.queued = r.queued[1:]
		r.mu.Unlock()
		fn()
	}
}

// opSink records Emit batches for broker/projector assertions.
type opSink struct {
	mu      sync.Mutex
	batches [][]Op
	onEmit  func()
}

func (s *opSink) Emit(ops []Op) {
	s.mu.Lock()
	cp := make([]Op, len(ops))
	copy(cp, ops)
	s.batches = append(s.batches, cp)
	hook := s.onEmit
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
}

func (s *opSink) flatOps() []Op {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Op
	for _, b := range s.batches {
		out = append(out, cloneOps(b)...)
	}
	return out
}

func (s *opSink) reset() {
	s.mu.Lock()
	s.batches = nil
	s.mu.Unlock()
}

// fakeActions implements SessionActions with overridable hooks and call logging.
type fakeActions struct {
	mu    sync.Mutex
	calls map[string][]any

	submitPrompt        func(context.Context, PromptRequest) error
	cancelTurn          func(context.Context, CancelRequest) error
	steerAction         func(context.Context, SteerRequest) error
	cancelOrchestration func(context.Context, OrchestrationCancelRequest) error
	invokeHotkey        func(context.Context, PluginHotkeyRequest) error
	runCommand          func(context.Context, CommandRequest) error
	selectModel         func(context.Context, ModelSelectRequest) error
	setThinking         func(context.Context, ThinkingRequest) error
	setMode             func(context.Context, ModeRequest) error
	setTool             func(context.Context, ToolSetRequest) error
	newSession          func(context.Context, SessionNewRequest) error
	loadSession         func(context.Context, SessionLoadRequest) error
	deleteSession       func(context.Context, SessionDeleteRequest) error
	respondInteraction  func(context.Context, InteractionResponse) error
	pageHistory         func(context.Context, HistoryPageRequest) (HistoryPageResult, error)
	complete            func(context.Context, CompletionRequest) (CompletionResponse, error)
}

var _ SessionActions = (*fakeActions)(nil)

func (f *fakeActions) record(name string, req any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = make(map[string][]any)
	}
	f.calls[name] = append(f.calls[name], req)
}

func (f *fakeActions) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls[name])
}

func (f *fakeActions) lastCall(name string) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.calls[name]
	if len(v) == 0 {
		return nil
	}
	return v[len(v)-1]
}

func (f *fakeActions) SubmitPrompt(ctx context.Context, req PromptRequest) error {
	f.record("SubmitPrompt", req)
	if f.submitPrompt != nil {
		return f.submitPrompt(ctx, req)
	}
	return nil
}

func (f *fakeActions) CancelTurn(ctx context.Context, req CancelRequest) error {
	f.record("CancelTurn", req)
	if f.cancelTurn != nil {
		return f.cancelTurn(ctx, req)
	}
	return nil
}

func (f *fakeActions) SteerAction(ctx context.Context, req SteerRequest) error {
	f.record("SteerAction", req)
	if f.steerAction != nil {
		return f.steerAction(ctx, req)
	}
	return nil
}

func (f *fakeActions) CancelOrchestration(ctx context.Context, req OrchestrationCancelRequest) error {
	f.record("CancelOrchestration", req)
	if f.cancelOrchestration != nil {
		return f.cancelOrchestration(ctx, req)
	}
	return nil
}

func (f *fakeActions) InvokePluginHotkey(ctx context.Context, req PluginHotkeyRequest) error {
	f.record("InvokePluginHotkey", req)
	if f.invokeHotkey != nil {
		return f.invokeHotkey(ctx, req)
	}
	return nil
}

func (f *fakeActions) RunCommand(ctx context.Context, req CommandRequest) error {
	f.record("RunCommand", req)
	if f.runCommand != nil {
		return f.runCommand(ctx, req)
	}
	return nil
}

func (f *fakeActions) SelectModel(ctx context.Context, req ModelSelectRequest) error {
	f.record("SelectModel", req)
	if f.selectModel != nil {
		return f.selectModel(ctx, req)
	}
	return nil
}

func (f *fakeActions) SetThinking(ctx context.Context, req ThinkingRequest) error {
	f.record("SetThinking", req)
	if f.setThinking != nil {
		return f.setThinking(ctx, req)
	}
	return nil
}

func (f *fakeActions) SetMode(ctx context.Context, req ModeRequest) error {
	f.record("SetMode", req)
	if f.setMode != nil {
		return f.setMode(ctx, req)
	}
	return nil
}

func (f *fakeActions) SetTool(ctx context.Context, req ToolSetRequest) error {
	f.record("SetTool", req)
	if f.setTool != nil {
		return f.setTool(ctx, req)
	}
	return nil
}

func (f *fakeActions) NewSession(ctx context.Context, req SessionNewRequest) error {
	f.record("NewSession", req)
	if f.newSession != nil {
		return f.newSession(ctx, req)
	}
	return nil
}

func (f *fakeActions) LoadSession(ctx context.Context, req SessionLoadRequest) error {
	f.record("LoadSession", req)
	if f.loadSession != nil {
		return f.loadSession(ctx, req)
	}
	return nil
}

func (f *fakeActions) DeleteSession(ctx context.Context, req SessionDeleteRequest) error {
	f.record("DeleteSession", req)
	if f.deleteSession != nil {
		return f.deleteSession(ctx, req)
	}
	return nil
}

func (f *fakeActions) RespondInteraction(ctx context.Context, req InteractionResponse) error {
	f.record("RespondInteraction", req)
	if f.respondInteraction != nil {
		return f.respondInteraction(ctx, req)
	}
	return nil
}

func (f *fakeActions) PageHistory(ctx context.Context, req HistoryPageRequest) (HistoryPageResult, error) {
	if f.pageHistory != nil {
		return f.pageHistory(ctx, req)
	}
	return HistoryPageResult{Items: []ChatItem{}}, nil
}

func (f *fakeActions) Complete(ctx context.Context, req CompletionRequest) (CompletionResponse, error) {
	if f.complete != nil {
		return f.complete(ctx, req)
	}
	return CompletionResponse{Items: []CompletionItem{}}, nil
}

func testClientID(n int) string {
	return fmt.Sprintf("ci_%032x", n)
}

func testActionID(n int) string {
	return fmt.Sprintf("act_%032x", n)
}

func testCRID(n int) string {
	return fmt.Sprintf("crq_%032x", n)
}

func mustJSONRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal JSON: %v", err)
	}
	return raw
}

func makeActionEnv(t *testing.T, id, kind, crid string, body any) Envelope {
	t.Helper()
	rawBody := json.RawMessage("{}")
	if body != nil {
		if raw, ok := body.(json.RawMessage); ok {
			rawBody = raw
		} else if s, ok := body.(string); ok {
			rawBody = json.RawMessage(s)
		} else {
			rawBody = mustJSONRaw(t, body)
		}
	}
	return Envelope{
		V:    ProtocolVersion,
		T:    TypeChatAction,
		ID:   id,
		Data: mustJSONRaw(t, ActionBody{Kind: kind, ClientRequestID: crid, Body: rawBody}),
	}
}

func decodeData[T any](t *testing.T, raw json.RawMessage) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal %s into %T: %v", string(raw), out, err)
	}
	return out
}

func assertActionCode(t *testing.T, err error, wantCode string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", wantCode)
	}
	ack := MapError(err)
	if ack.OK || ack.Code != wantCode {
		t.Fatalf("error %v mapped to %+v, want code %q", err, ack, wantCode)
	}
}

func actionErrorHTTPStatus(t *testing.T, err error) int {
	t.Helper()
	var ae *ActionError
	if !errors.As(err, &ae) {
		t.Fatalf("expected *ActionError, got %v", err)
	}
	return ae.HTTPStatus()
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func waitClosed(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s to close", label)
	}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func opPayload(t *testing.T, opName string, payload any) Op {
	t.Helper()
	return Op{Op: opName, Data: mustJSONRaw(t, payload)}
}

func goalUpsertOp(t *testing.T, g GoalCard) Op {
	t.Helper()
	return opPayload(t, OpGoalUpsert, map[string]any{"goal": g})
}

func orchUpsertOp(t *testing.T, c OrchestrationCard) Op {
	t.Helper()
	return opPayload(t, OpOrchestrationUpsert, map[string]any{"card": c})
}

func ivOp(t *testing.T, opName string, iv InteractionView) Op {
	t.Helper()
	return opPayload(t, opName, map[string]any{"interaction": iv})
}

func noticeOp(t *testing.T, text string) Op {
	t.Helper()
	return Op{Op: OpNotice, Data: mustJSONRaw(t, map[string]any{"level": "info", "text": text})}
}

func msgUpsertOp(t *testing.T, item ChatItem, hint *int) Op {
	t.Helper()
	return Op{Op: OpMessageUpsert, Data: mustJSONRaw(t, struct {
		Item      ChatItem `json:"item"`
		IndexHint *int     `json:"index_hint,omitempty"`
	}{item, hint})}
}

func toolUpsertOp(t *testing.T, itemID string, tool ToolItem) Op {
	t.Helper()
	return Op{Op: OpToolUpsert, Data: mustJSONRaw(t, map[string]any{"item_id": itemID, "tool": tool})}
}

func toolAppendOp(t *testing.T, callID, field string, from int, text string) Op {
	t.Helper()
	return Op{Op: OpToolAppend, Data: mustJSONRaw(t, map[string]any{
		"tool_call_id": callID, "field": field, "from": from, "text": text,
	})}
}
