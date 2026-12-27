// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"strings"
	"sync"

	"github.com/pijalu/goa/tui"
)

// SelectorHandle mutates or dismisses a live selector surface without
// firing the caller's selection callback.
type SelectorHandle interface {
	UpdateItems(items []tui.SelectorItem, mode string) // mode: "set" | "update"
	CloseSilently()
	RequestID() string
}

// DismissHandle silently dismisses an open prompt surface.
type DismissHandle interface {
	CloseSilently()
}

type noopHandle struct{}

func (noopHandle) UpdateItems([]tui.SelectorItem, string) {}
func (noopHandle) CloseSilently()                         {}
func (noopHandle) RequestID() string                      { return "" }

// SelectOptions describes a selector prompt on either TUI or chat surfaces.
type SelectOptions struct {
	Title          string
	Items          []tui.SelectorItem
	Current        string
	Keymap         tui.SelectorKeymap
	Sticky         bool
	AllowCancel    bool
	Loading        bool
	Variant        string
	OriginClientID string
	RequestID      string
	PluginID       string
}

// ConfirmOptions describes a confirm card (or selector-styled approval card).
type ConfirmOptions struct {
	Title          string
	Body           string
	BodyFormat     string
	Options        []tui.ConfirmOption
	Items          []tui.SelectorItem
	DefaultID      string
	AllowCancel    bool
	Variant        string
	OriginClientID string
	RequestID      string
	PluginID       string
	TimeoutMS      int64
}

// ConfirmMultiOptions describes a multi-toggle + action-button card.
type ConfirmMultiOptions struct {
	Title          string
	Body           string
	Options        []tui.ConfirmOption
	DefaultID      string
	AllowCancel    bool
	OriginClientID string
	RequestID      string
}

// PromptOptions describes a single/multiline text prompt.
type PromptOptions struct {
	Title          string
	Prompt         string
	Current        string
	Sensitive      bool
	Multiline      bool
	Required       bool
	AllowCancel    bool
	OriginClientID string
	RequestID      string
}

// MainInputOptions describes a composer-banner prompt on chat (or the main
// input line prompt on TUI).
type MainInputOptions struct {
	Prompt         string
	OriginClientID string
	RequestID      string
}

// Prompter is the host prompt seam used by interactive commands and tools.
// Every callback is delivered at most once (except non-closing sticky Select
// emits, which deliver once per user pick and finish with the closing emit).
type Prompter interface {
	Select(opts SelectOptions, onSelected func(string, bool)) SelectorHandle
	Confirm(opts ConfirmOptions, onResult func(string))
	ConfirmMulti(opts ConfirmMultiOptions, onDone func(tui.MultiConfirmResult))
	Prompt(opts PromptOptions, onSubmit func(string, bool)) DismissHandle
	MainInput(opts MainInputOptions, onSubmit func(string), onCancel func()) DismissHandle
	Clarify(ctx context.Context, card *tui.ClarifyCard) (string, bool)
	SetEditorText(text string)
}

// scopedPrompter binds an origin chat client ID onto every prompt opened by a
// single command invocation. Captured by closure, so it is race-free even when
// async command goroutines use the callbacks concurrently.
type scopedPrompter struct {
	inner          Prompter
	originClientID string
}

func (s scopedPrompter) bind(origin string) string {
	if s.originClientID != "" {
		return s.originClientID
	}
	return origin
}

func (s scopedPrompter) Select(opts SelectOptions, onSelected func(string, bool)) SelectorHandle {
	opts.OriginClientID = s.bind(opts.OriginClientID)
	return s.inner.Select(opts, onSelected)
}

func (s scopedPrompter) Confirm(opts ConfirmOptions, onResult func(string)) {
	opts.OriginClientID = s.bind(opts.OriginClientID)
	s.inner.Confirm(opts, onResult)
}

func (s scopedPrompter) ConfirmMulti(opts ConfirmMultiOptions, onDone func(tui.MultiConfirmResult)) {
	opts.OriginClientID = s.bind(opts.OriginClientID)
	s.inner.ConfirmMulti(opts, onDone)
}

func (s scopedPrompter) Prompt(opts PromptOptions, onSubmit func(string, bool)) DismissHandle {
	opts.OriginClientID = s.bind(opts.OriginClientID)
	return s.inner.Prompt(opts, onSubmit)
}

func (s scopedPrompter) MainInput(opts MainInputOptions, onSubmit func(string), onCancel func()) DismissHandle {
	opts.OriginClientID = s.bind(opts.OriginClientID)
	return s.inner.MainInput(opts, onSubmit, onCancel)
}

func (s scopedPrompter) Clarify(ctx context.Context, card *tui.ClarifyCard) (string, bool) {
	return s.inner.Clarify(ctx, card)
}

func (s scopedPrompter) SetEditorText(text string) { s.inner.SetEditorText(text) }

// --- TUI implementation ---

type tuiPrompter struct {
	app *App
}

func newTUIPrompter(app *App) tuiPrompter { return tuiPrompter{app: app} }

func (p tuiPrompter) engine() *tui.TUI {
	if p.app == nil || p.app.subs == nil {
		return nil
	}
	return p.app.subs.tuiEngine
}

func (p tuiPrompter) applyOnLoop(fn func()) {
	if e := p.engine(); e != nil {
		e.ApplySync(fn)
		return
	}
	fn()
}

func deliverOnCommandLoop(app *App, fn func()) {
	if app != nil && app.subs != nil && app.subs.tuiEngine != nil {
		app.apply(fn)
		return
	}
	fn()
}

type tuiSelectorHandle struct {
	app *App
	sel *tui.Selector
}

func (h *tuiSelectorHandle) UpdateItems(items []tui.SelectorItem, mode string) {
	if h == nil || h.sel == nil || h.app == nil {
		return
	}
	h.app.apply(func() {
		if h.sel.IsClosed() {
			return
		}
		if mode == "set" {
			h.sel.SetItems(items)
		} else {
			h.sel.UpdateItems(items)
		}
	})
}

func (h *tuiSelectorHandle) CloseSilently() {
	if h == nil || h.sel == nil || h.app == nil {
		return
	}
	h.app.apply(func() { h.sel.CloseSilently() })
}

func (h *tuiSelectorHandle) RequestID() string { return "" }

type tuiInputHandle struct {
	app *App
	req *inputRequest
}

func (h *tuiInputHandle) CloseSilently() {
	if h == nil || h.app == nil || h.req == nil {
		return
	}
	h.app.runOnLoopSync(func() {
		if h.app.pendingInput == h.req {
			h.app.clearMainInputRequestOnLoop()
		}
	})
}

func (p tuiPrompter) Select(opts SelectOptions, onSelected func(string, bool)) SelectorHandle {
	var (
		sel *tui.Selector
		ok  bool
	)
	p.applyOnLoop(func() {
		e := p.engine()
		if e == nil {
			return
		}
		sel, ok = e.ShowSelectorWithHandle(opts.Title, opts.Items, opts.Current, opts.Keymap, opts.Sticky, func(value string, _ bool) {
			invokeSelectorCallback(p.app, sel, onSelected, value)
		})
	})
	if !ok || sel == nil {
		deliverOnCommandLoop(p.app, func() { invokeSelectorCallback(p.app, nil, onSelected, "") })
		return noopHandle{}
	}
	return &tuiSelectorHandle{app: p.app, sel: sel}
}

func (p tuiPrompter) Confirm(opts ConfirmOptions, onResult func(string)) {
	var once sync.Once
	finish := func(val string) {
		once.Do(func() {
			if onResult != nil {
				onResult(val)
			}
		})
	}
	if opts.Items != nil {
		p.confirmSelectorOnLoop(opts, finish)
		return
	}
	var ch <-chan string
	p.applyOnLoop(func() {
		e := p.engine()
		if e == nil {
			return
		}
		ch, _ = e.ShowConfirm(opts.Title, opts.Body, opts.Options, opts.DefaultID, opts.AllowCancel)
	})
	if ch == nil {
		deliverOnCommandLoop(p.app, func() { finish("") })
		return
	}
	go func() {
		id, ok := <-ch
		if !ok {
			id = ""
		}
		deliverOnCommandLoop(p.app, func() { finish(id) })
	}()
}

func (p tuiPrompter) confirmSelectorOnLoop(opts ConfirmOptions, finish func(string)) {
	var (
		sel *tui.Selector
		ok  bool
	)
	p.applyOnLoop(func() {
		e := p.engine()
		if e == nil {
			return
		}
		sel, ok = e.ShowSelectorWithHandle(opts.Title, opts.Items, opts.DefaultID, tui.SelectorKeymap{}, false, func(value string, _ bool) {
			finish(value)
		})
	})
	_ = sel
	if !ok {
		deliverOnCommandLoop(p.app, func() { finish("") })
	}
}

func (p tuiPrompter) ConfirmMulti(opts ConfirmMultiOptions, onDone func(tui.MultiConfirmResult)) {
	var ch <-chan tui.MultiConfirmResult
	p.applyOnLoop(func() {
		e := p.engine()
		if e == nil {
			return
		}
		e.HideAllOverlaysSync()
		ch, _ = e.ShowConfirmMulti(opts.Title, opts.Body, opts.Options, opts.DefaultID, opts.AllowCancel)
	})
	if ch == nil {
		fallback := make(chan tui.MultiConfirmResult, 1)
		fallback <- tui.MultiConfirmResult{Cancelled: true}
		ch = fallback
	}
	go func() {
		res, ok := <-ch
		if !ok {
			res = tui.MultiConfirmResult{Cancelled: true}
		}
		deliverOnCommandLoop(p.app, func() {
			if onDone != nil {
				onDone(res)
			}
		})
	}()
}

func (p tuiPrompter) Prompt(opts PromptOptions, onSubmit func(string, bool)) DismissHandle {
	if p.engine() == nil || p.app == nil {
		deliverOnCommandLoop(p.app, func() {
			if onSubmit != nil {
				onSubmit("", false)
			}
		})
		return noopHandle{}
	}
	promptText := opts.Prompt
	if promptText == "" {
		promptText = opts.Title
	}
	var once sync.Once
	var req *inputRequest
	p.applyOnLoop(func() {
		subs := p.app.subs
		runShowInputPrompt(subs, p.app, promptText, opts.Current, func(text string, ok bool) {
			once.Do(func() {
				if onSubmit != nil {
					onSubmit(text, ok)
				}
			})
		})
		req = p.app.pendingInput
	})
	return &tuiInputHandle{app: p.app, req: req}
}

func (p tuiPrompter) MainInput(opts MainInputOptions, onSubmit func(string), onCancel func()) DismissHandle {
	if p.app == nil {
		return noopHandle{}
	}
	var (
		once sync.Once
		req  *inputRequest
	)
	p.app.requestMainInputWithCancel(opts.Prompt,
		func(text string) {
			once.Do(func() {
				if onSubmit != nil {
					onSubmit(text)
				}
			})
		},
		func() {
			once.Do(func() {
				if onCancel != nil {
					onCancel()
				}
			})
		})
	p.app.runOnLoopSync(func() { req = p.app.pendingInput })
	return &tuiInputHandle{app: p.app, req: req}
}

func (p tuiPrompter) Clarify(ctx context.Context, card *tui.ClarifyCard) (string, bool) {
	e := p.engine()
	if e == nil || p.app == nil || e.OnCommandLoop() || card == nil {
		return "", false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return "", false
	}
	resCh := make(chan clarifyResult, 1)
	var once sync.Once
	push := func(r clarifyResult) { once.Do(func() { resCh <- r }) }
	refs := &clarifyTUIRefs{}

	p.openClarifyOnLoop(card, refs, push)
	cleanup := func() { p.cleanupClarifyOnLoop(refs) }
	select {
	case r := <-resCh:
		cleanup()
		return r.text, r.ok
	case <-ctx.Done():
		cleanup()
		return "", false
	case <-e.Stopped():
		cleanup()
		return "", false
	}
}

func (p tuiPrompter) openClarifyInputOnLoop(card *tui.ClarifyCard, refs *clarifyTUIRefs, push func(clarifyResult)) {
	if inp := p.app.subs.getInput(); inp != nil {
		inp.SetText("")
	}
	refs.input = p.MainInput(MainInputOptions{Prompt: clarifyInputPrompt(card)},
		func(text string) { push(clarifyResult{text: text, ok: true}) },
		func() { push(clarifyResult{ok: false}) })
}

func (p tuiPrompter) openClarifyLoopBody(e *tui.TUI, card *tui.ClarifyCard, refs *clarifyTUIRefs, push func(clarifyResult)) {
	select {
	case <-e.Stopped():
		push(clarifyResult{ok: false})
		return
	default:
	}
	if p.app.subs.chat != nil {
		p.app.subs.chat.AddClarifyCard(card)
	}
	if len(card.Options()) == 0 {
		p.openClarifyInputOnLoop(card, refs, push)
		return
	}
	title, items := clarifySelectorTitleItems(card)
	s, ok := e.ShowSelectorWithHandle(title, items, "", tui.SelectorKeymap{}, false, func(value string, _ bool) {
		if value == clarifyCustomAnswer {
			p.openClarifyInputOnLoop(card, refs, push)
			return
		}
		push(clarifyResult{text: value, ok: value != ""})
	})
	if !ok || s == nil {
		push(clarifyResult{ok: false})
		return
	}
	refs.sel = s
}

// openClarifyOnLoop opens the TUI clarify surface on commandLoop into refs so
// cancellation can dismiss it without a helper goroutine per card. All reads
// and writes of refs happen on commandLoop.
func (p tuiPrompter) openClarifyOnLoop(card *tui.ClarifyCard, refs *clarifyTUIRefs, push func(clarifyResult)) {
	p.applyOnLoop(func() {
		if e := p.engine(); e != nil {
			p.openClarifyLoopBody(e, card, refs, push)
			return
		}
		push(clarifyResult{ok: false})
	})
}

func (p tuiPrompter) cleanupClarifyOnLoop(refs *clarifyTUIRefs) {
	p.applyOnLoop(func() {
		if refs.sel != nil {
			refs.sel.CloseSilently()
			refs.sel = nil
		}
		if refs.input != nil {
			refs.input.CloseSilently()
			refs.input = nil
		}
	})
}

func clarifySelectorTitleItems(card *tui.ClarifyCard) (string, []tui.SelectorItem) {
	title := card.Title()
	if label := card.ProgressLabel(); label != "" {
		title = strings.TrimSpace(title + " — " + label)
	}
	question := card.Question()
	if title == "" {
		title = question
	} else if question != "" && question != title {
		title += "\n" + question
	}
	options := card.Options()
	items := make([]tui.SelectorItem, 0, len(options)+1)
	for _, opt := range options {
		items = append(items, tui.SelectorItem{Value: opt, Label: opt, PreserveOrder: true})
	}
	if !card.Closed() {
		items = append(items, tui.SelectorItem{Value: clarifyCustomAnswer, Label: clarifyCustomLabel, PreserveOrder: true})
	}
	return title, items
}

func (p tuiPrompter) SetEditorText(text string) {
	p.applyOnLoop(func() {
		if p.app == nil || p.app.subs == nil {
			return
		}
		if inp := p.app.subs.getInput(); inp != nil {
			inp.SetText(text)
		}
	})
}
