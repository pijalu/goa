// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

// ShowConfirm displays a plugin confirmation modal (goa.ui.confirm, plan §4).
// The result channel delivers the chosen option ID, or "" when the user
// dismissed the dialog (Esc / implicit Cancel row). The returned handle hides
// the card programmatically — the presenter uses it when the job ends
// out-of-band (bridge timeout / shutdown) so no ghost modal lingers. Per §9
// Q3 this takes input focus like ShowSelector — see ConfirmCard's doc
// comment for the decision record.
func (t *TUI) ShowConfirm(title, body string, options []ConfirmOption, defaultID string, allowCancel bool) (<-chan string, *OverlayHandle) {
	result := make(chan string, 1)
	card := NewConfirmCard(title, body, options, defaultID, allowCancel, func(id string, cancelled bool) {
		if cancelled {
			id = ""
		}
		select {
		case result <- id:
		default:
		}
	})
	handle := t.ShowOverlay(card, OverlayOptions{
		CaptureInput: true,
		Center:       true,
	})
	card.SetDone(func() { handle.Hide() })
	return result, handle
}

// MultiConfirmResult is the outcome of ShowConfirmMulti.
type MultiConfirmResult struct {
	// ActionID is the picked action row's ID ("accept", "reject", …); ""
	// when the user dismissed via Esc/Cancel.
	ActionID string
	// Selected holds the checked toggle-row IDs in display order at delivery
	// time. Empty for dismissals.
	Selected []string
	// Cancelled reports dismissal (Esc / implicit Cancel row).
	Cancelled bool
}

// ShowConfirmMulti displays the multi-select confirm modal (M6 §7 step 3,
// plugin hook review): Toggle rows render as checkboxes toggled with space or
// Enter; picking an action row delivers its ID plus the checked selection.
// Same focus/queueing contract as ShowConfirm (§9 Q3).
func (t *TUI) ShowConfirmMulti(title, body string, options []ConfirmOption, defaultID string, allowCancel bool) (<-chan MultiConfirmResult, *OverlayHandle) {
	result := make(chan MultiConfirmResult, 1)
	var card *ConfirmCard
	card = NewMultiConfirmCard(title, body, options, defaultID, allowCancel, func(id string, cancelled bool) {
		delivery := MultiConfirmResult{ActionID: id, Cancelled: cancelled}
		if !cancelled {
			delivery.Selected = card.SelectedIDs()
		}
		select {
		case result <- delivery:
		default:
		}
	})
	handle := t.ShowOverlay(card, OverlayOptions{
		CaptureInput: true,
		Center:       true,
	})
	card.SetDone(func() { handle.Hide() })
	return result, handle
}

func (t *TUI) ShowSelector(title string, items []SelectorItem, currentValue string) <-chan string {
	_, result := t.showSelector(title, items, currentValue)
	return result
}

// ShowSelectorKeyed is ShowSelector with per-instance hotkey bindings (see
// SelectorKeymap): /goal:manage uses it to repurpose '+'/'-' from add/delete
// to direct reordering. Pickers using ShowSelector keep the default bindings.
func (t *TUI) ShowSelectorKeyed(title string, items []SelectorItem, currentValue string, keys SelectorKeymap) <-chan string {
	sel, result := t.showSelector(title, items, currentValue)
	sel.SetKeymap(keys)
	return result
}

// ShowSelectorSticky is ShowSelector for toggle-style menus (B56): confirming
// a row keeps the picker open unless that row opts out via
// SelectorItem.CloseOnSelect (navigation / open-another-menu rows), and Escape
// always closes. The closed-over handler flips the value and refreshes the
// same overlay in place (Selector.UpdateItems), so the screen never rebuilds
// and the highlighted row never jumps.
func (t *TUI) ShowSelectorSticky(title string, items []SelectorItem, currentValue string) <-chan string {
	_, result := t.showSelectorSticky(title, items, currentValue)
	return result
}

func (t *TUI) showSelectorSticky(title string, items []SelectorItem, currentValue string) (*Selector, <-chan string) {
	sel, result := t.showSelector(title, items, currentValue)
	sel.SetSticky(true)
	return sel, result
}

// ShowSelectorLoading displays a selector pre-populated with a single
// "Loading…" placeholder item and returns both the live *Selector and the
// result channel. The caller fetches items asynchronously and pushes them via
// TUI.Apply(func() { sel.SetItems(realItems) }) when ready, giving the user
// immediate feedback instead of a frozen UI while a remote list (e.g. a
// provider's GET /models) is retrieved. On a tiny terminal it behaves like
// ShowSelector (inline cancel).
func (t *TUI) ShowSelectorLoading(title, loadingLabel string) (*Selector, <-chan string) {
	if loadingLabel == "" {
		loadingLabel = "Loading…"
	}
	placeholder := []SelectorItem{{Value: "", Label: loadingLabel, Description: "please wait"}}
	return t.showSelector(title, placeholder, "")
}

func (t *TUI) showSelector(title string, items []SelectorItem, currentValue string) (*Selector, <-chan string) {
	sel, result, _ := t.showSelectorOverlay(title, items, currentValue)
	return sel, result
}

// showSelectorOverlay shows the selector overlay and reports ok=false when
// the terminal is too small (termH < 4) and the selector was not overlaid.
func (t *TUI) showSelectorOverlay(title string, items []SelectorItem, currentValue string) (*Selector, <-chan string, bool) {
	result := make(chan string, 1)
	sel := NewSelector(title, items, currentValue, result)
	sel.SetTUI(t)
	_, termH := t.terminal.Size()
	if termH < 4 {
		// Terminal too small for overlay — render inline instead
		inlineResult := make(chan string, 1)
		go func() {
			inlineResult <- ""
		}()
		return sel, inlineResult, false
	}
	h := len(items) + 4
	if h > termH {
		h = termH
	}
	opts := OverlayOptions{
		CaptureInput: true,
		Height:       h,
	}
	handle := t.ShowOverlay(sel, opts)
	// activeSelector is maintained by addOverlayLocked/hideOverlay on the
	// commandLoop so programmatic hides and stacked selectors stay coherent.
	sel.SetDone(func() { handle.Hide() })
	return sel, result, true
}

// ShowSelectorWithHandle displays a selector with keymap, sticky mode, and a
// synchronous emit hook, returning the live selector and whether it was
// actually overlaid. When the terminal is too small (ok == false), no hook is
// attached and nil, false is returned so callers can delegate to another
// surface without risking an automatic cancel.
func (t *TUI) ShowSelectorWithHandle(title string, items []SelectorItem, current string, keys SelectorKeymap, sticky bool, onEmit func(value string, closes bool)) (*Selector, bool) {
	sel, _, ok := t.showSelectorOverlay(title, items, current)
	if !ok || sel == nil {
		return nil, false
	}
	sel.SetKeymap(keys)
	if sticky {
		sel.SetSticky(true)
	}
	sel.SetEmitHook(onEmit)
	return sel, true
}

// ActiveSelector returns the selector overlay currently on screen (nil when
// no selector is shown). A pure read for hosts and tests — safe from any
// goroutine (guarded by overlayMu).
func (t *TUI) ActiveSelector() *Selector {
	t.overlayMu.RLock()
	defer t.overlayMu.RUnlock()
	return t.activeSelector
}

// SelectorForChannel returns the live *Selector on the overlay stack whose
// result channel is ch, or nil when ch is not a TUI selector result channel.
// Safe from any goroutine (guarded by overlayMu).
func (t *TUI) SelectorForChannel(ch <-chan string) *Selector {
	t.overlayMu.RLock()
	defer t.overlayMu.RUnlock()
	for i := len(t.overlayStack) - 1; i >= 0; i-- {
		if s, ok := t.overlayStack[i].comp.(*Selector); ok && s.result == ch {
			return s
		}
	}
	return nil
}

// ShowInput displays a single-line input prompt as an overlay.
// The caller blocks on the returned channel until the user submits or cancels.
//
// Deprecated: this spawns a throwaway overlay Input that bypasses the main
// input zone. New code must capture text via the main input line
// (App.requestMainInput / core.Context.RequestMainInput) per the "Input
// discipline" guideline in docs/TUI.md. Retained for tests and any external
// callers; production code no longer invokes it.
func (t *TUI) ShowInput(prompt, current string) <-chan string {
	result := make(chan string, 1)
	in := NewInput()
	in.SetText(current)
	comp := &inputOverlay{prompt: prompt, input: in, result: result}
	in.SetOnSubmit(func(text string) {
		select {
		case result <- text:
		default:
		}
		if comp.done != nil {
			comp.done()
		}
	})
	opts := OverlayOptions{
		CaptureInput: true,
		Height:       3,
	}
	handle := t.ShowOverlay(comp, opts)
	comp.SetDone(func() {
		handle.Hide()
	})
	return result
}

// inputOverlay wraps an Input with a prompt label for use as an overlay.
type inputOverlay struct {
	prompt string
	input  *Input
	result chan string
	done   func()
}

func (o *inputOverlay) SetDone(fn func()) { o.done = fn }
func (o *inputOverlay) Render(width int) []string {
	var lines []string
	lines = append(lines, padToWidth(o.prompt, width))
	lines = append(lines, o.input.Render(width)...)
	return lines
}
func (o *inputOverlay) HandleInput(data string) {
	if matchesKey(data, KeyEscape) || matchesKey(data, KeyCtrlC) {
		if o.done != nil {
			o.done()
		}
		select {
		case o.result <- "":
		default:
		}
		return
	}
	o.input.HandleInput(data)
}
func (o *inputOverlay) SetFocused(f bool) { o.input.SetFocused(f) }
func (o *inputOverlay) Focused() bool     { return o.input.Focused() }
func (o *inputOverlay) Invalidate()       {}
