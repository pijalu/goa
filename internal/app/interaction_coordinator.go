// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
)

// InteractionCoordinator presents session-scoped prompts to both the chat
// broker and (when a TUI render loop is live) the terminal overlay stack, or to
// the originating chat client only. Exactly one user answer is delivered; a
// losing surface is dismissed silently.
type InteractionCoordinator struct {
	app       *App
	broker    *chat.InteractionBroker
	projector *chat.Projector
	runner    chat.CommandLoopRunner
	clock     chat.Clock
	presenter *chatPresenter

	watchersMu sync.Mutex
	watchers   map[string]*promptWatcher
	localSeq   atomic.Uint64
}

func newInteractionCoordinator(app *App, broker *chat.InteractionBroker, projector *chat.Projector, runner chat.CommandLoopRunner, clock chat.Clock) *InteractionCoordinator {
	c := &InteractionCoordinator{
		app:       app,
		broker:    broker,
		projector: projector,
		runner:    runner,
		clock:     clock,
		watchers:  make(map[string]*promptWatcher),
	}
	c.presenter = newChatPresenter(app, runner, broker, clock)
	return c
}

type promptWatcher struct {
	ch   chan struct{}
	once sync.Once
}

func (w *promptWatcher) stop() {
	if w == nil {
		return
	}
	w.once.Do(func() { close(w.ch) })
}

func (c *InteractionCoordinator) registerWatcher(key string) *promptWatcher {
	w := &promptWatcher{ch: make(chan struct{})}
	c.watchersMu.Lock()
	if prev := c.watchers[key]; prev != nil {
		prev.stop()
	}
	c.watchers[key] = w
	c.watchersMu.Unlock()
	return w
}

func (c *InteractionCoordinator) unregisterWatcher(key string, w *promptWatcher) {
	c.watchersMu.Lock()
	if c.watchers[key] == w {
		delete(c.watchers, key)
	}
	c.watchersMu.Unlock()
}

func (c *InteractionCoordinator) nowMS() int64 {
	if c.clock != nil {
		return c.clock.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (c *InteractionCoordinator) engine() *tui.TUI {
	if c.app == nil || c.app.subs == nil {
		return nil
	}
	return c.app.subs.tuiEngine
}

func (c *InteractionCoordinator) stoppedCh() <-chan struct{} {
	if e := c.engine(); e != nil {
		return e.Stopped()
	}
	return nil
}

func (c *InteractionCoordinator) renderActive() bool {
	if c.app == nil {
		return false
	}
	return c.app.renderActiveFlag.Load()
}

func (c *InteractionCoordinator) onLoop(fn func()) {
	if c.runner != nil {
		c.runner.Apply(fn)
		return
	}
	deliverOnCommandLoop(c.app, fn)
}

// deliverResult invokes fn on commandLoop while it is live, or inline once the
// loop has stopped (engine.Apply would silently drop the closure after Stop).
func (c *InteractionCoordinator) deliverResult(fn func()) {
	select {
	case <-c.stoppedCh():
		fn()
		return
	default:
	}
	c.onLoop(fn)
}

func (c *InteractionCoordinator) syncLoop(fn func()) {
	if e := c.engine(); e != nil {
		e.ApplySync(fn)
		return
	}
	fn()
}

func (c *InteractionCoordinator) openBroker(ctx context.Context, view chat.InteractionView, target chat.Target, cb func(chat.Outcome)) (chat.Handle, error) {
	if c.broker == nil {
		return nil, chat.ErrInteractionNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return c.broker.Open(chat.WithOutcomeCallback(ctx, cb), view, target)
}

func (c *InteractionCoordinator) dismissBrokerSilent(reqID, reason string) {
	if c.broker != nil && reqID != "" {
		c.broker.ResolveSilently(reqID, reason)
	}
}

func (c *InteractionCoordinator) tui() Prompter { return newTUIPrompter(c.app) }

// coordinatedPrompter is the Prompter implementation installed on App when the
// chat backend is active (for both chat and blocks/cells default UIs).
type coordinatedPrompter struct {
	coord          *InteractionCoordinator
	originClientID string
}

func (c coordinatedPrompter) originOf(explicit string) string {
	if explicit != "" {
		return explicit
	}
	return c.originClientID
}

func (c coordinatedPrompter) useDual(explicitOrigin string) bool {
	return c.coord != nil && c.coord.broker != nil && c.originOf(explicitOrigin) == "" && c.coord.renderActive()
}

func (c coordinatedPrompter) brokerOnly() bool {
	return c.coord != nil && c.coord.broker != nil
}

func (c coordinatedPrompter) Select(opts SelectOptions, onSelected func(string, bool)) SelectorHandle {
	if c.coord == nil {
		return newTUIPrompter(c.app()).Select(opts, onSelected)
	}
	opts.OriginClientID = c.originOf(opts.OriginClientID)
	if c.useDual(opts.OriginClientID) {
		return c.coord.dualSelect(opts, onSelected)
	}
	if c.brokerOnly() {
		return c.coord.presenter.Select(context.Background(), opts, onSelected)
	}
	return c.coord.tui().Select(opts, onSelected)
}

func (c coordinatedPrompter) app() *App {
	if c.coord != nil {
		return c.coord.app
	}
	return nil
}

func (c coordinatedPrompter) Confirm(opts ConfirmOptions, onResult func(string)) {
	c.ConfirmContext(context.Background(), opts, onResult)
}

func (c coordinatedPrompter) ConfirmContext(ctx context.Context, opts ConfirmOptions, onResult func(string)) {
	if c.coord == nil {
		newTUIPrompter(c.app()).Confirm(opts, onResult)
		return
	}
	opts.OriginClientID = c.originOf(opts.OriginClientID)
	if c.useDual(opts.OriginClientID) {
		c.coord.dualConfirm(ctx, opts, onResult)
		return
	}
	if c.brokerOnly() {
		c.coord.presenter.Confirm(ctx, opts, onResult)
		return
	}
	c.coord.tui().Confirm(opts, onResult)
}

func (c coordinatedPrompter) ConfirmMulti(opts ConfirmMultiOptions, onDone func(tui.MultiConfirmResult)) {
	if c.coord == nil {
		newTUIPrompter(c.app()).ConfirmMulti(opts, onDone)
		return
	}
	opts.OriginClientID = c.originOf(opts.OriginClientID)
	if c.useDual(opts.OriginClientID) {
		c.coord.dualConfirmMulti(opts, onDone)
		return
	}
	if c.brokerOnly() {
		c.coord.presenter.ConfirmMulti(context.Background(), opts, onDone)
		return
	}
	c.coord.tui().ConfirmMulti(opts, onDone)
}

func (c coordinatedPrompter) Prompt(opts PromptOptions, onSubmit func(string, bool)) DismissHandle {
	if c.coord == nil {
		return newTUIPrompter(c.app()).Prompt(opts, onSubmit)
	}
	opts.OriginClientID = c.originOf(opts.OriginClientID)
	if c.useDual(opts.OriginClientID) {
		return c.coord.dualPrompt(opts, onSubmit)
	}
	if c.brokerOnly() {
		return c.coord.presenter.Prompt(context.Background(), opts, onSubmit)
	}
	return c.coord.tui().Prompt(opts, onSubmit)
}

func (c coordinatedPrompter) MainInput(opts MainInputOptions, onSubmit func(string), onCancel func()) DismissHandle {
	if c.coord == nil {
		return newTUIPrompter(c.app()).MainInput(opts, onSubmit, onCancel)
	}
	opts.OriginClientID = c.originOf(opts.OriginClientID)
	if c.useDual(opts.OriginClientID) {
		return c.coord.dualMainInput(opts, onSubmit, onCancel)
	}
	if c.brokerOnly() {
		return c.coord.presenter.MainInput(context.Background(), opts, onSubmit, onCancel)
	}
	return c.coord.tui().MainInput(opts, onSubmit, onCancel)
}

func (c coordinatedPrompter) Clarify(ctx context.Context, card *tui.ClarifyCard) (string, bool) {
	if c.coord == nil {
		return newTUIPrompter(c.app()).Clarify(ctx, card)
	}
	origin := c.originOf("")
	if origin != "" || c.coord.broker == nil || !c.coord.renderActive() {
		if c.coord.broker != nil {
			return c.coord.presenter.clarifyFor(ctx, card, origin)
		}
		return c.coord.tui().Clarify(ctx, card)
	}
	return c.coord.dualClarify(ctx, card)
}

func (c coordinatedPrompter) SetEditorText(text string) {
	c.setEditorText(c.originOf(""), text)
}

func (c coordinatedPrompter) setEditorText(origin, text string) {
	newTUIPrompter(c.app()).SetEditorText(text)
	if c.coord == nil || c.coord.projector == nil {
		return
	}
	proj := c.coord.projector
	proj.Emit([]chat.Op{{
		Op:             "composer.prefill",
		TargetClientID: origin,
		Data:           mustRawJSON(map[string]any{"text": text, "mode": "replace"}),
	}})
}

func confirmWithContext(ctx context.Context, p Prompter, opts ConfirmOptions, onResult func(string)) {
	if cp, ok := p.(interface {
		ConfirmContext(context.Context, ConfirmOptions, func(string))
	}); ok {
		cp.ConfirmContext(ctx, opts, onResult)
		return
	}
	p.Confirm(opts, onResult)
}

// --- Dual-surface state machines ---

type coordResult[T any] struct {
	decided atomic.Bool
	ch      chan T
}

func newCoordResult[T any]() *coordResult[T] {
	return &coordResult[T]{ch: make(chan T, 1)}
}

func (r *coordResult[T]) tryResolve(v T) bool {
	if !r.decided.CompareAndSwap(false, true) {
		return false
	}
	r.ch <- v
	return true
}

type selOutcome struct {
	value      string
	ok         bool
	fromBroker bool
}

func (c *InteractionCoordinator) openDualSelectorTUI(opts SelectOptions, res *coordResult[selOutcome], onSelected func(string, bool)) *tui.Selector {
	var tuiSel *tui.Selector
	c.syncLoop(func() {
		e := c.engine()
		if e == nil {
			return
		}
		if prev := e.ActiveSelector(); prev != nil && !opts.Sticky {
			prev.CloseSilently()
		}
		var s *tui.Selector
		s, _ = e.ShowSelectorWithHandle(opts.Title, opts.Items, opts.Current, opts.Keymap, opts.Sticky, func(value string, closes bool) {
			if !closes {
				invokeSelectorCallback(c.app, s, onSelected, value)
				return
			}
			res.tryResolve(selOutcome{value: value, ok: value != ""})
		})
		tuiSel = s
	})
	return tuiSel
}

func (c *InteractionCoordinator) dualSelectorBrokerCallback(res *coordResult[selOutcome], tuiSel *tui.Selector, onSelected func(string, bool)) func(chat.Outcome) {
	return func(oc chat.Outcome) {
		if oc.Open {
			c.onLoop(func() {
				if !res.decided.Load() {
					invokeSelectorCallback(c.app, tuiSel, onSelected, oc.Value)
				}
			})
			return
		}
		res.tryResolve(selOutcome{
			value:      oc.Value,
			ok:         oc.Status == chat.StatusAnswered && oc.Value != "",
			fromBroker: true,
		})
	}
}

func (c *InteractionCoordinator) dualSelect(opts SelectOptions, onSelected func(string, bool)) SelectorHandle {
	scopeKey := selectorScopeKey("dual-selector", chatTargetFor(""), opts.Sticky)
	w := c.registerWatcher(scopeKey)
	c.presenter.supersedeTracked(scopeKey)
	res := newCoordResult[selOutcome]()

	tuiSel := c.openDualSelectorTUI(opts, res, onSelected)
	view := buildSelectorInteractionView(opts, opts.Loading, c.nowMS())
	bh, err := c.openBroker(context.Background(), view, chatTargetFor(""), c.dualSelectorBrokerCallback(res, tuiSel, onSelected))
	bReqID := ""
	if bh != nil && err == nil {
		bReqID = bh.RequestID()
		c.presenter.trackActive(scopeKey, bReqID)
	}
	if tuiSel == nil && err != nil {
		res.tryResolve(selOutcome{ok: false})
	}
	handle := &dualSelectorHandle{coord: c, brokerID: bReqID, tuiSel: tuiSel, km: opts.Keymap, w: w}
	go c.awaitDualSelect(scopeKey, w, res, bReqID, tuiSel, onSelected)
	return handle
}

func (c *InteractionCoordinator) awaitDualSelect(key string, w *promptWatcher, res *coordResult[selOutcome], bReqID string, tuiSel *tui.Selector, onSelected func(string, bool)) {
	defer c.unregisterWatcher(key, w)
	closeTUILoser := func() {
		c.deliverResult(func() {
			if tuiSel != nil {
				tuiSel.CloseSilently()
			}
		})
	}
	deliverSel := func(r selOutcome) {
		c.deliverResult(func() {
			invokeSelectorCallback(c.app, nil, func(v string, _ bool) {
				safeSelectorCb(onSelected, r.value, r.ok)
			}, r.value)
		})
	}
	select {
	case r := <-res.ch:
		if !r.fromBroker {
			c.dismissBrokerSilent(bReqID, "resolved_elsewhere")
		} else {
			closeTUILoser()
		}
		deliverSel(r)
	case <-w.ch:
		c.dismissBrokerSilent(bReqID, "superseded")
		closeTUILoser()
	case <-c.stoppedCh():
		res.decided.Store(true)
		c.dismissBrokerSilent(bReqID, "cancelled")
		closeTUILoser()
		deliverSel(selOutcome{ok: false})
	}
}

type dualSelectorHandle struct {
	coord    *InteractionCoordinator
	brokerID string
	tuiSel   *tui.Selector
	km       tui.SelectorKeymap
	w        *promptWatcher
}

func (h *dualSelectorHandle) UpdateItems(items []tui.SelectorItem, mode string) {
	if h == nil {
		return
	}
	if h.tuiSel != nil {
		(&tuiSelectorHandle{app: h.coord.app, sel: h.tuiSel}).UpdateItems(items, mode)
	}
	if h.coord != nil && h.coord.broker != nil && h.brokerID != "" {
		km := h.km
		_ = h.coord.broker.UpdateWithMode(h.brokerID, mode, func(v *chat.InteractionView) {
			v.Options = optionItemsFromSelectorItems(items, km)
			v.Loading = false
		})
	}
}

func (h *dualSelectorHandle) CloseSilently() {
	if h == nil || h.coord == nil {
		return
	}
	if h.w != nil {
		h.w.stop()
	}
	h.coord.dismissBrokerSilent(h.brokerID, "superseded")
	if h.tuiSel != nil {
		h.coord.syncLoop(func() { h.tuiSel.CloseSilently() })
	}
}

func (h *dualSelectorHandle) RequestID() string {
	if h == nil {
		return ""
	}
	return h.brokerID
}
