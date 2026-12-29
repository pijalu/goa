// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
)

type mainInputCancelReg struct {
	finishCancelled func()
}

// chatPresenter maps Prompter intents onto broker interactions. Callbacks are
// always delivered through the broker's CommandLoopRunner (commandLoop in
// production), at most once per terminal outcome.
type chatPresenter struct {
	app        *App
	runner     chat.CommandLoopRunner
	broker     *chat.InteractionBroker
	clock      chat.Clock
	mu         sync.Mutex
	active     map[string]string
	mainCancel map[string]*mainInputCancelReg
}

func newChatPresenter(app *App, runner chat.CommandLoopRunner, broker *chat.InteractionBroker, clock chat.Clock) *chatPresenter {
	return &chatPresenter{
		app:        app,
		runner:     runner,
		broker:     broker,
		clock:      clock,
		active:     make(map[string]string),
		mainCancel: make(map[string]*mainInputCancelReg),
	}
}

func (p *chatPresenter) nowMS() int64 {
	if p.clock != nil {
		return p.clock.Now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (p *chatPresenter) deliver(fn func()) {
	if p.app != nil && p.app.subs != nil && p.app.subs.tuiEngine != nil {
		select {
		case <-p.app.subs.tuiEngine.Stopped():
			// Loop has exited: Apply would drop the closure, so run inline.
			fn()
			return
		default:
		}
	}
	if p.runner != nil {
		p.runner.Apply(fn)
		return
	}
	deliverOnCommandLoop(p.app, fn)
}

func chatTargetFor(originClientID string) chat.Target {
	if originClientID != "" {
		return chat.Target{Scope: chat.ScopeClient, ClientID: originClientID}
	}
	return chat.Target{Scope: chat.ScopeSession}
}

func chatTargetKey(prefix string, target chat.Target) string {
	return prefix + "|" + strconv.Itoa(int(target.Scope)) + "|" + target.ClientID
}

func (p *chatPresenter) supersedeTracked(key string) {
	p.mu.Lock()
	prev := p.active[key]
	p.mu.Unlock()
	if prev == "" || p.broker == nil {
		return
	}
	p.broker.SupersedeScope(prev)
}

func (p *chatPresenter) clearMainCancel(key string, reg *mainInputCancelReg) {
	p.mu.Lock()
	if p.mainCancel[key] == reg {
		delete(p.mainCancel, key)
	}
	p.mu.Unlock()
}

// supersedeMainInput replaces the tracked MainInput on scopeKey: emits
// interaction.resolved{reason:"superseded", restore_draft:true} via SupersedeScope
// (silent on the broker callback) and then runs the prior onCancel once on loop.
func (p *chatPresenter) supersedeMainInput(key string) {
	p.supersedeTracked(key)
	p.mu.Lock()
	reg := p.mainCancel[key]
	p.mu.Unlock()
	if reg != nil && reg.finishCancelled != nil {
		reg.finishCancelled()
	}
}

func (p *chatPresenter) trackActive(key, reqID string) {
	p.mu.Lock()
	if reqID != "" {
		p.active[key] = reqID
	}
	p.mu.Unlock()
}

func (p *chatPresenter) open(ctx context.Context, view chat.InteractionView, target chat.Target, cb func(chat.Outcome)) (chat.Handle, error) {
	if p.broker == nil {
		return nil, chat.ErrInteractionNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return p.broker.Open(chat.WithOutcomeCallback(ctx, cb), view, target)
}

type brokerSelectorHandle struct {
	b      *chat.InteractionBroker
	reqID  string
	km     tui.SelectorKeymap
	closed atomic.Bool
}

func (h *brokerSelectorHandle) UpdateItems(items []tui.SelectorItem, mode string) {
	if h == nil || h.b == nil || h.closed.Load() {
		return
	}
	km := h.km
	_ = h.b.UpdateWithMode(h.reqID, mode, func(v *chat.InteractionView) {
		v.Options = optionItemsFromSelectorItems(items, km)
		v.Loading = false
	})
}

func (h *brokerSelectorHandle) CloseSilently() {
	if h == nil || h.b == nil {
		return
	}
	h.closed.Store(true)
	h.b.ResolveSilently(h.reqID, "resolved_elsewhere")
}

func (h *brokerSelectorHandle) RequestID() string {
	if h == nil {
		return ""
	}
	return h.reqID
}

type brokerDismissHandle struct {
	b         *chat.InteractionBroker
	reqID     string
	onDismiss func()
}

func (h *brokerDismissHandle) CloseSilently() {
	if h == nil || h.b == nil {
		return
	}
	h.b.ResolveSilently(h.reqID, "cancelled")
	if h.onDismiss != nil {
		h.onDismiss()
	}
}

func selectorOptionItems(opts SelectOptions, loading bool) []chat.OptionItem {
	if loading {
		return []chat.OptionItem{{
			Value:        "__loading__",
			Label:        "Loading…",
			Description:  "please wait",
			Disabled:     true,
			NonDeletable: true,
		}}
	}
	return optionItemsFromSelectorItems(opts.Items, opts.Keymap)
}

func selectorScopeKey(prefix string, target chat.Target, sticky bool) string {
	if sticky {
		return chatTargetKey(prefix+"-sticky", target)
	}
	return chatTargetKey(prefix, target)
}

// selectorOutcomeHandler guards non-closing sticky emits vs terminal delivery.
type selectorOutcomeHandler struct {
	p        *chatPresenter
	onSelect func(string, bool)
	finished atomic.Bool
}

func (h *selectorOutcomeHandler) handle(oc chat.Outcome) {
	if oc.Open {
		if !h.finished.Load() {
			h.p.deliver(func() {
				if !h.finished.Load() {
					safeSelectorCb(h.onSelect, oc.Value, oc.Value != "")
				}
			})
		}
		return
	}
	if !h.finished.CompareAndSwap(false, true) {
		return
	}
	val := oc.Value
	ok := oc.Status == chat.StatusAnswered && val != ""
	h.p.deliver(func() { safeSelectorCb(h.onSelect, val, ok) })
}

func (h *selectorOutcomeHandler) failClosed() {
	if h.finished.CompareAndSwap(false, true) {
		h.p.deliver(func() { safeSelectorCb(h.onSelect, "", false) })
	}
}

func (p *chatPresenter) Select(ctx context.Context, opts SelectOptions, onSelected func(string, bool)) SelectorHandle {
	if p == nil || p.broker == nil {
		p.deliver(func() { safeSelectorCb(onSelected, "", false) })
		return noopHandle{}
	}
	target := chatTargetFor(opts.OriginClientID)
	scopeKey := selectorScopeKey("selector", target, opts.Sticky)
	p.supersedeTracked(scopeKey)

	view := buildSelectorInteractionView(opts, opts.Loading, p.nowMS())
	handler := &selectorOutcomeHandler{p: p, onSelect: onSelected}
	h, err := p.open(ctx, view, target, handler.handle)
	if err != nil {
		handler.failClosed()
		return noopHandle{}
	}
	p.trackActive(scopeKey, h.RequestID())
	return &brokerSelectorHandle{b: p.broker, reqID: h.RequestID(), km: opts.Keymap}
}

func safeSelectorCb(cb func(string, bool), value string, ok bool) {
	if cb != nil {
		cb(value, ok)
	}
}

func selectorConfirmOptionItems(opts ConfirmOptions) []chat.OptionItem {
	if opts.Items != nil {
		out := make([]chat.OptionItem, 0, len(opts.Items))
		for _, it := range opts.Items {
			out = append(out, chat.OptionItem{
				Value:         it.Value,
				Label:         ansi.Strip(it.Label),
				Description:   ansi.Strip(it.Description),
				PreserveOrder: true,
			})
		}
		return out
	}
	out := confirmOptionsToOptionItems(opts.Options)
	for i := range out {
		out[i].PreserveOrder = true
	}
	return out
}

func (p *chatPresenter) Confirm(ctx context.Context, opts ConfirmOptions, onResult func(string)) {
	var once sync.Once
	finish := func(oc chat.Outcome) {
		once.Do(func() {
			val := ""
			if oc.Status == chat.StatusAnswered {
				val = oc.Value
			}
			p.deliver(func() {
				if onResult != nil {
					onResult(val)
				}
			})
		})
	}
	if p == nil || p.broker == nil {
		finish(chat.Outcome{Status: chat.StatusCancelled})
		return
	}
	bodyFormat := opts.BodyFormat
	if bodyFormat == "" {
		bodyFormat = "markdown"
	}
	view := chat.InteractionView{
		RequestID:   opts.RequestID,
		Kind:        "confirm",
		Variant:     opts.Variant,
		Title:       ansi.Strip(opts.Title),
		Body:        ansi.Strip(opts.Body),
		BodyFormat:  bodyFormat,
		Options:     selectorConfirmOptionItems(opts),
		Current:     opts.DefaultID,
		AllowCancel: opts.AllowCancel,
		PluginID:    opts.PluginID,
	}
	if opts.TimeoutMS > 0 {
		view.DeadlineUnixMS = p.nowMS() + opts.TimeoutMS
	}
	if _, err := p.open(ctx, view, chatTargetFor(opts.OriginClientID), finish); err != nil {
		finish(chat.Outcome{Status: chat.StatusCancelled})
	}
}

func (p *chatPresenter) ConfirmMulti(ctx context.Context, opts ConfirmMultiOptions, onDone func(tui.MultiConfirmResult)) {
	var once sync.Once
	finish := func(oc chat.Outcome) {
		once.Do(func() {
			res := tui.MultiConfirmResult{Cancelled: true}
			if oc.Status == chat.StatusAnswered {
				res = tui.MultiConfirmResult{ActionID: oc.ActionID, Selected: append([]string(nil), oc.SelectedIDs...)}
			}
			p.deliver(func() {
				if onDone != nil {
					onDone(res)
				}
			})
		})
	}
	if p == nil || p.broker == nil {
		finish(chat.Outcome{Status: chat.StatusCancelled})
		return
	}
	toggles, actions := confirmOptionsToTogglesActions(opts.Options)
	if len(actions) == 0 {
		id := opts.DefaultID
		if id == "" {
			id = "confirm"
		}
		actions = []chat.OptionItem{{Value: id, Label: "Confirm", PreserveOrder: true}}
	}
	view := chat.InteractionView{
		RequestID:   opts.RequestID,
		Kind:        "confirm_multi",
		Title:       ansi.Strip(opts.Title),
		Body:        ansi.Strip(opts.Body),
		BodyFormat:  "markdown",
		Toggles:     toggles,
		Actions:     actions,
		AllowCancel: opts.AllowCancel,
	}
	if _, err := p.open(ctx, view, chatTargetFor(opts.OriginClientID), finish); err != nil {
		finish(chat.Outcome{Status: chat.StatusCancelled})
	}
}

func (p *chatPresenter) Prompt(ctx context.Context, opts PromptOptions, onSubmit func(string, bool)) DismissHandle {
	var once sync.Once
	finish := func(oc chat.Outcome) {
		once.Do(func() {
			text, ok := "", false
			if oc.Status == chat.StatusAnswered {
				text, ok = oc.Text, true
			}
			p.deliver(func() {
				if onSubmit != nil {
					onSubmit(text, ok)
				}
			})
		})
	}
	if p == nil || p.broker == nil {
		finish(chat.Outcome{Status: chat.StatusCancelled})
		return noopHandle{}
	}
	target := chatTargetFor(opts.OriginClientID)
	scopeKey := chatTargetKey("prompt", target)
	p.supersedeTracked(scopeKey)

	title := opts.Title
	if title == "" {
		title = opts.Prompt
	}
	view := chat.InteractionView{
		RequestID:   opts.RequestID,
		Kind:        "prompt",
		Title:       ansi.Strip(title),
		InitialText: opts.Current,
		Multiline:   opts.Multiline || strings.Contains(opts.Current, "\n"),
		Sensitive:   opts.Sensitive,
		Required:    opts.Required,
		AllowCancel: opts.AllowCancel,
	}
	h, err := p.open(ctx, view, target, finish)
	if err != nil {
		finish(chat.Outcome{Status: chat.StatusCancelled})
		return noopHandle{}
	}
	p.trackActive(scopeKey, h.RequestID())
	return &brokerDismissHandle{b: p.broker, reqID: h.RequestID()}
}

type mainInputCallbackState struct {
	p        *chatPresenter
	scopeKey string
	reg      *mainInputCancelReg
	onSubmit func(string)
	onCancel func()
	once     sync.Once
}

func (s *mainInputCallbackState) complete(oc chat.Outcome) {
	s.once.Do(func() {
		s.p.clearMainCancel(s.scopeKey, s.reg)
		s.p.deliverMainInputResult(oc.Status == chat.StatusAnswered, oc.Text, s.onSubmit, s.onCancel)
	})
}

func (s *mainInputCallbackState) dismiss() {
	s.once.Do(func() { s.p.clearMainCancel(s.scopeKey, s.reg) })
}

func (p *chatPresenter) deliverMainInputResult(answered bool, text string, onSubmit func(string), onCancel func()) {
	p.deliver(func() { deliverMainInputCallback(answered, text, onSubmit, onCancel) })
}

func deliverMainInputCallback(answered bool, text string, onSubmit func(string), onCancel func()) {
	if answered {
		if onSubmit != nil {
			onSubmit(text)
		}
		return
	}
	if onCancel != nil {
		onCancel()
	}
}

func (p *chatPresenter) MainInput(ctx context.Context, opts MainInputOptions, onSubmit func(string), onCancel func()) DismissHandle {
	if p == nil || p.broker == nil {
		if onCancel != nil {
			onCancel()
		}
		return noopHandle{}
	}
	target := chatTargetFor(opts.OriginClientID)
	scopeKey := chatTargetKey("main_input", target)
	reg := &mainInputCancelReg{}
	state := &mainInputCallbackState{
		p: p, scopeKey: scopeKey, reg: reg, onSubmit: onSubmit, onCancel: onCancel,
	}
	p.supersedeMainInput(scopeKey)
	reg.finishCancelled = func() {
		state.complete(chat.Outcome{Status: chat.StatusCancelled, Reason: "superseded", Silent: true})
	}

	view := buildMainInputInteractionView(opts)
	h, err := p.open(ctx, view, target, state.complete)
	if err != nil {
		state.complete(chat.Outcome{Status: chat.StatusCancelled})
		return noopHandle{}
	}
	p.trackActive(scopeKey, h.RequestID())
	p.mu.Lock()
	p.mainCancel[scopeKey] = reg
	p.mu.Unlock()
	return &brokerDismissHandle{b: p.broker, reqID: h.RequestID(), onDismiss: state.dismiss}
}

func clarifyViewFromCard(card *tui.ClarifyCard) chat.InteractionView {
	snap := card.Snapshot()
	question := snap.Question
	if question == "" {
		question = snap.Title
	}
	if question == "" {
		question = "Clarifications needed"
	}
	body := snap.Summary
	if body == "" && snap.Title != question {
		body = snap.Title
	}
	opts := make([]chat.OptionItem, 0, len(snap.Options))
	for _, opt := range snap.Options {
		opts = append(opts, chat.OptionItem{Value: opt, Label: ansi.Strip(opt), PreserveOrder: true})
	}
	return chat.InteractionView{
		Kind:          "clarify",
		Title:         ansi.Strip(question),
		Body:          ansi.Strip(body),
		BodyFormat:    "markdown",
		Options:       opts,
		AllowFreeText: !snap.Closed,
		Required:      snap.Closed,
		AllowCancel:   true,
		Sticky:        false,
		Step:          snap.Step,
		Total:         snap.Total,
	}
}

func (p *chatPresenter) Clarify(ctx context.Context, card *tui.ClarifyCard) (string, bool) {
	return p.clarifyFor(ctx, card, "")
}

func clarifyOutcomeResult(oc chat.Outcome) (string, bool) {
	if oc.Status != chat.StatusAnswered {
		return "", false
	}
	if oc.Text != "" {
		return oc.Text, true
	}
	if oc.Value == "" {
		return "", false
	}
	return oc.Value, true
}

func (p *chatPresenter) stoppedChannel() <-chan struct{} {
	if p.app != nil && p.app.subs != nil && p.app.subs.tuiEngine != nil {
		return p.app.subs.tuiEngine.Stopped()
	}
	return nil
}

func (p *chatPresenter) clarifyFor(ctx context.Context, card *tui.ClarifyCard, originClientID string) (string, bool) {
	if card == nil || p == nil || p.broker == nil {
		return "", false
	}
	if p.stoppedChannel() != nil {
		if e := p.app.subs.tuiEngine; e.OnCommandLoop() {
			return "", false
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return "", false
	}

	// No e.cb callback needed: Done() closes after Outcome() is recorded for
	// every terminal transition (answered, cancel, skip, silent, close).
	h, err := p.broker.Open(context.Background(), clarifyViewFromCard(card), chatTargetFor(originClientID))
	if err != nil {
		return "", false
	}
	select {
	case <-h.Done():
		return clarifyOutcomeResult(h.Outcome())
	case <-ctx.Done():
		p.broker.ResolveSilently(h.RequestID(), "cancelled")
		return "", false
	case <-p.stoppedChannel():
		p.broker.ResolveSilently(h.RequestID(), "cancelled")
		return "", false
	}
}

// --- Pure InteractionView builders (shared by chatPresenter and coordinator) ---

func buildSelectorInteractionView(opts SelectOptions, loading bool, nowMS int64) chat.InteractionView {
	return chat.InteractionView{
		RequestID:        opts.RequestID,
		Kind:             "selector",
		Variant:          opts.Variant,
		Title:            ansi.Strip(opts.Title),
		Options:          selectorOptionItems(opts, loading),
		Current:          opts.Current,
		Sticky:           opts.Sticky,
		AllowCancel:      opts.AllowCancel,
		CanAdd:           tui.KeymapHasAdd(opts.Keymap),
		CanReorder:       tui.KeymapIsReorder(opts.Keymap),
		Loading:          loading,
		PluginID:         opts.PluginID,
		ServerTimeUnixMS: nowMS,
	}
}

func buildConfirmInteractionView(opts ConfirmOptions, nowMS int64) chat.InteractionView {
	bodyFormat := opts.BodyFormat
	if bodyFormat == "" {
		bodyFormat = "markdown"
	}
	v := chat.InteractionView{
		RequestID:   opts.RequestID,
		Kind:        "confirm",
		Variant:     opts.Variant,
		Title:       ansi.Strip(opts.Title),
		Body:        ansi.Strip(opts.Body),
		BodyFormat:  bodyFormat,
		Options:     selectorConfirmOptionItems(opts),
		Current:     opts.DefaultID,
		AllowCancel: opts.AllowCancel,
		PluginID:    opts.PluginID,
	}
	if opts.TimeoutMS > 0 {
		v.DeadlineUnixMS = nowMS + opts.TimeoutMS
	}
	return v
}

func buildConfirmMultiInteractionView(opts ConfirmMultiOptions) chat.InteractionView {
	toggles, actions := confirmOptionsToTogglesActions(opts.Options)
	if len(actions) == 0 {
		id := opts.DefaultID
		if id == "" {
			id = "confirm"
		}
		actions = []chat.OptionItem{{Value: id, Label: "Confirm", PreserveOrder: true}}
	}
	return chat.InteractionView{
		RequestID:   opts.RequestID,
		Kind:        "confirm_multi",
		Title:       ansi.Strip(opts.Title),
		Body:        ansi.Strip(opts.Body),
		BodyFormat:  "markdown",
		Toggles:     toggles,
		Actions:     actions,
		AllowCancel: opts.AllowCancel,
	}
}

func buildPromptInteractionView(opts PromptOptions) chat.InteractionView {
	title := opts.Title
	if title == "" {
		title = opts.Prompt
	}
	return chat.InteractionView{
		RequestID:   opts.RequestID,
		Kind:        "prompt",
		Title:       ansi.Strip(title),
		InitialText: opts.Current,
		Multiline:   opts.Multiline || strings.Contains(opts.Current, "\n"),
		Sensitive:   opts.Sensitive,
		Required:    opts.Required,
		AllowCancel: opts.AllowCancel,
	}
}

func buildMainInputInteractionView(opts MainInputOptions) chat.InteractionView {
	return chat.InteractionView{
		RequestID:   opts.RequestID,
		Kind:        "composer_prompt",
		Title:       ansi.Strip(opts.Prompt),
		AllowCancel: true,
	}
}
