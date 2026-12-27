// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"fmt"
	"sync/atomic"

	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/plugins"
	"github.com/pijalu/goa/tui"
)

func brokerDoneChan(bh chat.Handle) <-chan struct{} {
	if bh == nil {
		return nil
	}
	return bh.Done()
}

func brokerOutcomeOf(bh chat.Handle) chat.Outcome {
	if bh == nil {
		return chat.Outcome{Status: chat.StatusCancelled, Reason: "cancelled"}
	}
	return bh.Outcome()
}

func (c *InteractionCoordinator) nextLocalKey(prefix string) string {
	c.localSeq.Add(1)
	return fmt.Sprintf("%s-%d", prefix, c.localSeq.Load())
}

func hideOverlayIfVisible(h *tui.OverlayHandle) {
	if h == nil || h.Hide == nil {
		return
	}
	if h.IsVisible != nil && !h.IsVisible() {
		return
	}
	h.Hide()
}

// --- Confirm ---

func (c *InteractionCoordinator) dualConfirm(ctx context.Context, opts ConfirmOptions, onResult func(string)) {
	key := c.nextLocalKey("dual-confirm")
	w := c.registerWatcher(key)
	res := newCoordResult[string]()

	var (
		results <-chan string
		overlay *tui.OverlayHandle
		tuiSel  *tui.Selector
	)
	c.syncLoop(func() {
		e := c.engine()
		if e == nil {
			return
		}
		if opts.Items != nil {
			var s *tui.Selector
			s, _ = e.ShowSelectorWithHandle(opts.Title, opts.Items, opts.DefaultID, tui.SelectorKeymap{}, false, func(value string, _ bool) {
				res.tryResolve(value)
			})
			tuiSel = s
			return
		}
		results, overlay = e.ShowConfirm(opts.Title, opts.Body, opts.Options, opts.DefaultID, opts.AllowCancel)
	})

	view := buildConfirmInteractionView(opts, c.nowMS())
	bh, err := c.openBroker(ctx, view, chatTargetFor(""), func(oc chat.Outcome) {
		val := ""
		if oc.Status == chat.StatusAnswered {
			val = oc.Value
		}
		res.tryResolve(val)
	})
	bReqID := ""
	if bh != nil && err == nil {
		bReqID = bh.RequestID()
	}
	if tuiSel == nil && results == nil && err != nil {
		res.tryResolve("")
	}

	go c.awaitDualConfirm(key, w, res, results, bh, bReqID, tuiSel, overlay, onResult)
}

func confirmOutcomeValue(oc chat.Outcome) string {
	if oc.Status == chat.StatusAnswered {
		return oc.Value
	}
	return ""
}

func (c *InteractionCoordinator) awaitDualConfirm(key string, w *promptWatcher, res *coordResult[string], results <-chan string, bh chat.Handle, bReqID string, tuiSel *tui.Selector, overlay *tui.OverlayHandle, onResult func(string)) {
	defer c.unregisterWatcher(key, w)
	cleanupLoser := func(silentReason string) {
		c.dismissBrokerSilent(bReqID, silentReason)
		c.deliverResult(func() {
			if tuiSel != nil {
				tuiSel.CloseSilently()
			}
			hideOverlayIfVisible(overlay)
		})
	}
	bDone := brokerDoneChan(bh)
	var val string
	select {
	case val = <-res.ch:
	case v := <-results:
		res.tryResolve(v)
		val = <-res.ch
	case <-bDone:
		oc := brokerOutcomeOf(bh)
		if oc.Silent {
			res.decided.Store(true)
			cleanupLoser("cancelled")
			return
		}
		res.tryResolve(confirmOutcomeValue(oc))
		val = <-res.ch
	case <-w.ch:
		res.decided.Store(true)
		cleanupLoser("superseded")
		return
	case <-c.stoppedCh():
		res.decided.Store(true)
		cleanupLoser("cancelled")
		val = ""
	}
	cleanupLoser("resolved_elsewhere")
	c.deliverResult(func() {
		if onResult != nil {
			onResult(val)
		}
	})
}

// --- ConfirmMulti ---

func (c *InteractionCoordinator) dualConfirmMulti(opts ConfirmMultiOptions, onDone func(tui.MultiConfirmResult)) {
	key := c.nextLocalKey("dual-confirm-multi")
	w := c.registerWatcher(key)
	res := newCoordResult[tui.MultiConfirmResult]()
	cancelled := tui.MultiConfirmResult{Cancelled: true}

	var (
		results <-chan tui.MultiConfirmResult
		overlay *tui.OverlayHandle
	)
	c.syncLoop(func() {
		if e := c.engine(); e != nil {
			e.HideAllOverlaysSync()
			results, overlay = e.ShowConfirmMulti(opts.Title, opts.Body, opts.Options, opts.DefaultID, opts.AllowCancel)
		}
	})

	view := buildConfirmMultiInteractionView(opts)
	bh, err := c.openBroker(context.Background(), view, chatTargetFor(""), func(oc chat.Outcome) {
		out := cancelled
		if oc.Status == chat.StatusAnswered {
			out = tui.MultiConfirmResult{ActionID: oc.ActionID, Selected: append([]string(nil), oc.SelectedIDs...)}
		}
		res.tryResolve(out)
	})
	bReqID := ""
	if bh != nil && err == nil {
		bReqID = bh.RequestID()
	}
	if results == nil && err != nil {
		res.tryResolve(cancelled)
	}

	go c.awaitDualConfirmMulti(key, w, res, results, bh, bReqID, overlay, onDone)
}

func confirmMultiFromOutcome(oc chat.Outcome) tui.MultiConfirmResult {
	if oc.Status != chat.StatusAnswered {
		return tui.MultiConfirmResult{Cancelled: true}
	}
	return tui.MultiConfirmResult{ActionID: oc.ActionID, Selected: append([]string(nil), oc.SelectedIDs...)}
}

func (c *InteractionCoordinator) awaitDualConfirmMulti(key string, w *promptWatcher, res *coordResult[tui.MultiConfirmResult], results <-chan tui.MultiConfirmResult, bh chat.Handle, bReqID string, overlay *tui.OverlayHandle, onDone func(tui.MultiConfirmResult)) {
	defer c.unregisterWatcher(key, w)
	cleanup := func(reason string) {
		c.dismissBrokerSilent(bReqID, reason)
		c.deliverResult(func() { hideOverlayIfVisible(overlay) })
	}
	bDone := brokerDoneChan(bh)
	var out tui.MultiConfirmResult
	select {
	case out = <-res.ch:
	case r := <-results:
		res.tryResolve(r)
		out = <-res.ch
	case <-bDone:
		oc := brokerOutcomeOf(bh)
		if oc.Silent {
			res.decided.Store(true)
			cleanup("cancelled")
			return
		}
		res.tryResolve(confirmMultiFromOutcome(oc))
		out = <-res.ch
	case <-w.ch:
		res.decided.Store(true)
		cleanup("superseded")
		return
	case <-c.stoppedCh():
		res.decided.Store(true)
		out = tui.MultiConfirmResult{Cancelled: true}
	}
	cleanup("resolved_elsewhere")
	c.deliverResult(func() {
		if onDone != nil {
			onDone(out)
		}
	})
}

// --- Prompt ---

type promptOutcome struct {
	text string
	ok   bool
}

func (c *InteractionCoordinator) dualPrompt(opts PromptOptions, onSubmit func(string, bool)) DismissHandle {
	target := chatTargetFor("")
	scopeKey := chatTargetKey("prompt", target)
	w := c.registerWatcher(scopeKey)
	c.presenter.supersedeTracked(scopeKey)
	res := newCoordResult[promptOutcome]()

	tuiHandle := c.tui().Prompt(opts, func(text string, ok bool) {
		res.tryResolve(promptOutcome{text: text, ok: ok})
	})

	view := buildPromptInteractionView(opts)
	bh, err := c.openBroker(context.Background(), view, target, func(oc chat.Outcome) {
		res.tryResolve(promptOutcome{text: oc.Text, ok: oc.Status == chat.StatusAnswered})
	})
	bReqID := ""
	if bh != nil && err == nil {
		bReqID = bh.RequestID()
		c.presenter.trackActive(scopeKey, bReqID)
	}
	if tuiHandle == nil && err != nil {
		res.tryResolve(promptOutcome{ok: false})
	}

	cleanup := func(reason string) {
		c.dismissBrokerSilent(bReqID, reason)
		if tuiHandle != nil {
			tuiHandle.CloseSilently()
		}
	}
	dh := &dualDismissHandle{w: w, onClose: func() { cleanup("cancelled") }}
	go c.awaitDualPrompt(scopeKey, dh, res, bh, cleanup, onSubmit)
	return dh
}

func (c *InteractionCoordinator) awaitDualPrompt(key string, dh *dualDismissHandle, res *coordResult[promptOutcome], bh chat.Handle, cleanup func(string), onSubmit func(string, bool)) {
	defer c.unregisterWatcher(key, dh.w)
	bDone := brokerDoneChan(bh)
	var out promptOutcome
	select {
	case out = <-res.ch:
	case <-bDone:
		oc := brokerOutcomeOf(bh)
		if oc.Silent {
			res.decided.Store(true)
			cleanup("superseded")
			return
		}
		res.tryResolve(promptOutcome{text: oc.Text, ok: oc.Status == chat.StatusAnswered})
		out = <-res.ch
	case <-dh.w.ch:
		res.decided.Store(true)
		cleanup("superseded")
		return
	case <-c.stoppedCh():
		res.decided.Store(true)
		out = promptOutcome{ok: false}
	}
	cleanup("resolved_elsewhere")
	c.deliverResult(func() {
		if onSubmit != nil {
			onSubmit(out.text, out.ok)
		}
	})
}

type dualDismissHandle struct {
	w       *promptWatcher
	silent  atomic.Bool
	onClose func()
}

func (h *dualDismissHandle) CloseSilently() {
	if h == nil {
		return
	}
	h.silent.Store(true)
	if h.w != nil {
		h.w.stop()
	}
	if h.onClose != nil {
		h.onClose()
	}
}

// --- MainInput ---

type mainInputOutcome struct {
	answered bool
	text     string
}

func (c *InteractionCoordinator) dualMainInput(opts MainInputOptions, onSubmit func(string), onCancel func()) DismissHandle {
	target := chatTargetFor("")
	scopeKey := chatTargetKey("main_input", target)
	w := c.registerWatcher(scopeKey)
	c.presenter.supersedeTracked(scopeKey)
	res := newCoordResult[mainInputOutcome]()

	tuiHandle := c.tui().MainInput(opts,
		func(text string) { res.tryResolve(mainInputOutcome{answered: true, text: text}) },
		func() { res.tryResolve(mainInputOutcome{answered: false}) })

	view := buildMainInputInteractionView(opts)
	bh, err := c.openBroker(context.Background(), view, target, func(oc chat.Outcome) {
		res.tryResolve(mainInputOutcome{answered: oc.Status == chat.StatusAnswered, text: oc.Text})
	})
	bReqID := ""
	if bh != nil && err == nil {
		bReqID = bh.RequestID()
		c.presenter.trackActive(scopeKey, bReqID)
	}
	if tuiHandle == nil && err != nil {
		res.tryResolve(mainInputOutcome{answered: false})
	}

	cleanup := func(reason string) {
		c.dismissBrokerSilent(bReqID, reason)
		if tuiHandle != nil {
			tuiHandle.CloseSilently()
		}
	}
	dh := &dualDismissHandle{w: w, onClose: func() { cleanup("cancelled") }}
	go c.awaitDualMainInput(scopeKey, dh, res, bh, cleanup, onSubmit, onCancel)
	return dh
}

func mainInputOutcomeFromBroker(oc chat.Outcome) mainInputOutcome {
	return mainInputOutcome{answered: oc.Status == chat.StatusAnswered, text: oc.Text}
}

func (c *InteractionCoordinator) awaitDualMainInput(key string, dh *dualDismissHandle, res *coordResult[mainInputOutcome], bh chat.Handle, cleanup func(string), onSubmit func(string), onCancel func()) {
	defer c.unregisterWatcher(key, dh.w)
	bDone := brokerDoneChan(bh)
	deliverOut := func(out mainInputOutcome) {
		c.deliverMainInputOutcome(out, onSubmit, onCancel)
	}
	var out mainInputOutcome
	select {
	case out = <-res.ch:
	case <-bDone:
		oc := brokerOutcomeOf(bh)
		if oc.Silent {
			res.decided.Store(true)
			cleanup("superseded")
			if oc.Reason == "superseded" && !dh.silent.Load() {
				deliverOut(mainInputOutcome{answered: false})
			}
			return
		}
		res.tryResolve(mainInputOutcomeFromBroker(oc))
		out = <-res.ch
	case <-dh.w.ch:
		res.decided.Store(true)
		cleanup("superseded")
		if !dh.silent.Load() {
			// Replacement of an active MainInput cancels the prior one once.
			deliverOut(mainInputOutcome{answered: false})
		}
		return
	case <-c.stoppedCh():
		res.decided.Store(true)
		out = mainInputOutcome{answered: false}
	}
	cleanup("resolved_elsewhere")
	deliverOut(out)
}

func (c *InteractionCoordinator) deliverMainInputOutcome(out mainInputOutcome, onSubmit func(string), onCancel func()) {
	c.deliverResult(func() {
		if out.answered {
			if onSubmit != nil {
				onSubmit(out.text)
			}
			return
		}
		if onCancel != nil {
			onCancel()
		}
	})
}

// --- Clarify (blocking; must never run on commandLoop) ---

type clarifyTUIRefs struct {
	sel   *tui.Selector
	input DismissHandle
}

func (c *InteractionCoordinator) dualClarify(ctx context.Context, card *tui.ClarifyCard) (string, bool) {
	if card == nil {
		return "", false
	}
	if e := c.engine(); e != nil && e.OnCommandLoop() {
		return "", false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return "", false
	}
	key := c.nextLocalKey("dual-clarify")
	w := c.registerWatcher(key)
	defer c.unregisterWatcher(key, w)
	res := newCoordResult[clarifyResult]()
	refs := &clarifyTUIRefs{}

	c.openClarifyTUI(card, refs, func(r clarifyResult) { res.tryResolve(r) })

	view := clarifyViewFromCard(card)
	bh, err := c.openBroker(context.Background(), view, chatTargetFor(""), func(oc chat.Outcome) {
		res.tryResolve(clarifyResultFromBroker(oc))
	})
	bReqID := ""
	if bh != nil && err == nil {
		bReqID = bh.RequestID()
	}
	if refs.sel == nil && refs.input == nil && err != nil {
		return "", false
	}
	return c.awaitDualClarify(ctx, w, res, bh, refs, bReqID)
}

func (c *InteractionCoordinator) awaitDualClarify(ctx context.Context, w *promptWatcher, res *coordResult[clarifyResult], bh chat.Handle, refs *clarifyTUIRefs, bReqID string) (string, bool) {
	cleanup := func(reason string) {
		c.dismissBrokerSilent(bReqID, reason)
		c.cleanupClarifyTUI(refs)
	}
	abort := func(reason string) (string, bool) {
		res.decided.Store(true)
		cleanup(reason)
		return "", false
	}
	select {
	case out := <-res.ch:
		cleanup("resolved_elsewhere")
		return out.text, out.ok
	case <-brokerDoneChan(bh):
		out := clarifyResultFromBroker(brokerOutcomeOf(bh))
		res.decided.Store(true)
		cleanup("resolved_elsewhere")
		return out.text, out.ok
	case <-ctx.Done():
		return abort("cancelled")
	case <-w.ch:
		return abort("superseded")
	case <-c.stoppedCh():
		return abort("cancelled")
	}
}

func clarifyResultFromBroker(oc chat.Outcome) clarifyResult {
	if oc.Status != chat.StatusAnswered {
		return clarifyResult{ok: false}
	}
	if oc.Text != "" {
		return clarifyResult{text: oc.Text, ok: true}
	}
	return clarifyResult{text: oc.Value, ok: oc.Value != ""}
}

func (c *InteractionCoordinator) openClarifyTUI(card *tui.ClarifyCard, refs *clarifyTUIRefs, emit func(clarifyResult)) {
	c.syncLoop(func() {
		e := c.engine()
		if e == nil || c.app == nil || c.app.subs == nil {
			return
		}
		if c.app.subs.chat != nil {
			c.app.subs.chat.AddClarifyCard(card)
		}
		tp := newTUIPrompter(c.app)
		if len(card.Options()) > 0 {
			title, items := clarifySelectorTitleItems(card)
			openClarifyOptionSelector(e, tp, title, items, card, refs, emit)
			return
		}
		openClarifyFreeTextInput(c.app.subs, tp, card, refs, emit)
	})
}

func openClarifyFreeTextInput(subs *subsystems, tp Prompter, card *tui.ClarifyCard, refs *clarifyTUIRefs, emit func(clarifyResult)) {
	if inp := subs.getInput(); inp != nil {
		inp.SetText("")
	}
	refs.input = tp.MainInput(MainInputOptions{Prompt: clarifyInputPrompt(card)},
		func(text string) { emit(clarifyResult{text: text, ok: true}) },
		func() { emit(clarifyResult{ok: false}) })
}

func openClarifyOptionSelector(e *tui.TUI, tp Prompter, title string, items []tui.SelectorItem, card *tui.ClarifyCard, refs *clarifyTUIRefs, emit func(clarifyResult)) {
	s, ok := e.ShowSelectorWithHandle(title, items, "", tui.SelectorKeymap{}, false, func(value string, _ bool) {
		if value == clarifyCustomAnswer {
			refs.input = tp.MainInput(MainInputOptions{Prompt: clarifyInputPrompt(card)},
				func(text string) { emit(clarifyResult{text: text, ok: true}) },
				func() { emit(clarifyResult{ok: false}) })
			return
		}
		emit(clarifyResult{text: value, ok: value != ""})
	})
	if ok {
		refs.sel = s
	}
}

func (c *InteractionCoordinator) cleanupClarifyTUI(refs *clarifyTUIRefs) {
	c.syncLoop(func() {
		if refs.sel != nil {
			refs.sel.CloseSilently()
		}
		if refs.input != nil {
			refs.input.CloseSilently()
		}
	})
}

// --- Plugin confirm (FIFO drain; bridge owns timeout via job.Done) ---

func pluginConfirmInteractionView(job plugins.ConfirmJob) chat.InteractionView {
	return chat.InteractionView{
		RequestID:   fmt.Sprintf("plugin-confirm-%d", job.ID),
		Kind:        "confirm",
		Variant:     "plugin",
		PluginID:    job.Req.PluginID,
		Title:       job.Req.Title,
		Body:        job.Req.Body,
		BodyFormat:  "markdown",
		Options:     confirmOptionsToOptionItems(confirmOptionsFor(job.Req.Options)),
		Current:     job.Req.DefaultID,
		AllowCancel: job.Req.AllowCancel,
	}
}

func (c *InteractionCoordinator) presentPluginConfirm(engine *tui.TUI, job plugins.ConfirmJob) bool {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res := newCoordResult[string]()
	view := pluginConfirmInteractionView(job)
	bh, bErr := c.openBroker(ctx, view, chatTargetFor(""), func(oc chat.Outcome) {
		res.tryResolve(confirmOutcomeValue(oc))
	})

	var (
		results <-chan string
		overlay *tui.OverlayHandle
	)
	if c.renderActive() && engine != nil {
		c.syncLoop(func() {
			results, overlay = engine.ShowConfirm(
				job.Req.Title, job.Req.Body,
				confirmOptionsFor(job.Req.Options),
				job.Req.DefaultID, job.Req.AllowCancel,
			)
		})
	}
	if bErr != nil && results == nil {
		res.tryResolve("")
	}

	bReqID := ""
	if bh != nil {
		bReqID = bh.RequestID()
	}
	cleanupSurfaces := func() {
		c.dismissBrokerSilent(bReqID, "cancelled")
		c.onLoop(func() { hideOverlayIfVisible(overlay) })
	}

	stopped := c.stoppedCh()
	if engine != nil {
		stopped = engine.Stopped()
	}
	select {
	case id := <-res.ch:
		cleanupSurfaces()
		job.Resolve(confirmResponseFor(id))
		return true
	case id := <-results:
		res.decided.Store(true)
		c.dismissBrokerSilent(bReqID, "resolved_elsewhere")
		job.Resolve(confirmResponseFor(id))
		return true
	case <-job.Done():
		cleanupSurfaces()
		return true
	case <-stopped:
		cleanupSurfaces()
		job.Resolve(plugins.ConfirmResponse{Cancelled: true, Err: "shutdown"})
		return false
	}
}
