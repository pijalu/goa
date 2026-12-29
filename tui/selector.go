// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/internal/ansi"
)

// SelectorItem represents an option in a selection list.
// When AnimationFrames is set and this item is selected, the selector
// cycles through the frames on AnimationInterval to show a live preview.
type SelectorItem struct {
	Value       string
	Label       string
	Description string
	// CompactDescription is an optional shorter form used when Description
	// exceeds the row's description budget. Empty keeps legacy behavior.
	CompactDescription string
	Color              string        // optional: hex color for the label (empty = default)
	AnimationFrames    []string      // optional: animation frames (e.g., spinner preview)
	AnimationInterval  time.Duration // time between animation frames
	// PreserveOrder opts out of the default alphabetical Label sort: the
	// caller's item order is kept as-is. Use for chronologically ordered
	// lists (e.g. the /session picker) where sorting would destroy meaning.
	PreserveOrder bool
	// Editable opts the item into the 'e' edit hotkey: with an empty search
	// filter, pressing 'e' while this item is highlighted emits
	// "__edit__"+Value instead of starting a filter (used by /goal:manage to
	// edit a queued goal's description). On non-editable items 'e' keeps its
	// default filter behavior, so other pickers are unaffected.
	Editable bool
	// SearchLabel, when non-empty, replaces Label+Description as the text the
	// search filter matches against. Pickers whose Description carries
	// structural noise (e.g. the model picker's "provider=X model=Y")
	// set this to the user-meaningful terms (model name, provider name) so
	// typing "model" or "provider" does not match every row.
	SearchLabel string
	// CloseOnSelect opts the row OUT of staying in a sticky selector: pressing
	// Enter on it closes the picker like a plain selector's Enter (B56).
	// Toggle rows in sticky menus leave it false — their Enter only emits, the
	// handler flips the value and updates the items in place, so the screen
	// never rebuilds and the selection never jumps. Navigation rows (rows that
	// open a submenu) set it, and plain (non-sticky) selectors close on every
	// Enter regardless of this flag.
	CloseOnSelect bool
	// NonDeletable marks a row that must never emit a delete request via '-'
	// or the Delete key: both keys are consumed without emitting or closing
	// the selector, and the row does not count toward the "- delete" hint.
	// Use for action rows, sentinel rows, and built-in entries.
	NonDeletable bool
	// Disabled marks a non-interactive placeholder row (e.g. async loading
	// placeholder) that programmatic emits must never select. Default false
	// keeps existing keyboard behavior unchanged.
	Disabled bool
}

// SelectorKeymap configures what a Selector instance's hotkeys emit. The
// zero value keeps the default bindings shared by most pickers (/provider,
// /model, …): '+' emits "__add__", '-' emits "__delete__"+value, and the
// Delete key emits "__delete__"+value. Backspace never deletes — it only
// edits the search filter.
type SelectorKeymap struct {
	// ReorderMode repurposes '+'/'-' from add/delete to direct reordering
	// (used by /goal:manage): '+' emits "__moveup__"+value and '-' emits
	// "__movedown__"+value for the highlighted non-sentinel item; on sentinel
	// rows and empty lists the keys are consumed without emitting, so they
	// never pollute the search filter. The Delete key keeps the delete
	// emit, so deletion stays available (and confirmed by the caller) in
	// reorder mode.
	ReorderMode bool
	// DisableAdd suppresses the '+' add hotkey and '+ add' hint for selectors
	// that never handle "__add__" (e.g. config menu action/value pages). Zero
	// value keeps the default '+' -> "__add__" behavior. Explicit "__add__"
	// option rows remain selectable via normal row selection.
	DisableAdd bool
}

// Selector is a Component that shows a searchable list of options.
// When shown, the user can:
//   - Type to filter
//   - Up/Down to navigate
//   - Enter to select
//   - Escape to cancel
//   - Backspace/Delete (on a non-menu item) to trigger deletion; Backspace
//     only edits the search filter (it never deletes) and only the Delete key
//     deletes, so clearing a filter with Backspace can never emit a deletion
//   - 'e' (on an Editable item with an empty filter) to trigger editing
//
// The result is delivered through a channel.
//
// Concurrency: the commandLoop is the sole owner of Selector state.
// HandleInput, SetItems, Render and the animation-frame advance all run on
// the loop; the animation goroutine forwards each tick back to the loop via
// TUI.Apply. No mutex is required.
type Selector struct {
	Container

	title        string
	searchText   string
	items        []SelectorItem
	filtered     []SelectorItem
	selected     int
	currentValue string // the currently active option value (shown with ✓ marker)
	keymap       SelectorKeymap

	result chan string // delivers the selected value (empty on cancel)
	done   func()      // restores the editor

	tui *TUI // for requesting re-renders during animation

	// Animation state for the currently selected item
	animFrames    []string
	animInterval  time.Duration
	animIdx       int
	animTicker    *time.Ticker
	animStop      chan struct{}
	animItemValue string
	focused       atomic.Bool

	// sticky keeps the picker open when the user confirms a row that does
	// not opt out via SelectorItem.CloseOnSelect: the emit still delivers
	// the value, but done() (overlay hide + editor restore) is skipped so
	// toggle menus can refresh the flipped row in place (B56). Cancel
	// (Esc/CtrlC, emit "") always closes. Plain selectors (sticky=false)
	// close on every emit — unchanged behavior.
	sticky bool

	// closeCh is closed exactly once when the selector closes (selection that
	// closes the picker, cancel, or programmatic overlay hide). result is NEVER
	// closed: callers may share or inspect it after close.
	closeCh  chan struct{}
	closed   atomic.Bool
	doneOnce sync.Once
	// emitHook, when set by deliverSelectorEmits on commandLoop, receives emits
	// synchronously on commandLoop instead of relying on a channel pump.
	emitHook func(value string, closes bool)
}

// NewSelector creates a Selector. Items are sorted alphabetically by Label
// unless every item sets PreserveOrder, in which case the caller's order is
// kept (used for chronological lists such as the /session picker).
// currentValue is the currently active option (shown with a ✓ marker).
// Multiline titles are supported; each title paragraph wraps to the selector
// width instead of leaking raw line breaks into the row-oriented renderer.
// The result channel receives the selected value when the user confirms,
// or "" if cancelled.
func NewSelector(title string, items []SelectorItem, currentValue string, result chan string) *Selector {
	sorted := sortSelectorItems(items)

	s := &Selector{
		title:        title,
		items:        sorted,
		filtered:     sorted,
		selected:     findItemIndex(sorted, currentValue),
		currentValue: currentValue,
		result:       result,
		closeCh:      make(chan struct{}),
	}
	return s
}

// SortSelectorItems returns items in the exact display order used by
// Selector (sanitized text fields, original order when every item sets
// PreserveOrder, otherwise case-insensitive Label sort). Pure helper shared
// with non-TUI hosts so both surfaces order options identically.
func SortSelectorItems(items []SelectorItem) []SelectorItem {
	return sortSelectorItems(items)
}

// sortSelectorItems returns the items in display order: alphabetical by
// Label by default, or the caller's original order when every item opts out
// via PreserveOrder.
func sortSelectorItems(items []SelectorItem) []SelectorItem {
	out := make([]SelectorItem, len(items))
	copy(out, items)
	for i := range out {
		out[i].Label = sanitizeSelectorText(out[i].Label)
		out[i].Description = sanitizeSelectorText(out[i].Description)
		out[i].CompactDescription = sanitizeSelectorText(out[i].CompactDescription)
		out[i].SearchLabel = sanitizeSelectorText(out[i].SearchLabel)
	}
	if preserveSelectorOrder(out) {
		return out
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Label) < strings.ToLower(out[j].Label)
	})
	return out
}

// sanitizeSelectorText flattens dynamic item text onto one display line:
// newlines, carriage returns, and tabs become spaces. A raw \n inside a
// Label/Description would reach the row-oriented canvas and either split the
// popup into shifted rows with blank gaps or be silently cut at the first
// line feed by the width measurement — bugs.md: blank lines between command
// list entries. Values are semantic IDs and are left untouched.
func sanitizeSelectorText(s string) string {
	if !strings.ContainsAny(s, "\n\r\t") {
		return s // fast path: clean text
	}
	replacer := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ")
	return replacer.Replace(s)
}

// preserveSelectorOrder reports whether the caller's order should be kept:
// true only when the list is non-empty and every item sets PreserveOrder.
func preserveSelectorOrder(items []SelectorItem) bool {
	if len(items) == 0 {
		return false
	}
	for _, it := range items {
		if !it.PreserveOrder {
			return false
		}
	}
	return true
}

// SetDone sets the callback that restores the editor when selection ends.
func (s *Selector) SetDone(fn func()) { s.done = fn }

// SetKeymap sets the per-instance hotkey bindings (see SelectorKeymap). The
// default (never calling this) keeps '+' = add and '-' = delete.
func (s *Selector) SetKeymap(k SelectorKeymap) { s.keymap = k }

// SetTUI stores the TUI reference for triggering re-renders on animation.
func (s *Selector) SetTUI(t *TUI) { s.tui = t }

// SetItems replaces the options and resets filter, preserving the same
// ordering rules as NewSelector (alphabetical unless PreserveOrder is set).
func (s *Selector) SetItems(items []SelectorItem) {
	sorted := sortSelectorItems(items)
	s.items = sorted
	s.filtered = sorted
	s.selected = findItemIndex(sorted, s.currentValue)
}

// SelectedValue reports the value of the highlighted row ("" when the list
// is empty). A pure read for tests and hosts.
func (s *Selector) SelectedValue() string {
	if len(s.filtered) == 0 || s.selected < 0 || s.selected >= len(s.filtered) {
		return ""
	}
	return s.filtered[s.selected].Value
}

// Items returns a copy of the items in display order. A pure read for tests
// and hosts.
func (s *Selector) Items() []SelectorItem {
	out := make([]SelectorItem, len(s.items))
	copy(out, s.items)
	return out
}

// UpdateItems replaces the items in place, keeping the picker on the same
// row: the search text and filter are preserved, the highlight re-anchors to
// the Value of the row it was on (clamping when that row vanished from the
// filtered set), and the ✓ current-value marker is untouched. Unlike
// SetItems (the loading swap, which re-anchors to currentValue), toggle
// menus call this after flipping a value so the overlay is never rebuilt and
// the selection never jumps (B56).
func (s *Selector) UpdateItems(items []SelectorItem) {
	anchored := s.SelectedValue()
	sorted := sortSelectorItems(items)
	s.items = sorted
	s.applyFilter()
	if idx := indexOfItemValue(s.filtered, anchored); idx >= 0 {
		s.selected = idx
	} else if s.selected >= len(s.filtered) {
		s.selected = len(s.filtered) - 1
	}
	if s.selected < 0 {
		s.selected = 0
	}
	s.startAnimationForSelection()
}

// indexOfItemValue returns the index of the item with the given value, or
// -1 (findItemIndex cannot distinguish "first" from "not found").
func indexOfItemValue(items []SelectorItem, value string) int {
	if value == "" {
		return -1
	}
	for i, item := range items {
		if item.Value == value {
			return i
		}
	}
	return -1
}

func findItemIndex(items []SelectorItem, value string) int {
	for i, item := range items {
		if item.Value == value {
			return i
		}
	}
	return 0
}

// HandleInput processes navigation and selection keys. Runs on the
// commandLoop (sole owner); emit runs inline after the state mutation in the
// same step — there is no lock to release first.
func (s *Selector) HandleInput(data string) {
	if s.closed.Load() {
		return
	}
	emitVal := s.dispatchInput(data)
	if emitVal != nil {
		s.emit(*emitVal)
	}
}

// dispatchInput mutates selector state in response to a key and returns the
// value to emit (nil if none). Caller must hold s.mu.
func (s *Selector) dispatchInput(data string) *string {
	if v := s.handlePrintable(data); v != nil {
		return v
	}
	if v := s.handleBackspace(data); v != nil {
		return v
	}
	if v := s.handleDelete(data); v != nil {
		return v
	}
	if v := s.handleNav(data); v != nil {
		return v
	}
	if v := s.handleSelect(data); v != nil {
		return v
	}
	return s.handleCancel(data)
}

// handleDelete emits "__delete__"+value for the highlighted item when the
// user presses the Delete key. Backspace is intentionally NOT a delete
// trigger: it is exclusively the filter-editing key (see handleBackspace), so
// pressing Backspace to clear the search filter must never surface a deletion
// (previously Backspace with an empty filter emitted __delete__ — that made
// /model propose to delete the highlighted model, and closed the /config
// menu). Only KeyDelete and the '-' hotkey (handleHotkey) delete.
func (s *Selector) handleDelete(data string) *string {
	if !matchesKey(data, KeyDelete) {
		return nil
	}
	v, ok := s.deleteTargetValue()
	if !ok {
		return nil
	}
	emit := "__delete__" + v
	return &emit
}

// deleteTargetValue returns the highlighted item's Value when it may be
// deleted. NonDeletable rows and sentinel action rows are never delete targets,
// so the caller consumes the key without emitting or closing the picker.
func (s *Selector) deleteTargetValue() (string, bool) {
	if len(s.filtered) == 0 || s.selected < 0 || s.selected >= len(s.filtered) {
		return "", false
	}
	item := s.filtered[s.selected]
	if !CanDeleteItem(item, s.keymap) {
		return "", false
	}
	return item.Value, true
}

// isSelectorSentinel reports whether v is a selector action row rather than a
// deletable data item. The previous guard blocked deletion of any value with
// a "__" prefix; that also trapped legitimately persisted entries whose IDs
// began with "__delete__" (a leaked sentinel saved as a model ID, see
// Model delete), making them impossible to remove via '-'.
// Only exact sentinel action rows are non-deletable; a "__delete__"-prefixed
// value stays deletable so polluted entries can be removed.
func isSelectorSentinel(v string) bool {
	switch v {
	case "__add__", "__custom__":
		return true
	// /goal:manage action rows: the add-at-start/end rows and the Done row are
	// never deletable or movable — the reorder/delete keys are consumed on
	// them (the Done row previously emitted "__delete____done__", which
	// surfaced a bogus "queued goal not found" error).
	case "__add_first__", "__add_last__", "__done__":
		return true
	}
	return false
}

func (s *Selector) handlePrintable(data string) *string {
	if len(data) != 1 || data[0] < 32 || data[0] >= 127 {
		return nil
	}
	if s.searchText == "" {
		if emit, consumed := s.handleHotkey(data[0]); emit != nil || consumed {
			return emit
		}
	}
	s.searchText += data
	s.applyFilter()
	return nil
}

// handleHotkey processes the empty-filter hotkeys ('+', '-', 'e'). It returns
// the value to emit (nil when the hotkey does not apply) and whether the key
// is consumed (consumed keys never reach the search filter).
func (s *Selector) handleHotkey(key byte) (emit *string, consumed bool) {
	switch key {
	case '+':
		if s.keymap.ReorderMode {
			return s.moveHotkey("__moveup__"), true
		}
		if s.keymap.DisableAdd {
			return nil, true
		}
		v := "__add__"
		return &v, true
	case '-':
		if s.keymap.ReorderMode {
			return s.moveHotkey("__movedown__"), true
		}
		// '-' is always consumed: when deletion does not apply (sentinel
		// item or empty list) the key must not pollute the search filter.
		return s.deleteHotkey(), true
	case 'e':
		// 'e' is consumed ONLY by an editable row; otherwise it falls
		// through and starts a filter like any other letter.
		return s.editHotkey(), false
	}
	return nil, false
}

// moveHotkey implements the '+/-' hotkeys in ReorderMode (/goal:manage): emit
// prefix+value for the highlighted item, unless it is a sentinel action row
// or the list is empty.
func (s *Selector) moveHotkey(prefix string) *string {
	if len(s.filtered) == 0 || isSelectorSentinel(s.filtered[s.selected].Value) {
		return nil
	}
	v := prefix + s.filtered[s.selected].Value
	return &v
}

// deleteHotkey implements the '-' hotkey: emit "__delete__"+value for the
// highlighted item, unless it is a sentinel action row or the list is empty.
func (s *Selector) deleteHotkey() *string {
	v, ok := s.deleteTargetValue()
	if !ok {
		return nil
	}
	emit := "__delete__" + v
	return &emit
}

// editHotkey implements the 'e' hotkey: emit "__edit__"+value when the
// highlighted item opts in via SelectorItem.Editable.
func (s *Selector) editHotkey() *string {
	if len(s.filtered) == 0 || !s.filtered[s.selected].Editable {
		return nil
	}
	v := "__edit__" + s.filtered[s.selected].Value
	return &v
}

func (s *Selector) handleBackspace(data string) *string {
	if !matchesKey(data, KeyBackspace) || len(s.searchText) == 0 {
		return nil
	}
	s.searchText = s.searchText[:len(s.searchText)-1]
	s.applyFilter()
	return nil
}

func (s *Selector) handleNav(data string) *string {
	switch {
	case matchesKey(data, KeyDown) && len(s.filtered) > 0:
		prev := s.selected
		s.selected = (s.selected + 1) % len(s.filtered)
		if prev != s.selected {
			s.startAnimationForSelection()
		}
	case matchesKey(data, KeyUp) && len(s.filtered) > 0:
		prev := s.selected
		s.selected = (s.selected - 1 + len(s.filtered)) % len(s.filtered)
		if prev != s.selected {
			s.startAnimationForSelection()
		}
	default:
		return nil
	}
	return nil
}

// startAnimationForSelection checks the currently selected item and starts
// its animation if it has AnimationFrames.
func (s *Selector) startAnimationForSelection() {
	if len(s.filtered) == 0 {
		s.stopAnimation()
		return
	}
	item := s.filtered[s.selected]
	if len(item.AnimationFrames) > 0 {
		if item.Value == s.animItemValue {
			return // same item, keep going
		}
		s.stopAnimation()
		s.animFrames = item.AnimationFrames
		s.animInterval = item.AnimationInterval
		s.animIdx = 0
		s.animItemValue = item.Value
		if s.tui != nil && s.animInterval > 0 {
			s.animStop = make(chan struct{})
			s.animTicker = time.NewTicker(s.animInterval)
			go s.animateLoop(s.animStop, s.animTicker.C)
		}
	} else {
		s.stopAnimation()
	}
}

func (s *Selector) animateLoop(stop chan struct{}, tick <-chan time.Time) {
	for {
		select {
		case <-tick:
			if s.tui != nil {
				s.tui.Apply(s.advanceAnimFrame)
			}
		case <-stop:
			return
		}
	}
}

// advanceAnimFrame advances the animation frame for the currently selected
// item. Runs on the commandLoop (sole owner), so it takes no lock.
func (s *Selector) advanceAnimFrame() {
	if len(s.animFrames) > 0 {
		s.animIdx++
	}
}

func (s *Selector) stopAnimation() {
	if s.animTicker != nil {
		s.animTicker.Stop()
		s.animTicker = nil
	}
	if s.animStop != nil {
		close(s.animStop)
		s.animStop = nil
	}
	s.animFrames = nil
	s.animItemValue = ""
}

func (s *Selector) handleSelect(data string) *string {
	switch {
	case matchesKey(data, KeyEnter) && len(s.filtered) > 0:
		s.stopAnimation()
		v := s.filtered[s.selected].Value
		return &v
	case matchesKey(data, KeyTab) && len(s.filtered) > 0:
		s.stopAnimation()
		v := s.filtered[0].Value
		return &v
	}
	return nil
}

func (s *Selector) handleCancel(data string) *string {
	if matchesKey(data, KeyEscape) || matchesKey(data, KeyCtrlC) {
		s.stopAnimation()
		v := ""
		return &v
	}
	return nil
}

// selectorItemMatches reports whether the lowercase search term matches the
// item. When the item sets SearchLabel, only that text is searched (the
// Description is excluded); otherwise the filter matches Label or
// Description as before.
func selectorItemMatches(item SelectorItem, lowerTerm string) bool {
	if item.SearchLabel != "" {
		return strings.Contains(strings.ToLower(item.SearchLabel), lowerTerm)
	}
	return strings.Contains(strings.ToLower(item.Label), lowerTerm) ||
		strings.Contains(strings.ToLower(item.Description), lowerTerm)
}

func (s *Selector) applyFilter() {
	if s.searchText == "" {
		s.filtered = s.items
	} else {
		var f []SelectorItem
		lower := strings.ToLower(s.searchText)
		for _, item := range s.items {
			if selectorItemMatches(item, lower) {
				f = append(f, item)
			}
		}
		s.filtered = f
	}
	if s.selected >= len(s.filtered) {
		s.selected = len(s.filtered) - 1
	}
	if s.selected < 0 {
		s.selected = 0
	}
}

func (s *Selector) emit(value string) {
	if s.closed.Load() {
		return
	}
	closes := s.closesOn(value)
	if s.emitHook != nil {
		if closes {
			// Latch closed and detach the overlay BEFORE the callback runs so
			// it opens onto an empty overlay stack and burst keys never reach
			// this closing selector.
			s.closeWithDone()
		}
		s.emitHook(value, closes)
		return
	}
	if s.closeCh != nil {
		select {
		case <-s.closeCh:
			return
		default:
		}
	}
	select {
	case s.result <- value:
	default:
	}
	// Bare NewSelector widgets without a host done() hook (e.g. hotkey-driven
	// pickers driven directly via HandleInput in tests) emit command strings on
	// result and stay open until explicitly closed (markClosed/hideOverlay).
	// Overlay-hosted selectors always have done set via ShowSelector/SetDone.
	if closes && s.done != nil {
		s.closeWithDone()
	}
}

// SetEmitHook installs a synchronous commandLoop emit listener (host delivery).
func (s *Selector) SetEmitHook(fn func(value string, closes bool)) { s.emitHook = fn }

// Closed returns a channel closed once this selector can no longer emit.
func (s *Selector) Closed() <-chan struct{} { return s.closeCh }

// IsClosed reports whether this selector has closed (and ignores input/emit).
func (s *Selector) IsClosed() bool { return s.closed.Load() }

// markClosed latches the closed state once and reports whether this call won
// the transition. Never invokes done(), so it is safe from hideOverlay.
func (s *Selector) markClosed() bool {
	if !s.closed.CompareAndSwap(false, true) {
		return false
	}
	s.stopAnimation()
	if s.closeCh != nil {
		close(s.closeCh)
	}
	return true
}

// closeWithDone closes the selector and runs done() at most once, outside any
// non-reentrant lock so done() hiding the overlay cannot deadlock.
func (s *Selector) closeWithDone() {
	if s.markClosed() {
		s.doneOnce.Do(func() {
			if s.done != nil {
				s.done()
			}
		})
	}
}

// CloseSilently closes the selector and dismisses its overlay (via done)
// WITHOUT invoking emitHook and WITHOUT sending on or closing result. Used
// when another surface (or programmatic supersede) answered first: latching
// closed before running done guarantees every subsequent emit is a no-op.
func (s *Selector) CloseSilently() { s.closeWithDone() }

// currentFilteredItemPtr returns a copy of the currently highlighted
// filtered item, or nil when the selection index is out of range.
func (s *Selector) currentFilteredItemPtr() *SelectorItem {
	if len(s.filtered) == 0 || s.selected < 0 || s.selected >= len(s.filtered) {
		return nil
	}
	item := s.filtered[s.selected]
	return &item
}

// closesOn reports whether this emit should close the picker: always on
// cancel (""), always in plain selectors, and in sticky selectors only for
// rows that opt out via CloseOnSelect.
func (s *Selector) closesOn(value string) bool {
	return ClosesOnSelectorEmit(value, s.currentFilteredItemPtr(), s.sticky)
}

// ClosesOnSelectorEmit is the pure predicate behind Selector.closesOn:
// true on cancel (""), in non-sticky pickers, or when opt is nil; otherwise
// opt.CloseOnSelect.
func ClosesOnSelectorEmit(emit string, opt *SelectorItem, sticky bool) bool {
	if emit == "" || !sticky || opt == nil {
		return true
	}
	return opt.CloseOnSelect
}

// KeymapHasAdd reports whether '+' is bound to add rather than reorder.
func KeymapHasAdd(km SelectorKeymap) bool { return !km.ReorderMode && !km.DisableAdd }

// KeymapIsReorder reports whether the keymap is in reorder mode.
func KeymapIsReorder(km SelectorKeymap) bool { return km.ReorderMode }

// CanDeleteItem reports whether item may emit a delete request: not marked
// NonDeletable and not one of the exact sentinel action rows. ReorderMode
// deliberately does not disable deletion (Delete still deletes there).
func CanDeleteItem(item SelectorItem, km SelectorKeymap) bool {
	return !item.NonDeletable && !isSelectorSentinel(item.Value)
}

// findSelectorItem returns a value copy of the first item whose Value equals
// value (and is non-disabled when allowDisabled is false), or false.
func findSelectorItem(items []SelectorItem, value string, allowDisabled bool) (SelectorItem, bool) {
	for _, item := range items {
		if item.Value != value {
			continue
		}
		if item.Disabled && !allowDisabled {
			return SelectorItem{}, false
		}
		return item, true
	}
	return SelectorItem{}, false
}

// ResolveSelectorEmit formats and validates a programmatic selector action
// into the exact emit string and close decision Selector would produce.
// Pure function: never mutates items and never returns a pointer into it.
func ResolveSelectorEmit(action, value string, items []SelectorItem, keys SelectorKeymap, sticky bool) (emit string, closes bool, ok bool) {
	switch action {
	case "select", "toggle":
		opt, found := findSelectorItem(items, value, false)
		if !found {
			return "", false, false
		}
		return opt.Value, ClosesOnSelectorEmit(opt.Value, &opt, sticky), true
	case "done":
		return resolveDoneSelectorEmit(value, items, sticky)
	case "add":
		if !KeymapHasAdd(keys) {
			return "", false, false
		}
		return "__add__", !sticky, true
	case "delete":
		return resolveDeleteSelectorEmit(value, items, keys, sticky)
	case "edit":
		return resolveEditSelectorEmit(value, items, sticky)
	case "move_up", "move_down":
		return resolveMoveSelectorEmit(action, value, items, keys, sticky)
	}
	return "", false, false
}

func resolveDoneSelectorEmit(value string, items []SelectorItem, sticky bool) (string, bool, bool) {
	if value != "" && value != "__done__" {
		return "", false, false
	}
	opt, found := findSelectorItem(items, "__done__", false)
	if !found {
		return "", false, false
	}
	return "__done__", ClosesOnSelectorEmit("__done__", &opt, sticky), true
}

func resolveDeleteSelectorEmit(value string, items []SelectorItem, keys SelectorKeymap, sticky bool) (string, bool, bool) {
	opt, found := findSelectorItem(items, value, false)
	if !found || !CanDeleteItem(opt, keys) {
		return "", false, false
	}
	emit := "__delete__" + opt.Value
	return emit, ClosesOnSelectorEmit(emit, &opt, sticky), true
}

func resolveEditSelectorEmit(value string, items []SelectorItem, sticky bool) (string, bool, bool) {
	opt, found := findSelectorItem(items, value, false)
	if !found || !opt.Editable {
		return "", false, false
	}
	emit := "__edit__" + opt.Value
	return emit, ClosesOnSelectorEmit(emit, &opt, sticky), true
}

func resolveMoveSelectorEmit(action, value string, items []SelectorItem, keys SelectorKeymap, sticky bool) (string, bool, bool) {
	if !KeymapIsReorder(keys) {
		return "", false, false
	}
	opt, found := findSelectorItem(items, value, false)
	if !found || isSelectorSentinel(opt.Value) {
		return "", false, false
	}
	prefix := "__moveup__"
	if action == "move_down" {
		prefix = "__movedown__"
	}
	emit := prefix + opt.Value
	return emit, ClosesOnSelectorEmit(emit, &opt, sticky), true
}

// SetSticky keeps the picker open on value emits (see the sticky field).
func (s *Selector) SetSticky(sticky bool) { s.sticky = sticky }

func (s *Selector) Focused() bool { return s.focused.Load() }

func (s *Selector) SetFocused(focused bool) { s.focused.Store(focused) }

func (s *Selector) Render(width int) []string {
	return s.renderLocked(width)
}

const (
	// selectorMinWidth / selectorMaxWidth bound the picker box width. The
	// upper bound leaves room for a model row together with its catalog
	// details (display name, context window, price, capabilities) without
	// letting a very wide terminal stretch the box across the screen.
	selectorMinWidth = 30
	selectorMaxWidth = 120
)

func (s *Selector) renderLocked(width int) []string {
	if width > selectorMaxWidth {
		width = selectorMaxWidth
	}
	if width < selectorMinWidth {
		width = selectorMinWidth
	}

	colors := s.getColors()
	var lines []string
	lines = append(lines, s.renderTitle(colors, width)...)
	lines = append(lines, s.renderSeparator(colors.sep, width))
	lines = append(lines, s.renderSearchLine(colors))
	lines = append(lines, s.renderSeparator(colors.sep, width))
	lines = append(lines, s.renderItems(colors, width)...)
	lines = append(lines, s.renderSeparator(colors.sep, width))
	lines = append(lines, s.renderHint(colors))
	return lines
}

type selectorColors struct {
	title string
	sep   string
	sys   string
	suc   string
	ast   string
}

func (s *Selector) getColors() selectorColors {
	return selectorColors{
		title: TheTheme.ColorHex("assistant_msg"),
		sep:   TheTheme.ColorHex("separator"),
		sys:   TheTheme.ColorHex("system_msg"),
		suc:   TheTheme.ColorHex("tool_success"),
		ast:   TheTheme.ColorHex("assistant_msg"),
	}
}

func (s *Selector) renderTitle(c selectorColors, width int) []string {
	title := strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s.title)
	paragraphs := strings.Split(title, "\n")
	lines := make([]string, 0, len(paragraphs))
	for _, paragraph := range paragraphs {
		for _, line := range ansi.Wrap(paragraph, width) {
			lines = append(lines, ansi.Bold+ansi.Fg(c.title)+line+ansi.Reset)
		}
	}
	return lines
}

func (s *Selector) renderSeparator(color string, width int) string {
	return ansi.Fg(color) + strings.Repeat(ansi.BoxHorizontal, width) + ansi.Reset
}

func (s *Selector) renderSearchLine(c selectorColors) string {
	prompt := ansi.Fg(c.sys) + ansi.Faint + "search> " + ansi.Reset
	if s.searchText != "" {
		prompt += s.searchText
	}
	prompt += CURSOR_MARKER
	return prompt
}

func (s *Selector) renderHint(c selectorColors) string {
	hint := "  ↑↓ nav  /  type filter  /  enter  /  esc"
	if s.keymap.ReorderMode {
		if hasDeletableItems(s.items) {
			hint += "  /  " + ansi.Fg(c.suc) + "+ up / - down / del delete" + ansi.Reset
		}
	} else if s.keymap.DisableAdd {
		if hasDeletableItems(s.items) {
			hint += "  /  " + ansi.Fg(c.suc) + "- delete" + ansi.Reset
		}
	} else if hasDeletableItems(s.items) {
		hint += "  /  " + ansi.Fg(c.suc) + "+ add / - delete" + ansi.Reset
	}
	if hasEditableItems(s.items) {
		hint += "  /  " + ansi.Fg(c.suc) + "e edit" + ansi.Reset
	}
	return ansi.Fg(c.sys) + ansi.Faint + hint + ansi.Reset
}

func hasDeletableItems(items []SelectorItem) bool {
	for _, item := range items {
		if !item.NonDeletable && !strings.HasPrefix(item.Value, "__") {
			return true
		}
	}
	return false
}

func hasEditableItems(items []SelectorItem) bool {
	for _, item := range items {
		if item.Editable {
			return true
		}
	}
	return false
}

func (s *Selector) renderItems(c selectorColors, width int) []string {
	if len(s.filtered) == 0 {
		return []string{padToWidth(ansi.Fg(c.sys)+ansi.Faint+"  no matches"+ansi.Reset, width)}
	}

	var lines []string
	maxShow := s.visibleCount()
	start := s.itemWindowStart(maxShow)

	for i := start; i < start+maxShow && i < len(s.filtered); i++ {
		lines = append(lines, s.renderItem(c, i, width))
	}

	if len(s.filtered) > maxShow {
		more := len(s.filtered) - maxShow
		lines = append(lines, padToWidth(
			ansi.Fg(c.sys)+ansi.Faint+"("+itoa(more)+" more)"+ansi.Reset, width))
	}

	return lines
}

func (s *Selector) visibleCount() int {
	maxShow := 8
	if maxShow > len(s.filtered) {
		maxShow = len(s.filtered)
	}
	return maxShow
}

func (s *Selector) itemWindowStart(maxShow int) int {
	start := s.selected - maxShow/2
	if start < 0 {
		start = 0
	}
	if start+maxShow > len(s.filtered) {
		start = len(s.filtered) - maxShow
		if start < 0 {
			start = 0
		}
	}
	return start
}

func (s *Selector) renderItem(c selectorColors, idx, width int) string {
	item := s.filtered[idx]

	marker := ""
	if item.Value == s.currentValue {
		marker = ansi.Fg(c.suc) + "✓ " + ansi.Reset
	}

	// Build description: show animation frame for selected animated item.
	// Frames bypass compact fallback so a narrow box truncates the frame itself
	// rather than swapping it for CompactDescription.
	desc := item.Description
	compact := item.CompactDescription
	if idx == s.selected && len(s.animFrames) > 0 && item.Value == s.animItemValue {
		frame := s.animFrames[s.animIdx%len(s.animFrames)]
		desc = frame
		compact = ""
	}

	label := s.renderItemLabel(c, item, marker, idx == s.selected)
	return padToWidth(layoutItemRow(c, label, desc, compact, width), width)
}

// renderItemLabel builds the left cell of a row: the selection cursor, the ✓
// marker for the active value, and the label in its own color.
func (s *Selector) renderItemLabel(c selectorColors, item SelectorItem, marker string, selected bool) string {
	if selected {
		labelColor := c.ast
		if item.Color != "" {
			labelColor = item.Color
		}
		return ansi.Fg(c.suc) + "› " + ansi.Reset + marker +
			ansi.Fg(labelColor) + item.Label + ansi.Reset
	}
	labelColor := c.sys
	if item.Color != "" {
		labelColor = item.Color
	}
	// Labels stay at full weight: the faint grey is reserved for the
	// description column, so additional info always reads as secondary
	// whether or not its row is selected.
	return "  " + marker + ansi.Fg(labelColor) + item.Label + ansi.Reset
}

const (
	// selectorDescGap is the minimum number of blank columns kept between a
	// row's label and its right-aligned description, so the two never touch.
	selectorDescGap = 2
	// selectorDescMinWidth is the narrowest description worth rendering. Below
	// it only an ellipsis fragment survives, which reads as noise rather than
	// information, so the label wins the space instead.
	selectorDescMinWidth = 12
)

// layoutItemRow places a row's additional info (a model's catalog details, a
// mode's blurb, …) at the RIGHT edge of the box when the width permits, dimmed
// grey so the label stays the dominant element of the row. When the full desc
// overflows the description budget and compact is non-empty, compact is drawn
// instead (whole when it fits, value-first truncated when it also overflows).
// It returns the label alone — truncated to the box — when there is no room,
// and always returns a line no wider than width.
func layoutItemRow(c selectorColors, label, desc, compact string, width int) string {
	lw := visibleWidth(label)
	if desc == "" || lw+selectorDescGap+selectorDescMinWidth > width {
		return truncateToWidth(label, width, ellipsisGlyph)
	}
	avail := width - lw - selectorDescGap
	text := truncateToWidth(desc, avail, ellipsisGlyph)
	if visibleWidth(desc) > avail && compact != "" {
		text = truncateToWidth(compact, avail, ellipsisGlyph)
	}
	gap := width - lw - visibleWidth(text)
	return label + strings.Repeat(" ", gap) + ansi.Fg(c.sys) + ansi.Faint + text + ansi.Reset
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	r := ""
	for n > 0 {
		r = string(rune('0'+n%10)) + r
		n /= 10
	}
	return r
}
