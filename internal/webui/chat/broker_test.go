package chat

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func selectorView(kind string) InteractionView {
	return InteractionView{
		Kind:        kind,
		Title:       "Pick one",
		Options:     []OptionItem{{Value: "a", Label: "Alpha"}, {Value: "b", Label: "Beta"}},
		AllowCancel: true,
	}
}

func openBrokerEntry(t *testing.T, b *InteractionBroker, ctx context.Context, view InteractionView, target Target) Handle {
	t.Helper()
	h, err := b.Open(ctx, view, target)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	return h
}

func lastOpOfType(t *testing.T, sink *opSink, opName string) Op {
	t.Helper()
	ops := sink.flatOps()
	for i := len(ops) - 1; i >= 0; i-- {
		if ops[i].Op == opName {
			return ops[i]
		}
	}
	t.Fatalf("op %q not found among %d emitted ops", opName, len(ops))
	return Op{}
}

func resolvedPayload(t *testing.T, sink *opSink) struct {
	RequestID    string `json:"request_id"`
	Reason       string `json:"reason"`
	AnsweredBy   string `json:"answered_by,omitempty"`
	Value        string `json:"value,omitempty"`
	RestoreDraft bool   `json:"restore_draft,omitempty"`
} {
	t.Helper()
	op := lastOpOfType(t, sink, OpInteractionResolved)
	if op.TargetClientID != "" {
		t.Fatalf("interaction.resolved must be untargeted, got TargetClientID=%q", op.TargetClientID)
	}
	return decodeData[struct {
		RequestID    string `json:"request_id"`
		Reason       string `json:"reason"`
		AnsweredBy   string `json:"answered_by,omitempty"`
		Value        string `json:"value,omitempty"`
		RestoreDraft bool   `json:"restore_draft,omitempty"`
	}](t, op.Data)
}

func TestRespondForGateOrder(t *testing.T) {
	t.Run("gate1-tombstones-before-gates2-6", checkGate1TombstonesBeforeCaller)
	t.Run("gate1-deadline-and-ctx-before-caller", checkGate1DeadlineBeforeCaller)
	t.Run("gates2-3-4-caller-order", checkGates2To4Order)
	t.Run("gate5-version-before-gate6-validation", checkGate5BeforeGate6)
	t.Run("trusted-respond-skips-2-to-4", checkTrustedRespondSkipsCallerGates)
}

func driverCaller(cid string) BrokerCaller {
	return BrokerCaller{ClientID: cid, IsDriver: true}
}

func checkGate1TombstonesBeforeCaller(t *testing.T) {
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: &opSink{}})
	roCaller := BrokerCaller{ClientID: testClientID(2), ReadOnly: true}

	_, err := b.RespondFor(roCaller, Response{RequestID: "never-existed", Action: "select", Value: "a"})
	if !errors.Is(err, ErrInteractionNotFound) {
		t.Fatalf("gate 1 unknown must beat readOnly: got %v", err)
	}

	h := openBrokerEntry(t, b, context.Background(), selectorView("selector"), Target{Scope: ScopeSession})
	id := h.RequestID()
	if _, err := b.RespondFor(driverCaller(testClientID(1)), Response{RequestID: id, Action: "select", Value: "a"}); err != nil {
		t.Fatalf("initial close failed: %v", err)
	}
	_, err = b.RespondFor(roCaller, Response{RequestID: id, Action: "bogus", ExpectedVersion: 99})
	if !errors.Is(err, ErrInteractionResolved) || MapError(err).Code != "already_resolved" {
		t.Fatalf("gate 1 non-expired tombstone must beat readOnly/stale/invalid: got %v", err)
	}

	h2 := openBrokerEntry(t, b, context.Background(), selectorView("selector"), Target{Scope: ScopeSession})
	if !b.ResolveSilently(h2.RequestID(), "") {
		t.Fatal("ResolveSilently on pending must return true")
	}
	if b.ResolveSilently(h2.RequestID(), "") {
		t.Fatal("ResolveSilently second call on closed must return false")
	}
	if _, err := b.RespondFor(roCaller, Response{RequestID: h2.RequestID(), Action: "select", Value: "a"}); !errors.Is(err, ErrInteractionResolved) {
		t.Fatalf("ResolveSilently tombstone must yield ErrInteractionResolved: %v", err)
	}
}

func checkGate1DeadlineBeforeCaller(t *testing.T) {
	fc := newFakeClock()
	b := NewBroker(BrokerConfig{Clock: fc, Outputs: &opSink{}})
	var cbCount int
	ctx := WithOutcomeCallback(context.Background(), func(oc Outcome) { cbCount++ })
	v := selectorView("selector")
	v.DeadlineUnixMS = fc.Now().Add(10 * time.Second).UnixMilli()
	h := openBrokerEntry(t, b, ctx, v, Target{Scope: ScopeSession})

	fc.Advance(10 * time.Second) // nowMS == DeadlineUnixMS -> expired (>=)
	roViewer := BrokerCaller{ClientID: testClientID(9), IsDriver: false, ReadOnly: true}
	_, err := b.RespondFor(roViewer, Response{RequestID: h.RequestID(), Action: "select", Value: "a"})
	if !errors.Is(err, ErrInteractionExpired) || MapError(err).Code != "interaction_expired" {
		t.Fatalf("gate 1 deadline must beat readOnly/viewer: got %v", err)
	}
	if cbCount != 1 || !isClosed(h.Done()) || h.Outcome().Reason != "timeout" || h.Outcome().Silent {
		t.Fatalf("timeout transition outcome/callback wrong: cb=%d oc=%+v", cbCount, h.Outcome())
	}
	// Subsequent respond sees expired tombstone.
	if _, err := b.Respond(Response{RequestID: h.RequestID(), Action: "select", Value: "a"}); !errors.Is(err, ErrInteractionExpired) {
		t.Fatalf("expired tombstone must yield ErrInteractionExpired, got %v", err)
	}

	// Cancelled context beats gates 2-6 even before watcher goroutine runs.
	cctx, cancel := context.WithCancel(context.Background())
	hc := openBrokerEntry(t, b, cctx, selectorView("selector"), Target{Scope: ScopeSession})
	cancel()
	_, err = b.RespondFor(roViewer, Response{RequestID: hc.RequestID(), Action: "select", Value: "a"})
	if !errors.Is(err, ErrInteractionExpired) {
		t.Fatalf("gate 1 ctx.Err() must beat readOnly/viewer: %v", err)
	}
	waitClosed(t, hc.Done(), "ctx-cancelled handle done")
}

func checkGates2To4Order(t *testing.T) {
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: &opSink{}})
	cidA, cidB := testClientID(10), testClientID(20)
	h := openBrokerEntry(t, b, context.Background(), selectorView("selector"), Target{Scope: ScopeClient, ClientID: cidA})
	id := h.RequestID()

	cases := []struct {
		name   string
		caller BrokerCaller
		want   error
	}{
		{"gate2-readonly-beats-viewer-and-foreign", BrokerCaller{ClientID: cidB, IsDriver: false, ReadOnly: true}, ErrReadOnly},
		{"gate2-readonly-beats-driver", BrokerCaller{ClientID: cidB, IsDriver: true, ReadOnly: true}, ErrReadOnly},
		{"gate3-viewer-beats-foreign", BrokerCaller{ClientID: cidB, IsDriver: false, ReadOnly: false}, ErrReadOnly},
		{"gate4-foreign-driver-beats-version-and-action", BrokerCaller{ClientID: cidB, IsDriver: true}, ErrForbiddenInteraction},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := b.RespondFor(tc.caller, Response{RequestID: id, Action: "bogus", Value: "nope", ExpectedVersion: 999})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if len(b.Pending()) != 1 {
				t.Fatal("rejected response must not close entry")
			}
		})
	}
	// Empty ClientID also fails gate 4.
	if _, err := b.RespondFor(BrokerCaller{ClientID: "", IsDriver: true}, Response{RequestID: id, Action: "select", Value: "a"}); !errors.Is(err, ErrForbiddenInteraction) {
		t.Fatalf("empty caller ClientID on ScopeClient must be forbidden: %v", err)
	}
}

func checkGate5BeforeGate6(t *testing.T) {
	sink := &opSink{}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink})
	cidA := testClientID(30)
	v := selectorView("selector")
	v.Options = append(v.Options, OptionItem{Value: "dis", Label: "Disabled", Disabled: true})
	h := openBrokerEntry(t, b, context.Background(), v, Target{Scope: ScopeClient, ClientID: cidA})
	id := h.RequestID()
	owner := driverCaller(cidA)

	_, err := b.RespondFor(owner, Response{RequestID: id, Action: "bogus", ExpectedVersion: 999})
	if !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("gate 5 stale version must beat gate 6 invalid action: %v", err)
	}

	// Gate 6 failures keep entry open and map to canonical codes/sentinels.
	_, err = b.RespondFor(owner, Response{RequestID: id, Action: "bogus"})
	assertActionCode(t, err, "invalid_action")
	_, err = b.RespondFor(owner, Response{RequestID: id, Action: "select", Value: "missing"})
	assertActionCode(t, err, "invalid_option")
	if !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("invalid_option ActionError must match ErrInvalidResponse via Is: %v", err)
	}
	_, err = b.RespondFor(owner, Response{RequestID: id, Action: "select", Value: "dis"})
	assertActionCode(t, err, "invalid_option")
	_, err = b.RespondFor(owner, Response{RequestID: id, Action: "cancel"})
	if err != nil {
		t.Fatalf("cancel with AllowCancel=true should succeed: %v", err)
	}
	// Disallowed cancel gate 6 error code:
	h2 := openBrokerEntry(t, b, context.Background(), InteractionView{Kind: "prompt", AllowCancel: false}, Target{Scope: ScopeSession})
	_, err = b.RespondFor(driverCaller(testClientID(31)), Response{RequestID: h2.RequestID(), Action: "cancel"})
	if !errors.Is(err, ErrCancelNotAllowed) {
		t.Fatalf("expected ErrCancelNotAllowed via errors.Is, got %v", err)
	}
	assertActionCode(t, err, "cancel_not_allowed")
}

func checkTrustedRespondSkipsCallerGates(t *testing.T) {
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: &opSink{}})
	v := selectorView("selector")
	v.Version = 5
	h := openBrokerEntry(t, b, context.Background(), v, Target{Scope: ScopeClient, ClientID: testClientID(40)})
	// Trusted Respond with no caller skips read-only/driver/clientID gates.
	if _, err := b.Respond(Response{RequestID: h.RequestID(), Action: "select", Value: "a", ExpectedVersion: 999}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("Respond must still check ExpectedVersion: %v", err)
	}
	st, err := b.Respond(Response{RequestID: h.RequestID(), Action: "select", Value: "a", ExpectedVersion: 5})
	if err != nil || st != StatusAnswered || !isClosed(h.Done()) {
		t.Fatalf("trusted Respond valid close failed: st=%v err=%v", st, err)
	}
}

func TestBrokerNonClosingValidationKeepsEntry(t *testing.T) {
	t.Run("sticky-non-closing-emits", checkStickySelectorNonClosingEmits)
	t.Run("per-action-validation-matrix", checkBrokerValidationMatrix)
	t.Run("clarify-and-prompt-rules", checkClarifyAndPromptRules)
}

func stickySelectorView() InteractionView {
	return InteractionView{
		Kind: "selector", Title: "Sticky menu", Sticky: true, AllowCancel: true, CanAdd: true,
		Options: []OptionItem{
			{Value: "a", Label: "Toggle A", CloseOnSelect: false, CanDelete: true, Editable: true, CanEdit: true},
			{Value: "b", Label: "Go B", CloseOnSelect: true},
			{Value: "locked", Label: "Locked", Disabled: true},
			{Value: "__done__", Label: "Done"},
		},
	}
}

type stickyNonClosingCase struct {
	action   string
	value    string
	wantEmit string
}

func stickyNonClosingTable() []stickyNonClosingCase {
	return []stickyNonClosingCase{
		{"select", "a", "a"},
		{"toggle", "a", "a"},
		{"done", "", "__done__"},
		{"done", "__done__", "__done__"},
		{"add", "", "__add__"},
		{"delete", "a", "__delete__a"},
		{"edit", "a", "__edit__a"},
	}
}

func checkStickySelectorNonClosingEmits(t *testing.T) {
	sink := &opSink{}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink, Runner: inlineRunner{}})
	var outcomes []Outcome
	ctx := WithOutcomeCallback(context.Background(), func(oc Outcome) { outcomes = append(outcomes, oc) })
	h := openBrokerEntry(t, b, ctx, stickySelectorView(), Target{Scope: ScopeSession})
	id := h.RequestID()

	for _, nc := range stickyNonClosingTable() {
		assertStickyNonClosingOne(t, b, h, id, nc, sink, &outcomes)
	}
	assertStickyInvalidKeepsOpen(t, b, h, id)
	assertStickyDoneCloseOnSelectCloses(t, b, h, id, sink)
}

func countOpsNamed(ops []Op, name string) int {
	n := 0
	for _, op := range ops {
		if op.Op == name {
			n++
		}
	}
	return n
}

func assertStickyNonClosingOne(t *testing.T, b *InteractionBroker, h Handle, id string, nc stickyNonClosingCase, sink *opSink, outcomes *[]Outcome) {
	t.Helper()
	sink.reset()
	*outcomes = (*outcomes)[:0]
	st, err := b.Respond(Response{RequestID: id, Action: nc.action, Value: nc.value})
	requireNoError(t, err)
	if st != StatusAnswered {
		t.Fatalf("%s non-closing status = %v, want answered", nc.action, st)
	}
	if isClosed(h.Done()) || len(b.Pending()) != 1 {
		t.Fatalf("%s non-closing closed the entry!", nc.action)
	}
	wantOC := []Outcome{{Status: StatusAnswered, Reason: nc.action, Value: nc.wantEmit, Open: true}}
	if !reflect.DeepEqual(*outcomes, wantOC) {
		t.Fatalf("%s non-closing outcomes = %+v, want %+v", nc.action, *outcomes, wantOC)
	}
	if countOpsNamed(sink.flatOps(), OpInteractionResolved) != 0 {
		t.Fatalf("%s non-closing emitted interaction.resolved!", nc.action)
	}
	wantRes := map[string]any{"resolved": false, "open": true}
	if res := b.LastActionResult(id); !reflect.DeepEqual(res, wantRes) {
		t.Fatalf("%s non-closing LastActionResult = %v", nc.action, res)
	}
}

func assertStickyInvalidKeepsOpen(t *testing.T, b *InteractionBroker, h Handle, id string) {
	t.Helper()
	cases := []struct {
		resp     Response
		wantCode string
	}{
		{Response{RequestID: id, Action: "add", Value: "__add__"}, "invalid_action"},
		{Response{RequestID: id, Action: "delete", Value: "__done__"}, "delete_not_allowed"},
		{Response{RequestID: id, Action: "edit", Value: "b"}, "edit_not_allowed"},
		{Response{RequestID: id, Action: "move_up", Value: "a"}, "invalid_action"},
		{Response{RequestID: id, Action: "done", Value: "not-done"}, "invalid_option"},
	}
	for _, tc := range cases {
		assertBrokerRespondCodeKeepsOpen(t, b, h, tc.resp, tc.wantCode)
	}
}

func assertBrokerRespondCodeKeepsOpen(t *testing.T, b *InteractionBroker, h Handle, resp Response, wantCode string) {
	t.Helper()
	_, err := b.Respond(resp)
	assertActionCode(t, err, wantCode)
	if isClosed(h.Done()) || len(b.Pending()) != 1 {
		t.Fatalf("rejected response %+v must keep entry open (code %s)", resp, wantCode)
	}
}

func setOptionCloseOnSelect(v *InteractionView, val string) {
	for i := range v.Options {
		if v.Options[i].Value == val {
			v.Options[i].CloseOnSelect = true
		}
	}
}

func assertStickyDoneCloseOnSelectCloses(t *testing.T, b *InteractionBroker, h Handle, id string, sink *opSink) {
	t.Helper()
	requireNoError(t, b.Update(id, func(v *InteractionView) { setOptionCloseOnSelect(v, "__done__") }))
	sink.reset()
	st, err := b.Respond(Response{RequestID: id, Action: "done", Value: "__done__"})
	requireNoError(t, err)
	got := []any{st, isClosed(h.Done()), len(b.Pending())}
	if !reflect.DeepEqual(got, []any{StatusAnswered, true, 0}) {
		t.Fatalf("sticky done with CloseOnSelect=true should close: %v", got)
	}
	rp := resolvedPayload(t, sink)
	// §9.3 row 19: wire value populated ONLY for non-Sensitive closing select.
	if rp.Reason != "answered" || rp.Value != "" || h.Outcome().Value != "__done__" {
		t.Fatalf("closing done wire/outcome payload = %+v oc=%+v", rp, h.Outcome())
	}
}

func checkBrokerValidationMatrix(t *testing.T) {
	t.Run("reorder-selector", checkReorderModeSelectorActions)
	t.Run("confirm-multi", checkConfirmMultiRules)
	t.Run("confirm", checkConfirmRules)
	t.Run("sensitive-select-wire-value", checkSensitiveSelectWireValue)
	t.Run("view-only-pager-pty", checkViewOnlyKindsCancelOnly)
}

func checkReorderModeSelectorActions(t *testing.T) {
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: &opSink{}})
	rv := stickySelectorView()
	rv.CanAdd = false
	rv.CanReorder = true
	hr := openBrokerEntry(t, b, context.Background(), rv, Target{Scope: ScopeSession})
	_, err := b.Respond(Response{RequestID: hr.RequestID(), Action: "move_down", Value: "a"})
	requireNoError(t, err)
	if oc := b.LastActionResult(hr.RequestID()); oc["open"] != true {
		t.Fatalf("move_down non-closing result = %v", oc)
	}
	_, err = b.Respond(Response{RequestID: hr.RequestID(), Action: "move_up", Value: "__done__"})
	assertActionCode(t, err, "invalid_option")
	_, err = b.Respond(Response{RequestID: hr.RequestID(), Action: "delete", Value: "a"})
	requireNoError(t, err) // sticky opt CloseOnSelect=false? delete on "a" non-closing in sticky
	assertBrokerRespondCodeKeepsOpen(t, b, hr, Response{RequestID: hr.RequestID(), Action: "add"}, "invalid_action")
}

func checkConfirmMultiRules(t *testing.T) {
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: &opSink{}})
	cidA := testClientID(50)
	cm := InteractionView{
		Kind: "confirm_multi", AllowCancel: true,
		Toggles: []OptionItem{{Value: "t1"}, {Value: "t2"}, {Value: "t3"}},
		Actions: []OptionItem{{Value: "ok"}, {Value: "disabled-act", Disabled: true}},
	}
	hc := openBrokerEntry(t, b, context.Background(), cm, Target{Scope: ScopeSession})
	_, err := b.RespondFor(driverCaller(cidA), Response{RequestID: hc.RequestID(), Action: "confirm_multi", ActionID: "disabled-act"})
	assertActionCode(t, err, "invalid_option")
	_, err = b.RespondFor(driverCaller(cidA), Response{RequestID: hc.RequestID(), Action: "confirm_multi", ActionID: "ok", SelectedIDs: []string{"t2", "bogus"}})
	assertActionCode(t, err, "invalid_option")
	st, err := b.RespondFor(driverCaller(cidA), Response{RequestID: hc.RequestID(), Action: "confirm_multi", ActionID: "ok", SelectedIDs: []string{"t3", "t1", "t3"}})
	requireNoError(t, err)
	got := []any{st, hc.Outcome().SelectedIDs, hc.Outcome().ActionID}
	if !reflect.DeepEqual(got, []any{StatusAnswered, []string{"t1", "t3"}, "ok"}) {
		t.Fatalf("confirm_multi ordered dedup outcome wrong: %v", got)
	}
}

func checkConfirmRules(t *testing.T) {
	cidA := testClientID(50)
	cv := InteractionView{Kind: "confirm", AllowCancel: false, Options: []OptionItem{{Value: "yes"}, {Value: "no", Disabled: true}}}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: &opSink{}})
	hcf := openBrokerEntry(t, b, context.Background(), cv, Target{Scope: ScopeSession})
	for _, val := range []string{"", "no", "nope"} {
		_, err := b.Respond(Response{RequestID: hcf.RequestID(), Action: "confirm", Value: val})
		assertActionCode(t, err, "invalid_option")
	}
	sink2 := &opSink{}
	b2 := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink2})
	hcf2 := openBrokerEntry(t, b2, context.Background(), cv, Target{Scope: ScopeSession})
	_, err := b2.RespondFor(driverCaller(cidA), Response{RequestID: hcf2.RequestID(), Action: "confirm", Value: "yes"})
	requireNoError(t, err)
	rp := resolvedPayload(t, sink2)
	if got := []string{rp.AnsweredBy, rp.Value, rp.Reason}; !reflect.DeepEqual(got, []string{cidA, "", "answered"}) {
		t.Fatalf("confirm resolved payload = %+v (value must be empty on wire)", got)
	}
}

func checkSensitiveSelectWireValue(t *testing.T) {
	for _, sens := range []bool{true, false} {
		assertSensitiveSelectWireValue(t, sens)
	}
}

func assertSensitiveSelectWireValue(t *testing.T, sens bool) {
	t.Helper()
	sk := &opSink{}
	bs := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sk})
	sv := selectorView("selector")
	sv.Sensitive = sens
	hs := openBrokerEntry(t, bs, context.Background(), sv, Target{Scope: ScopeSession})
	_, err := bs.Respond(Response{RequestID: hs.RequestID(), Action: "select", Value: "a"})
	requireNoError(t, err)
	wantVal := ""
	if !sens {
		wantVal = "a"
	}
	if gotVal := resolvedPayload(t, sk).Value; gotVal != wantVal {
		t.Fatalf("Sensitive=%v wire value = %q, want %q", sens, gotVal, wantVal)
	}
}

func checkViewOnlyKindsCancelOnly(t *testing.T) {
	for _, kind := range []string{"pager", "pty"} {
		assertViewOnlyKindCancelOnly(t, kind)
	}
}

func assertViewOnlyKindCancelOnly(t *testing.T, kind string) {
	t.Helper()
	for _, act := range []string{"select", "submit_text", "confirm"} {
		b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: &opSink{}})
		hp := openBrokerEntry(t, b, context.Background(), InteractionView{Kind: kind, AllowCancel: true}, Target{Scope: ScopeSession})
		_, err := b.Respond(Response{RequestID: hp.RequestID(), Action: act, Value: "x", Text: "t"})
		assertActionCode(t, err, "invalid_action")
		st, err := b.Respond(Response{RequestID: hp.RequestID(), Action: "cancel"})
		requireNoError(t, err)
		if st != StatusCancelled {
			t.Fatalf("%s cancel status = %v, want cancelled", kind, st)
		}
	}
}

type clarifyRuleCase struct {
	name       string
	view       InteractionView
	text       string
	action     string
	wantCode   string // "" = success closing
	wantStatus ResponseStatus
	wantReason string
	wantText   string
}

func clarifyRuleTable() []clarifyRuleCase {
	clarOpts := []OptionItem{{Value: "apple"}, {Value: "banana"}, {Value: "disabled-opt", Disabled: true}}
	return []clarifyRuleCase{
		{name: "exact", view: InteractionView{Kind: "clarify", Options: clarOpts}, action: "submit_text", text: "banana", wantStatus: StatusAnswered, wantReason: "answered", wantText: "banana"},
		{name: "numeric-2", view: InteractionView{Kind: "clarify", Options: clarOpts}, action: "submit_text", text: "2", wantStatus: StatusAnswered, wantReason: "answered", wantText: "banana"},
		{name: "numeric-3-disabled", view: InteractionView{Kind: "clarify", Options: clarOpts}, action: "submit_text", text: "3", wantCode: "invalid_option"},
		{name: "numeric-0", view: InteractionView{Kind: "clarify", Options: clarOpts}, action: "submit_text", text: "0", wantCode: "invalid_option"},
		{name: "near-miss-rejected", view: InteractionView{Kind: "clarify", Options: clarOpts}, action: "submit_text", text: "app", wantCode: "invalid_option"},
		{name: "exact-option-ok", view: InteractionView{Kind: "clarify", Options: clarOpts, AllowFreeText: false}, action: "submit_text", text: "apple", wantStatus: StatusAnswered, wantReason: "answered", wantText: "apple"},
		{name: "disabled-exact-rejected", view: InteractionView{Kind: "clarify", Options: clarOpts, AllowFreeText: true}, action: "submit_text", text: "disabled-opt", wantCode: "invalid_option"},
		{name: "free-text-trimmed", view: InteractionView{Kind: "clarify", Options: clarOpts, AllowFreeText: true}, action: "submit_text", text: "  custom answer  ", wantStatus: StatusAnswered, wantReason: "answered", wantText: "custom answer"},
		{name: "sticky-numeric-rejected", view: InteractionView{Kind: "clarify", Sticky: true, Options: clarOpts}, action: "submit_text", text: "1", wantCode: "invalid_option"},
		{name: "non-required-skip-empty", view: InteractionView{Kind: "clarify", Options: clarOpts}, action: "submit_text", text: "", wantStatus: StatusCancelled, wantReason: "skipped"},
		{name: "non-required-cancel-skip", view: InteractionView{Kind: "clarify", Options: clarOpts, AllowCancel: true}, action: "cancel", wantStatus: StatusCancelled, wantReason: "skipped"},
		{name: "required-empty-rejected", view: InteractionView{Kind: "clarify", Required: true, Options: clarOpts}, action: "submit_text", text: "", wantCode: "validation_error"},
		{name: "required-cancel-allowed-by-allowcancel", view: InteractionView{Kind: "clarify", Required: true, AllowCancel: true, Options: clarOpts}, action: "cancel", wantStatus: StatusCancelled, wantReason: "cancelled"},
		{name: "too-long-text", view: InteractionView{Kind: "prompt", AllowFreeText: true}, action: "submit_text", text: string(make([]byte, MaxInteractionTextBytes+1)), wantCode: "validation_error"},
		{name: "prompt-required-empty", view: InteractionView{Kind: "prompt", Required: true}, action: "submit_text", text: "", wantCode: "validation_error"},
	}
}

func checkClarifyAndPromptRules(t *testing.T) {
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: &opSink{}})
	for _, tc := range clarifyRuleTable() {
		assertClarifyRuleCase(t, b, tc)
	}
	for _, how := range []string{"submit", "cancel", "supersede"} {
		assertComposerPromptRestoreDraft(t, how)
	}
}

func assertClarifyRuleCase(t *testing.T, b *InteractionBroker, tc clarifyRuleCase) {
	t.Helper()
	h := openBrokerEntry(t, b, context.Background(), tc.view, Target{Scope: ScopeSession})
	st, err := b.Respond(Response{RequestID: h.RequestID(), Action: tc.action, Text: tc.text})
	if tc.wantCode != "" {
		assertActionCode(t, err, tc.wantCode)
		if isClosed(h.Done()) {
			t.Fatalf("%s: rejected clarify/prompt response must keep entry open", tc.name)
		}
		return
	}
	requireNoError(t, err)
	got := []any{st, h.Outcome().Reason, h.Outcome().Text}
	if !reflect.DeepEqual(got, []any{tc.wantStatus, tc.wantReason, tc.wantText}) {
		t.Fatalf("%s: got %v, want status=%v reason=%s text=%q", tc.name, got, tc.wantStatus, tc.wantReason, tc.wantText)
	}
}

func runComposerPromptClose(b *InteractionBroker, rid, how string) {
	switch how {
	case "submit":
		_, _ = b.Respond(Response{RequestID: rid, Action: "submit_text", Text: "typed"})
	case "cancel":
		_, _ = b.Respond(Response{RequestID: rid, Action: "cancel"})
	default:
		b.SupersedeScope(rid)
	}
}

func assertComposerPromptRestoreDraft(t *testing.T, how string) {
	t.Helper()
	sink := &opSink{}
	bc := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink})
	h := openBrokerEntry(t, bc, context.Background(), InteractionView{Kind: "composer_prompt", AllowCancel: true}, Target{Scope: ScopeSession})
	runComposerPromptClose(bc, h.RequestID(), how)
	if rp := resolvedPayload(t, sink); !rp.RestoreDraft {
		t.Fatalf("composer_prompt %s must set restore_draft:true: %+v", how, rp)
	}
}

func TestBrokerCallbackAfterUnlock(t *testing.T) {
	t.Run("callbacks-after-unlock-and-runner", checkCallbacksAfterUnlock)
	t.Run("once-only-concurrent-race", checkConcurrentRespondOnceOnly)
	t.Run("registration-and-panic-recovery", checkCallbackRegistrationAndRecovery)
}

func assertMutexNotHeld(t *testing.T, mu *sync.Mutex, what string) {
	t.Helper()
	if !mu.TryLock() {
		t.Errorf("%s mutex held", what)
		return
	}
	mu.Unlock()
}

func assertMutexesNotHeld(t *testing.T, mus []*sync.Mutex, what string) {
	t.Helper()
	for _, mu := range mus {
		assertMutexNotHeld(t, mu, what)
	}
}

func makeBrokerUnlockFanout(t *testing.T, mus []*sync.Mutex) func(uint64, []byte) []any {
	return func(uint64, []byte) []any {
		assertMutexesNotHeld(t, mus, "Projector.Emit fanout while broker.mu held")
		return nil
	}
}

func checkCallbacksAfterUnlock(t *testing.T) {
	p := NewProjector(newFakeClock())
	bInline := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: p, Runner: inlineRunner{}})
	qr := &queueRunner{}
	bq := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: p, Runner: qr})
	p.attachFanout(makeBrokerUnlockFanout(t, []*sync.Mutex{&bInline.mu, &bq.mu}))

	assertQueuedRunnerCallback(t, bq, hqOrOpen(t, bq, "selector"), qr)
	assertInlineCallbackLockFree(t, p, bInline)
}

func hqOrOpen(t *testing.T, b *InteractionBroker, kind string) Handle {
	t.Helper()
	return openBrokerEntry(t, b, context.Background(), selectorView(kind), Target{Scope: ScopeSession})
}

func assertQueuedRunnerCallback(t *testing.T, bq *InteractionBroker, hq Handle, qr *queueRunner) {
	t.Helper()
	ranCb := false
	var cbOc Outcome
	bq.OnOutcome(hq.RequestID(), func(oc Outcome) {
		ranCb = true
		cbOc = oc
		_ = bq.Pending()
		_ = bq.LastActionResult(hq.RequestID())
		assertMutexNotHeld(t, &bq.mu, "broker.mu during callback")
	})
	_, err := bq.Respond(Response{RequestID: hq.RequestID(), Action: "select", Value: "a"})
	requireNoError(t, err)
	if ranCb || qr.queuedLen() != 1 {
		t.Fatalf("runner callback must be queued via Apply, ran=%v queued=%d", ranCb, qr.queuedLen())
	}
	if !isClosed(hq.Done()) {
		t.Fatal("done must be closed before runner.Apply callbacks execute")
	}
	qr.Drain()
	got := []any{ranCb, cbOc.Status, cbOc.Value}
	if !reflect.DeepEqual(got, []any{true, StatusAnswered, "a"}) {
		t.Fatalf("callback outcome wrong: %v", got)
	}
}

func assertInlineCallbackLockFree(t *testing.T, p *Projector, bInline *InteractionBroker) {
	t.Helper()
	inlineRan := 0
	hi := openBrokerEntry(t, bInline, context.Background(), selectorView("selector"), Target{Scope: ScopeSession})
	bInline.OnOutcome(hi.RequestID(), func(Outcome) {
		inlineRan++
		_ = bInline.Pending()
		assertMutexNotHeld(t, &bInline.mu, "broker.mu during inline callback")
		assertMutexNotHeld(t, &p.mu, "projector.mu during inline callback")
	})
	_, err := bInline.Respond(Response{RequestID: hi.RequestID(), Action: "select", Value: "b"})
	requireNoError(t, err)
	if inlineRan != 1 {
		t.Fatalf("inline callback ran %d times, want 1", inlineRan)
	}
	_, err = bInline.Respond(Response{RequestID: hi.RequestID(), Action: "select", Value: "b"})
	if !errors.Is(err, ErrInteractionResolved) {
		t.Fatalf("second respond expected ErrInteractionResolved, got %v", err)
	}
	if inlineRan != 1 {
		t.Fatalf("callback fired more than once: %d", inlineRan)
	}
}

func checkConcurrentRespondOnceOnly(t *testing.T) {
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: &opSink{}, Runner: inlineRunner{}})
	var cbCount atomic.Int32
	ctx := WithOutcomeCallback(context.Background(), func(oc Outcome) { cbCount.Add(1) })
	cm := InteractionView{Kind: "confirm", AllowCancel: true, Options: []OptionItem{{Value: "yes"}}}
	h := openBrokerEntry(t, b, ctx, cm, Target{Scope: ScopeSession})

	const n = 24
	var wg sync.WaitGroup
	results := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := b.Respond(Response{RequestID: h.RequestID(), Action: "confirm", Value: "yes"})
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	okCount, resolvedCount := 0, 0
	for err := range results {
		if err == nil {
			okCount++
		} else if errors.Is(err, ErrInteractionResolved) {
			resolvedCount++
		}
	}
	if okCount != 1 || resolvedCount != n-1 || cbCount.Load() != 1 {
		t.Fatalf("concurrent Respond: ok=%d resolved=%d callbacks=%d, want 1/%d/1", okCount, resolvedCount, cbCount.Load(), n-1)
	}
}

type nonBrokerHandle struct{ id string }

func (h nonBrokerHandle) RequestID() string                          { return h.id }
func (h nonBrokerHandle) Done() <-chan struct{}                      { return make(chan struct{}) }
func (h nonBrokerHandle) Outcome() Outcome                           { return Outcome{} }
func (h nonBrokerHandle) UpdateView(fn func(*InteractionView)) error { return nil }

func checkCallbackRegistrationAndRecovery(t *testing.T) {
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: &opSink{}, Runner: inlineRunner{}})
	assertCallbackPanicIsolation(t, b)
	assertSetOutcomeCallbackLifecycle(t, b)
	assertResolveSilentlyWakesPresenter(t, b)
	assertHandleOutcomeDeepCopy(t, b)
}

func assertCallbackPanicIsolation(t *testing.T, b *InteractionBroker) {
	t.Helper()
	if b.OnOutcome("missing-id", func(Outcome) {}) {
		t.Fatal("OnOutcome on unknown request must return false")
	}
	if SetOutcomeCallback(nonBrokerHandle{id: "x"}, func(Outcome) {}) {
		t.Fatal("SetOutcomeCallback on non-brokerHandle must return false")
	}
	var calls []string
	h1 := openBrokerEntry(t, b, context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
	h2 := openBrokerEntry(t, b, context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
	b.OnOutcome(h1.RequestID(), func(Outcome) { calls = append(calls, "first"); panic("cb boom") })
	b.OnOutcome(h2.RequestID(), func(Outcome) { calls = append(calls, "second") })
	b.CancelScope("*", "cancelled") // must not panic out to caller
	if !reflect.DeepEqual(calls, []string{"first", "second"}) {
		t.Fatalf("runCallbackSafely recovery failed to continue post loop: %v", calls)
	}
	if !isClosed(h1.Done()) || !isClosed(h2.Done()) {
		t.Fatal("CancelScope must close done channels even when callbacks panic")
	}
}

func assertSetOutcomeCallbackLifecycle(t *testing.T, b *InteractionBroker) {
	t.Helper()
	h3 := openBrokerEntry(t, b, context.Background(), selectorView("prompt"), Target{Scope: ScopeSession})
	count3 := 0
	if !SetOutcomeCallback(h3, func(Outcome) { count3++ }) {
		t.Fatal("SetOutcomeCallback on live handle must return true")
	}
	if !SetOutcomeCallback(h3, nil) {
		t.Fatal("SetOutcomeCallback nil must return true")
	}
	_, err := b.Respond(Response{RequestID: h3.RequestID(), Action: "cancel"})
	requireNoError(t, err)
	if count3 != 0 {
		t.Fatal("nil callback must disable previous callback")
	}
	if SetOutcomeCallback(h3, func(Outcome) {}) {
		t.Fatal("SetOutcomeCallback on closed handle must return false")
	}
}

func assertResolveSilentlyWakesPresenter(t *testing.T, b *InteractionBroker) {
	t.Helper()
	ctx := WithOutcomeCallback(context.Background(), func(Outcome) {
		t.Error("callback must not run on ResolveSilently")
	})
	hs := openBrokerEntry(t, b, ctx, selectorView("prompt"), Target{Scope: ScopeSession})
	resDone := make(chan Outcome, 1)
	go func() {
		<-hs.Done()
		resDone <- hs.Outcome()
	}()
	if !b.ResolveSilently(hs.RequestID(), "resolved_elsewhere") {
		t.Fatal("ResolveSilently should succeed")
	}
	select {
	case oc := <-resDone:
		want := Outcome{Status: StatusCancelled, Reason: "resolved_elsewhere", Silent: true}
		if !reflect.DeepEqual(oc, want) {
			t.Fatalf("silent outcome wrong: %+v", oc)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Done() did not unblock after ResolveSilently")
	}
}

func assertHandleOutcomeDeepCopy(t *testing.T, b *InteractionBroker) {
	t.Helper()
	cm := InteractionView{Kind: "confirm_multi", AllowCancel: true, Toggles: []OptionItem{{Value: "t1"}}, Actions: []OptionItem{{Value: "a"}}}
	hm := openBrokerEntry(t, b, context.Background(), cm, Target{Scope: ScopeSession})
	_, err := b.Respond(Response{RequestID: hm.RequestID(), Action: "confirm_multi", ActionID: "a", SelectedIDs: []string{"t1"}})
	requireNoError(t, err)
	o1 := hm.Outcome()
	o1.SelectedIDs[0] = "MUTATED"
	if hm.Outcome().SelectedIDs[0] != "t1" {
		t.Fatal("Handle.Outcome() returned aliased SelectedIDs")
	}
}

func TestBrokerOrphanPromotion(t *testing.T) {
	t.Run("continuous-absence-ttl", checkOrphanPromotionTTLAndReset)
	t.Run("promotion-wire-and-cross-driver", checkOrphanPromotionCommitAndAnswer)
	t.Run("dedup-live-check-and-nil-hook", checkOrphanLiveCheckOutsideLockAndDedup)
}

func newOrphanBroker(fc *fakeClock, sink *opSink, live map[string]bool, mu *sync.Mutex) *InteractionBroker {
	return NewBroker(BrokerConfig{
		Clock:   fc,
		Outputs: sink,
		HasLiveClient: func(clientID string) bool {
			mu.Lock()
			defer mu.Unlock()
			return live[clientID]
		},
	})
}

func setMapLive(mu *sync.Mutex, m map[string]bool, key string, val bool) {
	mu.Lock()
	m[key] = val
	mu.Unlock()
}

func assertEntryScopeIs(t *testing.T, b *InteractionBroker, wantScope string) {
	t.Helper()
	if got := b.Pending()[0].Scope; got != wantScope {
		t.Fatalf("entry scope = %q, want %q", got, wantScope)
	}
}

func checkOrphanPromotionTTLAndReset(t *testing.T) {
	fc := newFakeClock()
	sink := &opSink{}
	cidOrigin := testClientID(100)
	var mu sync.Mutex
	live := map[string]bool{cidOrigin: true}
	b := newOrphanBroker(fc, sink, live, &mu)
	h := openBrokerEntry(t, b, context.Background(), selectorView("selector"), Target{Scope: ScopeClient, ClientID: cidOrigin})

	if pend := b.Pending(); pend[0].Scope != ScopeNameClient || pend[0].OriginClientID != cidOrigin {
		t.Fatalf("initial scope wrong: %+v", pend)
	}
	// Client live for 2x TTL -> never promotes.
	fc.Advance(2 * OriginOrphanTTL)
	b.Sweep()
	assertEntryScopeIs(t, b, ScopeNameClient)

	// Absence starts at first dead sweep (T0+1s); promoted only after continuous OriginOrphanTTL.
	setMapLive(&mu, live, cidOrigin, false)
	fc.Advance(time.Second)
	b.Sweep() // records orphanSince = T0+1s
	fc.Advance(OriginOrphanTTL - 2*time.Second)
	b.Sweep()
	assertEntryScopeIs(t, b, ScopeNameClient)

	// Client briefly reconnects -> resets continuous absence clock.
	setMapLive(&mu, live, cidOrigin, true)
	b.Sweep()
	setMapLive(&mu, live, cidOrigin, false)
	b.Sweep() // new absence period starts at this sweep
	fc.Advance(OriginOrphanTTL - time.Second)
	b.Sweep()
	assertEntryScopeIs(t, b, ScopeNameClient)

	// Exact OriginOrphanTTL since latest orphanSince -> lazy promotion via Pending().
	verBefore := b.Pending()[0].Version
	fc.Advance(time.Second)
	sink.reset()
	pend := b.Pending() // Pending() runs b.sweep() internally
	got := []any{pend[0].Scope, pend[0].Version, pend[0].OriginClientID, isClosed(h.Done())}
	if !reflect.DeepEqual(got, []any{ScopeNameSession, verBefore + 1, cidOrigin, false}) {
		t.Fatalf("promoted view wrong: %v", got)
	}
}

func checkOrphanPromotionCommitAndAnswer(t *testing.T) {
	fc := newFakeClock()
	sink := &opSink{}
	cidOrigin := testClientID(100)
	var mu sync.Mutex
	live := map[string]bool{} // absent from the start
	b := newOrphanBroker(fc, sink, live, &mu)
	v := selectorView("selector")
	h := openBrokerEntry(t, b, context.Background(), v, Target{Scope: ScopeClient, ClientID: cidOrigin})
	b.Sweep() // sets orphanSince
	fc.Advance(OriginOrphanTTL)
	sink.reset()
	b.Sweep()
	ver := b.Pending()[0].Version

	updOp := lastOpOfType(t, sink, OpInteractionUpdated)
	updData := decodeData[struct {
		Interaction InteractionView `json:"interaction"`
		Mode        string          `json:"mode"`
	}](t, updOp.Data)
	gotUpd := []any{updOp.TargetClientID, updData.Mode, updData.Interaction.Scope, updData.Interaction.Version}
	if !reflect.DeepEqual(gotUpd, []any{"", "update", ScopeNameSession, ver}) {
		t.Fatalf("interaction.updated wire payload wrong: %v", gotUpd)
	}

	// Idempotent further sweeps do not re-emit or bump version.
	sink.reset()
	b.Sweep()
	b.Sweep()
	if len(sink.flatOps()) != 0 || b.Pending()[0].Version != ver {
		t.Fatal("promotion must be idempotent once ScopeSession")
	}

	// Promoted entry is now answerable by any session driver (gate 4 no longer restricts to origin).
	otherCID := testClientID(200)
	otherDriver := driverCaller(otherCID)
	st, err := b.RespondFor(otherDriver, Response{RequestID: h.RequestID(), Action: "select", Value: "a"})
	requireNoError(t, err)
	rp := resolvedPayload(t, sink)
	if st != StatusAnswered || rp.AnsweredBy != otherCID || rp.Value != "a" {
		t.Fatalf("promoted entry answer wrong: st=%v rp=%+v", st, rp)
	}
}

func checkOrphanLiveCheckOutsideLockAndDedup(t *testing.T) {
	fc := newFakeClock()
	cid1, cid2 := testClientID(101), testClientID(102)
	calls := map[string]int{}
	var b *InteractionBroker
	b = NewBroker(BrokerConfig{
		Clock: fc,
		HasLiveClient: func(cid string) bool {
			assertMutexNotHeld(t, &b.mu, "HasLiveClient while broker.mu held")
			calls[cid]++
			return true
		},
	})
	// Empty pending returns before evaluating HasLiveClient at all.
	b.Sweep()
	if len(calls) != 0 {
		t.Fatalf("empty pending must not call HasLiveClient: %v", calls)
	}
	// Two entries for cid1, one for cid2 -> distinct client IDs evaluated once each.
	_, err := b.Open(context.Background(), selectorView("selector"), Target{Scope: ScopeClient, ClientID: cid1})
	requireNoError(t, err)
	_, err = b.Open(context.Background(), selectorView("prompt"), Target{Scope: ScopeClient, ClientID: cid1})
	requireNoError(t, err)
	_, err = b.Open(context.Background(), selectorView("selector"), Target{Scope: ScopeClient, ClientID: cid2})
	requireNoError(t, err)
	_, err = b.Open(context.Background(), selectorView("selector"), Target{Scope: ScopeSession})
	requireNoError(t, err)

	calls = map[string]int{}
	b.Sweep()
	wantCalls := map[string]int{cid1: 1, cid2: 1}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("HasLiveClient calls = %v, want %v (dedup distinct client IDs)", calls, wantCalls)
	}

	// nil HasLiveClient: never promotes even after long absence, safe Sweep.
	fcNoHook := newFakeClock()
	bNoHook := NewBroker(BrokerConfig{Clock: fcNoHook, Outputs: &opSink{}})
	_, err = bNoHook.Open(context.Background(), selectorView("selector"), Target{Scope: ScopeClient, ClientID: cid1})
	requireNoError(t, err)
	fcNoHook.Advance(5 * OriginOrphanTTL)
	bNoHook.Sweep()
	assertEntryScopeIs(t, bNoHook, ScopeNameClient)
}
