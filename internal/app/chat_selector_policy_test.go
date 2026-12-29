// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
	"github.com/stretchr/testify/require"
)

func equivalenceSelectorItems() []tui.SelectorItem {
	return []tui.SelectorItem{
		{Value: "alpha", Label: "Alpha"},
		{Value: "beta", Label: "Beta", CloseOnSelect: true},
		{Value: "gamma", Label: "Gamma", NonDeletable: true},
		{Value: "delta", Label: "Delta", Editable: true},
		{Value: "disabled-opt", Label: "Disabled", Disabled: true, Editable: true},
		{Value: "__add__", Label: "Add", NonDeletable: true},
		{Value: "__custom__", Label: "Custom", NonDeletable: true},
		{Value: "__add_first__", Label: "AddFirst", NonDeletable: true},
		{Value: "__add_last__", Label: "AddLast", NonDeletable: true},
		{Value: "__done__", Label: "Done", NonDeletable: true, CloseOnSelect: true},
		{Value: "__delete__foo", Label: "LiteralDelete"},
		{Value: "__moveup__alpha", Label: "LiteralMoveUp"},
		{Value: "dup", Label: "FirstDup", Disabled: true},
		{Value: "dup", Label: "SecondDup"},
	}
}

func canonicalSelectorView(sticky, reorder bool, items []tui.SelectorItem) chat.InteractionView {
	km := tui.SelectorKeymap{ReorderMode: reorder}
	return chat.InteractionView{
		Kind:        "selector",
		Title:       "Pick one",
		Sticky:      sticky,
		AllowCancel: true,
		CanAdd:      tui.KeymapHasAdd(km),
		CanReorder:  tui.KeymapIsReorder(km),
		Options:     optionItemsFromSelectorItems(items, km),
		Scope:       "session",
	}
}

type policyTriple struct {
	emit   string
	closes bool
	ok     bool
}

func policyViewMethods(p chat.SelectorPolicy, view chat.InteractionView, vals []string, actions []string) map[string]policyTriple {
	out := make(map[string]policyTriple)
	out["perm:CanAdd"] = policyTriple{ok: p.CanAdd()}
	out["perm:CanReorder"] = policyTriple{ok: p.CanReorder()}
	for _, o := range view.Options {
		out["cdel:"+o.Label] = policyTriple{ok: p.CanDeleteItem(o)}
		out["cedit:"+o.Label] = policyTriple{ok: p.CanEditItem(o)}
	}
	for _, v := range vals {
		out["closes:"+v] = policyTriple{closes: p.ClosesOn(v)}
	}
	for _, a := range actions {
		for _, v := range vals {
			e, c, ok := p.ResolveEmit(a, v)
			out[fmt.Sprintf("emit:%s:%s", a, v)] = policyTriple{emit: e, closes: c, ok: ok}
		}
	}
	return out
}

// referencePolicyMethods re-derives expected policy methods straight from the
// exported tui pure functions and spec rules on presenter-mapped OptionItems.
func referencePolicyItems(view chat.InteractionView) ([]tui.SelectorItem, map[string]policyTriple) {
	items := make([]tui.SelectorItem, 0, len(view.Options))
	out := make(map[string]policyTriple)
	out["perm:CanAdd"] = policyTriple{ok: view.CanAdd}
	out["perm:CanReorder"] = policyTriple{ok: view.CanReorder}
	for _, o := range view.Options {
		items = append(items, tui.SelectorItem{
			Value: o.Value, Label: o.Label, Disabled: o.Disabled,
			CloseOnSelect: o.CloseOnSelect, NonDeletable: !o.CanDelete,
			Editable: o.Editable, PreserveOrder: o.PreserveOrder,
		})
		out["cdel:"+o.Label] = policyTriple{ok: o.CanDelete}
		out["cedit:"+o.Label] = policyTriple{ok: o.CanEdit}
	}
	return items, out
}

func referencePolicyCloses(items []tui.SelectorItem, sticky bool, vals []string, out map[string]policyTriple) {
	for _, v := range vals {
		// ClosesOn searches any item (including disabled/sentinels) by value.
		var matched *tui.SelectorItem
		for i := range items {
			if items[i].Value == v {
				matched = &items[i]
				break
			}
		}
		out["closes:"+v] = policyTriple{closes: tui.ClosesOnSelectorEmit(v, matched, sticky)}
	}
}

func referenceEmitForAction(a, v string, view chat.InteractionView, items []tui.SelectorItem, km tui.SelectorKeymap) (string, bool, bool) {
	if a == "add" {
		if view.CanAdd {
			return "__add__", !view.Sticky, true
		}
		return "", false, false
	}
	return tui.ResolveSelectorEmit(a, v, items, km, view.Sticky)
}

func referencePolicyMethods(view chat.InteractionView, vals []string, actions []string) map[string]policyTriple {
	km := tui.SelectorKeymap{ReorderMode: view.CanReorder}
	items, out := referencePolicyItems(view)
	referencePolicyCloses(items, view.Sticky, vals, out)
	for _, a := range actions {
		for _, v := range vals {
			e, c, ok := referenceEmitForAction(a, v, view, items, km)
			out[fmt.Sprintf("emit:%s:%s", a, v)] = policyTriple{emit: e, closes: c, ok: ok}
		}
	}
	return out
}

type policyBrokerSnapshot struct {
	Status     chat.ResponseStatus
	ErrCode    string
	ErrStatus  int
	LastResult map[string]any
	Pending    []chat.InteractionView
	Closed     bool
	Outcome    chat.Outcome
	OutcomeCB  []chat.Outcome
}

func runSelectorBrokerScenario(t *testing.T, factory chat.SelectorPolicyFactory, view chat.InteractionView, steps []chat.Response, readOnly bool) ([]policyBrokerSnapshot, []chat.Op) {
	t.Helper()
	rec := &chatOpRecorder{}
	clk := newChatFixedClock()
	b := chat.NewBroker(chat.BrokerConfig{
		Clock: clk, Outputs: rec, Runner: chatSyncRunner{}, PolicyFactory: factory,
	})
	v := view
	v.RequestID = "equiv-req-fixed"
	h, err := b.Open(context.Background(), v, chat.Target{Scope: chat.ScopeSession})
	require.NoError(t, err, "broker Open")
	require.NotNil(t, h)

	var cbMu = make(chan struct{}, 1)
	cbMu <- struct{}{}
	var cbs []chat.Outcome
	b.OnOutcome(h.RequestID(), func(oc chat.Outcome) {
		<-cbMu
		cbs = append(cbs, oc)
		cbMu <- struct{}{}
	})

	caller := chat.BrokerCaller{ClientID: validChatTestCID(77), IsDriver: !readOnly, ReadOnly: readOnly}
	snaps := make([]policyBrokerSnapshot, 0, len(steps))
	for _, step := range steps {
		step.RequestID = h.RequestID()
		st, err := b.RespondFor(caller, step)
		code := ""
		codeStatus := 0
		if err != nil {
			ack := chat.MapError(err)
			code = ack.Code
			codeStatus = chat.HTTPStatusForCode(ack.Code)
		}
		<-cbMu
		cbCopy := append([]chat.Outcome(nil), cbs...)
		cbMu <- struct{}{}
		snaps = append(snaps, policyBrokerSnapshot{
			Status: st, ErrCode: code, ErrStatus: codeStatus,
			LastResult: b.LastActionResult(h.RequestID()),
			Pending:    b.Pending(),
			Closed:     isChanClosed(h.Done()),
			Outcome:    h.Outcome(),
			OutcomeCB:  cbCopy,
		})
		clk.Advance(25)
	}
	return snaps, rec.all()
}

func isChanClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func requirePolicyParity(t *testing.T, v chat.InteractionView, vals, actions []string, label string) {
	t.Helper()
	p := tuiSelectorPolicyFactory(&v)
	require.NotNil(t, p)
	got := policyViewMethods(p, v, vals, actions)
	want := referencePolicyMethods(v, vals, actions)
	for k, w := range want {
		require.Equal(t, w, got[k], "%s key=%s", label, k)
	}
}

func explicitPolicyOptions() []chat.OptionItem {
	return []chat.OptionItem{
		{Value: "alpha", Label: "Alpha", CanDelete: true},
		{Value: "disabled-opt", Label: "DisabledOpt", Disabled: true, Editable: true, CanEdit: true, CanDelete: true},
		{Value: "nd-with-candelete", Label: "NonDel", NonDeletable: true, CanDelete: false},
		{Value: "__done__", Label: "Done", NonDeletable: true, CanDelete: false, CloseOnSelect: true},
		{Value: "dup", Label: "DupFirstDisabled", Disabled: true, CanDelete: true},
		{Value: "dup", Label: "DupSecond", CanDelete: true, Editable: true, CanEdit: true},
	}
}

func assertPolicyHardAnchors(t *testing.T, explicitOpts []chat.OptionItem) {
	t.Helper()
	// Hard anchors that must hold regardless of helper conventions:
	vd := chat.InteractionView{Kind: "selector", Sticky: false, CanAdd: true, Options: explicitOpts}
	pd := newTUIPolicy(vd)
	for _, act := range []string{"select", "toggle", "edit", "delete"} {
		e, c, ok := pd.ResolveEmit(act, "disabled-opt")
		require.False(t, ok, "disabled option must never resolve %s: emit=%q closes=%v", act, e, c)
		require.Empty(t, e)
	}
	// Also nil-entry factory never returns nil.
	np := tuiSelectorPolicyFactory(nil)
	require.NotNil(t, np)
	_, _, ok := np.ResolveEmit("select", "anything")
	require.False(t, ok)
}

func testSelectorPolicyMethodParity(t *testing.T, baseItems []tui.SelectorItem, vals, actions []string) {
	t.Helper()
	for _, sticky := range []bool{false, true} {
		for _, reorder := range []bool{false, true} {
			view := canonicalSelectorView(sticky, reorder, baseItems)
			requirePolicyParity(t, view, vals, actions, fmt.Sprintf("sticky=%v reorder=%v", sticky, reorder))
		}
	}
	// Explicit OptionItem views (independent of presenter serializer) and
	// decoupled CanAdd/CanReorder combinations.
	explicitOpts := explicitPolicyOptions()
	for _, canAdd := range []bool{false, true} {
		for _, canMove := range []bool{false, true} {
			v := chat.InteractionView{Kind: "selector", Sticky: true, AllowCancel: true, CanAdd: canAdd, CanReorder: canMove, Options: explicitOpts}
			requirePolicyParity(t, v, vals, actions, fmt.Sprintf("explicit CanAdd=%v CanReorder=%v", canAdd, canMove))
		}
	}
	assertPolicyHardAnchors(t, explicitOpts)
}

func testSelectorDisabledOptionBroker(t *testing.T) {
	items := []tui.SelectorItem{{Value: "ok", Label: "OK"}, {Value: "no", Label: "No", Disabled: true, Editable: true}}
	opts := optionItemsFromSelectorItems(items, tui.SelectorKeymap{})
	require.Len(t, opts, 2)
	byVal := map[string]chat.OptionItem{}
	for _, o := range opts {
		byVal[o.Value] = o
	}
	require.True(t, byVal["no"].Disabled, "OptionItem.Disabled must be serialized from SelectorItem.Disabled")
	require.False(t, byVal["ok"].Disabled)

	view := chat.InteractionView{Kind: "selector", Title: "T", AllowCancel: true, CanAdd: true, Options: opts, Scope: "session"}
	for _, factory := range []chat.SelectorPolicyFactory{nil, tuiSelectorPolicyFactory} {
		rec := &chatOpRecorder{}
		b := chat.NewBroker(chat.BrokerConfig{Clock: newChatFixedClock(), Outputs: rec, Runner: chatSyncRunner{}, PolicyFactory: factory})
		h, err := b.Open(context.Background(), view, chat.Target{Scope: chat.ScopeSession})
		require.NoError(t, err)
		for _, act := range []string{"select", "toggle", "edit", "delete"} {
			st, err := b.RespondFor(chat.BrokerCaller{ClientID: validChatTestCID(1), IsDriver: true}, chat.Response{RequestID: h.RequestID(), Action: act, Value: "no"})
			require.Error(t, err, "broker must reject %s on disabled option (factoryNil=%v)", act, factory == nil)
			require.NotEqual(t, chat.StatusAnswered, st)
			require.False(t, isChanClosed(h.Done()))
		}
		b.Close("test done")
	}
}

type selectorParityScenario struct {
	name    string
	view    chat.InteractionView
	steps   []chat.Response
	readAll bool
}

func sequenceParityScenarios(baseItems []tui.SelectorItem, twelveActions []string) []selectorParityScenario {
	var scenarios []selectorParityScenario
	vals := []string{"alpha", "beta", "gamma", "delta", "disabled-opt", "__done__", "__custom__", "dup", "missing"}
	for _, sticky := range []bool{false, true} {
		for _, reorder := range []bool{false, true} {
			v := canonicalSelectorView(sticky, reorder, baseItems)
			// One scenario stepping through all 12 response actions in sequence.
			var seq []chat.Response
			for _, a := range twelveActions {
				for _, val := range vals {
					seq = append(seq, chat.Response{Action: a, Value: val, ExpectedVersion: 0})
				}
			}
			seq = append(seq, chat.Response{Action: "add", Value: "__add__"}, chat.Response{Action: "cancel"})
			scenarios = append(scenarios, selectorParityScenario{
				name:  fmt.Sprintf("seq-sticky-%v-reorder-%v", sticky, reorder),
				view:  v,
				steps: seq,
			})
		}
	}
	return scenarios
}

func isSelectorMoveAction(a string) bool {
	return a == "move_up" || a == "move_down"
}

func singleActionParityScenarios(baseItems []tui.SelectorItem, twelveActions []string) []selectorParityScenario {
	var scenarios []selectorParityScenario
	vals := []string{"alpha", "beta", "delta", "disabled-opt", "__done__", "__add__", "__delete__foo", "__moveup__alpha"}
	// Fresh-open single-action closes (so closing actions on non-sticky views are compared from open state).
	for _, sticky := range []bool{false, true} {
		for _, a := range twelveActions {
			for _, val := range vals {
				v := canonicalSelectorView(sticky, isSelectorMoveAction(a), baseItems)
				scenarios = append(scenarios, selectorParityScenario{
					name:  fmt.Sprintf("single-%v-%s-%s", sticky, a, val),
					view:  v,
					steps: []chat.Response{{Action: a, Value: val}, {Action: "select", Value: "alpha"}},
				})
			}
		}
	}
	return scenarios
}

func staticParityScenarios(baseItems []tui.SelectorItem) []selectorParityScenario {
	// Invalid actions, bad versions, read-only / non-driver rejections.
	return []selectorParityScenario{
		{name: "invalid-actions", view: canonicalSelectorView(true, true, baseItems), steps: []chat.Response{
			{Action: "bogus", Value: "alpha"},
			{Action: "select", Value: "missing"},
			{Action: "select", Value: "alpha", ExpectedVersion: 999},
			{Action: "done", Value: "wrong"},
			{Action: "delete", Value: "__done__"},
			{Action: "cancel"},
			{Action: "cancel"},
		}},
		{name: "read-only", view: canonicalSelectorView(false, false, baseItems), readAll: true, steps: []chat.Response{
			{Action: "select", Value: "alpha"}, {Action: "cancel"},
		}},
	}
}

func assertBrokerScenarioParity(t *testing.T, sc selectorParityScenario) {
	t.Helper()
	defSnaps, defOps := runSelectorBrokerScenario(t, nil, sc.view, sc.steps, sc.readAll)
	tuiSnaps, tuiOps := runSelectorBrokerScenario(t, tuiSelectorPolicyFactory, sc.view, sc.steps, sc.readAll)
	if !reflect.DeepEqual(defSnaps, tuiSnaps) {
		for i := range defSnaps {
			if !reflect.DeepEqual(defSnaps[i], tuiSnaps[i]) {
				t.Fatalf("scenario %s step %d snapshot diverged:\ndefault: %+v\ntui:     %+v", sc.name, i, defSnaps[i], tuiSnaps[i])
			}
		}
		t.Fatalf("scenario %s snapshots diverged", sc.name)
	}
	if !reflect.DeepEqual(defOps, tuiOps) {
		t.Fatalf("scenario %s emitted ops diverged (%d vs %d)", sc.name, len(defOps), len(tuiOps))
	}
}

func TestSelectorPolicyFactoryEquivalence(t *testing.T) {
	baseItems := equivalenceSelectorItems()
	vals := []string{"", "missing", "__done__", "__add__", "__custom__", "__delete__alpha", "__edit__delta", "alpha"}
	for _, it := range baseItems {
		vals = append(vals, it.Value)
	}
	actions := []string{"select", "toggle", "done", "add", "delete", "edit", "move_up", "move_down", "cancel", "bogus", ""}

	t.Run("policy-methods-match-tui-reference", func(t *testing.T) {
		testSelectorPolicyMethodParity(t, baseItems, vals, actions)
	})

	t.Run("broker-disabled-option-rejected-and-serializer-preserves-disabled", func(t *testing.T) {
		testSelectorDisabledOptionBroker(t)
	})

	t.Run("broker-twelve-actions-parity", func(t *testing.T) {
		twelveActions := []string{"select", "toggle", "done", "add", "delete", "edit", "move_up", "move_down", "cancel"}
		scenarios := sequenceParityScenarios(baseItems, twelveActions)
		scenarios = append(scenarios, singleActionParityScenarios(baseItems, twelveActions)...)
		scenarios = append(scenarios, staticParityScenarios(baseItems)...)
		for _, sc := range scenarios {
			t.Run(sc.name, func(t *testing.T) { assertBrokerScenarioParity(t, sc) })
		}
	})
}
