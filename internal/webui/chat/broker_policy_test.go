package chat

import (
	"context"
	"reflect"
	"testing"
)

// Independent reference model of spec §9.4 SelectorPolicy / tui.ResolveSelectorEmit
// semantics. Deliberately reimplemented from spec rules without calling
// selectorViewPolicy helpers so equivalence checks are non-tautological.
type refSelOption struct {
	Value         string
	CloseOnSelect bool
	NonDeletable  bool
	Disabled      bool
	Editable      bool
}

type refSelectorPolicy struct {
	view InteractionView
}

func refIsSentinel(v string) bool {
	switch v {
	case "__add__", "__custom__", "__add_first__", "__add_last__", "__done__":
		return true
	}
	return false
}

func refItemFromOption(o OptionItem) refSelOption {
	return refSelOption{
		Value:         o.Value,
		CloseOnSelect: o.CloseOnSelect,
		NonDeletable:  !o.CanDelete,
		Disabled:      o.Disabled,
		Editable:      o.CanEdit,
	}
}

func refItemsFromView(v InteractionView) []refSelOption {
	out := make([]refSelOption, len(v.Options))
	for i, o := range v.Options {
		out[i] = refItemFromOption(o)
	}
	return out
}

func refCanDeleteItem(it refSelOption) bool {
	return !it.NonDeletable && !refIsSentinel(it.Value)
}

func refClosesOnSelectorEmit(emit string, opt *refSelOption, sticky bool) bool {
	if emit == "" || !sticky || opt == nil {
		return true
	}
	return opt.CloseOnSelect
}

func refFoundNonDisabled(opt refSelOption) (refSelOption, bool) {
	if opt.Disabled {
		return refSelOption{}, false
	}
	return opt, true
}

func refFindNonDisabled(items []refSelOption, value string) (refSelOption, bool) {
	for _, it := range items {
		if it.Value == value {
			return refFoundNonDisabled(it)
		}
	}
	return refSelOption{}, false
}

func refFindAny(opts []OptionItem, value string) (OptionItem, bool) {
	for _, o := range opts {
		if o.Value == value {
			return o, true
		}
	}
	return OptionItem{}, false
}

func (p refSelectorPolicy) CanDeleteItem(opt OptionItem) bool {
	return refCanDeleteItem(refItemFromOption(opt))
}

func (p refSelectorPolicy) CanEditItem(opt OptionItem) bool {
	return opt.CanEdit
}

func (p refSelectorPolicy) CanAdd() bool     { return p.view.CanAdd }
func (p refSelectorPolicy) CanReorder() bool { return p.view.CanReorder }

func (p refSelectorPolicy) ClosesOn(emit string) bool {
	if o, ok := refFindAny(p.view.Options, emit); ok {
		it := refItemFromOption(o)
		return refClosesOnSelectorEmit(emit, &it, p.view.Sticky)
	}
	return refClosesOnSelectorEmit(emit, nil, p.view.Sticky)
}

func (p refSelectorPolicy) ResolveEmit(action, value string) (string, bool, bool) {
	switch action {
	case "select", "toggle":
		return refResolveSelectEmit(p.view, value)
	case "done":
		return refResolveDoneEmit(p.view, value)
	case "add":
		return refResolveAddEmit(p.view)
	case "delete":
		return refResolveDeleteEmit(p.view, value)
	case "edit":
		return refResolveEditEmit(p.view, value)
	case "move_up", "move_down":
		return refResolveMoveEmit(p.view, action, value)
	}
	return "", false, false
}

func refResolveSelectEmit(v InteractionView, value string) (string, bool, bool) {
	it, ok := refFindNonDisabled(refItemsFromView(v), value)
	if !ok {
		return "", false, false
	}
	return it.Value, refClosesOnSelectorEmit(it.Value, &it, v.Sticky), true
}

func refResolveDoneEmit(v InteractionView, value string) (string, bool, bool) {
	if value != "" && value != "__done__" {
		return "", false, false
	}
	it, ok := refFindNonDisabled(refItemsFromView(v), "__done__")
	if !ok {
		return "", false, false
	}
	return "__done__", refClosesOnSelectorEmit("__done__", &it, v.Sticky), true
}

func refResolveAddEmit(v InteractionView) (string, bool, bool) {
	// KeymapHasAdd = !keymap.ReorderMode = view.CanAdd on presenter-consistent views.
	if !v.CanAdd {
		return "", false, false
	}
	return "__add__", !v.Sticky, true
}

func refResolveDeleteEmit(v InteractionView, value string) (string, bool, bool) {
	it, ok := refFindNonDisabled(refItemsFromView(v), value)
	if !ok || !refCanDeleteItem(it) {
		return "", false, false
	}
	emit := "__delete__" + it.Value
	return emit, refClosesOnSelectorEmit(emit, &it, v.Sticky), true
}

func refResolveEditEmit(v InteractionView, value string) (string, bool, bool) {
	it, ok := refFindNonDisabled(refItemsFromView(v), value)
	if !ok || !it.Editable {
		return "", false, false
	}
	emit := "__edit__" + it.Value
	return emit, refClosesOnSelectorEmit(emit, &it, v.Sticky), true
}

func refResolveMoveEmit(v InteractionView, action, value string) (string, bool, bool) {
	if !v.CanReorder {
		return "", false, false
	}
	it, ok := refFindNonDisabled(refItemsFromView(v), value)
	if !ok || refIsSentinel(it.Value) {
		return "", false, false
	}
	prefix := "__moveup__"
	if action == "move_down" {
		prefix = "__movedown__"
	}
	emit := prefix + it.Value
	return emit, refClosesOnSelectorEmit(emit, &it, v.Sticky), true
}

func refPolicyFactory(entry *InteractionView) SelectorPolicy {
	return refSelectorPolicy{view: entry.DeepCopy()}
}

func TestSelectorPolicyDefaultVsFactory(t *testing.T) {
	t.Run("matrix-policy-equivalence", checkSelectorPolicyMatrixEquivalence)
	t.Run("anchor-known-emits-and-sentinels", checkSelectorPolicyAnchorExpectations)
	t.Run("broker-default-vs-factory-parity", checkBrokerDefaultVsFactoryParity)
	t.Run("factory-routing-and-nil-fallback", checkPolicyFactoryRoutingAndFallback)
	t.Run("selector-validation-codes-and-flags", checkSelectorPolicyValidationCodes)
}

func presenterPolicyOptions() []OptionItem {
	raw := []OptionItem{
		{Value: "alpha", Label: "Alpha"},
		{Value: "beta", Label: "Beta", CloseOnSelect: true},
		{Value: "gamma", Label: "Gamma", NonDeletable: true},
		{Value: "delta", Label: "Delta", Editable: true, CloseOnSelect: false},
		{Value: "disabled-opt", Label: "Dis", Disabled: true, CloseOnSelect: false, Editable: true},
		{Value: "__add__", Label: "Add", NonDeletable: true},
		{Value: "__custom__", Label: "Custom", NonDeletable: true},
		{Value: "__add_first__", Label: "AddFirst", NonDeletable: true},
		{Value: "__add_last__", Label: "AddLast", NonDeletable: true},
		{Value: "__done__", Label: "Done", NonDeletable: true, CloseOnSelect: true},
		{Value: "__delete__foo", Label: "LiteralDeletePrefix", NonDeletable: false},
	}
	// Presenter invariants (§9.4): CanDelete from CanDeleteItem, CanEdit from Editable.
	for i := range raw {
		raw[i].CanDelete = !raw[i].NonDeletable && !refIsSentinel(raw[i].Value)
		raw[i].CanEdit = raw[i].Editable && !raw[i].Disabled
	}
	return raw
}

func policyTestValues(opts []OptionItem) []string {
	vals := []string{"", "missing-val", "__delete__alpha", "__edit__alpha", "not-a-value"}
	for _, o := range opts {
		vals = append(vals, o.Value)
	}
	return vals
}

func checkSelectorPolicyMatrixEquivalence(t *testing.T) {
	opts := presenterPolicyOptions()
	vals := policyTestValues(opts)
	actions := []string{"select", "toggle", "done", "add", "delete", "edit", "move_up", "move_down", "cancel", "bogus", ""}
	for _, sticky := range []bool{false, true} {
		for _, reorder := range []bool{false, true} {
			v := InteractionView{Kind: "selector", Sticky: sticky, CanReorder: reorder, CanAdd: !reorder, Options: opts}
			assertPoliciesMatchAcrossInputs(t, v, opts, vals, actions)
		}
	}
	// Also check CanAdd/CanReorder/ClosesOn methods even with explicit non-keymap CanAdd combos.
	for _, canAdd := range []bool{false, true} {
		v := InteractionView{Kind: "selector", Sticky: true, CanReorder: false, CanAdd: canAdd, Options: opts}
		dp, rp := selectorViewPolicy{view: v}, refPolicyFactory(&v)
		assertPermissionMethodsMatch(t, v, opts, vals, dp, rp)
	}
}

func assertPoliciesMatchAcrossInputs(t *testing.T, v InteractionView, opts []OptionItem, vals, actions []string) {
	t.Helper()
	dp := selectorViewPolicy{view: v}
	rp := refPolicyFactory(&v)
	assertPermissionMethodsMatch(t, v, opts, vals, dp, rp)
	for _, action := range actions {
		for _, val := range vals {
			gotE, gotC, gotOK := dp.ResolveEmit(action, val)
			wantE, wantC, wantOK := rp.ResolveEmit(action, val)
			if gotE != wantE || gotC != wantC || gotOK != wantOK {
				t.Fatalf("sticky=%v reorder=%v CanAdd=%v ResolveEmit(%q,%q) = (%q,%v,%v), want (%q,%v,%v)",
					v.Sticky, v.CanReorder, v.CanAdd, action, val, gotE, gotC, gotOK, wantE, wantC, wantOK)
			}
		}
	}
}

func assertPermissionMethodsMatch(t *testing.T, v InteractionView, opts []OptionItem, vals []string, dp SelectorPolicy, rp SelectorPolicy) {
	t.Helper()
	if dp.CanAdd() != rp.CanAdd() || dp.CanReorder() != rp.CanReorder() {
		t.Fatalf("CanAdd/CanReorder mismatch: %v/%v vs %v/%v", dp.CanAdd(), dp.CanReorder(), rp.CanAdd(), rp.CanReorder())
	}
	for _, o := range opts {
		if dp.CanDeleteItem(o) != rp.CanDeleteItem(o) || dp.CanEditItem(o) != rp.CanEditItem(o) {
			t.Fatalf("CanDeleteItem/CanEditItem mismatch on %q", o.Value)
		}
	}
	for _, emit := range vals {
		if dp.ClosesOn(emit) != rp.ClosesOn(emit) {
			t.Fatalf("ClosesOn(%q) mismatch: %v vs %v (sticky=%v)", emit, dp.ClosesOn(emit), rp.ClosesOn(emit), v.Sticky)
		}
	}
}

func assertResolveTriple(t *testing.T, p SelectorPolicy, action, value, wantEmit string, wantCloses, wantOK bool) {
	t.Helper()
	e, c, ok := p.ResolveEmit(action, value)
	if e != wantEmit || c != wantCloses || ok != wantOK {
		t.Fatalf("ResolveEmit(%q,%q) = (%q,%v,%v), want (%q,%v,%v)", action, value, e, c, ok, wantEmit, wantCloses, wantOK)
	}
}

func checkSelectorPolicyAnchorExpectations(t *testing.T) {
	opts := presenterPolicyOptions()
	plain := selectorViewPolicy{view: InteractionView{Sticky: false, CanAdd: true, CanReorder: false, Options: opts}}
	assertResolveTriple(t, plain, "delete", "alpha", "__delete__alpha", true, true)
	assertResolveTriple(t, plain, "delete", "__delete__foo", "__delete____delete__foo", true, true)
	assertResolveTriple(t, plain, "delete", "__add__", "", false, false)
	assertResolveTriple(t, plain, "delete", "__custom__", "", false, false)
	assertResolveTriple(t, plain, "delete", "__add_first__", "", false, false)
	assertResolveTriple(t, plain, "delete", "__add_last__", "", false, false)
	assertResolveTriple(t, plain, "delete", "__done__", "", false, false)
	assertResolveTriple(t, plain, "delete", "__delete__alpha", "", false, false) // literal lookup: "__delete__alpha" is not an option
	assertResolveTriple(t, plain, "add", "__add__", "__add__", true, true)       // policy ignores value, uses CanAdd
	assertResolveTriple(t, plain, "done", "", "__done__", true, true)
	assertResolveTriple(t, plain, "done", "bogus", "", false, false)
	assertResolveTriple(t, plain, "edit", "delta", "__edit__delta", true, true)
	assertResolveTriple(t, plain, "edit", "disabled-opt", "", false, false) // Disabled rejected by findOption
	assertResolveTriple(t, plain, "move_up", "alpha", "", false, false)     // ReorderMode false

	reorder := selectorViewPolicy{view: InteractionView{Sticky: true, CanAdd: false, CanReorder: true, Options: opts}}
	assertResolveTriple(t, reorder, "add", "", "", false, false)
	assertResolveTriple(t, reorder, "move_up", "alpha", "__moveup__alpha", false, true)
	assertResolveTriple(t, reorder, "move_down", "alpha", "__movedown__alpha", false, true)
	assertResolveTriple(t, reorder, "move_up", "__done__", "", false, false) // sentinel not movable
	assertResolveTriple(t, reorder, "move_up", "__delete__foo", "__moveup____delete__foo", false, true)
	assertResolveTriple(t, reorder, "select", "alpha", "alpha", false, true)
	assertResolveTriple(t, reorder, "select", "beta", "beta", true, true) // CloseOnSelect=true closes even when sticky

	stickyDone := selectorViewPolicy{view: InteractionView{Sticky: true, CanAdd: true, Options: opts}}
	assertResolveTriple(t, stickyDone, "done", "__done__", "__done__", true, true) // __done__ has CloseOnSelect=true
	if !plain.ClosesOn("") || !reorder.ClosesOn("") {
		t.Fatal("ClosesOn(\"\") must always be true")
	}
	if !reorder.ClosesOn("unknown-highlight-value") {
		t.Fatal("ClosesOn on nil opt must be true")
	}
}

type brokerParityScenario struct {
	name  string
	view  InteractionView
	steps []Response
}

func selectorParityScenarios() []brokerParityScenario {
	baseOpts := presenterPolicyOptions()
	stickyView := InteractionView{
		Kind: "selector", Title: "Sticky", Sticky: true, AllowCancel: true, CanAdd: true, Options: baseOpts,
	}
	reorderView := stickyView
	reorderView.CanAdd = false
	reorderView.CanReorder = true
	return []brokerParityScenario{
		{
			name: "sticky-nonclosing-then-closing",
			view: stickyView,
			steps: []Response{
				{Action: "select", Value: "alpha"},
				{Action: "toggle", Value: "alpha"},
				{Action: "toggle", Value: "beta"},
				{Action: "add"},
				{Action: "delete", Value: "alpha"},
				{Action: "delete", Value: "__delete__foo"},
				{Action: "delete", Value: "__custom__"},
				{Action: "edit", Value: "delta"},
				{Action: "done"},
				{Action: "cancel"},
			},
		},
		{
			name: "reorder-mode-selector",
			view: reorderView,
			steps: []Response{
				{Action: "move_up", Value: "alpha"},
				{Action: "move_down", Value: "beta"},
				{Action: "move_up", Value: "__done__"},
				{Action: "move_up", Value: "disabled-opt"},
				{Action: "add"},
				{Action: "select", Value: "alpha"}, // closes because CloseOnSelect? alpha has false -> stays open
				{Action: "cancel"},
			},
		},
		{
			name: "plain-selector-closes-on-select-edit-add-delete",
			view: InteractionView{Kind: "selector", Sticky: false, AllowCancel: true, CanAdd: true, Options: baseOpts},
			steps: []Response{
				{Action: "toggle", Value: "alpha"},
				{Action: "delete", Value: "missing"},
			},
		},
	}
}

type brokerScenarioSnapshot struct {
	Status     ResponseStatus
	Code       string
	LastResult map[string]any
	Pending    []InteractionView
	DoneClosed bool
	Outcome    Outcome
}

func captureScenarioSnapshot(st ResponseStatus, err error, b *InteractionBroker, h Handle, rid string) brokerScenarioSnapshot {
	code := ""
	if err != nil {
		code = MapError(err).Code
	}
	return brokerScenarioSnapshot{
		Status:     st,
		Code:       code,
		LastResult: b.LastActionResult(rid),
		Pending:    b.Pending(),
		DoneClosed: isClosed(h.Done()),
		Outcome:    h.Outcome(),
	}
}

func runBrokerScenario(t *testing.T, factory SelectorPolicyFactory, sc brokerParityScenario) ([]brokerScenarioSnapshot, []Op) {
	t.Helper()
	sink := &opSink{}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), Outputs: sink, Runner: inlineRunner{}, PolicyFactory: factory})
	v := sc.view
	v.RequestID = "parity-rid-" + sc.name
	h := openBrokerEntry(t, b, context.Background(), v, Target{Scope: ScopeSession})
	out := make([]brokerScenarioSnapshot, 0, len(sc.steps))
	for _, step := range sc.steps {
		step.RequestID = h.RequestID()
		st, err := b.RespondFor(driverCaller(testClientID(77)), step)
		out = append(out, captureScenarioSnapshot(st, err, b, h, h.RequestID()))
	}
	return out, sink.flatOps()
}

func checkBrokerDefaultVsFactoryParity(t *testing.T) {
	for _, sc := range selectorParityScenarios() {
		gotSnaps, gotOps := runBrokerScenario(t, nil, sc)
		wantSnaps, wantOps := runBrokerScenario(t, refPolicyFactory, sc)
		if !reflect.DeepEqual(gotSnaps, wantSnaps) {
			t.Fatalf("scenario %q snapshots diverged between default and ref factory", sc.name)
		}
		if !reflect.DeepEqual(gotOps, wantOps) {
			t.Fatalf("scenario %q emitted ops diverged between default and ref factory", sc.name)
		}
		// Also prove plain-selector `select` and `delete` closing parity explicitly.
	}

	// Plain selector close-on-select / add / delete / edit closing sequences across fresh opens.
	plainActions := []Response{
		{Action: "select", Value: "alpha"},
		{Action: "add"},
		{Action: "delete", Value: "alpha"},
		{Action: "edit", Value: "delta"},
		{Action: "done"},
	}
	for _, act := range plainActions {
		sc := brokerParityScenario{
			name:  "plain-close",
			view:  InteractionView{Kind: "selector", Sticky: false, AllowCancel: true, CanAdd: true, Options: presenterPolicyOptions()},
			steps: []Response{act},
		}
		gotSnaps, gotOps := runBrokerScenario(t, nil, sc)
		wantSnaps, wantOps := runBrokerScenario(t, refPolicyFactory, sc)
		if !reflect.DeepEqual(gotSnaps, wantSnaps) || !reflect.DeepEqual(gotOps, wantOps) {
			t.Fatalf("plain closing action %q parity failed", act.Action)
		}
		if len(gotSnaps) != 1 || gotSnaps[0].Status != StatusAnswered {
			t.Fatalf("plain selector action %q expected closing StatusAnswered, got %+v", act.Action, gotSnaps)
		}
	}
}

type recordingPolicyFactory struct {
	calls      []InteractionView
	mutateArg  bool
	returnNil  bool
	customEmit string
	customOpen bool
}

func (f *recordingPolicyFactory) factory(entry *InteractionView) SelectorPolicy {
	f.calls = append(f.calls, entry.DeepCopy())
	if f.mutateArg {
		entry.Title = "MUTATED-IN-FACTORY"
		entry.Options[0].Value = "MUTATED-OPT-VALUE"
	}
	if f.returnNil {
		return nil
	}
	return spyCustomPolicy{emit: f.customEmit, open: f.customOpen}
}

type spyCustomPolicy struct {
	emit string
	open bool
}

func (p spyCustomPolicy) CanDeleteItem(opt OptionItem) bool { return true }
func (p spyCustomPolicy) CanEditItem(opt OptionItem) bool   { return true }
func (p spyCustomPolicy) CanAdd() bool                      { return true }
func (p spyCustomPolicy) CanReorder() bool                  { return true }
func (p spyCustomPolicy) ClosesOn(emit string) bool         { return !p.open }

func (p spyCustomPolicy) ResolveEmit(action, value string) (string, bool, bool) {
	if action != "select" {
		return "", false, false
	}
	return p.emit, !p.open, true
}

func checkPolicyFactoryRoutingAndFallback(t *testing.T) {
	t.Run("custom-policy-routing-and-update-rebind", checkCustomPolicyRoutingAndUpdateRebind)
	t.Run("nil-factory-return-falls-back-pristine", checkNilFactoryReturnFallsBackPristine)
}

func checkCustomPolicyRoutingAndUpdateRebind(t *testing.T) {
	rec := &recordingPolicyFactory{customEmit: "FIRST_CUSTOM_EMIT", customOpen: true}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), PolicyFactory: rec.factory})
	v := selectorView("selector")
	h := openBrokerEntry(t, b, context.Background(), v, Target{Scope: ScopeSession})
	if len(rec.calls) != 1 {
		t.Fatalf("PolicyFactory must be called once at Open, got %d", len(rec.calls))
	}

	// Custom ResolveEmit emit string + open=true yields non-closing outcome with custom emit.
	oc := respondSelectOutcome(t, b, h.RequestID(), "a")
	wantOC := Outcome{Status: StatusAnswered, Reason: "select", Value: "FIRST_CUSTOM_EMIT", Open: true}
	if !reflect.DeepEqual(oc, wantOC) || isClosed(h.Done()) {
		t.Fatalf("custom non-closing policy outcome = %+v, want %+v", oc, wantOC)
	}

	// Update re-resolves policy via PolicyFactory and sees updated view.
	rec.customEmit = "SECOND_CUSTOM_EMIT"
	rec.customOpen = false
	requireNoError(t, b.Update(h.RequestID(), func(iv *InteractionView) { iv.Title = "Rebound title" }))
	if len(rec.calls) != 2 || rec.calls[1].Title != "Rebound title" {
		t.Fatalf("Update must re-invoke PolicyFactory with updated view: calls=%d %+v", len(rec.calls), rec.calls)
	}
	cbCh := make(chan Outcome, 4)
	b.OnOutcome(h.RequestID(), func(oc Outcome) { cbCh <- oc })
	st, err := b.Respond(Response{RequestID: h.RequestID(), Action: "select", Value: "a"})
	requireNoError(t, err)
	closedOC := <-cbCh
	wantClosed := Outcome{Status: StatusAnswered, Reason: "answered", Value: "SECOND_CUSTOM_EMIT"}
	if st != StatusAnswered || !isClosed(h.Done()) || !reflect.DeepEqual(closedOC, wantClosed) {
		t.Fatalf("custom closing after Update rebind wrong: st=%v closed=%v oc=%+v", st, isClosed(h.Done()), closedOC)
	}
	if h.Outcome().Value != "SECOND_CUSTOM_EMIT" {
		t.Fatalf("Handle.Outcome after custom closing = %+v", h.Outcome())
	}
}

func respondSelectOutcome(t *testing.T, b *InteractionBroker, rid, val string) Outcome {
	t.Helper()
	cbCh := make(chan Outcome, 4)
	if !b.OnOutcome(rid, func(oc Outcome) { cbCh <- oc }) {
		t.Fatal("OnOutcome failed")
	}
	st, err := b.Respond(Response{RequestID: rid, Action: "select", Value: val})
	requireNoError(t, err)
	if st != StatusAnswered {
		t.Fatalf("Respond status = %v, want answered", st)
	}
	return <-cbCh
}

func checkNilFactoryReturnFallsBackPristine(t *testing.T) {
	rec := &recordingPolicyFactory{returnNil: true, mutateArg: true}
	b := NewBroker(BrokerConfig{Clock: newFakeClock(), PolicyFactory: rec.factory})
	h := openBrokerEntry(t, b, context.Background(), selectorView("selector"), Target{Scope: ScopeSession})
	pend := b.Pending()[0]
	if pend.Title != "Pick one" || pend.Options[0].Value != "a" {
		t.Fatalf("factory mutation leaked into broker view: %+v", pend)
	}
	// Fallback selectorViewPolicy must also see unmutated options and close on non-sticky select "a".
	st, err := b.Respond(Response{RequestID: h.RequestID(), Action: "select", Value: "a"})
	requireNoError(t, err)
	if st != StatusAnswered || h.Outcome().Value != "a" || !isClosed(h.Done()) {
		t.Fatalf("nil factory fallback must use pristine selectorViewPolicy: st=%v oc=%+v", st, h.Outcome())
	}
}

func checkSelectorPolicyValidationCodes(t *testing.T) {
	// edit missing option -> invalid_option (400); edit present non-editable -> edit_not_allowed (403).
	b := NewBroker(BrokerConfig{Clock: newFakeClock()})
	ev := selectorView("selector")
	he := openBrokerEntry(t, b, context.Background(), ev, Target{Scope: ScopeSession})
	_, err := b.Respond(Response{RequestID: he.RequestID(), Action: "edit", Value: "absent-opt"})
	assertActionCode(t, err, "invalid_option")
	if got := actionErrorHTTPStatus(t, err); got != 400 {
		t.Fatalf("edit absent option HTTPStatus = %d, want 400", got)
	}
	_, err = b.Respond(Response{RequestID: he.RequestID(), Action: "edit", Value: "a"})
	assertActionCode(t, err, "edit_not_allowed")
	if got := actionErrorHTTPStatus(t, err); got != 403 {
		t.Fatalf("edit non-editable option HTTPStatus = %d, want 403", got)
	}

	// delete missing option -> delete_not_allowed 403.
	_, err = b.Respond(Response{RequestID: he.RequestID(), Action: "delete", Value: "absent-opt"})
	assertActionCode(t, err, "delete_not_allowed")

	// Unknown action string -> invalid_action.
	_, err = b.Respond(Response{RequestID: he.RequestID(), Action: "bogus_action"})
	assertActionCode(t, err, "invalid_action")

	// submit_text not allowed on selector -> invalid_action.
	_, err = b.Respond(Response{RequestID: he.RequestID(), Action: "submit_text", Text: "hi"})
	assertActionCode(t, err, "invalid_action")

	// Cancel disallowed when AllowCancel=false (and pager/pty respect AllowCancel).
	hc := openBrokerEntry(t, b, context.Background(), InteractionView{Kind: "pager", AllowCancel: false}, Target{Scope: ScopeSession})
	_, err = b.Respond(Response{RequestID: hc.RequestID(), Action: "cancel"})
	assertActionCode(t, err, "cancel_not_allowed")

	// done when __done__ absent or disabled -> invalid_option; done value "" or "__done__" ok when present enabled.
	vd := selectorView("selector")
	hd := openBrokerEntry(t, b, context.Background(), vd, Target{Scope: ScopeSession})
	_, err = b.Respond(Response{RequestID: hd.RequestID(), Action: "done"})
	assertActionCode(t, err, "invalid_option")

	vDisabledDone := selectorView("selector")
	vDisabledDone.Options = append(vDisabledDone.Options, OptionItem{Value: "__done__", Disabled: true})
	hdd := openBrokerEntry(t, b, context.Background(), vDisabledDone, Target{Scope: ScopeSession})
	_, err = b.Respond(Response{RequestID: hdd.RequestID(), Action: "done"})
	assertActionCode(t, err, "invalid_option")

	vEnabledDone := selectorView("selector")
	vEnabledDone.Options = append(vEnabledDone.Options, OptionItem{Value: "__done__"})
	hde := openBrokerEntry(t, b, context.Background(), vEnabledDone, Target{Scope: ScopeSession})
	_, err = b.Respond(Response{RequestID: hde.RequestID(), Action: "done", Value: "__done__"})
	requireNoError(t, err)
	// Non-closing? non-sticky so closes=true -> entry removed; Next done on same rid yields already_resolved.
	_, err = b.Respond(Response{RequestID: hde.RequestID(), Action: "done", Value: "__done__"})
	assertActionCode(t, err, "already_resolved")
}
