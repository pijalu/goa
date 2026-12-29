package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// nilCtx is a deliberately nil context.Context, used to prove the port
// helpers and the action processor fail closed (or normalize) a nil context.
// It is a package var rather than a literal so the intent is named and
// staticcheck does not flag every call site as an accidental nil.
var nilCtx context.Context

type execOutcome struct {
	ack  AckData
	send bool
}

func execAsync(p *Processor, ctx context.Context, env Envelope, caller ActionCaller, ch chan<- execOutcome) {
	ack, send := p.Execute(ctx, env, caller)
	ch <- execOutcome{ack: ack, send: send}
}

func awaitExec(t *testing.T, ch <-chan execOutcome) execOutcome {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Processor.Execute goroutine")
		return execOutcome{}
	}
}

func awaitSignal(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for signal: %s", label)
	}
}

func setResultIfNonNil(ctx context.Context, v any) {
	if v != nil {
		SetActionResult(ctx, v)
	}
}

func blockOnRelease(started chan struct{}, release <-chan struct{}) {
	started <- struct{}{}
	<-release
}

func makeBlockingCancelHook(started chan struct{}, release <-chan struct{}, retErr error) func(context.Context, CancelRequest) error {
	return func(_ context.Context, _ CancelRequest) error {
		blockOnRelease(started, release)
		return retErr
	}
}

func makeBlockingPromptHook(started chan struct{}, release <-chan struct{}, retErr error) func(context.Context, PromptRequest) error {
	return func(ctx context.Context, _ PromptRequest) error {
		blockOnRelease(started, release)
		return retErr
	}
}

func inflightForClient(p *Processor, cid string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.inflight[cid]
}

func totalInflight(p *Processor) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, v := range p.inflight {
		n += v
	}
	return n
}

func idemMapLen(p *Processor, cid string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.idem[cid])
}

func cridMapLen(p *Processor) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.crid)
}

func bucketTokens(p *Processor, cid, kind string) float64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	cm := p.buckets[cid]
	if cm == nil || cm[kind] == nil {
		return 0
	}
	return cm[kind].tokens
}

func goodDriverCaller(cid string) ActionCaller {
	return ActionCaller{ClientID: cid, IsDriver: true, ReadOnly: false}
}

func mustAckOK(t *testing.T, ack AckData, send bool) {
	t.Helper()
	if !send || !ack.OK {
		t.Fatalf("expected OK ack with send=true, got send=%v ack=%+v", send, ack)
	}
}

func assertAckFailure(t *testing.T, ack AckData, send bool, wantCode string) {
	t.Helper()
	if !send || ack.OK || ack.Code != wantCode {
		t.Fatalf("expected failure code %q (send=true), got send=%v ack=%+v", wantCode, send, ack)
	}
	if wantCode != "rate_limited" && wantCode != "stale_session" && len(ack.Result) != 0 {
		t.Fatalf("failure code %q must omit result, got %s", wantCode, string(ack.Result))
	}
}

func retryAfterMSFromAck(t *testing.T, ack AckData) int {
	t.Helper()
	m := decodeData[map[string]int](t, ack.Result)
	return m["retry_after_ms"]
}

func TestProcessorIgnoresClientOpField(t *testing.T) {
	t.Run("steer-op-forced-for-all-4-kinds", checkSteerOpForcedAllKinds)
	t.Run("steer-body-type-error-validation", checkSteerBodyValidation)
	t.Run("all-17-mutating-kinds-dispatch-exact-dtos", checkAllMutatingKindsDispatch)
	t.Run("tool-set-body-validation-and-read-only", checkToolSetBodyValidation)
	t.Run("action-result-sink-and-context-helpers", checkActionResultAndContextHelpers)
}

func checkSteerOpForcedAllKinds(t *testing.T) {
	cases := []struct {
		kind    string
		wantOp  string
		body    string
		wantReq SteerRequest
	}{
		{"steering.remove", "remove", `{"op":"send_now","index":2,"return_to_composer":true}`, SteerRequest{Op: "remove", Index: 2, ReturnToComposer: true}},
		{"steering.send_now", "send_now", `{"op":"followup_remove","index":0,"return_to_composer":false}`, SteerRequest{Op: "send_now", Index: 0, ReturnToComposer: false}},
		{"followup.remove", "followup_remove", `{"op":"remove","index":3}`, SteerRequest{Op: "followup_remove", Index: 3}},
		{"followup.send_now", "followup_send_now", `{"op":"remove","index":4,"return_to_composer":true}`, SteerRequest{Op: "followup_send_now", Index: 4, ReturnToComposer: true}},
		// Even absent or hostile op strings are overwritten.
		{"followup.send_now", "followup_send_now", `{"op":"__delete__x","index":7}`, SteerRequest{Op: "followup_send_now", Index: 7}},
		{"steering.remove", "remove", `{"index":1}`, SteerRequest{Op: "remove", Index: 1}},
	}
	for _, tc := range cases {
		fa := &fakeActions{}
		p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa, SessionID: func() string { return "sess-steer" }})
		env := makeActionEnv(t, testActionID(1), tc.kind, "", json.RawMessage(tc.body))
		ack, send := p.Execute(context.Background(), env, goodDriverCaller(testClientID(10)))
		mustAckOK(t, ack, send)
		if fa.count("SteerAction") != 1 {
			t.Fatalf("%s SteerAction calls = %d, want 1", tc.kind, fa.count("SteerAction"))
		}
		got, ok := fa.lastCall("SteerAction").(SteerRequest)
		if !ok || !reflect.DeepEqual(got, tc.wantReq) {
			t.Fatalf("%s SteerRequest = %+v, want %+v", tc.kind, got, tc.wantReq)
		}
	}
}

func checkToolSetBodyValidation(t *testing.T) {
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa})
	caller := goodDriverCaller(testClientID(12))

	// Body decode failures and type errors are validation_error and must never
	// reach SessionActions.SetTool.
	badBodies := []string{
		`{"name":123,"enabled":true}`,
		`{"name":"verify","enabled":"yes"}`,
	}
	for i, body := range badBodies {
		env := makeActionEnv(t, testActionID(100+i), "tool.set", "", body)
		ack, send := p.Execute(context.Background(), env, caller)
		assertAckFailure(t, ack, send, "validation_error")
		if actionStatusOf(ack.Code) != 400 {
			t.Fatalf("tool.set validation_error status = %d, want 400", actionStatusOf(ack.Code))
		}
	}
	if fa.count("SetTool") != 0 {
		t.Fatalf("SetTool must not be called for undecodable bodies, calls=%d", fa.count("SetTool"))
	}

	// A body without enabled decodes to a nil pointer; the action surface owns
	// the "enabled is required" rejection, so the DTO must arrive nil.
	envMissing := makeActionEnv(t, testActionID(110), "tool.set", "", `{"name":"verify"}`)
	ackMissing, sendMissing := p.Execute(context.Background(), envMissing, caller)
	mustAckOK(t, ackMissing, sendMissing)
	got, ok := fa.lastCall("SetTool").(ToolSetRequest)
	if !ok || got.Name != "verify" || got.Enabled != nil {
		t.Fatalf("tool.set DTO for missing enabled = %+v, want {Name:verify Enabled:nil}", fa.lastCall("SetTool"))
	}

	// Explicit false must survive decoding as a non-nil false pointer.
	envFalse := makeActionEnv(t, testActionID(111), "tool.set", "", `{"name":"verify","enabled":false}`)
	ackFalse, sendFalse := p.Execute(context.Background(), envFalse, caller)
	mustAckOK(t, ackFalse, sendFalse)
	gotFalse, _ := fa.lastCall("SetTool").(ToolSetRequest)
	if gotFalse.Enabled == nil || *gotFalse.Enabled {
		t.Fatalf("tool.set DTO for enabled=false = %+v, want non-nil false pointer", gotFalse)
	}

	// Read-only and viewer callers are refused by the generic gate with
	// read_only (403) and never reach SetTool.
	before := fa.count("SetTool")
	for _, rc := range []ActionCaller{
		{ClientID: testClientID(13), IsDriver: true, ReadOnly: true},
		{ClientID: testClientID(14), IsDriver: false, ReadOnly: false},
	} {
		env := makeActionEnv(t, testActionID(120), "tool.set", "", `{"name":"verify","enabled":true}`)
		ack, send := p.Execute(context.Background(), env, rc)
		assertAckFailure(t, ack, send, "read_only")
		if actionStatusOf(ack.Code) != 403 {
			t.Fatalf("tool.set read_only status = %d, want 403", actionStatusOf(ack.Code))
		}
	}
	if fa.count("SetTool") != before {
		t.Fatalf("read-only callers must not reach SetTool, calls=%d want %d", fa.count("SetTool"), before)
	}
}

func checkSteerBodyValidation(t *testing.T) {
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa})
	// index must be int -> decodeKindBody fails with validation_error, SteerAction not called.
	env := makeActionEnv(t, testActionID(1), "steering.remove", "", `{"op":"remove","index":"two"}`)
	ack, send := p.Execute(context.Background(), env, goodDriverCaller(testClientID(10)))
	assertAckFailure(t, ack, send, "validation_error")
	if actionStatusOf(ack.Code) != 400 || fa.count("SteerAction") != 0 {
		t.Fatalf("steer validation_error status=%d calls=%d", actionStatusOf(ack.Code), fa.count("SteerAction"))
	}
	// Non-steer kind DTO decode failure also yields validation_error.
	env2 := makeActionEnv(t, testActionID(2), "command.run", "", `{"command":123}`)
	ack2, send2 := p.Execute(context.Background(), env2, goodDriverCaller(testClientID(10)))
	assertAckFailure(t, ack2, send2, "validation_error")
	if fa.count("RunCommand") != 0 {
		t.Fatal("RunCommand must not be called on undecodable body")
	}
}

func actionStatusOf(code string) int { return HTTPStatusForCode(code) }

type dispatchCase struct {
	kind       string
	method     string
	crid       string
	body       any
	wantMethod any
}

func mutatingDispatchTable(live string) []dispatchCase {
	return []dispatchCase{
		{"prompt.submit", "SubmitPrompt", "", PromptRequest{Text: "hello world", Mode: "queue", AttachmentIDs: []string{"att1", "att2"}, SteerTarget: "main"}, PromptRequest{Text: "hello world", Mode: "queue", AttachmentIDs: []string{"att1", "att2"}, SteerTarget: "main"}},
		{"turn.cancel", "CancelTurn", "", CancelRequest{Reason: "user-stop", ExpectedTurnID: "turn-7"}, CancelRequest{Reason: "user-stop", ExpectedTurnID: "turn-7"}},
		{"command.run", "RunCommand", "", CommandRequest{Command: "/model", Args: "gpt"}, CommandRequest{Command: "/model", Args: "gpt"}},
		{"interaction.respond", "RespondInteraction", "", InteractionResponse{RequestID: "ir-1", Action: "select", Value: "v1", Text: "", ActionID: "", SelectedIDs: []string{"t1"}, ExpectedVersion: 4}, InteractionResponse{RequestID: "ir-1", Action: "select", Value: "v1", SelectedIDs: []string{"t1"}, ExpectedVersion: 4}},
		{"model.select", "SelectModel", "", ModelSelectRequest{Provider: "anthropic", Model: "claude-x"}, ModelSelectRequest{Provider: "anthropic", Model: "claude-x"}},
		{"thinking.set", "SetThinking", "", ThinkingRequest{Level: "high"}, ThinkingRequest{Level: "high"}},
		{"mode.set", "SetMode", "", ModeRequest{Mode: "plan", Autonomy: "auto"}, ModeRequest{Mode: "plan", Autonomy: "auto"}},
		{"tool.set", "SetTool", "", ToolSetRequest{Name: "verify", Enabled: ptr(true)}, ToolSetRequest{Name: "verify", Enabled: ptr(true)}},
		{"session.new", "NewSession", "", SessionNewRequest{ExpectedSessionID: live, Confirm: true}, SessionNewRequest{ExpectedSessionID: live, Confirm: true}},
		{"session.load", "LoadSession", "", SessionLoadRequest{Name: "mysess", ExpectedSessionID: live, Confirm: true}, SessionLoadRequest{Name: "mysess", ExpectedSessionID: live, Confirm: true}},
		{"session.delete", "DeleteSession", "", SessionDeleteRequest{Name: "old-sess"}, SessionDeleteRequest{Name: "old-sess"}},
		{"steering.remove", "SteerAction", "", map[string]any{"op": "evil", "index": 5, "return_to_composer": true}, SteerRequest{Op: "remove", Index: 5, ReturnToComposer: true}},
		{"steering.send_now", "SteerAction", "", map[string]any{"op": "remove", "index": 6}, SteerRequest{Op: "send_now", Index: 6}},
		{"followup.remove", "SteerAction", "", map[string]any{"op": "send_now", "index": 8}, SteerRequest{Op: "followup_remove", Index: 8}},
		{"followup.send_now", "SteerAction", "", map[string]any{"op": "remove", "index": 9}, SteerRequest{Op: "followup_send_now", Index: 9}},
		{"orchestration.cancel", "CancelOrchestration", "", OrchestrationCancelRequest{RunID: "orch-run-3"}, OrchestrationCancelRequest{RunID: "orch-run-3"}},
		{"plugin.hotkey", "InvokePluginHotkey", "", PluginHotkeyRequest{KeyName: "F9"}, PluginHotkeyRequest{KeyName: "F9"}},
	}
}

func checkAllMutatingKindsDispatch(t *testing.T) {
	live := "sess-live-dispatch"
	cases := mutatingDispatchTable(live)
	if len(cases) != 17 {
		t.Fatalf("expected 17 mutating kinds in table, got %d", len(cases))
	}
	seenKinds := map[string]bool{}
	for i, tc := range cases {
		seenKinds[tc.kind] = true
		assertOneDispatchCase(t, live, i, tc)
	}
	if len(seenKinds) != 17 || len(AllowedActionKinds()) != 18 {
		t.Fatalf("expected 17 distinct mutating kinds + ping = 18: seen=%d allowed=%d", len(seenKinds), len(AllowedActionKinds()))
	}
	if !containsString(AllowedActionKinds(), "ping") {
		t.Fatal("AllowedActionKinds must include ping")
	}
}

func assertOneDispatchCase(t *testing.T, live string, i int, tc dispatchCase) {
	t.Helper()
	crid := testCRID(i + 1)
	fa := &fakeActions{}
	var gotCaller BrokerCaller
	var gotCRID string
	fa.submitPrompt = func(ctx context.Context, _ PromptRequest) error {
		gotCaller = BrokerCallerFromContext(ctx)
		gotCRID = ClientRequestIDFromContext(ctx)
		return nil
	}
	fa.cancelTurn = func(ctx context.Context, _ CancelRequest) error {
		gotCaller = BrokerCallerFromContext(ctx)
		gotCRID = ClientRequestIDFromContext(ctx)
		return nil
	}
	fa.runCommand = func(ctx context.Context, _ CommandRequest) error {
		gotCaller = BrokerCallerFromContext(ctx)
		gotCRID = ClientRequestIDFromContext(ctx)
		return nil
	}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa, SessionID: func() string { return live }})
	cid := testClientID(300 + i)
	env := makeActionEnv(t, testActionID(i+1), tc.kind, crid, tc.body)
	ack, send := p.Execute(context.Background(), env, goodDriverCaller(cid))
	mustAckOK(t, ack, send)
	if string(ack.Result) != "{}" {
		t.Fatalf("%s default Result = %s, want {}", tc.kind, string(ack.Result))
	}
	if fa.count(tc.method) != 1 || !reflect.DeepEqual(fa.lastCall(tc.method), tc.wantMethod) {
		t.Fatalf("%s dispatched to %s with %+v, want %+v", tc.kind, tc.method, fa.lastCall(tc.method), tc.wantMethod)
	}
	if tc.kind == "prompt.submit" || tc.kind == "turn.cancel" || tc.kind == "command.run" {
		wantBC := BrokerCaller{ClientID: cid, IsDriver: true, ReadOnly: false}
		if !reflect.DeepEqual(gotCaller, wantBC) || gotCRID != crid {
			t.Fatalf("%s ctx caller/crid = %+v/%q, want %+v/%q", tc.kind, gotCaller, gotCRID, wantBC, crid)
		}
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func checkActionResultAndContextHelpers(t *testing.T) {
	checkContextHelperPorts(t)
	checkActionResultSinkBehavior(t)
}

func checkContextHelperPorts(t *testing.T) {
	checkBrokerCallerAndCRIDCtxPorts(t)
	checkActionResultSinkPorts(t)
}

func checkBrokerCallerAndCRIDCtxPorts(t *testing.T) {
	if !reflect.DeepEqual(BrokerCallerFromContext(context.Background()), BrokerCaller{ReadOnly: true}) ||
		!reflect.DeepEqual(BrokerCallerFromContext(nilCtx), BrokerCaller{ReadOnly: true}) {
		t.Fatal("BrokerCallerFromContext missing must fail closed with ReadOnly:true")
	}
	bc := BrokerCaller{ClientID: "ci_x", IsDriver: true, ReadOnly: false}
	if !reflect.DeepEqual(BrokerCallerFromContext(WithBrokerCaller(context.Background(), bc)), bc) {
		t.Fatal("WithBrokerCaller round-trip failed")
	}
	if ClientRequestIDFromContext(context.Background()) != "" || ClientRequestIDFromContext(nilCtx) != "" {
		t.Fatal("ClientRequestIDFromContext absent must be empty")
	}
	if ClientRequestIDFromContext(WithClientRequestID(context.Background(), "crq_abc")) != "crq_abc" {
		t.Fatal("WithClientRequestID round-trip failed")
	}
}

func checkActionResultSinkPorts(t *testing.T) {
	if SetActionResult(nilCtx, 1) || SetActionResult(context.Background(), 1) {
		t.Fatal("SetActionResult without sink must return false")
	}
	if _, ok := ActionResultFromContext(context.Background()); ok {
		t.Fatal("ActionResultFromContext without sink must return ok=false")
	}
	if _, ok := ActionResultFromContext(nilCtx); ok {
		t.Fatal("ActionResultFromContext(nil) must return ok=false")
	}
	sctx := WithActionResultSink(context.Background())
	if _, ok := ActionResultFromContext(sctx); ok {
		t.Fatal("fresh sink must report unset")
	}
	if !SetActionResult(sctx, map[string]any{"k": "v1"}) || SetActionResult(sctx, map[string]any{"k": "v2"}) {
		t.Fatal("SetActionResult must be first-write-wins")
	}
	if v, ok := ActionResultFromContext(sctx); !ok || !reflect.DeepEqual(v, map[string]any{"k": "v1"}) {
		t.Fatalf("ActionResultFromContext = %v ok=%v", v, ok)
	}
}

func checkActionResultSinkBehavior(t *testing.T) {
	fa := &fakeActions{}
	fa.cancelTurn = func(ctx context.Context, _ CancelRequest) error {
		SetActionResult(ctx, map[string]any{"stopped": true, "n": 1})
		SetActionResult(ctx, "second-ignored")
		return nil
	}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa})
	ack, send := p.Execute(context.Background(), makeActionEnv(t, testActionID(50), "turn.cancel", "", nil), goodDriverCaller(testClientID(50)))
	mustAckOK(t, ack, send)
	wantRes := map[string]any{"stopped": true, "n": float64(1)}
	if !reflect.DeepEqual(decodeData[map[string]any](t, ack.Result), wantRes) {
		t.Fatalf("ack.Result from SetActionResult = %s", string(ack.Result))
	}

	fa.cancelTurn = func(ctx context.Context, _ CancelRequest) error {
		SetActionResult(ctx, make(chan int)) // unmarshalable -> {} fallback
		return nil
	}
	ack2, send2 := p.Execute(context.Background(), makeActionEnv(t, testActionID(51), "turn.cancel", "", nil), goodDriverCaller(testClientID(50)))
	mustAckOK(t, ack2, send2)
	if string(ack2.Result) != "{}" {
		t.Fatalf("unmarshalable SetActionResult value must fall back to {}, got %s", string(ack2.Result))
	}
}

func assertDedupAndCount(t *testing.T, ack AckData, wantDedup bool, gotCount, wantCount int) {
	t.Helper()
	if ack.Dedup != wantDedup || gotCount != wantCount {
		t.Fatalf("got Dedup=%v count=%d, want Dedup=%v count=%d (ack=%+v)", ack.Dedup, gotCount, wantDedup, wantCount, ack)
	}
}

func TestPromptCRIDSessionScoped(t *testing.T) {
	t.Run("session-scoped-across-clients-and-rotation", checkCRIDSessionScoping)
	t.Run("non-prompt-ignores-crid-and-failure-not-cached", checkCRIDNonPromptAndFailureRules)
	t.Run("idemp-caches-nondedup-failure-crid-does-not", checkCRIDVsIDempFailureContrast)
	t.Run("concurrent-crid-inflight-dedups-one-execution", checkCRIDConcurrentInflight)
	t.Run("crid-waiter-timeout-and-ctx-cancel", checkCRIDWaiterTimeoutAndCancel)
	t.Run("crid-ttl-and-512-fifo", checkCRIDTTLAndFIFO)
}

func checkCRIDSessionScoping(t *testing.T) {
	var curSession atomic.Value
	curSession.Store("sess-1")
	liveFn := func() string { return curSession.Load().(string) }
	fa := &fakeActions{}
	var seenCRIDs []string
	fa.submitPrompt = func(ctx context.Context, _ PromptRequest) error {
		seenCRIDs = append(seenCRIDs, ClientRequestIDFromContext(ctx))
		SetActionResult(ctx, map[string]any{"delivered_as": "new_turn"})
		return nil
	}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa, SessionID: liveFn})
	crid := testCRID(1)
	body := map[string]any{"text": "hello", "expected_session_id": "sess-1"}

	ackA, sendA := p.Execute(context.Background(), makeActionEnv(t, testActionID(1), "prompt.submit", crid, body), goodDriverCaller(testClientID(1)))
	mustAckOK(t, ackA, sendA)
	assertDedupAndCount(t, ackA, false, fa.count("SubmitPrompt"), 1)
	if !reflect.DeepEqual(seenCRIDs, []string{crid}) {
		t.Fatalf("SubmitPrompt ctx ClientRequestID = %v, want [%s]", seenCRIDs, crid)
	}

	// Second tab (different clientID, NEW action ID) same crid in same session -> dedup.
	ackB, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(2), "prompt.submit", crid, body), goodDriverCaller(testClientID(2)))
	mustAckOK(t, ackB, true)
	assertDedupAndCount(t, ackB, true, fa.count("SubmitPrompt"), 1)
	if !bytes.Equal(ackA.Result, ackB.Result) {
		t.Fatalf("crid replay Result must match original: %s vs %s", string(ackA.Result), string(ackB.Result))
	}

	// Same session+crid with different text still dedups (never start a second turn).
	otherBody := map[string]any{"text": "different text same crid", "expected_session_id": "sess-1"}
	ackOther, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(3), "prompt.submit", crid, otherBody), goodDriverCaller(testClientID(2)))
	mustAckOK(t, ackOther, true)
	assertDedupAndCount(t, ackOther, true, fa.count("SubmitPrompt"), 1)

	// Rotate live session -> same crid in new session executes again.
	curSession.Store("sess-2")
	bodyS2 := map[string]any{"text": "hello", "expected_session_id": "sess-2"}
	ackS2, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(4), "prompt.submit", crid, bodyS2), goodDriverCaller(testClientID(1)))
	mustAckOK(t, ackS2, true)
	assertDedupAndCount(t, ackS2, false, fa.count("SubmitPrompt"), 2)
	if cridMapLen(p) != 2 {
		t.Fatalf("expected 2 session-scoped crid entries, got %d", cridMapLen(p))
	}

	// Back to sess-1 -> earlier entry still dedups.
	curSession.Store("sess-1")
	ackBack, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(5), "prompt.submit", crid, body), goodDriverCaller(testClientID(3)))
	mustAckOK(t, ackBack, true)
	assertDedupAndCount(t, ackBack, true, fa.count("SubmitPrompt"), 2)
}

func codeToActionErr(codes []string, i int) error {
	if i < 0 || i >= len(codes) {
		return nil
	}
	switch codes[i] {
	case "":
		return nil
	case "rate_limited":
		return NewActionError("rate_limited", "").WithRetryAfter(150)
	case "raw_error":
		return errors.New("raw backend secret failure")
	case "ctx_deadline":
		return context.DeadlineExceeded
	default:
		return NewActionError(codes[i], "")
	}
}

func makeSeqCancelHook(n *atomic.Int32, codes []string) func(context.Context, CancelRequest) error {
	return func(_ context.Context, _ CancelRequest) error {
		idx := int(n.Add(1)) - 1
		return codeToActionErr(codes, idx)
	}
}

func makeSeqPromptHook(n *atomic.Int32, codes []string) func(context.Context, PromptRequest) error {
	return func(_ context.Context, _ PromptRequest) error {
		idx := int(n.Add(1)) - 1
		return codeToActionErr(codes, idx)
	}
}

func checkCRIDNonPromptAndFailureRules(t *testing.T) {
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa, SessionID: func() string { return "sess-x" }})
	crid := testCRID(9)
	for i := 1; i <= 2; i++ {
		env := makeActionEnv(t, testActionID(100+i), "command.run", crid, CommandRequest{Command: "/ls"})
		ack, send := p.Execute(context.Background(), env, goodDriverCaller(testClientID(1)))
		mustAckOK(t, ack, send)
		if ack.Dedup {
			t.Fatal("non-prompt.submit with distinct Envelope.ID must not crid-dedup")
		}
	}
	if fa.count("RunCommand") != 2 || cridMapLen(p) != 0 {
		t.Fatalf("non-prompt crid handling wrong: runCount=%d cridLen=%d", fa.count("RunCommand"), cridMapLen(p))
	}

	// Failure not cached in crid: turn_busy then retry (new Envelope.ID, same crid) re-executes and caches success.
	var n atomic.Int32
	fa.submitPrompt = makeSeqPromptHook(&n, []string{"turn_busy", ""})
	body := map[string]any{"text": "hi"}
	ack1, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(201), "prompt.submit", crid, body), goodDriverCaller(testClientID(1)))
	assertAckFailure(t, ack1, true, "turn_busy")
	if cridMapLen(p) != 0 {
		t.Fatal("failed prompt.submit must be deleted from p.crid")
	}
	ack2, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(202), "prompt.submit", crid, body), goodDriverCaller(testClientID(1)))
	mustAckOK(t, ack2, true)
	assertDedupAndCount(t, ack2, false, fa.count("SubmitPrompt"), 2)
	ack3, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(203), "prompt.submit", crid, body), goodDriverCaller(testClientID(1)))
	mustAckOK(t, ack3, true)
	assertDedupAndCount(t, ack3, true, fa.count("SubmitPrompt"), 2)
}

func checkCRIDVsIDempFailureContrast(t *testing.T) {
	fa := &fakeActions{}
	fa.submitPrompt = func(_ context.Context, _ PromptRequest) error {
		return NewActionError("turn_busy", "")
	}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa, SessionID: func() string { return "sess-x" }})
	crid := testCRID(11)
	body := map[string]any{"text": "steer me"}
	id := testActionID(301)

	// turn_busy IS cached in per-client idemp: same Envelope.ID retries dedup.
	ack1, _ := p.Execute(context.Background(), makeActionEnv(t, id, "prompt.submit", crid, body), goodDriverCaller(testClientID(1)))
	assertAckFailure(t, ack1, true, "turn_busy")
	ackSameID, _ := p.Execute(context.Background(), makeActionEnv(t, id, "prompt.submit", crid, body), goodDriverCaller(testClientID(1)))
	assertAckFailure(t, ackSameID, true, "turn_busy")
	assertDedupAndCount(t, ackSameID, true, fa.count("SubmitPrompt"), 1)

	// NOT in crid: Retry with a NEW action ID re-executes SubmitPrompt.
	ackNewID, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(302), "prompt.submit", crid, body), goodDriverCaller(testClientID(2)))
	assertAckFailure(t, ackNewID, true, "turn_busy")
	assertDedupAndCount(t, ackNewID, false, fa.count("SubmitPrompt"), 2)

	// Same Envelope.ID with different crid -> id_conflict (bodyHash binds crid too).
	ackConflict, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(302), "prompt.submit", testCRID(12), body), goodDriverCaller(testClientID(2)))
	assertAckFailure(t, ackConflict, true, "id_conflict")
}

func checkCRIDConcurrentInflight(t *testing.T) {
	fc := newFakeClock()
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	fa := &fakeActions{}
	fa.submitPrompt = makeBlockingPromptHook(started, release, nil)
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa, SessionID: func() string { return "sess-c" }})
	crid := testCRID(21)
	body := map[string]any{"text": "one shared prompt"}

	chA := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), makeActionEnv(t, testActionID(401), "prompt.submit", crid, body), goodDriverCaller(testClientID(1)), chA)
	awaitSignal(t, started, "first SubmitPrompt entered hook")
	assertMutexNotHeld(t, &p.mu, "Processor.mu while SubmitPrompt running")

	chB := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), makeActionEnv(t, testActionID(402), "prompt.submit", crid, body), goodDriverCaller(testClientID(2)), chB)
	waitForFakeTimers(t, fc, 1) // tab B waiting on 10s timer in waitCRID
	close(release)

	rA := awaitExec(t, chA)
	rB := awaitExec(t, chB)
	mustAckOK(t, rA.ack, rA.send)
	mustAckOK(t, rB.ack, rB.send)
	assertDedupAndCount(t, rA.ack, false, fa.count("SubmitPrompt"), 1)
	assertDedupAndCount(t, rB.ack, true, fa.count("SubmitPrompt"), 1)
}

func waitForFakeTimers(t *testing.T, fc *fakeClock, minTimers int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for fc.pendingTimers() < minTimers {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for >= %d fake timers, have %d", minTimers, fc.pendingTimers())
		}
		runtime.Gosched()
	}
}

func checkCRIDWaiterTimeoutAndCancel(t *testing.T) {
	t.Run("10s-clock-timeout-returns-command-loop-busy", checkCRIDClockTimeout)
	t.Run("ctx-cancel-returns-command-loop-busy", checkCRIDContextCancel)
}

func checkCRIDClockTimeout(t *testing.T) {
	fc := newFakeClock()
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	fa := &fakeActions{}
	fa.submitPrompt = makeBlockingPromptHook(started, release, nil)
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa, SessionID: func() string { return "sess-to" }})
	crid := testCRID(22)
	body := map[string]any{"text": "slow submit"}

	chA := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), makeActionEnv(t, testActionID(411), "prompt.submit", crid, body), goodDriverCaller(testClientID(1)), chA)
	awaitSignal(t, started, "holder SubmitPrompt started")

	chB := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), makeActionEnv(t, testActionID(412), "prompt.submit", crid, body), goodDriverCaller(testClientID(2)), chB)
	waitForFakeTimers(t, fc, 1)

	fc.Advance(11 * time.Second)
	rB := awaitExec(t, chB)
	assertAckFailure(t, rB.ack, rB.send, "command_loop_busy")
	if actionStatusOf(rB.ack.Code) != 503 || rB.ack.Message != "prompt submission timed out" {
		t.Fatalf("crid timeout ack wrong: %+v", rB.ack)
	}
	close(release)
	rA := awaitExec(t, chA)
	mustAckOK(t, rA.ack, rA.send)
	ackC, sendC := p.Execute(context.Background(), makeActionEnv(t, testActionID(413), "prompt.submit", crid, body), goodDriverCaller(testClientID(3)))
	mustAckOK(t, ackC, sendC)
	assertDedupAndCount(t, ackC, true, fa.count("SubmitPrompt"), 1)
}

func checkCRIDContextCancel(t *testing.T) {
	fc := newFakeClock()
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	fa := &fakeActions{}
	fa.submitPrompt = makeBlockingPromptHook(started, release, nil)
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa, SessionID: func() string { return "sess-cc" }})
	crid := testCRID(23)
	body := map[string]any{"text": "cancelled waiter"}

	chA := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), makeActionEnv(t, testActionID(421), "prompt.submit", crid, body), goodDriverCaller(testClientID(1)), chA)
	awaitSignal(t, started, "holder SubmitPrompt started")

	ctxB, cancelB := context.WithCancel(context.Background())
	chB := make(chan execOutcome, 1)
	go execAsync(p, ctxB, makeActionEnv(t, testActionID(422), "prompt.submit", crid, body), goodDriverCaller(testClientID(2)), chB)
	waitForFakeTimers(t, fc, 1)
	cancelB()
	rB := awaitExec(t, chB)
	assertAckFailure(t, rB.ack, rB.send, "command_loop_busy")
	if rB.ack.Message != "prompt submission cancelled" {
		t.Fatalf("crid ctx-cancel message = %q", rB.ack.Message)
	}
	close(release)
	rA := awaitExec(t, chA)
	mustAckOK(t, rA.ack, rA.send)
	if fa.count("SubmitPrompt") != 1 {
		t.Fatal("SubmitPrompt must still have run once")
	}
}

func checkCRIDTTLAndFIFO(t *testing.T) {
	t.Run("10m-ttl-expiry", checkCRIDTTLExpiry)
	t.Run("512-fifo-cap", checkCRIDFIFO512)
}

func checkCRIDTTLExpiry(t *testing.T) {
	fc := newFakeClock()
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa, SessionID: func() string { return "sess-ttl" }})
	crid := testCRID(31)
	body := map[string]any{"text": "ttl check"}

	_, _ = p.Execute(context.Background(), makeActionEnv(t, testActionID(431), "prompt.submit", crid, body), goodDriverCaller(testClientID(1)))
	fc.Advance(10 * time.Minute) // exact TTL still cached
	ackExact, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(432), "prompt.submit", crid, body), goodDriverCaller(testClientID(2)))
	mustAckOK(t, ackExact, true)
	assertDedupAndCount(t, ackExact, true, fa.count("SubmitPrompt"), 1)
	fc.Advance(time.Millisecond) // now strictly > 10m -> expired
	ackAfter, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(433), "prompt.submit", crid, body), goodDriverCaller(testClientID(3)))
	mustAckOK(t, ackAfter, true)
	assertDedupAndCount(t, ackAfter, false, fa.count("SubmitPrompt"), 2)
	if cridMapLen(p) != 1 {
		t.Fatalf("expired crid entry must be pruned so p.crid size is 1, got %d", cridMapLen(p))
	}
}

func checkCRIDFIFO512(t *testing.T) {
	fc := newFakeClock()
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa, SessionID: func() string { return "sess-fifo" }})
	caller := goodDriverCaller(testClientID(1))
	const total = 513
	cridAt := func(i int) string { return testCRID(1000 + i) }
	for i := 0; i < total; i++ {
		fc.Advance(time.Second) // +2 tokens/s refill > 1 consumed; total 513s < 600s TTL
		env := makeActionEnv(t, testActionID(5000+i), "prompt.submit", cridAt(i), map[string]any{"text": "m", "i": i})
		ack, send := p.Execute(context.Background(), env, caller)
		mustAckOK(t, ack, send)
	}
	assertDedupAndCount(t, AckData{Dedup: false}, false, fa.count("SubmitPrompt"), total)
	if got := cridMapLen(p); got != 512 {
		t.Fatalf("p.crid size = %d, want capped at 512", got)
	}
	// crid #1 (second oldest, still within newest 512) still dedups.
	fc.Advance(time.Second)
	ackKept, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(9001), "prompt.submit", cridAt(1), map[string]any{"text": "m", "i": 1}), caller)
	mustAckOK(t, ackKept, true)
	assertDedupAndCount(t, ackKept, true, fa.count("SubmitPrompt"), total)
	// Oldest crid #0 evicted by FIFO -> new action ID re-executes it.
	fc.Advance(time.Second)
	ackOld, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(9000), "prompt.submit", cridAt(0), map[string]any{"text": "m", "i": 0}), caller)
	mustAckOK(t, ackOld, true)
	assertDedupAndCount(t, ackOld, false, fa.count("SubmitPrompt"), total+1)
}

func TestProcessorIdempotency(t *testing.T) {
	t.Run("same-id-same-body-dedups-compact-whitespace", checkIDempBasicDedupAndHash)
	t.Run("id-scoped-per-client-and-hash-parts", checkIDempKeyScopingAndHashParts)
	t.Run("non-transient-cached-transient-not-cached", checkIDempTransientVsPersistent)
	t.Run("inflight-concurrent-wait-dedup-conflict-and-mu-free", checkIDempInflightConcurrent)
	t.Run("inflight-waiter-ctx-cancel-and-30s-timeout-no-ack", checkIDempInflightAbandon)
	t.Run("transient-completion-wakes-waiters-rate-limited-250", checkIDempTransientWakesWaiters)
	t.Run("inflight-cap-32-rate-limited-uncached", checkIDempInflightCap32)
	t.Run("fifo-256-and-10m-ttl-and-global-prune", checkIDempBoundsAndTTL)
	t.Run("per-kind-token-buckets-table-and-refill", checkProcessorTokenBuckets)
	t.Run("envelope-shape-gates-ping-metrics-panic-fallback", checkProcessorGatesPingAndSafety)
}

func checkIDempBasicDedupAndHash(t *testing.T) {
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa})
	caller := goodDriverCaller(testClientID(10))
	id := testActionID(1)

	env1 := makeActionEnv(t, id, "turn.cancel", "", json.RawMessage(`{"reason":"user","expected_turn_id":"t1"}`))
	ack1, send1 := p.Execute(context.Background(), env1, caller)
	mustAckOK(t, ack1, send1)
	assertDedupAndCount(t, ack1, false, fa.count("CancelTurn"), 1)

	// Whitespace-only formatting difference -> jsonCompact equal -> dedup hit.
	env2 := makeActionEnv(t, id, "turn.cancel", "", json.RawMessage(`{  "reason" : "user" ,   "expected_turn_id" : "t1" }`))
	ack2, _ := p.Execute(context.Background(), env2, caller)
	mustAckOK(t, ack2, true)
	assertDedupAndCount(t, ack2, true, fa.count("CancelTurn"), 1)
	if !bytes.Equal(ack1.Result, ack2.Result) {
		t.Fatal("dedup Result must be byte-identical to original")
	}

	// Same ID different body -> id_conflict (409, uncached, never executes).
	env3 := makeActionEnv(t, id, "turn.cancel", "", json.RawMessage(`{"reason":"other"}`))
	ack3, send3 := p.Execute(context.Background(), env3, caller)
	assertAckFailure(t, ack3, send3, "id_conflict")
	if actionStatusOf("id_conflict") != 409 || ack3.Message != "action id already used with a different payload" || fa.count("CancelTurn") != 1 {
		t.Fatalf("id_conflict details wrong: %+v", ack3)
	}
	// id_conflict itself never overwrites cached entry.
	ackAgain, _ := p.Execute(context.Background(), env1, caller)
	assertDedupAndCount(t, ackAgain, true, fa.count("CancelTurn"), 1)

	// Exact computeBodyHash rule properties: whitespace-insensitive, sensitive to kind/crid/body-order.
	rawCompact1 := json.RawMessage(`{"a": 1, "b": [true, "x"]}`)
	rawCompact2 := json.RawMessage(`{"a":1,"b":[true,"x"]}`)
	if computeBodyHash("prompt.submit", "crq_1", rawCompact1) != computeBodyHash("prompt.submit", "crq_1", rawCompact2) {
		t.Fatal("computeBodyHash must compact whitespace")
	}
	if computeBodyHash("prompt.submit", "crq_1", rawCompact1) == computeBodyHash("turn.cancel", "crq_1", rawCompact1) {
		t.Fatal("computeBodyHash must include kind")
	}
	if computeBodyHash("prompt.submit", "crq_1", rawCompact1) == computeBodyHash("prompt.submit", "crq_2", rawCompact1) {
		t.Fatal("computeBodyHash must include client_request_id")
	}
}

func checkIDempKeyScopingAndHashParts(t *testing.T) {
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa})
	id := testActionID(77)
	cidA, cidB := testClientID(11), testClientID(12)
	body := map[string]any{"reason": "r"}

	ackA, _ := p.Execute(context.Background(), makeActionEnv(t, id, "turn.cancel", "", body), goodDriverCaller(cidA))
	mustAckOK(t, ackA, true)
	ackB, _ := p.Execute(context.Background(), makeActionEnv(t, id, "turn.cancel", "", body), goodDriverCaller(cidB))
	mustAckOK(t, ackB, true)
	assertDedupAndCount(t, ackB, false, fa.count("CancelTurn"), 2) // separate per-client idemp namespaces

	// Different kind with same env.ID on cidA -> id_conflict (hash binds kind).
	ackKind, _ := p.Execute(context.Background(), makeActionEnv(t, id, "command.run", "", map[string]any{"reason": "r"}), goodDriverCaller(cidA))
	assertAckFailure(t, ackKind, true, "id_conflict")
	// Different crid with same env.ID on cidA -> id_conflict (hash binds crid).
	ackCRID, _ := p.Execute(context.Background(), makeActionEnv(t, id, "turn.cancel", testCRID(5), body), goodDriverCaller(cidA))
	assertAckFailure(t, ackCRID, true, "id_conflict")

	// json.Compact does not reorder object keys -> key-order change changes bodyHash (exact spec rule).
	ackKeyOrder, _ := p.Execute(context.Background(), makeActionEnv(t, id, "turn.cancel", "", json.RawMessage(`{"expected_turn_id":"t9","reason":"r"}`)), goodDriverCaller(cidA))
	assertAckFailure(t, ackKeyOrder, true, "id_conflict")
	// Original entry on cidA unaffected by id_conflict attempts.
	ackStillA, _ := p.Execute(context.Background(), makeActionEnv(t, id, "turn.cancel", "", body), goodDriverCaller(cidA))
	assertDedupAndCount(t, ackStillA, true, fa.count("CancelTurn"), 2)
}

func checkIDempTransientVsPersistent(t *testing.T) {
	cid := testClientID(20)
	caller := goodDriverCaller(cid)
	// turn_busy (non-transient 409) cached in idemp.
	fa1 := &fakeActions{}
	fa1.cancelTurn = makeSeqCancelHook(new(atomic.Int32), []string{"turn_busy"})
	p1 := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa1})
	id1 := testActionID(1)
	ack1, _ := p1.Execute(context.Background(), makeActionEnv(t, id1, "turn.cancel", "", nil), caller)
	assertAckFailure(t, ack1, true, "turn_busy")
	ack1b, _ := p1.Execute(context.Background(), makeActionEnv(t, id1, "turn.cancel", "", nil), caller)
	assertAckFailure(t, ack1b, true, "turn_busy")
	assertDedupAndCount(t, ack1b, true, fa1.count("CancelTurn"), 1)
	if ack1.Message != ack1b.Message || !bytes.Equal(ack1.Result, ack1b.Result) {
		t.Fatal("dedup failure replay must preserve code/message/result")
	}

	// command_loop_busy and rate_limited are transient -> deleted from idemp so same-ID retry executes fresh.
	for _, code := range []string{"command_loop_busy", "rate_limited"} {
		fa := &fakeActions{}
		var n atomic.Int32
		fa.cancelTurn = makeSeqCancelHook(&n, []string{code, ""})
		p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa})
		id := testActionID(2)
		a1, _ := p.Execute(context.Background(), makeActionEnv(t, id, "turn.cancel", "", nil), caller)
		assertAckFailure(t, a1, true, code)
		if code == "rate_limited" && retryAfterMSFromAck(t, a1) != 150 {
			t.Fatalf("rate_limited retry_after_ms from ActionError RetryAfterMS = %d, want 150", retryAfterMSFromAck(t, a1))
		}
		a2, _ := p.Execute(context.Background(), makeActionEnv(t, id, "turn.cancel", "", nil), caller)
		mustAckOK(t, a2, true)
		assertDedupAndCount(t, a2, false, fa.count("CancelTurn"), 2)
		a3, _ := p.Execute(context.Background(), makeActionEnv(t, id, "turn.cancel", "", nil), caller)
		mustAckOK(t, a3, true)
		assertDedupAndCount(t, a3, true, fa.count("CancelTurn"), 2)
	}

	// Raw non-ActionError error -> internal_error without raw err text (and cached since non-transient).
	faRaw := &fakeActions{}
	faRaw.cancelTurn = makeSeqCancelHook(new(atomic.Int32), []string{"raw_error"})
	pRaw := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: faRaw})
	r1, _ := pRaw.Execute(context.Background(), makeActionEnv(t, testActionID(3), "turn.cancel", "", nil), caller)
	assertAckFailure(t, r1, true, "internal_error")
	if strings.Contains(r1.Message, "secret") || r1.Message == "raw backend secret failure" {
		t.Fatalf("internal_error ack must not leak raw err text: %q", r1.Message)
	}

	// context.DeadlineExceeded from SessionActions maps to transient command_loop_busy (uncached).
	faDl := &fakeActions{}
	faDl.cancelTurn = makeSeqCancelHook(new(atomic.Int32), []string{"ctx_deadline", ""})
	pDl := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: faDl})
	d1, _ := pDl.Execute(context.Background(), makeActionEnv(t, testActionID(4), "turn.cancel", "", nil), caller)
	assertAckFailure(t, d1, true, "command_loop_busy")
	d2, _ := pDl.Execute(context.Background(), makeActionEnv(t, testActionID(4), "turn.cancel", "", nil), caller)
	mustAckOK(t, d2, true)
	assertDedupAndCount(t, d2, false, faDl.count("CancelTurn"), 2)
}

func makeBlockingCancelHookResult(started chan struct{}, release <-chan struct{}, resVal any, retErr error) func(context.Context, CancelRequest) error {
	return func(ctx context.Context, _ CancelRequest) error {
		blockOnRelease(started, release)
		setResultIfNonNil(ctx, resVal)
		return retErr
	}
}

func checkIDempInflightConcurrent(t *testing.T) {
	fc := newFakeClock()
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	fa := &fakeActions{}
	fa.cancelTurn = makeBlockingCancelHookResult(started, release, map[string]string{"ran": "once"}, nil)
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa})
	cid := testClientID(30)
	caller := goodDriverCaller(cid)
	id := testActionID(31)
	env := makeActionEnv(t, id, "turn.cancel", "", map[string]string{"reason": "go"})

	ch1 := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), env, caller, ch1)
	awaitSignal(t, started, "holder CancelTurn started")
	assertMutexNotHeld(t, &p.mu, "Processor.mu while SessionActions running")
	if inflightForClient(p, cid) != 1 || totalInflight(p) != 1 {
		t.Fatal("expected 1 inflight slot during execution")
	}

	// Inflight conflict (same ID, different body) returns id_conflict immediately without waiting.
	confEnv := makeActionEnv(t, id, "turn.cancel", "", map[string]string{"reason": "different"})
	cAck, cSend := p.Execute(context.Background(), confEnv, caller)
	assertAckFailure(t, cAck, cSend, "id_conflict")

	// Concurrent inflight retry (same ID, matching body) blocks in waitIdemInflight on 30s timer.
	ch2 := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), env, caller, ch2)
	waitForFakeTimers(t, fc, 1)
	assertMutexNotHeld(t, &p.mu, "Processor.mu while inflight waiter blocked")
	if isChannelReady(ch2) {
		t.Fatal("inflight waiter must still be blocked before original finishes")
	}

	close(release)
	r1 := awaitExec(t, ch1)
	r2 := awaitExec(t, ch2)
	mustAckOK(t, r1.ack, r1.send)
	mustAckOK(t, r2.ack, r2.send)
	if r1.ack.Dedup || !r2.ack.Dedup || !bytes.Equal(r1.ack.Result, r2.ack.Result) || fa.count("CancelTurn") != 1 {
		t.Fatalf("inflight dedup wrong: r1.Dedup=%v r2.Dedup=%v count=%d", r1.ack.Dedup, r2.ack.Dedup, fa.count("CancelTurn"))
	}
	if totalInflight(p) != 0 || idemMapLen(p, cid) != 1 {
		t.Fatalf("post-completion inflight/idem state wrong: inflight=%d idemLen=%d", totalInflight(p), idemMapLen(p, cid))
	}
}

func isChannelReady(ch <-chan execOutcome) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func checkIDempInflightAbandon(t *testing.T) {
	t.Run("ctx-cancel-returns-send-false-empty-ack", checkIDempWaiterCtxCancel)
	t.Run("30s-timer-returns-send-false-and-original-caches", checkIDempWaiterClockTimeout)
}

func checkIDempWaiterCtxCancel(t *testing.T) {
	fc := newFakeClock()
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	fa := &fakeActions{}
	fa.cancelTurn = makeBlockingCancelHook(started, release, nil)
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa})
	cid := testClientID(31)
	caller := goodDriverCaller(cid)
	env := makeActionEnv(t, testActionID(32), "turn.cancel", "", nil)

	ch1 := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), env, caller, ch1)
	awaitSignal(t, started, "holder started")

	ctx2, cancel2 := context.WithCancel(context.Background())
	ch2 := make(chan execOutcome, 1)
	go execAsync(p, ctx2, env, caller, ch2)
	waitForFakeTimers(t, fc, 1)
	cancel2()
	r2 := awaitExec(t, ch2)
	if r2.send || !reflect.DeepEqual(r2.ack, AckData{}) {
		t.Fatalf("abandoned ctx-cancelled inflight wait must return (AckData{}, false), got %+v send=%v", r2.ack, r2.send)
	}
	close(release)
	r1 := awaitExec(t, ch1)
	mustAckOK(t, r1.ack, r1.send)
	// Original still cached so next retry gets Dedup:true.
	ack3, send3 := p.Execute(context.Background(), env, caller)
	mustAckOK(t, ack3, send3)
	assertDedupAndCount(t, ack3, true, fa.count("CancelTurn"), 1)
}

func checkIDempWaiterClockTimeout(t *testing.T) {
	fc := newFakeClock()
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	fa := &fakeActions{}
	fa.cancelTurn = makeBlockingCancelHook(started, release, nil)
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa})
	cid := testClientID(32)
	caller := goodDriverCaller(cid)
	env := makeActionEnv(t, testActionID(33), "turn.cancel", "", nil)

	ch1 := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), env, caller, ch1)
	awaitSignal(t, started, "holder started")

	ch2 := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), env, caller, ch2)
	waitForFakeTimers(t, fc, 1)
	fc.Advance(31 * time.Second) // 30s max inflight wait exceeded
	r2 := awaitExec(t, ch2)
	if r2.send || !reflect.DeepEqual(r2.ack, AckData{}) {
		t.Fatalf("30s abandoned inflight wait must return (AckData{}, false), got %+v send=%v", r2.ack, r2.send)
	}
	if isChannelReady(ch1) {
		t.Fatal("original execution must keep running independently after waiter timeout")
	}
	close(release)
	r1 := awaitExec(t, ch1)
	mustAckOK(t, r1.ack, r1.send)
	ack3, send3 := p.Execute(context.Background(), env, caller)
	mustAckOK(t, ack3, send3)
	assertDedupAndCount(t, ack3, true, fa.count("CancelTurn"), 1)
	if totalInflight(p) != 0 {
		t.Fatal("no inflight slots may leak after timeout")
	}
}

func checkIDempTransientWakesWaiters(t *testing.T) {
	fc := newFakeClock()
	started := make(chan struct{}, 8)
	release := make(chan struct{})
	fa := &fakeActions{}
	fa.cancelTurn = makeBlockingCancelHook(started, release, NewActionError("command_loop_busy", ""))
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa})
	cid := testClientID(33)
	caller := goodDriverCaller(cid)
	env := makeActionEnv(t, testActionID(34), "turn.cancel", "", nil)

	ch1 := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), env, caller, ch1)
	awaitSignal(t, started, "holder started")
	ch2 := make(chan execOutcome, 1)
	go execAsync(p, context.Background(), env, caller, ch2)
	waitForFakeTimers(t, fc, 1)

	close(release)
	r1 := awaitExec(t, ch1)
	r2 := awaitExec(t, ch2)
	assertAckFailure(t, r1.ack, r1.send, "command_loop_busy")
	assertAckFailure(t, r2.ack, r2.send, "rate_limited")
	if retryAfterMSFromAck(t, r2.ack) != 250 || r2.ack.Message != "concurrent action was rate limited" {
		t.Fatalf("transient inflight waiter rate_limited details wrong: %+v", r2.ack)
	}
	if fa.count("CancelTurn") != 1 {
		t.Fatalf("thundering herd prevented: CancelTurn must run once, ran %d", fa.count("CancelTurn"))
	}
	if idemMapLen(p, cid) != 0 || totalInflight(p) != 0 {
		t.Fatal("transient idem entry must be deleted and inflight released")
	}
	// Fresh retry of same ID now executes cleanly (transient was not cached).
	fa.cancelTurn = nil // both prior goroutines joined above; safe to swap hook
	ack3, send3 := p.Execute(context.Background(), env, caller)
	mustAckOK(t, ack3, send3)
	if fa.count("CancelTurn") != 2 || ack3.Dedup {
		t.Fatalf("post-transient retry must execute fresh, count=%d dedup=%v", fa.count("CancelTurn"), ack3.Dedup)
	}
}

func checkIDempInflightCap32(t *testing.T) {
	fc := newFakeClock()
	started := make(chan struct{}, 64)
	release := make(chan struct{})
	fa := &fakeActions{}
	fa.cancelTurn = makeBlockingCancelHook(started, release, nil)
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa})
	cid := testClientID(34)
	caller := goodDriverCaller(cid)

	results := make(chan execOutcome, 64)
	for i := 1; i <= 32; i++ {
		go execAsync(p, context.Background(), makeActionEnv(t, testActionID(100+i), "turn.cancel", "", nil), caller, results)
		awaitSignal(t, started, "holder entered CancelTurn hook") // token consumed before advancing clock
		fc.Advance(time.Second)                                   // refill bucket for next holder
	}
	if inflightForClient(p, cid) != 32 || idemMapLen(p, cid) != 32 {
		t.Fatalf("expected 32 inflight, got %d idemLen=%d", inflightForClient(p, cid), idemMapLen(p, cid))
	}

	id33Env := assertInflightCapRejects33rd(t, p, fc, caller, cid)

	// An EXISTING inflight ID still joins dedup wait even when cap 32 reached.
	joinEnv := makeActionEnv(t, testActionID(101), "turn.cancel", "", nil)
	go execAsync(p, context.Background(), joinEnv, caller, results)
	waitForFakeTimers(t, fc, 1) // join-waiter registered 30s timer -> in waitIdemInflight, not cap-rejected

	close(release)
	okCount, dedupCount := countInflightBatchResults(t, results, 33)
	if okCount != 32 || dedupCount != 1 {
		t.Fatalf("expected 32 fresh + 1 dedup, got %d + %d", okCount, dedupCount)
	}
	if totalInflight(p) != 0 || idemMapLen(p, cid) != 32 {
		t.Fatal("inflight count must drain to 0 with 32 completed entries cached")
	}
	// Uncached 33rd ID now executes for real.
	ack33b, send33b := p.Execute(context.Background(), id33Env, caller)
	mustAckOK(t, ack33b, send33b)
	assertDedupAndCount(t, ack33b, false, fa.count("CancelTurn"), 33)
}

func assertInflightCapRejects33rd(t *testing.T, p *Processor, fc *fakeClock, caller ActionCaller, cid string) Envelope {
	t.Helper()
	fc.Advance(time.Second)
	id33Env := makeActionEnv(t, testActionID(133), "turn.cancel", "", nil)
	ack33, send33 := p.Execute(context.Background(), id33Env, caller)
	assertAckFailure(t, ack33, send33, "rate_limited")
	if retryAfterMSFromAck(t, ack33) != 250 || actionStatusOf(ack33.Code) != 429 {
		t.Fatalf("inflight cap 33rd retry_after_ms = %d, want 250 (429)", retryAfterMSFromAck(t, ack33))
	}
	if idemMapLen(p, cid) != 32 || inflightForClient(p, cid) != 32 {
		t.Fatal("33rd inflight cap rejection must be uncached and not consume inflight slot")
	}
	return id33Env
}

func countInflightBatchResults(t *testing.T, ch <-chan execOutcome, n int) (int, int) {
	t.Helper()
	okCount, dedupCount := 0, 0
	for i := 0; i < n; i++ {
		r := awaitExec(t, ch)
		mustAckOK(t, r.ack, r.send)
		if r.ack.Dedup {
			dedupCount++
		} else {
			okCount++
		}
	}
	return okCount, dedupCount
}

func checkIDempBoundsAndTTL(t *testing.T) {
	t.Run("10m-ttl-exact-boundary", checkIDempTTL10m)
	t.Run("256-completed-fifo-cap", checkIDempFIFO256)
	t.Run("global-256-clientid-prune-idle-stale", checkIDempGlobalClientPrune)
}

func checkIDempTTL10m(t *testing.T) {
	fc := newFakeClock()
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa})
	caller := goodDriverCaller(testClientID(35))
	env := makeActionEnv(t, testActionID(40), "turn.cancel", "", map[string]any{"reason": "x"})

	_, send := p.Execute(context.Background(), env, caller)
	if !send {
		t.Fatal("first Execute must send")
	}
	fc.Advance(10 * time.Minute)
	ackExact, _ := p.Execute(context.Background(), env, caller)
	mustAckOK(t, ackExact, true)
	assertDedupAndCount(t, ackExact, true, fa.count("CancelTurn"), 1)

	fc.Advance(time.Millisecond) // strictly > 10m -> expired from idemp
	ackExpired, _ := p.Execute(context.Background(), env, caller)
	mustAckOK(t, ackExpired, true)
	assertDedupAndCount(t, ackExpired, false, fa.count("CancelTurn"), 2)
	p.mu.Lock()
	orderLen := len(p.idemOrder[caller.ClientID])
	p.mu.Unlock()
	if orderLen != 1 || idemMapLen(p, caller.ClientID) != 1 {
		t.Fatalf("pruned idemOrder must be compacted and rebuilt cleanly: orderLen=%d", orderLen)
	}
}

func checkIDempFIFO256(t *testing.T) {
	fc := newFakeClock()
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa})
	cid := testClientID(36)
	caller := goodDriverCaller(cid)
	idAt := func(i int) string { return testActionID(10000 + i) }
	bodyAt := func(i int) map[string]any {
		return map[string]any{"reason": "r", "expected_turn_id": "t" + strconv.Itoa(i)}
	}

	const total = 257
	for i := 0; i < total; i++ {
		fc.Advance(2 * time.Second) // refill 20 tokens (burst 20), total elapsed 514s < 600s TTL
		ack, send := p.Execute(context.Background(), makeActionEnv(t, idAt(i), "turn.cancel", "", bodyAt(i)), caller)
		mustAckOK(t, ack, send)
	}
	if idemMapLen(p, cid) != 256 || totalInflight(p) != 0 {
		t.Fatalf("idem per-client map len = %d, want capped at 256 completed", idemMapLen(p, cid))
	}
	// Check retained oldest (#1) BEFORE re-executing evicted #0 (which would append and evict #1).
	fc.Advance(2 * time.Second)
	ackKept, _ := p.Execute(context.Background(), makeActionEnv(t, idAt(1), "turn.cancel", "", bodyAt(1)), caller)
	mustAckOK(t, ackKept, true)
	assertDedupAndCount(t, ackKept, true, fa.count("CancelTurn"), total)

	fc.Advance(2 * time.Second)
	ackEvicted, _ := p.Execute(context.Background(), makeActionEnv(t, idAt(0), "turn.cancel", "", bodyAt(0)), caller)
	mustAckOK(t, ackEvicted, true)
	assertDedupAndCount(t, ackEvicted, false, fa.count("CancelTurn"), total+1)
}

func checkIDempGlobalClientPrune(t *testing.T) {
	fc := newFakeClock()
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa})
	for i := 0; i < 256; i++ {
		cid := testClientID(20000 + i)
		ack, send := p.Execute(context.Background(), makeActionEnv(t, testActionID(30000+i), "turn.cancel", "", nil), goodDriverCaller(cid))
		mustAckOK(t, ack, send)
	}
	p.mu.Lock()
	bucketsBefore := len(p.idem)
	p.mu.Unlock()
	if bucketsBefore != 256 {
		t.Fatalf("expected 256 per-client idem buckets, got %d", bucketsBefore)
	}
	fc.Advance(11 * time.Minute) // all entries > 10m old and zero inflight
	cidLast := testClientID(20999)
	ackLast, sendLast := p.Execute(context.Background(), makeActionEnv(t, testActionID(30999), "turn.cancel", "", nil), goodDriverCaller(cidLast))
	mustAckOK(t, ackLast, sendLast)
	p.mu.Lock()
	idemBucketsAfter := len(p.idem)
	orderBucketsAfter := len(p.idemOrder)
	bucketsMapAfter := len(p.buckets)
	p.mu.Unlock()
	if idemBucketsAfter != 1 || orderBucketsAfter != 1 || bucketsMapAfter != 1 {
		t.Fatalf("idle stale client buckets must be pruned when len(p.idem)>=256: idem=%d order=%d buckets=%d", idemBucketsAfter, orderBucketsAfter, bucketsMapAfter)
	}
}

func checkProcessorTokenBuckets(t *testing.T) {
	t.Run("exact-18-kind-burst-refill-table", checkBucketSpecTableExact)
	t.Run("prompt-submit-refill-and-retry-after-ms", checkPromptSubmitBucketRefill)
	t.Run("session-new-and-bucket-isolation-and-rate-before-idem", checkSessionBucketAndIsolation)
	t.Run("stale-buckets-pruned-over-256-clients", checkStaleBucketsPruned)
}

func checkBucketSpecTableExact(t *testing.T) {
	type br struct{ burst, refill float64 }
	want := map[string]br{
		"prompt.submit":        {10, 2},
		"command.run":          {10, 5},
		"interaction.respond":  {20, 10},
		"steering.remove":      {20, 10},
		"steering.send_now":    {20, 10},
		"followup.remove":      {20, 10},
		"followup.send_now":    {20, 10},
		"orchestration.cancel": {20, 10},
		"turn.cancel":          {20, 10},
		"plugin.hotkey":        {20, 10},
		"model.select":         {10, 2},
		"thinking.set":         {10, 2},
		"mode.set":             {10, 2},
		"tool.set":             {10, 2},
		"session.new":          {3, 0.5},
		"session.load":         {3, 0.5},
		"session.delete":       {5, 1},
		"ping":                 {0, 0},
	}
	got := map[string]br{}
	for k, spec := range actionKindTable {
		got[k] = br{spec.burst, spec.refill}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("actionKindTable burst/refill mismatch:\ngot  %v\nwant %v", got, want)
	}
}

func checkPromptSubmitBucketRefill(t *testing.T) {
	fc := newFakeClock()
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa, SessionID: func() string { return "s" }})
	cid := testClientID(40)
	caller := goodDriverCaller(cid)

	for i := 0; i < 10; i++ {
		env := makeActionEnv(t, testActionID(40000+i), "prompt.submit", "", map[string]any{"text": "x"})
		ack, send := p.Execute(context.Background(), env, caller)
		mustAckOK(t, ack, send)
	}
	rid11 := testActionID(40010)
	env11 := makeActionEnv(t, rid11, "prompt.submit", "", map[string]any{"text": "eleventh"})
	a11, s11 := p.Execute(context.Background(), env11, caller)
	assertAckFailure(t, a11, s11, "rate_limited")
	if retryAfterMSFromAck(t, a11) != 500 {
		t.Fatalf("11th prompt.submit retry_after_ms = %d, want 500", retryAfterMSFromAck(t, a11))
	}
	fc.Advance(100 * time.Millisecond)
	a11b, _ := p.Execute(context.Background(), env11, caller)
	assertAckFailure(t, a11b, true, "rate_limited")
	if retryAfterMSFromAck(t, a11b) != 400 {
		t.Fatalf("after 100ms backoff retry_after_ms = %d, want 400", retryAfterMSFromAck(t, a11b))
	}
	// Rate-limited id must NOT be in idemp; after 400ms more retry with DIFFERENT body under same ID succeeds (no id_conflict).
	fc.Advance(400 * time.Millisecond)
	env11NewBody := makeActionEnv(t, rid11, "prompt.submit", "", map[string]any{"text": "different body after rate limit"})
	a11ok, s11ok := p.Execute(context.Background(), env11NewBody, caller)
	mustAckOK(t, a11ok, s11ok)
	if a11ok.Dedup || fa.count("SubmitPrompt") != 11 {
		t.Fatal("rate-limited attempt must never enter idemp (no id_conflict, executes fresh)")
	}
}

func checkSessionBucketAndIsolation(t *testing.T) {
	fc := newFakeClock()
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa, SessionID: func() string { return "s" }})
	cidA, cidB := testClientID(41), testClientID(42)
	callerA, callerB := goodDriverCaller(cidA), goodDriverCaller(cidB)

	bodyNew := map[string]any{"expected_session_id": "s", "confirm": true}
	for i := 0; i < 3; i++ {
		ack, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(41000+i), "session.new", "", bodyNew), callerA)
		mustAckOK(t, ack, true)
	}
	a4, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(41003), "session.new", "", bodyNew), callerA)
	assertAckFailure(t, a4, true, "rate_limited")
	if retryAfterMSFromAck(t, a4) != 2000 {
		t.Fatalf("session.new 4th retry_after_ms = %d, want 2000 (0.5/s refill)", retryAfterMSFromAck(t, a4))
	}
	fc.Advance(500 * time.Millisecond)
	a4b, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(41003), "session.new", "", bodyNew), callerA)
	if retryAfterMSFromAck(t, a4b) != 1500 {
		t.Fatalf("session.new after 0.5s retry_after_ms = %d, want 1500", retryAfterMSFromAck(t, a4b))
	}

	// Per-client isolation: cidB has its own session.new bucket.
	ackB, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(41004), "session.new", "", bodyNew), callerB)
	mustAckOK(t, ackB, true)
	// Per-kind isolation: cidA session.new exhausted but command.run still allowed.
	ackCmd, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(41005), "command.run", "", map[string]any{"command": "/help"}), callerA)
	mustAckOK(t, ackCmd, true)

	// Spec §9.5 step 1: bucket gate runs BEFORE idemp lookup, so an already-cached id also gets rate_limited when bucket is empty.
	cidC := testClientID(43)
	callerC := goodDriverCaller(cidC)
	turnBody := map[string]any{"reason": "x"}
	for i := 0; i < 20; i++ {
		ack, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(42000+i), "turn.cancel", "", turnBody), callerC)
		mustAckOK(t, ack, true)
	}
	cachedEnv := makeActionEnv(t, testActionID(42000), "turn.cancel", "", turnBody)
	aCachedRL, _ := p.Execute(context.Background(), cachedEnv, callerC)
	assertAckFailure(t, aCachedRL, true, "rate_limited")
}

func checkStaleBucketsPruned(t *testing.T) {
	fc := newFakeClock()
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa})
	for i := 0; i < 260; i++ {
		cid := testClientID(50000 + i)
		ack, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(50000+i), "turn.cancel", "", nil), goodDriverCaller(cid))
		mustAckOK(t, ack, true)
	}
	p.mu.Lock()
	nBefore := len(p.buckets)
	p.mu.Unlock()
	if nBefore != 260 {
		t.Fatalf("expected 260 client buckets, got %d", nBefore)
	}
	fc.Advance(11 * time.Minute) // all idle > 10m
	cidNew := testClientID(50999)
	ackNew, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(50999), "turn.cancel", "", nil), goodDriverCaller(cidNew))
	mustAckOK(t, ackNew, true)
	p.mu.Lock()
	nAfter := len(p.buckets)
	p.mu.Unlock()
	if nAfter != 1 {
		t.Fatalf("idle stale buckets must be pruned when len(p.buckets)>256: got %d, want 1", nAfter)
	}
}

func checkProcessorGatesPingAndSafety(t *testing.T) {
	t.Run("envelope-shape-matrix", checkProcessorEnvelopeShapeMatrix)
	t.Run("gate-order-2a-2b-2c-2d", checkProcessorGateOrder)
	t.Run("session-gates-exact-fields", checkProcessorSessionGates)
	t.Run("ping-inline-bypass-and-payload", checkProcessorPingInline)
	t.Run("panic-recovery-and-inflight-cleanup", checkProcessorPanicRecovery)
	t.Run("broker-fallback-interaction-respond", checkProcessorBrokerFallback)
	t.Run("processor-metrics-integration", checkProcessorMetricsIntegration)
	t.Run("live-session-id-precedence-and-nil-ctx", checkProcessorSessionIDAndNilCtx)
}

type shapeCase struct {
	name     string
	env      Envelope
	wantCode string
}

func shapeCases(t *testing.T) []shapeCase {
	id := testActionID(1)
	validTurn := makeActionEnv(t, id, "turn.cancel", "", nil)
	return []shapeCase{
		{"bad-version", func() Envelope { e := validTurn; e.V = 2; return e }(), "unsupported_version"},
		{"wrong-envelope-type", func() Envelope { e := validTurn; e.T = "chat.hello"; return e }(), "invalid_action"},
		{"empty-id", func() Envelope { e := validTurn; e.ID = ""; return e }(), "invalid_action_id"},
		{"bad-chars-id", func() Envelope { e := validTurn; e.ID = "bad id!"; return e }(), "invalid_action_id"},
		{"too-long-id", func() Envelope { e := validTurn; e.ID = strings.Repeat("a", 129); return e }(), "invalid_action_id"},
		{"empty-data", func() Envelope { e := validTurn; e.Data = nil; return e }(), "bad_message"},
		{"non-object-data", func() Envelope { e := validTurn; e.Data = json.RawMessage(`[1,2]`); return e }(), "bad_message"},
		{"broken-json-data", func() Envelope { e := validTurn; e.Data = json.RawMessage(`{"kind":`); return e }(), "bad_message"},
		{"unknown-kind", makeActionEnv(t, id, "nuke.all", "", nil), "invalid_action"},
		{"empty-kind", makeActionEnv(t, id, "", "", nil), "invalid_action"},
		{"array-body", makeActionEnv(t, id, "turn.cancel", "", json.RawMessage(`[]`)), "invalid_action"},
		{"null-body", makeActionEnv(t, id, "turn.cancel", "", json.RawMessage(`null`)), "invalid_action"},
		{"short-crid", makeActionEnv(t, id, "prompt.submit", "crq_short", map[string]any{"text": "x"}), "invalid_action"},
		{"upper-hex-crid", makeActionEnv(t, id, "prompt.submit", "crq_"+strings.Repeat("A", 32), map[string]any{"text": "x"}), "invalid_action"},
		{"non-hex-crid", makeActionEnv(t, id, "prompt.submit", "crq_"+strings.Repeat("g", 32), map[string]any{"text": "x"}), "invalid_action"},
	}
}

func totalFakeCalls(fa *fakeActions) int {
	fa.mu.Lock()
	defer fa.mu.Unlock()
	n := 0
	for _, v := range fa.calls {
		n += len(v)
	}
	return n
}

func checkProcessorEnvelopeShapeMatrix(t *testing.T) {
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa})
	for _, tc := range shapeCases(t) {
		ack, send := p.Execute(context.Background(), tc.env, goodDriverCaller(testClientID(60)))
		assertAckFailure(t, ack, send, tc.wantCode)
	}
	if totalFakeCalls(fa) != 0 {
		t.Fatal("shape-rejected actions must never reach SessionActions")
	}
	// Valid boundary IDs (128 chars, allowed charset) pass shape checks.
	for _, goodID := range []string{strings.Repeat("A", 128), "AZaz09_-"} {
		ack, _ := p.Execute(context.Background(), makeActionEnv(t, goodID, "turn.cancel", "", nil), goodDriverCaller(testClientID(61)))
		mustAckOK(t, ack, true)
	}
	// Omitted body field defaults to {}.
	ackOmit, _ := p.Execute(context.Background(), Envelope{V: 1, T: "chat.action", ID: testActionID(62), Data: json.RawMessage(`{"kind":"turn.cancel"}`)}, goodDriverCaller(testClientID(61)))
	mustAckOK(t, ackOmit, true)
}

func hasKindBucket(p *Processor, cid, kind string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buckets[cid] != nil && p.buckets[cid][kind] != nil
}

func checkProcessorGateOrder(t *testing.T) {
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa, SessionID: func() string { return "live-s" }})
	driverDead := ActionCaller{
		ClientID: testClientID(70), IsDriver: true, ReadOnly: false, IsHTTP: true, SessionID: "wrong",
		Live: func() bool { return false },
	}
	// 2a before 2b and 2c.
	a, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(1), "turn.cancel", "", nil), driverDead)
	assertAckFailure(t, a, true, "client_token_invalid")
	if actionStatusOf(a.Code) != 401 {
		t.Fatalf("client_token_invalid status = %d, want 401", actionStatusOf(a.Code))
	}
	// Shape before 2a.
	badV := makeActionEnv(t, testActionID(2), "turn.cancel", "", nil)
	badV.V = 99
	b0, _ := p.Execute(context.Background(), badV, driverDead)
	assertAckFailure(t, b0, true, "unsupported_version")

	// 2b (HTTP ?s= mismatch) before 2c.
	bCaller := ActionCaller{ClientID: testClientID(71), IsDriver: false, ReadOnly: true, IsHTTP: true, SessionID: "wrong"}
	b, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(3), "turn.cancel", "", nil), bCaller)
	assertAckFailure(t, b, true, "stale_session")

	// 2c (read_only / viewer) before 2d and without touching idemp or bucket.
	cidC := testClientID(72)
	roCaller := ActionCaller{ClientID: cidC, IsDriver: true, ReadOnly: true}
	roAck, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(4), "turn.cancel", "", nil), roCaller)
	assertAckFailure(t, roAck, true, "read_only")
	viewerCaller := ActionCaller{ClientID: cidC, IsDriver: false, ReadOnly: false}
	vAck, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(4), "turn.cancel", "", nil), viewerCaller)
	assertAckFailure(t, vAck, true, "read_only")
	if actionStatusOf("read_only") != 403 || idemMapLen(p, cidC) != 0 || hasKindBucket(p, cidC, "turn.cancel") {
		t.Fatal("2c read_only rejections must be 403 and must not touch idemp or buckets")
	}

	// Bucket tokens NOT consumed by read_only requests, and 2c before 2d on exhausted bucket.
	cidD := testClientID(73)
	goodCaller := goodDriverCaller(cidD)
	for i := 0; i < 20; i++ {
		ack, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(200+i), "turn.cancel", "", nil), goodCaller)
		mustAckOK(t, ack, true)
	}
	beforeTokens := bucketTokens(p, cidD, "turn.cancel")
	roOnExhausted, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(999), "turn.cancel", "", nil), ActionCaller{ClientID: cidD, IsDriver: true, ReadOnly: true})
	assertAckFailure(t, roOnExhausted, true, "read_only")
	if bucketTokens(p, cidD, "turn.cancel") != beforeTokens {
		t.Fatal("read_only attempt must not decrement bucket tokens")
	}
	// Rate-limited attempts never enter idemp (id 999 not stored despite prior 2c attempt with same ID).
	rlAck, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(999), "turn.cancel", "", nil), goodCaller)
	assertAckFailure(t, rlAck, true, "rate_limited")
	if idemMapLen(p, cidD) != 20 {
		t.Fatalf("rate-limited attempt must not create idemp entry: idemLen=%d", idemMapLen(p, cidD))
	}
	// caller.Live nil allowed.
	nilLive, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(700), "command.run", "", map[string]any{"command": "/h"}), ActionCaller{ClientID: testClientID(74), IsDriver: true, Live: nil})
	mustAckOK(t, nilLive, true)
	// Second Live() check inside runReserved catches mid-flight disconnect before executing SessionActions.
	var liveCalls atomic.Int32
	flakyLive := func() bool { return liveCalls.Add(1) < 2 }
	midDead, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(701), "command.run", "", map[string]any{"command": "/h"}), ActionCaller{ClientID: testClientID(75), IsDriver: true, Live: flakyLive})
	assertAckFailure(t, midDead, true, "client_token_invalid")
}

func checkProcessorSessionGates(t *testing.T) {
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa, SessionID: func() string { return "live-s" }})
	cid := testClientID(80)

	// HTTP ?s= required non-empty and equal to live; Result carries current_session_id.
	for _, qS := range []string{"", "old-s"} {
		hc := ActionCaller{ClientID: cid, IsDriver: true, IsHTTP: true, SessionID: qS}
		ack, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(1), "turn.cancel", "", nil), hc)
		assertAckFailure(t, ack, true, "stale_session")
		wantRes := map[string]any{"current_session_id": "live-s"}
		if !reflect.DeepEqual(decodeData[map[string]any](t, ack.Result), wantRes) || actionStatusOf(ack.Code) != 409 {
			t.Fatalf("stale_session result/status wrong: %s", string(ack.Result))
		}
	}
	hOK := ActionCaller{ClientID: cid, IsDriver: true, IsHTTP: true, SessionID: "live-s"}
	ackH, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(2), "turn.cancel", "", nil), hOK)
	mustAckOK(t, ackH, true)

	// WS ignores ActionCaller.SessionID (only HTTP ?s= uses it).
	wsCaller := ActionCaller{ClientID: cid, IsDriver: true, IsHTTP: false, SessionID: "stale-attach-hint"}
	ackWS, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(3), "turn.cancel", "", nil), wsCaller)
	mustAckOK(t, ackWS, true)

	// session.new / session.load require non-empty expected_session_id == live.
	uid := 1000
	nextID := func() string { uid++; return testActionID(uid) }
	for _, kind := range []string{"session.new", "session.load"} {
		for _, exp := range []string{"", "old-s"} {
			ack, _ := p.Execute(context.Background(), makeActionEnv(t, nextID(), kind, "", map[string]any{"expected_session_id": exp}), goodDriverCaller(cid))
			assertAckFailure(t, ack, true, "stale_session")
		}
		ackOK, _ := p.Execute(context.Background(), makeActionEnv(t, nextID(), kind, "", map[string]any{"expected_session_id": "live-s"}), goodDriverCaller(cid))
		mustAckOK(t, ackOK, true)
	}
	// prompt.submit checks expected_session_id only when non-empty.
	ackPErr, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(20), "prompt.submit", "", map[string]any{"text": "x", "expected_session_id": "old-s"}), goodDriverCaller(cid))
	assertAckFailure(t, ackPErr, true, "stale_session")
	for i, exp := range []string{"", "live-s"} {
		ackPOK, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(21+i), "prompt.submit", "", map[string]any{"text": "x", "expected_session_id": exp}), goodDriverCaller(cid))
		mustAckOK(t, ackPOK, true)
	}
	// Non-session DTO kind ignores expected_session_id field.
	ackMS, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(30), "model.select", "", map[string]any{"model": "m", "expected_session_id": "old-s"}), goodDriverCaller(cid))
	mustAckOK(t, ackMS, true)
}

func assertPingResult(t *testing.T, ack AckData, send bool, wantSeq uint64, wantSID string, wantServerMS int64, wantCTMS string) {
	t.Helper()
	mustAckOK(t, ack, send)
	m := decodeData[map[string]json.RawMessage](t, ack.Result)
	if ack.Dedup || string(m["pong"]) != "true" {
		t.Fatalf("ping must return pong:true Dedup:false, got %+v", ack)
	}
	var gotSeq uint64
	var gotSID string
	var gotMS int64
	requireNoError(t, json.Unmarshal(m["seq"], &gotSeq))
	requireNoError(t, json.Unmarshal(m["session_id"], &gotSID))
	requireNoError(t, json.Unmarshal(m["server_time_unix_ms"], &gotMS))
	if gotSeq != wantSeq || gotSID != wantSID || gotMS != wantServerMS {
		t.Fatalf("ping fields seq/sid/ms = %d/%q/%d, want %d/%q/%d", gotSeq, gotSID, gotMS, wantSeq, wantSID, wantServerMS)
	}
	ct, hasCT := m["client_time_ms"]
	if wantCTMS == "" && hasCT {
		t.Fatalf("non-numeric client_time_ms must be omitted, got %s", string(ct))
	}
	if wantCTMS != "" && (!hasCT || string(ct) != wantCTMS) {
		t.Fatalf("numeric client_time_ms = %s (present=%v), want %s", string(ct), hasCT, wantCTMS)
	}
}

func checkProcessorPingInline(t *testing.T) {
	fc := newFakeClock()
	fc.Advance(12345 * time.Millisecond)
	proj := NewProjector(fc)
	proj.Emit([]Op{noticeOp(t, "1"), noticeOp(t, "2"), noticeOp(t, "3")})
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa, Projector: proj, SessionID: func() string { return "sess-ping" }})

	hostileCaller := ActionCaller{
		ClientID: testClientID(90), IsDriver: false, ReadOnly: true, IsHTTP: true, SessionID: "wrong",
		Live: func() bool { return false },
	}
	wantSeq := proj.CutSeq()
	wantMS := fc.Now().UnixMilli()

	ctCases := []struct{ raw, want string }{
		{`123`, `123`},
		{`-5`, `-5`},
		{`12.5`, `12.5`},
		{`0`, `0`},
		{`"123"`, ""}, // string -> omitted
		{`true`, ""},  // bool -> omitted
		{`null`, ""},  // null -> omitted
		{`"-12"`, ""}, // string number -> omitted
		{`-bad`, ""},  // invalid number literal -> omitted (use valid JSON string object below)
	}
	for i := 0; i < 100; i++ {
		tc := ctCases[i%len(ctCases)]
		body := map[string]json.RawMessage{}
		if tc.raw != `-bad` {
			body["client_time_ms"] = json.RawMessage(tc.raw)
		}
		// Same Envelope.ID reused on every ping: must never id_conflict or dedup!
		env := makeActionEnv(t, testActionID(1), "ping", testCRID(1), body)
		ack, send := p.Execute(context.Background(), env, hostileCaller)
		assertPingResult(t, ack, send, wantSeq, "sess-ping", wantMS, tc.want)
	}
	// Invalid-number starting with '-' inside JSON string is already string -> omitted; test raw JSON `-1.5e2` exponent number:
	ackExp, sendExp := p.Execute(context.Background(), makeActionEnv(t, testActionID(2), "ping", "", json.RawMessage(`{"client_time_ms":-1.5}`)), hostileCaller)
	assertPingResult(t, ackExp, sendExp, wantSeq, "sess-ping", wantMS, "-1.5")

	// ping still requires valid envelope shape.
	assertPingShapeRejected(t, p, hostileCaller)

	// ping never touches SessionActions, idemp, crid, buckets, inflight.
	p.mu.Lock()
	idemLen, cridLen, bucketsLen, inflightLen := len(p.idem), len(p.crid), len(p.buckets), len(p.inflight)
	p.mu.Unlock()
	if totalFakeCalls(fa) != 0 || idemLen != 0 || cridLen != 0 || bucketsLen != 0 || inflightLen != 0 {
		t.Fatalf("ping leaked state: faCalls=%d idem=%d crid=%d buckets=%d inflight=%d", totalFakeCalls(fa), idemLen, cridLen, bucketsLen, inflightLen)
	}

	// Nil SessionID func -> proj.LiveSessionID(); both nil -> "" and seq 0.
	pProjOnly := NewProcessor(ProcessorConfig{Clock: fc, Projector: proj})
	ackProj, _ := pProjOnly.Execute(context.Background(), makeActionEnv(t, testActionID(3), "ping", "", nil), hostileCaller)
	assertPingResult(t, ackProj, true, proj.CutSeq(), proj.LiveSessionID(), wantMS, "")
	pBare := NewProcessor(ProcessorConfig{Clock: fc})
	ackBare, _ := pBare.Execute(context.Background(), makeActionEnv(t, testActionID(4), "ping", "", nil), hostileCaller)
	assertPingResult(t, ackBare, true, 0, "", wantMS, "")
}

func assertPingShapeRejected(t *testing.T, p *Processor, caller ActionCaller) {
	t.Helper()
	badID := makeActionEnv(t, "bad id", "ping", "", nil)
	a1, _ := p.Execute(context.Background(), badID, caller)
	assertAckFailure(t, a1, true, "invalid_action_id")
	badBody := makeActionEnv(t, testActionID(5), "ping", "", json.RawMessage(`5`))
	a2, _ := p.Execute(context.Background(), badBody, caller)
	assertAckFailure(t, a2, true, "invalid_action")
	badCRID := makeActionEnv(t, testActionID(6), "ping", "bad-crid", nil)
	a3, _ := p.Execute(context.Background(), badCRID, caller)
	assertAckFailure(t, a3, true, "invalid_action")
	// Omitted body field still pings OK.
	a4, s4 := p.Execute(context.Background(), Envelope{V: 1, T: "chat.action", ID: testActionID(7), Data: json.RawMessage(`{"kind":"ping"}`)}, caller)
	mustAckOK(t, a4, s4)
}

func checkProcessorPanicRecovery(t *testing.T) {
	var logBuf bytes.Buffer
	logger := log.New(&logBuf, "", 0)
	fc := newFakeClock()
	fa := &fakeActions{}
	fa.submitPrompt = func(_ context.Context, _ PromptRequest) error { panic("kaboom secret detail") }
	fa.cancelTurn = func(_ context.Context, _ CancelRequest) error { panic("turn cancel panic") }
	p := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa, Logger: logger, SessionID: func() string { return "s" }})
	cid := testClientID(95)
	caller := goodDriverCaller(cid)
	crid := testCRID(50)
	body := map[string]any{"text": "panic me"}

	ack, send := p.Execute(context.Background(), makeActionEnv(t, testActionID(60), "prompt.submit", crid, body), caller)
	assertAckFailure(t, ack, send, "internal_error")
	if actionStatusOf(ack.Code) != 500 || !strings.Contains(logBuf.String(), "panic in chat.action") || !strings.Contains(logBuf.String(), "kaboom secret detail") {
		t.Fatalf("panic must produce internal_error 500 and log stack: ack=%+v log=%s", ack, logBuf.String())
	}
	if totalInflight(p) != 0 || cridMapLen(p) != 0 {
		t.Fatalf("panic leaked inflight or crid entries: inflight=%d crid=%d", totalInflight(p), cridMapLen(p))
	}
	// Subsequent SubmitPrompt with NEW action ID and SAME crid runs immediately (no stuck crid done channel).
	fa.submitPrompt = nil
	ack2, send2 := p.Execute(context.Background(), makeActionEnv(t, testActionID(61), "prompt.submit", crid, body), caller)
	mustAckOK(t, ack2, send2)

	// Non-prompt kind panic also contained and idempotency settled.
	aCancel, sCancel := p.Execute(context.Background(), makeActionEnv(t, testActionID(62), "turn.cancel", "", nil), caller)
	assertAckFailure(t, aCancel, sCancel, "internal_error")
	if totalInflight(p) != 0 {
		t.Fatal("turn.cancel panic must not leak inflight slot")
	}
	// Default nil Logger also safe on panic.
	pNoLog := NewProcessor(ProcessorConfig{Clock: fc, Actions: fa})
	fa.cancelTurn = func(_ context.Context, _ CancelRequest) error { panic("default logger panic") }
	aNoLog, _ := pNoLog.Execute(context.Background(), makeActionEnv(t, testActionID(63), "turn.cancel", "", nil), caller)
	assertAckFailure(t, aNoLog, true, "internal_error")
}

func checkProcessorBrokerFallback(t *testing.T) {
	fc := newFakeClock()
	b := NewBroker(BrokerConfig{Clock: fc, Outputs: &opSink{}})
	p := NewProcessor(ProcessorConfig{Clock: fc, Broker: b, Actions: nil, SessionID: func() string { return "s" }})
	caller := goodDriverCaller(testClientID(96))

	// Closing selector select via broker fallback -> {"resolved":true,"request_id":...}.
	h1 := openBrokerEntry(t, b, context.Background(), selectorView("selector"), Target{Scope: ScopeSession})
	ack1, send1 := p.Execute(context.Background(), makeActionEnv(t, testActionID(1), "interaction.respond", "", InteractionResponse{RequestID: h1.RequestID(), Action: "select", Value: "a"}), caller)
	mustAckOK(t, ack1, send1)
	want1 := map[string]any{"resolved": true, "request_id": h1.RequestID()}
	if !reflect.DeepEqual(decodeData[map[string]any](t, ack1.Result), want1) {
		t.Fatalf("broker fallback closing Result = %s, want %v", string(ack1.Result), want1)
	}

	// Sticky selector non-closing select via fallback -> {"resolved":false,"open":true}.
	stickyV := stickySelectorView()
	hs := openBrokerEntry(t, b, context.Background(), stickyV, Target{Scope: ScopeSession})
	ackNS, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(2), "interaction.respond", "", InteractionResponse{RequestID: hs.RequestID(), Action: "select", Value: "a"}), caller)
	mustAckOK(t, ackNS, true)
	wantNS := map[string]any{"resolved": false, "open": true}
	if !reflect.DeepEqual(decodeData[map[string]any](t, ackNS.Result), wantNS) {
		t.Fatalf("broker fallback non-closing Result = %s, want %v", string(ackNS.Result), wantNS)
	}

	// Invalid option -> invalid_option; ScopeClient forbidden caller -> forbidden_interaction.
	ackInv, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(3), "interaction.respond", "", InteractionResponse{RequestID: hs.RequestID(), Action: "select", Value: "zzz"}), caller)
	assertAckFailure(t, ackInv, true, "invalid_option")
	cidOwner := testClientID(97)
	hc := openBrokerEntry(t, b, context.Background(), selectorView("selector"), Target{Scope: ScopeClient, ClientID: cidOwner})
	ackForb, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(4), "interaction.respond", "", InteractionResponse{RequestID: hc.RequestID(), Action: "select", Value: "a"}), caller)
	assertAckFailure(t, ackForb, true, "forbidden_interaction")
	ackBadBody, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(5), "interaction.respond", "", json.RawMessage(`{"request_id":123,"action":"select"}`)), caller)
	assertAckFailure(t, ackBadBody, true, "validation_error")

	// When Actions non-nil, SessionActions.RespondInteraction takes precedence over broker fallback.
	fa := &fakeActions{}
	pWithActions := NewProcessor(ProcessorConfig{Clock: fc, Broker: b, Actions: fa})
	ackViaActions, _ := pWithActions.Execute(context.Background(), makeActionEnv(t, testActionID(6), "interaction.respond", "", InteractionResponse{RequestID: hc.RequestID(), Action: "cancel"}), caller)
	mustAckOK(t, ackViaActions, true)
	if fa.count("RespondInteraction") != 1 || len(b.Pending()) != 2 {
		t.Fatalf("SessionActions.RespondInteraction must take precedence over broker fallback: calls=%d pending=%d", fa.count("RespondInteraction"), len(b.Pending()))
	}

	// Nil actions AND nil broker -> internal_error.
	pNil := NewProcessor(ProcessorConfig{Clock: fc})
	ackNil, _ := pNil.Execute(context.Background(), makeActionEnv(t, testActionID(7), "interaction.respond", "", InteractionResponse{RequestID: "x", Action: "cancel"}), caller)
	assertAckFailure(t, ackNil, true, "internal_error")
}

func metricSeriesTriple(t *testing.T, m *Metrics, kind string) []uint64 {
	t.Helper()
	p := parsePromText(t, m.String())
	return []uint64{
		sampleUint(t, p, metricsPrefix+"actions_total", `{kind="`+kind+`",result="error"}`),
		sampleUint(t, p, metricsPrefix+"actions_total", `{kind="`+kind+`",result="ok"}`),
		sampleUint(t, p, metricsPrefix+"action_duration_seconds_count", `{kind="`+kind+`"}`),
	}
}

func checkProcessorMetricsIntegration(t *testing.T) {
	m := newMetrics(nil)
	fa := &fakeActions{}
	p := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa, Projector: NewProjector(newFakeClock()), Metrics: m})
	caller := goodDriverCaller(testClientID(98))

	bPing := metricSeriesTriple(t, m, "ping")
	ackP, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(1), "ping", "", nil), caller)
	mustAckOK(t, ackP, true)
	assertMetricDelta(t, metricSeriesTriple(t, m, "ping"), bPing, []uint64{0, 1, 1})

	bTurn := metricSeriesTriple(t, m, "turn.cancel")
	ackRO, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(2), "turn.cancel", "", nil), ActionCaller{ClientID: caller.ClientID, ReadOnly: true, IsDriver: false})
	assertAckFailure(t, ackRO, true, "read_only")
	assertMetricDelta(t, metricSeriesTriple(t, m, "turn.cancel"), bTurn, []uint64{1, 0, 1})

	// Cache dedup hits also observed once each.
	idOK := testActionID(3)
	_, _ = p.Execute(context.Background(), makeActionEnv(t, idOK, "turn.cancel", "", nil), caller)
	_, _ = p.Execute(context.Background(), makeActionEnv(t, idOK, "turn.cancel", "", nil), caller)
	assertMetricDelta(t, metricSeriesTriple(t, m, "turn.cancel"), bTurn, []uint64{1, 2, 3})

	// Pre-processor / non-admitted envelopes never touch actions_total or histogram.
	before := m.String()
	driveNonAdmittedActions(t, p, caller)
	if m.String() != before {
		t.Fatal("non-admitted actions (bad v, bad id, unknown kind, non-chat.action T, bad JSON) must not touch metrics")
	}

	// Admitted envelope that fails shape on inner body is still counted as error.
	bPing2 := metricSeriesTriple(t, m, "ping")
	ackBadBody, _ := p.Execute(context.Background(), makeActionEnv(t, testActionID(4), "ping", "", json.RawMessage(`[1]`)), caller)
	assertAckFailure(t, ackBadBody, true, "invalid_action")
	assertMetricDelta(t, metricSeriesTriple(t, m, "ping"), bPing2, []uint64{1, 0, 1})

	// ObserveRejected touches actions_total only, never histogram.
	bPS := metricSeriesTriple(t, m, "prompt.submit")
	p.ObserveRejected("prompt.submit")
	assertMetricDelta(t, metricSeriesTriple(t, m, "prompt.submit"), bPS, []uint64{1, 0, 0})
	p.ObserveRejected("not.a.kind") // dropped by allowlist
	assertMetricDelta(t, metricSeriesTriple(t, m, "prompt.submit"), bPS, []uint64{1, 0, 0})
	NewProcessor(ProcessorConfig{}).ObserveRejected("ping") // nil metrics safe
}

func assertMetricDelta(t *testing.T, got, before, wantDelta []uint64) {
	t.Helper()
	d := make([]uint64, len(got))
	for i := range got {
		d[i] = got[i] - before[i]
	}
	if !reflect.DeepEqual(d, wantDelta) {
		t.Fatalf("metric delta = %v, want %v", d, wantDelta)
	}
}

func driveNonAdmittedActions(t *testing.T, p *Processor, caller ActionCaller) {
	t.Helper()
	badV := makeActionEnv(t, testActionID(20), "turn.cancel", "", nil)
	badV.V = 2
	b0 := makeActionEnv(t, "bad id", "turn.cancel", "", nil)
	b1 := makeActionEnv(t, testActionID(21), "unknown.kind", "", nil)
	b2 := makeActionEnv(t, testActionID(22), "turn.cancel", "", nil)
	b2.T = "chat.resync"
	b3 := Envelope{V: 1, T: "chat.action", ID: testActionID(23), Data: json.RawMessage(`not-json`)}
	for _, env := range []Envelope{badV, b0, b1, b2, b3} {
		ack, send := p.Execute(context.Background(), env, caller)
		if send != true || ack.OK {
			t.Errorf("non-admitted case should fail with send=true: %+v send=%v", ack, send)
		}
	}
}

func checkProcessorSessionIDAndNilCtx(t *testing.T) {
	proj := NewProjector(newFakeClock())
	p1 := NewProcessor(ProcessorConfig{Projector: proj, SessionID: func() string { return "from-fn" }})
	if p1.liveSessionID() != "from-fn" {
		t.Fatalf("SessionID func must take precedence, got %q", p1.liveSessionID())
	}
	p2 := NewProcessor(ProcessorConfig{Projector: proj})
	if p2.liveSessionID() != proj.LiveSessionID() {
		t.Fatalf("nil SessionID func must fall back to Projector.LiveSessionID, got %q", p2.liveSessionID())
	}
	p3 := NewProcessor(ProcessorConfig{})
	if p3.liveSessionID() != "" {
		t.Fatal("both nil must yield empty liveSessionID")
	}
	// Nil ctx passed to Execute is normalized and works.
	fa := &fakeActions{}
	p4 := NewProcessor(ProcessorConfig{Clock: newFakeClock(), Actions: fa})
	ack, send := p4.Execute(nilCtx, makeActionEnv(t, testActionID(80), "turn.cancel", "", nil), goodDriverCaller(testClientID(99)))
	mustAckOK(t, ack, send)
}
