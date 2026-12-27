// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"encoding/json"
	"fmt"
	"strings"
)

func (cv *ChatViewport) Snapshot() []MessageData { return cv.Conversation.Snapshot() }

// Children returns the views of all entries in order (read accessor).
func (cv *ChatViewport) Children() []Component {
	var views []Component
	cv.ForEach(func(e MessageEntry) { views = append(views, e.View) })
	return views
}

// IsScrolledOff reports whether component c's rendered rows lie entirely in
// terminal scrollback (committed) and can therefore NEVER be repainted: the
// compositor clamps the window top to its scrollback watermark, so a later
// state change of c is INVISIBLE on screen — the symptom behind Issue 6 (a
// tool completing after its running-state rows scrolled off leaves a frozen
// "◉" ghost). The app uses this to append a compact completion echo for such
// tools.
//
// The decision reads the compositor's scrollback watermark directly (canvas
// rows [0, watermark) are committed) instead of re-deriving the visible band
// from layout measurements. The former viewportH−bottomChromeH formula could
// disagree with the committed frame (stale chrome after a bubble clear, the
// budget-vs-band mismatch, …) and appended spurious echoes for tools whose
// completion was plainly visible. The watermark and the entry offsets are
// always a consistent pair from the same committed frame: appends between
// frames never move existing entries' offsets, and every offset/linecount
// recomputation happens inside a snapshot whose commit then publishes the
// watermark. Unknown geometry (never rendered, stale offset, zero watermark)
// reports false — never a spurious echo. While the viewport is suppressed
// (orchestration mode) its rows are not on the canvas at all, so the check
// is meaningless and also reports false.
func (cv *ChatViewport) IsScrolledOff(c Component) bool {
	if c == nil || cv.suppressed {
		return false
	}
	wm := int(cv.scrollWatermark.Load())
	if wm <= 0 {
		return false // nothing committed to scrollback: every row repaintable
	}
	for i := range cv.entries {
		e := &cv.entries[i]
		if e.View != c {
			continue
		}
		if e.renderedLines == nil || e.lineOffset < 0 {
			return false // unknown geometry: no spurious echo
		}
		// Canvas rows of the entry: [origin+offset, origin+offset+len).
		// Fully committed (frozen) iff its last row precedes the watermark.
		return cv.transcriptOrigin+e.lineOffset+len(e.renderedLines) <= wm
	}
	return false
}

// ── Typed factory helpers (compose factory + Append) ──

// AddMessage appends a message built from a ChatMessage (legacy data shape).
func (cv *ChatViewport) AddMessage(msg *ChatMessage) {
	comp := cv.buildMessageComponent(msg)
	switch msg.Type {
	case ConsoleCompanionMessage:
		comp = &gutteredComponent{inner: comp, color: "#a371f7", kind: "companion"}
	case ConsoleCompanionThinkingBlock:
		comp = &gutteredComponent{inner: comp, color: "#6e7681", kind: "companion_thinking"}
	}
	cv.Append(MessageEntry{
		Data: MessageData{Type: msg.Type, Text: msg.Content, Meta: msg.Meta},
		View: comp,
	})
	switch msg.Type {
	case ConsoleAssistantMessage, ConsoleThinkingBlock, ConsoleAgentMessage,
		ConsoleCompanionMessage, ConsoleCompanionThinkingBlock:
	default:
	}
}

// AddUserMessage adds a user message (blue background, bright text).
func (cv *ChatViewport) AddUserMessage(text string) {
	cv.AddUserMessageMeta(text, nil)
}

// AddUserMessageMeta appends a user bubble with defensive-copied metadata
// and returns its assigned entry ID. Appends even when text is empty so
// attachment-only prompts get one user card.
func (cv *ChatViewport) AddUserMessageMeta(text string, meta map[string]string) int {
	var metaCopy map[string]string
	if len(meta) > 0 {
		metaCopy = make(map[string]string, len(meta))
		for k, v := range meta {
			metaCopy[k] = v
		}
	}
	return cv.Append(MessageEntry{
		Data: MessageData{Type: ConsoleUserMessage, Text: text, Meta: metaCopy},
		View: newUserMessage(text),
	})
}

// AddAssistantMessage adds an assistant message (markdown).
func (cv *ChatViewport) AddAssistantMessage(text string) {
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage, Text: text}, View: newAssistantMessage(text)})
}

// AddSystemMessage adds a dim system message inside a bordered panel.
func (cv *ChatViewport) AddSystemMessage(text string) {
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleSystemMessage, Text: text}, View: newSystemMessage(text)})
}

// AddInfoMessage adds a plain informational message (no box/background).
func (cv *ChatViewport) AddInfoMessage(text string) {
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleInfoMessage, Text: text}, View: newInfoMessage(text)})
}

// AddThinkingBlock adds a thinking/reasoning block.
func (cv *ChatViewport) AddThinkingBlock(text string, expanded bool) {
	comp := newThinkingBlock(text)
	comp.expanded = expanded
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleThinkingBlock, Text: text}, View: comp})
}

// AddSystemMessagePreformatted adds a system message rendered as plain text
// line-by-line, skipping markdown parsing entirely.
func (cv *ChatViewport) AddSystemMessagePreformatted(text string) {
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleSystemMessage, Text: text}, View: newSystemMessagePreformatted(text)})
}

// AddToolCall adds a tool-call component (amber).
func (cv *ChatViewport) AddToolCall(name, args string) {
	content := fmt.Sprintf("◉ %s %s", name, args)
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleToolCall, Text: content}, View: newToolCall(content)})
}

// AddToolResult adds a tool-result component.
func (cv *ChatViewport) AddToolResult(text string) {
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleToolResult, Text: text}, View: newToolResult(text)})
}

// AddToolEcho appends the compact completion echo for a tool that finished
// while scrolled into terminal scrollback. Rendered as a boxed one-liner in
// the tool's status color (green ✓ / red ✗) so it reads as a continuation of
// the tool call block (bugs.md 2026-08-26); persisted as ConsoleToolResult.
func (cv *ChatViewport) AddToolEcho(text string, ok bool) {
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleToolResult, Text: text}, View: newToolEcho(text, ok)})
}

// AddAgentMessage is defined in agent_message.go (factory + AddMessage).

// FlashNotice implements the ScrollbackGuard notice sink: it shows a
// transient one-line flash (⚡ …) in the chat. Tool widgets call it through
// the guard when a user toggle is blocked because the widget's rows are
// committed to terminal scrollback.
func (cv *ChatViewport) FlashNotice(text string) {
	cv.AddFlashMessage(text)
}

// AddFlashMessage adds a transient flash (⚡ …). When the last entry is already
// a system flash of the same kind, it is updated in place instead of stacking.
func (cv *ChatViewport) AddFlashMessage(text string) {
	kind := flashKind(text)
	if kind != "" && cv.updateLastFlash(kind, text) {
		return
	}
	cv.AddSystemMessage(text)
}

// updateLastFlash updates the most recent system message in place when it is
// a flash of the same kind. Read-first: a mismatched kind or an identical
// duplicate never dirties an unrelated entry or bumps the viewport generation.
func (cv *ChatViewport) updateLastFlash(kind, text string) bool {
	idx := -1
	for i := len(cv.entries) - 1; i >= 0; i-- {
		if cv.entries[i].Data.Type == ConsoleSystemMessage {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	e := &cv.entries[idx]
	sm, ok := e.View.(*systemMessage)
	if !ok || flashKind(e.Data.Text) != kind {
		return false
	}
	if e.Data.Text == text {
		return true
	}
	sm.SetText(text)
	e.Data.Text = text
	e.dirty = true
	cv.sceneSnap = nil
	cv.generation++
	return true
}

// flashKind returns the dedup key for a flash message.
func flashKind(text string) string {
	if !strings.HasPrefix(text, "⚡") {
		return ""
	}
	idx := strings.Index(text, ":")
	if idx < 0 {
		return ""
	}
	return strings.TrimRight(text[:idx], " ")
}

// AddComponent adds an arbitrary Component (e.g. goal markers) as a raw entry.
func (cv *ChatViewport) AddComponent(comp Component) {
	cv.Append(MessageEntry{Data: MessageData{Type: -1}, View: comp})
}

// AddClarifyCard appends a clarification card (from the ask_user_question tool)
// into the conversation viewport. The card is display-only; the answer is
// captured on the main input line by the host.
func (cv *ChatViewport) AddClarifyCard(card *ClarifyCard) {
	if card == nil {
		return
	}
	cv.Append(MessageEntry{Data: MessageData{Type: -1}, View: card})
}

// AddToolExecution adds an interactive tool component and returns it.
// If argsJSON contains incomplete/partial JSON (during streaming), args
// parsing is skipped but the tool name/header are still set.
func (cv *ChatViewport) AddToolExecution(name, argsJSON string) *ToolExecutionComponent {
	tc := NewToolExecution(name, "")
	// Decode args once and share the map with header formatting; partial JSON
	// during streaming fails silently and leaves argsComplete false.
	err := json.Unmarshal([]byte(argsJSON), &tc.args)
	formatMap := tc.args
	if err != nil {
		formatMap = nil
	} else {
		// Centralized transition: stamps the "waiting" clock (Bug W).
		tc.markArgsComplete()
		tc.lastArgsJSON = argsJSON
	}
	tc.toolArgs = formatToolArgsFromMap(name, formatMap)
	idx := len(cv.entries)
	tc.SetOnInvalidate(func() {
		cv.markToolEntryDirty(tc, &idx)
	})
	// Track running-tool count for the render loop's live ticker (B002), and
	// re-arm the off-screen resync at the completion boundary: the terminal
	// status must rewrite the stale running rows (frozen "elapsed") with the
	// true final "Took" line.
	tc.onStatusChange = func(old, new ToolStatus) {
		if old == ToolRunning {
			cv.runningToolCount.Add(-1)
		}
		if new == ToolRunning {
			cv.runningToolCount.Add(1)
			return
		}
		if old != ToolSuccess && old != ToolError {
			cv.rearmOffscreenResync(tc)
			cv.maybeResyncOffscreenTool(tc)
		}
	}
	// Attach the global tool-view policy so the widget honours the config
	// default and live Shift+Left toggles from its first render.
	tc.SetToolViewPolicy(cv)
	cv.Append(MessageEntry{Data: MessageData{Type: ConsoleToolCall, Text: name}, View: tc})
	return tc
}

// markToolEntryDirty marks a tool widget's entry dirty in O(1) via its last
// known index (falling back to a scan only if entries were removed in front of
// it). Called from widget mutation hooks on the command loop, potentially on
// every streamed tool token, so a linear scan per token made long sessions O(n²).
func (cv *ChatViewport) markToolEntryDirty(tc *ToolExecutionComponent, idx *int) {
	i := *idx
	if i < 0 || i >= len(cv.entries) || cv.entries[i].View != tc {
		i = -1
		for j := range cv.entries {
			if cv.entries[j].View == tc {
				i = j
				break
			}
		}
		if i < 0 {
			return
		}
		*idx = i
	}
	cv.entries[i].dirty = true
	cv.generation++
	// Off-screen boundary: a live widget whose rows are committed to scrollback
	// just changed (progress/status) — its update can never be painted there,
	// so request the one-time scrollback resync.
	cv.maybeResyncOffscreenTool(tc)
}

// AddAgentThinkingBlock appends a thinking block labeled with the agent's
// display name. Used by the orchestrator conversation path so each agent's
// thinking is rendered in its own distinct, in-place-updating block.
func (cv *ChatViewport) AddAgentThinkingBlock(label, text string, expanded bool) *thinkingBlock {
	comp := newThinkingBlock(text)
	comp.expanded = expanded
	comp.agentLabel = label
	cv.Append(MessageEntry{
		Data: MessageData{Type: ConsoleThinkingBlock, Text: text, Meta: map[string]string{"agent": label}},
		View: comp,
	})
	return comp
}

// UpdateAgentThinking updates the most recent agent-labeled thinking block for
// label with the accumulated text. Returns true if a matching block was found.
func (cv *ChatViewport) UpdateAgentThinking(label, text string) bool {
	idx := cv.lastAgentEntryIndex(label, ConsoleThinkingBlock)
	if idx < 0 {
		return false
	}
	e := &cv.entries[idx]
	e.Data.Text = text
	if tb, ok := e.View.(*thinkingBlock); ok {
		tb.SetText(text)
	}
	e.dirty = true
	cv.generation++
	return true
}

// AddAgentContent appends an assistant message from a specific agent.
func (cv *ChatViewport) AddAgentContent(label, text string) Component {
	msg := newAgentMessage(text, label)
	cv.Append(MessageEntry{
		Data: MessageData{Type: ConsoleAgentMessage, Text: text, Meta: map[string]string{"agent": label}},
		View: msg,
	})
	return msg
}

// UpdateAgentContent updates the most recent agent-labeled content block for
// label with the accumulated text. Returns true if a matching block was found.
func (cv *ChatViewport) UpdateAgentContent(label, text string) bool {
	idx := cv.lastAgentEntryIndex(label, ConsoleAgentMessage)
	if idx < 0 {
		return false
	}
	e := &cv.entries[idx]
	e.Data.Text = text
	setViewText(e.View, text)
	e.dirty = true
	cv.generation++
	return true
}

// LastEntry returns a pointer to the last entry slot, or nil if the viewport is
// empty. O(1). Like any slice-element pointer, it is invalidated by a later
// Append that reallocates the backing slice — callers retaining identity across
// appends must retain View (see IsLastView) or re-fetch LastEntry before use.
func (cv *ChatViewport) LastEntry() *MessageEntry {
	if len(cv.entries) == 0 {
		return nil
	}
	return &cv.entries[len(cv.entries)-1]
}

// IsLastEntry reports in O(1) whether e points at the viewport's current last
// entry slot.
func (cv *ChatViewport) IsLastEntry(e *MessageEntry) bool {
	return e != nil && len(cv.entries) > 0 && e == &cv.entries[len(cv.entries)-1]
}

// IsLastView reports in O(1) whether v is the View of the viewport's last entry.
// View pointers stay stable across Append slice reallocations, so callers that
// track a streaming block's view can verify last-entry position safely.
func (cv *ChatViewport) IsLastView(v Component) bool {
	if v == nil || len(cv.entries) == 0 {
		return false
	}
	return cv.entries[len(cv.entries)-1].View == v
}

// UpdateLastAgentThinking updates the trailing thinking block in place ONLY when
// e is still the viewport's last entry (O(1) identity check, never a label scan
// and no label filtering). Returns false without touching Model, View, or
// generation when e is nil, not last, or not a thinking block, so the caller can
// open a fresh tail block instead of mutating a buried row.
func (cv *ChatViewport) UpdateLastAgentThinking(e *MessageEntry, label, text string) bool {
	if !cv.IsLastEntry(e) || e.Data.Type != ConsoleThinkingBlock {
		return false
	}
	e.Data.Text = text
	setViewText(e.View, text)
	e.dirty = true
	cv.generation++
	return true
}

// UpdateLastAgentContent updates the trailing agent message in place ONLY when
// e is still the viewport's last entry (O(1) identity check). Returns false
// without side effects otherwise so callers append a new tail block.
func (cv *ChatViewport) UpdateLastAgentContent(e *MessageEntry, label, text string) bool {
	if !cv.IsLastEntry(e) || e.Data.Type != ConsoleAgentMessage {
		return false
	}
	e.Data.Text = text
	setViewText(e.View, text)
	e.dirty = true
	cv.generation++
	return true
}

// lastAgentEntryIndex returns the index of the most recent entry whose meta
// agent matches label and whose type is one of types (or any type if types is
// empty).
func (cv *ChatViewport) lastAgentEntryIndex(label string, types ...ConsoleItemType) int {
	for i := len(cv.entries) - 1; i >= 0; i-- {
		if e := cv.entries[i]; e.Data.Meta != nil && e.Data.Meta["agent"] == label {
			if len(types) == 0 {
				return i
			}
			for _, t := range types {
				if e.Data.Type == t {
					return i
				}
			}
		}
	}
	return -1
}

// AddAgentToolExecution adds an agent-labeled tool widget and returns it.
func (cv *ChatViewport) AddAgentToolExecution(label, name, argsJSON string) *ToolExecutionComponent {
	tc := cv.AddToolExecution(name, argsJSON)
	tc.SetAgentLabel(label)
	// Stamp the meta entry so the per-agent filter can attribute this tool to
	// the agent. UpdateLast modifies the real entry in place; LastWhere
	// returned a copy that would not persist.
	cv.UpdateLast([]ConsoleItemType{ConsoleToolCall}, func(e *MessageEntry) {
		if e.View == tc {
			if e.Data.Meta == nil {
				e.Data.Meta = map[string]string{"agent": label}
			} else {
				e.Data.Meta["agent"] = label
			}
		}
	})
	return tc
}

// InvalidateRunningToolWidgets requests an in-place update of every running
// tool widget on the next Render call. The actual cache patch happens in
// Render so all shared state mutations stay on the render goroutine.
func (cv *ChatViewport) InvalidateRunningToolWidgets() {
	cv.toolWidgetsDirty.Store(true)
}

// HasRunningToolWidgets reports whether any tool widget is currently in
// ToolRunning state. Safe for cross-goroutine reads (uses an atomic counter
// maintained by SetStatus on the commandLoop). Used by the render loop to
// decide whether to keep the live refresh ticker alive (B002).
func (cv *ChatViewport) HasRunningToolWidgets() bool {
	return cv.runningToolCount.Load() > 0
}

// patchRunningToolWidgets updates the spinner frame for every live tool
// widget without marking the whole conversation dirty. The per-entry rendered
// lines and the frame cache are patched in place, so the compositor never has
// to reprocess the full chat history on every spinner tick. Live means
// Running (elapsed ticking) OR Pending with complete args (the "waiting Ns…"
// display of a queued call, Bug W — it must tick too).
func (cv *ChatViewport) patchRunningToolWidgets(width int) {
	if width == 0 || cv.renderCache.lines == nil {
		return
	}
	for i := range cv.entries {
		tc, ok := cv.entries[i].View.(*ToolExecutionComponent)
		if !ok || !isLiveToolWidget(tc) {
			continue
		}
		tc.markBoxDirty()
		tc.ensureBox()
		tc.Invalidate()
		cv.updateEntryInCache(i, width)
	}
}

// isLiveToolWidget reports whether a tool widget has a ticking timer:
// Running (elapsed) or args-complete Pending (waiting, Bug W).
func isLiveToolWidget(tc *ToolExecutionComponent) bool {
	return tc.Status() == ToolRunning ||
		(tc.Status() == ToolPending && tc.ArgsComplete())
}

// updateEntryInCache re-renders a single entry and splices its lines into the
// full frame cache at its lineOffset, shifting subsequent lineOffsets by the
// line-count delta. Only stale offsets or an active agent filter fall back to a
// full rebuild — a live tool widget growing or shrinking no longer discards
// the whole transcript's render cache.
func (cv *ChatViewport) updateEntryInCache(i, width int) {
	e := &cv.entries[i]
	oldLen := len(e.renderedLines)
	newLines := sanitizeCursorMarkerLines(e.View.Render(width))
	e.renderedLines = newLines
	e.renderedWidth = width
	e.dirty = false

	if cv.renderCache.lines == nil {
		return
	}
	start := e.lineOffset
	if cv.agentFilter != "" || !cv.cacheRangeMatches(i, start, oldLen) {
		cv.fullRebuild(width)
		return
	}
	cv.spliceFrameCache(start, oldLen, newLines)
	if delta := len(newLines) - oldLen; delta != 0 {
		for j := i + 1; j < len(cv.entries); j++ {
			cv.entries[j].lineOffset += delta
		}
	}
}

func (cv *ChatViewport) cacheRangeMatches(i, start, oldLen int) bool {
	if start < 0 || start+oldLen > len(cv.renderCache.lines) {
		return false
	}
	if i == 0 {
		return start == 0
	}
	prev := &cv.entries[i-1]
	return prev.lineOffset+len(prev.renderedLines) == start
}

// spliceFrameCache replaces renderCache.lines[start:start+oldLen] with newLines
// using overlap-safe copy moves, growing capacity ahead of time when needed.
func (cv *ChatViewport) spliceFrameCache(start, oldLen int, newLines []string) {
	delta := len(newLines) - oldLen
	oldTotal := len(cv.renderCache.lines)
	newTotal := oldTotal + delta
	if newTotal > cap(cv.renderCache.lines) {
		cv.ensureRenderCapacity(newTotal + cv.estimatedTailLines(0))
	}
	lines := cv.renderCache.lines[:newTotal]
	if delta != 0 {
		copy(lines[start+len(newLines):], cv.renderCache.lines[start+oldLen:oldTotal])
	}
	copy(lines[start:start+len(newLines)], newLines)
	cv.renderCache.lines = lines
	cv.sceneSnap = nil
}

// ── Mutation primitives ──

// RemoveLastMessage removes and returns the last message's view (any type).
func (cv *ChatViewport) RemoveLastMessage() Component {
	e, ok := cv.RemoveLast(nil) // use override that invalidates cache
	if !ok {
		return nil
	}
	return e.View
}

// RemoveLastMessageOfType removes the most recent message only if it matches one
// of types. Used to clean up partial assistant/thinking blocks after cancel.
func (cv *ChatViewport) RemoveLastMessageOfType(types ...ConsoleItemType) bool {
	_, ok := cv.RemoveLast(types) // use override that invalidates cache
	return ok
}

// SetLastCompanionDone marks the most recent companion message as done/collapsed.
func (cv *ChatViewport) SetLastCompanionDone() {
	v := cv.LastView([]ConsoleItemType{ConsoleCompanionMessage})
	if g, ok := v.(*gutteredComponent); ok && g.kind == "companion" {
		if c, ok := g.inner.(*collapsibleComponent); ok {
			c.SetDone()
		}
	}
}

// LastAssistantText returns the most recent assistant message text (/copy).
func (cv *ChatViewport) LastAssistantText() string { return cv.Conversation.LastAssistantText() }

// SetLastMessageMeta sets or clears (empty value) one metadata flag on the
// most recent entry matching types. Like UpdateLastMessage it keeps model data
// and view invalidation in one commandLoop-owned mutation.
func (cv *ChatViewport) SetLastMessageMeta(types []ConsoleItemType, key, value string) bool {
	if key == "" {
		return false
	}
	return cv.UpdateLast(types, func(e *MessageEntry) {
		if value == "" {
			if e.Data.Meta != nil {
				delete(e.Data.Meta, key)
			}
			return
		}
		if e.Data.Meta == nil {
			e.Data.Meta = make(map[string]string)
		}
		e.Data.Meta[key] = value
	})
}

// UpdateLastMessage replaces the content of the last message matching msgType.
// Used for streaming: the single write path updates both Model data and View.
func (cv *ChatViewport) UpdateLastMessage(text string, msgType ConsoleItemType) {
	cv.UpdateLast([]ConsoleItemType{msgType}, func(e *MessageEntry) {
		e.Data.Text = text
		setViewText(e.View, text)
	})
}

// setViewText updates a view's text via the SetText interface. Using the
// interface (not a per-type switch) is Open/Closed: any present or future
// view that implements SetText is handled without modifying this function.
func setViewText(view Component, text string) {
	if s, ok := view.(interface{ SetText(string) }); ok {
		s.SetText(text)
	}
}

// Messages returns the conversation as ChatMessage objects (legacy shape),
// fulfilling the prior API from the Model snapshot.
func (cv *ChatViewport) Messages() []*ChatMessage {
	snap := cv.Snapshot()
	out := make([]*ChatMessage, len(snap))
	for i, d := range snap {
		out[i] = &ChatMessage{Type: d.Type, Content: d.Text, Meta: d.Meta}
	}
	return out
}

// buildMessageComponent creates the right Component for each message type.
func (cv *ChatViewport) buildMessageComponent(msg *ChatMessage) Component {
	switch msg.Type {
	case ConsoleUserMessage:
		return newUserMessage(msg.Content)
	case ConsoleAssistantMessage:
		return newAssistantMessage(msg.Content)
	case ConsoleSystemMessage:
		return newSystemMessage(msg.Content)
	case ConsoleInfoMessage:
		return newInfoMessage(msg.Content)
	case ConsoleToolCall:
		return newToolCall(msg.Content)
	case ConsoleToolResult:
		return newToolResult(msg.Content)
	case ConsoleAgentMessage:
		agent := ""
		if msg.Meta != nil {
			agent = msg.Meta["agent"]
		}
		return newAgentMessage(msg.Content, agent)
	case ConsoleCompanionMessage, ConsoleCompanionThinkingBlock, ConsoleThinkingBlock:
		return cv.buildSpecialMessageComponent(msg)
	default:
		return NewText(msg.Content, 0, 0)
	}
}

func (cv *ChatViewport) buildSpecialMessageComponent(msg *ChatMessage) Component {
	switch msg.Type {
	case ConsoleCompanionMessage:
		return newCollapsibleComponent("companion", msg.Content)
	case ConsoleCompanionThinkingBlock:
		return newCompanionThinkingBlock(msg.Content)
	case ConsoleThinkingBlock:
		return newThinkingBlock(msg.Content)
	}
	return NewText(msg.Content, 0, 0)
}
