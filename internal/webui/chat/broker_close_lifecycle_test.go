package chat

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBrokerCloseUnblocksCallbacksFailClosed(t *testing.T) {
	t.Run("close-shutdown-fail-closed", checkBrokerCloseFailClosed)
	t.Run("close-reasons-and-post-close", checkBrokerCloseReasonsAndReopen)
	t.Run("context-cancel-unblocks-waiter", checkBrokerContextCancelUnblocks)
}

func checkBrokerCloseFailClosed(t *testing.T) {
	sink := &opSink{}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink, Runner: inlineRunner{}})

	views := []InteractionView{
		{Kind: "prompt", Title: "p", AllowCancel: false},
		{Kind: "confirm", Title: "c", AllowCancel: false, Options: []OptionItem{{Value: "ok"}}},
		{Kind: "clarify", Title: "cl", Required: true, AllowCancel: false, Options: []OptionItem{{Value: "x"}}},
		{Kind: "selector", Title: "s", Sticky: true, AllowCancel: false},
		{Kind: "composer_prompt", Title: "cp", AllowCancel: false},
	}
	var mu sync.Mutex
	var cbOutcomes []Outcome
	waiters := make(chan Outcome, len(views))
	for _, v := range views {
		ctx := WithOutcomeCallback(context.Background(), func(oc Outcome) {
			mu.Lock()
			cbOutcomes = append(cbOutcomes, oc)
			mu.Unlock()
		})
		h := openBrokerEntry(t, b, ctx, v, Target{Scope: ScopeSession})
		go func(h Handle) {
			<-h.Done()
			waiters <- h.Outcome()
		}(h)
	}

	b.Close("") // empty reason defaults to shutdown

	mu.Lock()
	gotCBs := append([]Outcome(nil), cbOutcomes...)
	mu.Unlock()
	wantOC := Outcome{Status: StatusCancelled, Reason: "shutdown"}
	assertOutcomeListEqual(t, gotCBs, wantOC, len(views))
	assertCloseWaiterOutcomes(t, waiters, wantOC, len(views))
	assertAllResolvedOpsReason(t, sink, "shutdown", len(views))
	if len(b.Pending()) != 0 {
		t.Fatal("Close must clear pending map")
	}

	b.Close("shutdown")
	mu.Lock()
	afterSecond := len(cbOutcomes)
	mu.Unlock()
	if afterSecond != len(views) {
		t.Fatal("second Close must not re-fire callbacks")
	}
}

func assertOutcomeListEqual(t *testing.T, got []Outcome, want Outcome, n int) {
	t.Helper()
	if len(got) != n {
		t.Fatalf("outcome count = %d, want %d", len(got), n)
	}
	for i, oc := range got {
		if !reflect.DeepEqual(oc, want) {
			t.Fatalf("outcome %d = %+v, want %+v", i, oc, want)
		}
	}
}

func assertCloseWaiterOutcomes(t *testing.T, ch <-chan Outcome, want Outcome, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		select {
		case oc := <-ch:
			if !reflect.DeepEqual(oc, want) {
				t.Fatalf("waiter %d outcome = %+v, want %+v", i, oc, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("Close failed to unblock waiter %d on Done()", i)
		}
	}
}

func assertAllResolvedOpsReason(t *testing.T, sink *opSink, wantReason string, wantCount int) {
	t.Helper()
	count := 0
	for _, op := range sink.flatOps() {
		if op.Op != OpInteractionResolved {
			continue
		}
		count++
		d := decodeData[map[string]any](t, op.Data)
		if d["reason"] != wantReason || op.TargetClientID != "" {
			t.Fatalf("interaction.resolved wrong: target=%q data=%v", op.TargetClientID, d)
		}
	}
	if count != wantCount {
		t.Fatalf("interaction.resolved count = %d, want %d", count, wantCount)
	}
}

func checkBrokerCloseReasonsAndReopen(t *testing.T) {
	allowedWire := map[string]bool{
		"answered": true, "cancelled": true, "skipped": true, "timeout": true,
		"superseded": true, "shutdown": true, "resolved_elsewhere": true, "session_changed": true,
	}
	for _, reason := range []string{"shutdown", "session_changed", "session ended", "custom-weird-reason"} {
		assertCloseReasonWireAndTombstone(t, reason, allowedWire)
	}

	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: &opSink{}})
	b.Close("shutdown")
	_, err := b.Open(context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
	assertActionCode(t, err, "session_ended")
	var ae *ActionError
	if !errors.As(err, &ae) || ae.HTTPStatus() != 503 {
		t.Fatalf("Open after Close must be session_ended 503: %v", err)
	}
}

func assertCloseReasonWireAndTombstone(t *testing.T, reason string, allowedWire map[string]bool) {
	t.Helper()
	sink := &opSink{}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink})
	h := openBrokerEntry(t, b, context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
	b.Close(reason)
	if len(b.Pending()) != 0 {
		t.Fatal("Close must clear all pending entries")
	}
	rp := resolvedPayload(t, sink)
	if !allowedWire[rp.Reason] || rp.RequestID != h.RequestID() {
		t.Fatalf("Close(%q) wire reason %q not in 8-value enum", reason, rp.Reason)
	}
	_, err := b.Respond(Response{RequestID: h.RequestID(), Action: "cancel"})
	if !errors.Is(err, ErrInteractionResolved) {
		t.Fatalf("post-Close Respond must wrap ErrInteractionResolved: %v", err)
	}
	assertActionCode(t, err, "already_resolved")
}

func checkBrokerContextCancelUnblocks(t *testing.T) {
	sink := &opSink{}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink, Runner: inlineRunner{}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := openBrokerEntry(t, b, ctx, selectorView("prompt"), Target{Scope: ScopeSession})
	cancel()
	waitClosed(t, h.Done(), "broker ctx cancel done")
	// runPost emits ops before closing done, and expirePending commits tombstone before runPost.
	rp := resolvedPayload(t, sink)
	if got := []any{rp.Reason, len(b.Pending())}; !reflect.DeepEqual(got, []any{"timeout", 0}) {
		t.Fatalf("ctx expiry wire reason/pending wrong: %v", got)
	}
	_, err := b.Respond(Response{RequestID: h.RequestID(), Action: "cancel"})
	if !errors.Is(err, ErrInteractionExpired) {
		t.Fatalf("ctx-expired tombstone must return ErrInteractionExpired: %v", err)
	}
	assertActionCode(t, err, "interaction_expired")
	wantOC := Outcome{Status: StatusCancelled, Reason: "timeout"}
	if !reflect.DeepEqual(h.Outcome(), wantOC) {
		t.Fatalf("ctx expiry handle outcome wrong: %+v", h.Outcome())
	}
}

func TestBrokerLifecycleUpdateScopesAndLimits(t *testing.T) {
	t.Run("update-version-and-mode", checkBrokerUpdateBehavior)
	t.Run("cancel-scope-keys", checkCancelScopeKeys)
	t.Run("cancel-scope-reasons", checkCancelScopeReasons)
	t.Run("resolve-silently-and-supersede", checkResolveSilentlyAndSupersede)
	t.Run("open-clientid-validation", checkOpenClientIDValidation)
	t.Run("open-requestid-and-version", checkOpenRequestIDAndVersion)
	t.Run("open-overflow-cap", checkOpenOverflowCap)
	t.Run("tombstone-ttl-60s", checkTombstoneTTL60s)
	t.Run("tombstone-fifo-cap", checkTombstoneFIFO1024)
}

func checkBrokerUpdateBehavior(t *testing.T) {
	fc := newFakeClock()
	sink := &opSink{}
	b := NewBroker(BrokerConfig{Clock: fc, Outputs: sink})
	cidA := testClientID(500)
	v := selectorView("selector")
	v.Version = 3
	h := openBrokerEntry(t, b, context.Background(), v, Target{Scope: ScopeClient, ClientID: cidA})

	assertUpdateWithModeSet(t, b, h, fc, sink, cidA)
	assertUpdateDefaultModeAndOptimisticRetry(t, b, h, sink)
	assertUpdateErrorCases(t, b, h)
}

func mutateSelectorSpoofBaseFields(iv *InteractionView) {
	iv.Title = "Updated title"
	iv.RequestID = "HACKED-ID"     // broker must preserve RequestID
	iv.Scope = ScopeNameSession    // broker must preserve Scope
	iv.OriginClientID = "spoof-me" // broker must preserve OriginClientID
}

func assertUpdateWithModeSet(t *testing.T, b *InteractionBroker, h Handle, fc *fakeClock, sink *opSink, cidA string) {
	t.Helper()
	fc.Advance(250 * time.Millisecond)
	sink.reset()
	requireNoError(t, b.UpdateWithMode(h.RequestID(), "set", mutateSelectorSpoofBaseFields))
	updOp := lastOpOfType(t, sink, OpInteractionUpdated)
	d := decodeData[struct {
		Interaction InteractionView `json:"interaction"`
		Mode        string          `json:"mode"`
	}](t, updOp.Data)
	wantView := InteractionView{
		RequestID: h.RequestID(), Version: 4, Kind: "selector", Title: "Updated title",
		Options:     []OptionItem{{Value: "a", Label: "Alpha"}, {Value: "b", Label: "Beta"}},
		AllowCancel: true, Scope: ScopeNameClient, OriginClientID: cidA, ServerTimeUnixMS: fc.Now().UnixMilli(),
	}
	gotMeta := []string{d.Mode, updOp.TargetClientID}
	if !reflect.DeepEqual(gotMeta, []string{"set", ""}) || !reflect.DeepEqual(d.Interaction, wantView) {
		t.Fatalf("UpdateWithMode('set') mismatch:\ngot  meta=%v view=%+v\nwant meta=[set ] view=%+v", gotMeta, d.Interaction, wantView)
	}
}

func makeOptimisticRetryUpdate(t *testing.T, b *InteractionBroker, rid string, calls *int) func(*InteractionView) {
	return func(iv *InteractionView) {
		*calls++
		if *calls == 1 {
			requireNoError(t, b.Update(rid, func(inner *InteractionView) { inner.Step = 7 }))
		}
		iv.Title = "After optimistic retry"
	}
}

func assertUpdateDefaultModeAndOptimisticRetry(t *testing.T, b *InteractionBroker, h Handle, sink *opSink) {
	t.Helper()
	requireNoError(t, h.UpdateView(func(iv *InteractionView) { iv.Title = "Second" }))
	d2 := decodeData[struct {
		Mode string `json:"mode"`
	}](t, lastOpOfType(t, sink, OpInteractionUpdated).Data)
	pend := b.Pending()[0]
	got := []any{d2.Mode, pend.Version, pend.Title}
	if !reflect.DeepEqual(got, []any{"update", int64(5), "Second"}) {
		t.Fatalf("Handle.UpdateView default mode/version wrong: %v", got)
	}

	calls := 0
	err := b.Update(h.RequestID(), makeOptimisticRetryUpdate(t, b, h.RequestID(), &calls))
	requireNoError(t, err)
	gotPend := b.Pending()[0]
	gotRetry := []any{calls, gotPend.Version, gotPend.Step, gotPend.Title}
	wantRetry := []any{2, int64(7), 7, "After optimistic retry"}
	if !reflect.DeepEqual(gotRetry, wantRetry) {
		t.Fatalf("optimistic retry result = %v, want %v", gotRetry, wantRetry)
	}
}

func mutateViewStep7(iv *InteractionView) { iv.Step = 7 }

func makeAlwaysBumpNestedUpdate(t *testing.T, b *InteractionBroker, rid string, calls *int) func(*InteractionView) {
	return func(_ *InteractionView) {
		*calls++
		requireNoError(t, b.Update(rid, mutateViewStep7))
	}
}

func assertUpdateErrorCases(t *testing.T, b *InteractionBroker, h Handle) {
	t.Helper()
	if err := b.Update(h.RequestID(), nil); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("Update(nil fn) = %v, want ErrInvalidResponse", err)
	}
	if err := b.Update("nonexistent-id", func(*InteractionView) {}); !errors.Is(err, ErrInteractionNotFound) {
		t.Fatalf("Update(missing id) = %v, want ErrInteractionNotFound", err)
	}
	_, err := b.Respond(Response{RequestID: h.RequestID(), Action: "select", Value: "a"})
	requireNoError(t, err)
	if err := b.Update(h.RequestID(), func(*InteractionView) {}); !errors.Is(err, ErrInteractionNotFound) {
		t.Fatalf("Update on resolved entry = %v, want ErrInteractionNotFound", err)
	}

	// Exhaust 32 optimistic retries -> stale_version.
	h2 := openBrokerEntry(t, b, context.Background(), selectorView("selector"), Target{Scope: ScopeSession})
	calls := 0
	staleErr := b.Update(h2.RequestID(), makeAlwaysBumpNestedUpdate(t, b, h2.RequestID(), &calls))
	assertActionCode(t, staleErr, "stale_version")
	if calls != 32 {
		t.Fatalf("expected 32 retry attempts, got %d", calls)
	}
}

func cancelScopeTestKeys() []string {
	return []string{
		"request_id", ScopeNameClient, "origin", "client:origin", "plug", "variant", "tool-call", "*",
	}
}

func cancelScopeIDForKey(key, rid, cid string) string {
	switch key {
	case "request_id":
		return rid
	case "origin":
		return cid
	case "client:origin":
		return "client:" + cid
	}
	return key
}

func checkCancelScopeKeys(t *testing.T) {
	for _, key := range cancelScopeTestKeys() {
		assertCancelScopeKeyMatches(t, key)
	}
}

func assertCancelScopeKeyMatches(t *testing.T, key string) {
	t.Helper()
	sink := &opSink{}
	cidA := testClientID(600)
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink, Runner: inlineRunner{}})
	h := openBrokerEntry(t, b, context.Background(), InteractionView{
		Kind: "selector", PluginID: "plug", Variant: "variant", ToolCallID: "tool-call",
	}, Target{Scope: ScopeClient, ClientID: cidA})
	cbCount := 0
	b.OnOutcome(h.RequestID(), func(Outcome) { cbCount++ })
	b.CancelScope(cancelScopeIDForKey(key, h.RequestID(), cidA), "session_changed")
	got := []any{isClosed(h.Done()), len(b.Pending()), cbCount}
	if !reflect.DeepEqual(got, []any{true, 0, 1}) {
		t.Fatalf("CancelScope key %q failed: %v", key, got)
	}
	if rp := resolvedPayload(t, sink); rp.Reason != "session_changed" {
		t.Fatalf("CancelScope wire reason = %q", rp.Reason)
	}
}

func checkCancelScopeReasons(t *testing.T) {
	sink := &opSink{}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink, Runner: inlineRunner{}})
	h := openBrokerEntry(t, b, context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
	b.CancelScope("", "session_changed") // empty scopeID must never match anything
	b.CancelScope("other-scope-id", "session_changed")
	if len(b.Pending()) != 1 {
		t.Fatal("CancelScope on unmatched/empty scope must not cancel unrelated entries")
	}

	cbCount := 0
	b.OnOutcome(h.RequestID(), func(Outcome) { cbCount++ })
	b.CancelScope(ScopeNameSession, "") // ScopeNameSession matches Scope=session
	got1 := []any{resolvedPayload(t, sink).Reason, cbCount, h.Outcome().Reason}
	if !reflect.DeepEqual(got1, []any{"cancelled", 1, "cancelled"}) {
		t.Fatalf("CancelScope empty reason normalization wrong: %v", got1)
	}

	h2 := openBrokerEntry(t, b, context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
	b.CancelScope("*", "weird internal reason")
	got2 := []string{h2.Outcome().Reason, resolvedPayload(t, sink).Reason}
	if !reflect.DeepEqual(got2, []string{"weird internal reason", "cancelled"}) {
		t.Fatalf("unknown cancel reason handling wrong: %v", got2)
	}

	cb3 := 0
	h3 := openBrokerEntry(t, b, WithOutcomeCallback(context.Background(), func(Outcome) { cb3++ }), selectorView("prompt"), Target{Scope: ScopeSession})
	b.CancelScope("*", "superseded")
	got3 := []any{h3.Outcome().Silent, cb3, resolvedPayload(t, sink).Reason}
	if !reflect.DeepEqual(got3, []any{true, 0, "superseded"}) {
		t.Fatalf("superseded CancelScope silent rule wrong: %v", got3)
	}
}

func checkResolveSilentlyAndSupersede(t *testing.T) {
	assertResolveSilentlyClosesWithoutCallback(t)
	assertSupersedeScopeBehavior(t)
}

func assertResolveSilentlyClosesWithoutCallback(t *testing.T) {
	t.Helper()
	sink := &opSink{}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink, Runner: inlineRunner{}})
	cbCount := 0
	h := openBrokerEntry(t, b, WithOutcomeCallback(context.Background(), func(Outcome) { cbCount++ }), selectorView("prompt"), Target{Scope: ScopeSession})
	if !b.ResolveSilently(h.RequestID(), "") {
		t.Fatal("first ResolveSilently must return true")
	}
	if b.ResolveSilently(h.RequestID(), "") {
		t.Fatal("second ResolveSilently on closed entry must return false")
	}
	oc := h.Outcome()
	got := []any{isClosed(h.Done()), cbCount, oc.Status, oc.Reason, oc.Silent}
	want := []any{true, 0, StatusCancelled, "resolved_elsewhere", true}
	if !reflect.DeepEqual(got, want) || resolvedPayload(t, sink).Reason != "resolved_elsewhere" {
		t.Fatalf("ResolveSilently outcome/wire wrong: %v %+v", got, resolvedPayload(t, sink))
	}
	if got := b.LastActionResult(h.RequestID()); !reflect.DeepEqual(got, map[string]any{"resolved": false}) {
		t.Fatalf("ResolveSilently LastActionResult = %v", got)
	}
}

func assertSupersedeScopeBehavior(t *testing.T) {
	t.Helper()
	sink := &opSink{}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink, Runner: inlineRunner{}})
	cidA := testClientID(601)
	cbCount := 0
	openBrokerEntry(t, b, WithOutcomeCallback(context.Background(), func(Outcome) { cbCount++ }), selectorView("selector"), Target{Scope: ScopeClient, ClientID: cidA})
	openBrokerEntry(t, b, context.Background(), selectorView("selector"), Target{Scope: ScopeClient, ClientID: cidA})
	openBrokerEntry(t, b, context.Background(), selectorView("selector"), Target{Scope: ScopeSession})
	if n := b.SupersedeScope(cidA); n != 2 || len(b.Pending()) != 1 || cbCount != 0 {
		t.Fatalf("SupersedeScope count/pending/callback wrong: n=%d pending=%d cb=%d", n, len(b.Pending()), cbCount)
	}
	if b.SupersedeScope(cidA) != 0 {
		t.Fatal("second SupersedeScope on same scope must return 0")
	}

	// Supersede on composer_prompt sets restore_draft:true on wire.
	cidB := testClientID(602)
	cp := selectorView("composer_prompt")
	hCP := openBrokerEntry(t, b, context.Background(), cp, Target{Scope: ScopeClient, ClientID: cidB})
	if n := b.SupersedeScope("client:" + cidB); n != 1 {
		t.Fatalf("SupersedeScope(client:cidB) count = %d, want 1", n)
	}
	rp := resolvedPayload(t, sink)
	if !rp.RestoreDraft || rp.Reason != "superseded" || rp.RequestID != hCP.RequestID() {
		t.Fatalf("composer_prompt supersede wire payload wrong: %+v", rp)
	}
}

func checkOpenClientIDValidation(t *testing.T) {
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: nil})
	badCIDs := []string{"", "not-a-client-id", "ci_" + strings.Repeat("z", 32), "ci_" + strings.Repeat("A", 32), "ci_" + strings.Repeat("0", 31)}
	for _, badCID := range badCIDs {
		assertBadScopeClientOpen(t, b, badCID)
	}
	if len(b.Pending()) != 0 {
		t.Fatal("failed Open must not register pending entry")
	}
	goodCID := "ci_" + strings.Repeat("0", 32)
	h, err := b.Open(context.Background(), selectorView("selector"), Target{Scope: ScopeClient, ClientID: goodCID})
	requireNoError(t, err)
	iv := b.Pending()[0]
	if iv.Scope != ScopeNameClient || iv.OriginClientID != goodCID {
		t.Fatal("ScopeClient Open must set scope=client and origin_client_id")
	}
	b.Close("shutdown")
	<-h.Done()
}

func assertBadScopeClientOpen(t *testing.T, b *InteractionBroker, badCID string) {
	t.Helper()
	_, err := b.Open(context.Background(), selectorView("selector"), Target{Scope: ScopeClient, ClientID: badCID})
	assertActionCode(t, err, "validation_error")
	var ae *ActionError
	if !errors.As(err, &ae) || ae.HTTPStatus() != 400 {
		t.Fatalf("ScopeClient bad ClientID %q must be 400 validation_error: %v", badCID, err)
	}
}

func checkOpenRequestIDAndVersion(t *testing.T) {
	fc := newFakeClock()
	b := NewBroker(BrokerConfig{Clock: fc})
	assertExplicitRequestIDOpen(t, b, fc)
	assertMintedRequestIDsAndUnknownResult(t, b, fc)
}

func assertExplicitRequestIDOpen(t *testing.T, b *InteractionBroker, fc *fakeClock) {
	t.Helper()
	v := selectorView("selector")
	v.RequestID = "fixed-rid"
	v.Version = 0
	h1 := openBrokerEntry(t, b, nil, v, Target{Scope: ScopeSession}) // nil ctx must not panic
	if !reflect.DeepEqual(h1.Outcome(), Outcome{}) {
		t.Fatal("pending handle Outcome should be zero value before close")
	}
	if SetOutcomeCallback(nonBrokerHandle{id: "x"}, func(Outcome) {}) {
		t.Fatal("SetOutcomeCallback on non-broker Handle must return false")
	}
	if b.OnOutcome("missing-rid", func(Outcome) {}) {
		t.Fatal("OnOutcome on missing request_id must return false")
	}
	pend1 := b.Pending()[0]
	wantMeta := []any{int64(1), fc.Now().UnixMilli(), "fixed-rid"}
	gotMeta := []any{pend1.Version, pend1.ServerTimeUnixMS, pend1.RequestID}
	if !reflect.DeepEqual(gotMeta, wantMeta) {
		t.Fatalf("explicit RequestID normalization wrong: %+v", pend1)
	}
	_, err := b.Open(context.Background(), v, Target{Scope: ScopeSession})
	assertActionCode(t, err, "invalid_action")
}

func assertMintedRequestIDsAndUnknownResult(t *testing.T, b *InteractionBroker, fc *fakeClock) {
	t.Helper()
	v2 := selectorView("selector")
	v2.Version = 0
	h2 := openBrokerEntry(t, b, context.Background(), v2, Target{Scope: ScopeSession})
	h3 := openBrokerEntry(t, b, context.Background(), v2, Target{Scope: ScopeSession})
	iv2, iv3 := b.Pending()[1], b.Pending()[2]
	gotIDs := []string{iv2.RequestID, iv3.RequestID, h2.RequestID(), h3.RequestID()}
	wantIDs := []string{h2.RequestID(), h3.RequestID(), h2.RequestID(), h3.RequestID()}
	if iv2.RequestID == "" || iv3.RequestID == "" || iv2.RequestID == iv3.RequestID || iv2.RequestID == "fixed-rid" {
		t.Fatalf("minted RequestIDs must be non-empty and distinct: %q %q", iv2.RequestID, iv3.RequestID)
	}
	if !reflect.DeepEqual(gotIDs, wantIDs) || iv3.Version != 1 || iv3.ServerTimeUnixMS != fc.Now().UnixMilli() {
		t.Fatalf("minted RequestID handle/version/time wrong: %+v", iv3)
	}
	wantUnknown := map[string]any{"resolved": true, "request_id": "never-seen"}
	if got := b.LastActionResult("never-seen"); !reflect.DeepEqual(got, wantUnknown) {
		t.Fatalf("LastActionResult unknown = %v, want %v", got, wantUnknown)
	}
}

func checkOpenOverflowCap(t *testing.T) {
	fc := newFakeClock()
	var overflowMsgs []string
	bFull := NewBroker(BrokerConfig{
		Clock:          fc,
		OnOpenOverflow: func(msg string) { overflowMsgs = append(overflowMsgs, msg) },
	})
	assertOpenOverflowAt256(t, bFull, &overflowMsgs)
	assertPendingDeepCopyAndDistinct(t, bFull)
	assertOpenAfterFreeAndCancelAll(t, bFull)
	assertBrokerInterfaceAndRealClock(t)
}

func assertOpenOverflowAt256(t *testing.T, bFull *InteractionBroker, overflowMsgs *[]string) {
	t.Helper()
	for i := 0; i < maxPendingInteractions; i++ {
		_, err := bFull.Open(context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
		requireNoError(t, err)
	}
	_, err := bFull.Open(context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
	if !errors.Is(err, ErrTooManyInteractions) {
		t.Fatalf("256 overflow expected ErrTooManyInteractions: %v", err)
	}
	if len(*overflowMsgs) != 1 || (*overflowMsgs)[0] == "" {
		t.Fatalf("OnOpenOverflow callback expected once with message: %v", *overflowMsgs)
	}
	if MapError(err).Code != "too_many_interactions" || HTTPStatusForCode(MapError(err).Code) != 429 {
		t.Fatalf("ErrTooManyInteractions mapped code/status = %s/%d", MapError(err).Code, HTTPStatusForCode(MapError(err).Code))
	}
}

func requestIDsAllDistinct(pend []InteractionView) bool {
	seen := make(map[string]bool, len(pend))
	for _, iv := range pend {
		if iv.RequestID == "" || seen[iv.RequestID] {
			return false
		}
		seen[iv.RequestID] = true
	}
	return true
}

func assertPendingDeepCopyAndDistinct(t *testing.T, bFull *InteractionBroker) {
	t.Helper()
	pendAll := bFull.Pending()
	if len(pendAll) != maxPendingInteractions || !requestIDsAllDistinct(pendAll) {
		t.Fatal("Pending() length or distinctness wrong")
	}
	firstID := pendAll[0].RequestID
	pendAll[0].Title = "MUTATED-COPY"
	pendAll[0].Options[0].Label = "MUTATED-OPT"
	freshFirst := bFull.Pending()[0]
	if freshFirst.Title == "MUTATED-COPY" || freshFirst.Options[0].Label == "MUTATED-OPT" || freshFirst.RequestID != firstID {
		t.Fatal("Pending() returned aliased view")
	}
}

func assertOpenAfterFreeAndCancelAll(t *testing.T, bFull *InteractionBroker) {
	t.Helper()
	firstID := bFull.Pending()[0].RequestID
	_, err := bFull.Respond(Response{RequestID: firstID, Action: "cancel"})
	requireNoError(t, err)
	_, err = bFull.Open(context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
	if err != nil {
		t.Fatalf("Open after freeing pending slot failed: %v", err)
	}
	bFull.CancelScope("*", "cancelled")
	if len(bFull.Pending()) != 0 {
		t.Fatal("CancelScope('*') must clear all remaining entries")
	}
}

func assertBrokerInterfaceAndRealClock(t *testing.T) {
	t.Helper()
	var iface Broker = NewBroker(BrokerConfig{})
	h, err := iface.Open(context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
	requireNoError(t, err)
	nowMS := time.Now().UnixMilli()
	iv := iface.Pending()[0]
	if iv.ServerTimeUnixMS < nowMS-5000 || iv.ServerTimeUnixMS > nowMS+5000 {
		t.Fatal("NewBroker with nil Clock must use realClock")
	}
	requireNoError(t, iface.Update(h.RequestID(), func(v *InteractionView) { v.Title = "via iface" }))
	if iface.Pending()[0].Title != "via iface" {
		t.Fatal("Broker.Update via interface failed")
	}
	_, err = iface.Respond(Response{RequestID: h.RequestID(), Action: "cancel"})
	requireNoError(t, err)
}

func checkTombstoneTTL60s(t *testing.T) {
	fc := newFakeClock()
	b := NewBroker(BrokerConfig{Clock: fc})
	h := openBrokerEntry(t, b, context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
	_, err := b.Respond(Response{RequestID: h.RequestID(), Action: "cancel"})
	requireNoError(t, err)
	fc.Advance(resolvedTombstoneTTL) // exactly TTL (not strictly >) still present
	_, err = b.Respond(Response{RequestID: h.RequestID(), Action: "cancel"})
	if !errors.Is(err, ErrInteractionResolved) {
		t.Fatalf("tombstone at exact TTL boundary must still resolve as ErrInteractionResolved: %v", err)
	}
	fc.Advance(time.Millisecond) // now > TTL -> expired from tombstone table -> not_found
	_, err = b.Respond(Response{RequestID: h.RequestID(), Action: "cancel"})
	if !errors.Is(err, ErrInteractionNotFound) {
		t.Fatalf("tombstone after TTL must be ErrInteractionNotFound: %v", err)
	}
}

func checkTombstoneFIFO1024(t *testing.T) {
	b := NewBroker(BrokerConfig{Clock: newFakeClock()})
	const total = maxTombstones + 10
	ids := make([]string, total)
	for i := 0; i < total; i++ {
		v := selectorView("prompt")
		v.RequestID = fmt.Sprintf("tomb-req-%d", i)
		h := openBrokerEntry(t, b, context.Background(), v, Target{Scope: ScopeSession})
		ids[i] = h.RequestID()
		_, err := b.Respond(Response{RequestID: ids[i], Action: "cancel"})
		requireNoError(t, err)
	}
	b.mu.Lock()
	tombLen := len(b.tombstones)
	b.mu.Unlock()
	if tombLen != maxTombstones {
		t.Fatalf("tombstone count = %d, want capped at %d", tombLen, maxTombstones)
	}
	for i := 0; i < 10; i++ {
		_, err := b.Respond(Response{RequestID: ids[i], Action: "cancel"})
		if !errors.Is(err, ErrInteractionNotFound) {
			t.Fatalf("evicted tombstone %d must be ErrInteractionNotFound: %v", i, err)
		}
	}
	if _, err := b.Respond(Response{RequestID: ids[total-1], Action: "cancel"}); !errors.Is(err, ErrInteractionResolved) {
		t.Fatalf("recent tombstone must still yield ErrInteractionResolved: %v", err)
	}
}
