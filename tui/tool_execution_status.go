// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pijalu/goa/internal/ansi"
)

func (tc *ToolExecutionComponent) SetOnInvalidate(fn func()) {
	tc.onInvalidate = fn
}

// SetToolViewPolicy attaches the global tool-view policy (effective expand
// mode + preview line count) from the owning ChatViewport. Must be called
// before the first render so the widget honours the config/Shift+Left state.
func (tc *ToolExecutionComponent) SetToolViewPolicy(p ToolViewPolicy) {
	tc.viewPolicy = p
	tc.invalidateBody()
	tc.markBoxDirty()
	tc.Invalidate()
	if tc.onInvalidate != nil {
		tc.onInvalidate()
	}
}

// SetAgentLabel sets the display label prefix for the tool widget.
func (tc *ToolExecutionComponent) SetAgentLabel(label string) {
	if tc.agentLabel == label {
		return
	}
	tc.agentLabel = label
	tc.markBoxDirty()
	tc.Invalidate()
	if tc.onInvalidate != nil {
		tc.onInvalidate()
	}
}

// SetOutput sets the tool's output text.
func (tc *ToolExecutionComponent) SetOutput(output string) {
	nbytes := len(output)
	nlines := strings.Count(output, "\n")
	if output != "" && !strings.HasSuffix(output, "\n") {
		nlines++ // final partial line
	}
	if tc.output == output && tc.outputBytes == nbytes && tc.outputLines == nlines {
		return
	}
	tc.output = output
	tc.fullOutput = ""
	tc.outputBytes = nbytes
	tc.outputLines = nlines
	tc.invalidateBody()
	tc.markBoxDirty()
	tc.Invalidate()
	if tc.onInvalidate != nil {
		tc.onInvalidate()
	}
}

// SetFullOutput records the complete unbudgeted tool output for non-terminal
// consumers (e.g. native chat full-output paging) without changing rendered text.
// Cleared whenever SetOutput applies a new output string.
func (tc *ToolExecutionComponent) SetFullOutput(full string) {
	if tc == nil || tc.fullOutput == full {
		return
	}
	tc.fullOutput = full
}

// Status returns the current execution status.
func (tc *ToolExecutionComponent) Status() ToolStatus {
	return tc.status
}

// ToolName returns the name of the tool being executed.
func (tc *ToolExecutionComponent) ToolName() string {
	return tc.toolName
}

// ArgsComplete returns whether all tool call arguments have been received.
func (tc *ToolExecutionComponent) ArgsComplete() bool {
	return tc.argsComplete
}

// IsPartial reports whether the widget is still streaming/running and its
// output is a partial snapshot (e.g. streamed progress from a long-running
// tool). The final result clears it.
func (tc *ToolExecutionComponent) IsPartial() bool {
	return tc.isPartial
}

// SetStatus changes the execution status.
func (tc *ToolExecutionComponent) SetStatus(status ToolStatus) {
	old, oldPartial := tc.status, tc.isPartial
	tc.status = status
	if status == ToolSuccess || status == ToolError {
		tc.isPartial = false
	}
	// Restart the elapsed timer when execution actually begins so the display
	// reflects the execution phase only (streaming/approval time excluded) and
	// stays within the tool's timeout bound. Re-setting ToolRunning (duplicate
	// non-delta events) must NOT restart the timer.
	if status == ToolRunning && old != ToolRunning {
		tc.startTime = time.Now()
	}
	if old == status && oldPartial == tc.isPartial {
		return
	}
	tc.invalidateBody()
	tc.markBoxDirty()
	tc.Invalidate()
	if tc.onInvalidate != nil {
		tc.onInvalidate()
	}
	if tc.onStatusChange != nil && old != status {
		tc.onStatusChange(old, status)
	}
}

// SetPartial marks the component as still streaming/running.
func (tc *ToolExecutionComponent) SetPartial(partial bool) {
	if tc.isPartial == partial {
		return
	}
	tc.isPartial = partial
	tc.invalidateBody()
	tc.markBoxDirty()
	tc.Invalidate()
	if tc.onInvalidate != nil {
		tc.onInvalidate()
	}
}

// SetDuration sets the execution duration string (e.g., "0.04s").
func (tc *ToolExecutionComponent) SetDuration(d string) {
	if tc.duration == d {
		return
	}
	tc.duration = d
	tc.markBoxDirty()
	tc.Invalidate()
	if tc.onInvalidate != nil {
		tc.onInvalidate()
	}
}

// ── Rendering (delegated to Container which renders spacer + box children) ──

// Invalidate clears cached rendering state.
func (tc *ToolExecutionComponent) Invalidate() {
	tc.Container.Invalidate()
}

// Render renders the tool execution widget. It captures the viewport width
// (feeding the call-line budget and the header clamp; a change rebuilds the
// box) and, while the tool is running or pending, recomputes the elapsed
// duration on every frame so the user sees live timing.
func (tc *ToolExecutionComponent) Render(width int) []string {
	if width != tc.renderWidth {
		tc.renderWidth = width
		tc.markBoxDirty()
	}
	tc.ensureBox()
	if tc.status == ToolPending || tc.status == ToolRunning {
		if !tc.startTime.IsZero() {
			elapsed := fmt.Sprintf("elapsed %s", formatDuration(time.Since(tc.startTime)))
			if tc.box.duration != elapsed && tc.box.duration != tc.timeoutPrefix()+elapsed {
				// Rebuild the whole box so the spinner icon and duration both
				// refresh on the next render cycle.
				tc.updateBox()
			}
		}
	}
	return tc.Container.Render(width)
}

// ── Helpers ──

func (tc *ToolExecutionComponent) bgColor() string {
	switch tc.status {
	case ToolPending, ToolRunning:
		return TheTheme.ColorHex("tool_pending_bg")
	case ToolSuccess:
		return TheTheme.ColorHex("tool_success_bg")
	case ToolError:
		return TheTheme.ColorHex("tool_error_bg")
	default:
		return ""
	}
}

func (tc *ToolExecutionComponent) statusIcon() (icon string, color string) {
	switch tc.status {
	case ToolPending:
		if tc.argsComplete {
			// Queued behind the scheduler (conflict / MaxParallel): show the
			// hourglass so the wait is visually distinct from execution
			// (Bug W: use ⧖ instead of the dots for waiting).
			return "⧖", TheTheme.ColorHex("tool_running")
		}
		return "◉", TheTheme.ColorHex("tool_running")
	case ToolRunning:
		// Static amber dot for the on-going marker — never the animated
		// spinner frame (keep the yellow dot).
		return "●", TheTheme.ColorHex("tool_running")
	case ToolSuccess:
		return "✓", TheTheme.ColorHex("tool_success")
	case ToolError:
		return "✗", TheTheme.ColorHex("tool_error")
	default:
		return "·", TheTheme.ColorHex("system_msg")
	}
}

// effectivePreviewLines returns the Summary preview line count: the view
// policy's value when it has one, the TUI default otherwise. It is the number
// the renderers show for a collapsed body, and the block plane exports it so the
// web page's tool card previews exactly as many lines as the terminal does
// (bugs.md B23).
func (tc *ToolExecutionComponent) effectivePreviewLines() int {
	if tc.viewPolicy != nil {
		if n := tc.viewPolicy.EffectivePreviewLines(); n > 0 {
			return n
		}
	}
	return defaultToolPreviewLines
}

// effectiveExpanded returns the effective expanded state for the widget,
// considering both the per-widget toggle (tc.expanded) and the global view
// policy. For read tools, the showRead policy prevents global expansion when
// false so read output stays silent by default, while the per-widget toggle
// (Shift+Left/Enter on the block) still works.
func (tc *ToolExecutionComponent) effectiveExpanded() bool {
	// An explicit per-widget toggle wins over the global policy in both
	// directions, and persists across streaming re-renders.
	if tc.expandedSet {
		return tc.expanded
	}
	if tc.viewPolicy == nil {
		return tc.expanded
	}
	if !tc.viewPolicy.EffectiveToolsExpanded() {
		return tc.expanded
	}
	if tc.toolName == "read" && !tc.viewPolicy.ShowReadContent() {
		return tc.expanded
	}
	return true
}

func (tc *ToolExecutionComponent) bgANSI() string {
	bgHex := tc.bgColor()
	if bgHex == "" {
		return ""
	}
	return ansi.Bg(bgHex)
}

// HandleInput processes key events for expand/collapse.
func (tc *ToolExecutionComponent) HandleInput(data string) {
	if matchesKey(data, KeyShiftLeft) || matchesKey(data, KeyEnter) {
		tc.setExpandedExplicit(!tc.effectiveExpanded())
	}
}

// ── ToolArgs formatting ──

// FormatToolArgs formats tool arguments for display.
func FormatToolArgs(name string, argsJSON string) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(argsJSON), &m); err != nil {
		return ""
	}
	return formatToolArgsFromMap(name, m)
}

// formatToolArgsFromMap formats already-decoded JSON tool arguments. Callers
// that also store args in structured form (SetArgsJSON, AddToolExecution) pass
// their decoded map here so args are unmarshalled once per call, not per field.
func formatToolArgsFromMap(name string, m map[string]any) string {
	switch name {
	case "read":
		return formatReadFileArgsMap(m)
	case "write":
		return jsonStringField(m, "path")
	case "edit":
		return formatEditArgsMap(m)
	case "search":
		return formatSearchArgsMap(m)
	case "bash":
		cmd := jsonStringField(m, "command")
		if len(cmd) > 60 {
			cmd = cmd[:57] + "..."
		}
		return cmd
	case "lsp":
		return formatLSPArgsMap(m)
	default:
		return formatDefaultToolArgsMap(m)
	}
}

func formatEditArgsMap(m map[string]any) string {
	path := jsonStringField(m, "path")
	op := jsonStringField(m, "operation")
	if op != "" {
		return fmt.Sprintf("%s (%s)", path, op)
	}
	return path
}

func formatSearchArgsMap(m map[string]any) string {
	pattern := jsonStringField(m, "pattern")
	path := jsonStringField(m, "path")
	if path != "" {
		return fmt.Sprintf("%s in %s", pattern, path)
	}
	return pattern
}

func formatDefaultToolArgsMap(m map[string]any) string {
	fields := [...]string{"path", "command", "name", "pattern", "id"}
	for _, f := range fields {
		if v := jsonStringField(m, f); v != "" {
			return v
		}
	}
	return ""
}

// formatLSPArgsMap formats lsp arguments so the operation and its target are
// visible in the call header (the default field probe would show only the
// path, hiding the op and, for workspaceSymbol, the queried term):
//
//	symbols            → "symbols main.go"
//	definition/hover/… → "definition main.go:12:4" (line/character are
//	                     0-indexed in the args; shown 1-indexed)
//	workspaceSymbol    → `workspaceSymbol "Foo"` (path is only a routing
//	                     anchor for this op and would mislead)
//	rename             → `rename main.go:12:4 → Bar`
func formatLSPArgsMap(m map[string]any) string {
	op := jsonStringField(m, "op")
	path := jsonStringField(m, "path")
	query := jsonStringField(m, "query")
	newName := jsonStringField(m, "newName")
	if op == "workspaceSymbol" && query != "" {
		return fmt.Sprintf("%s %q", op, query)
	}
	target := path
	if line, char := jsonIndexPlusOne(m, "line"), jsonIndexPlusOne(m, "character"); line != "" && char != "" {
		target = path + ":" + line + ":" + char
	}
	if newName != "" {
		target += " → " + newName
	}
	return strings.TrimSpace(op + " " + target)
}

// jsonIndexPlusOne returns the 1-indexed display string for an LSP line or
// character field. Integral JSON numbers bump directly with strconv.Itoa so
// callers avoid a float -> Sprintf string -> Atoi -> Itoa roundtrip and fmt's
// sync.Pool-backed formatter allocations; all other field shapes keep
// bumpIndex(jsonIntField(...)) semantics.
func jsonIndexPlusOne(m map[string]any, field string) string {
	if v, ok := m[field].(float64); ok && v == float64(int(v)) {
		return strconv.Itoa(int(v) + 1)
	}
	return bumpIndex(jsonIntField(m, field))
}

// bumpIndex converts a 0-indexed LSP line/character string to its 1-indexed
// display form, matching the path:line:col convention used by tool results.
// Non-numeric input is returned unchanged.
func bumpIndex(s string) string {
	if n, err := strconv.Atoi(s); err == nil {
		return strconv.Itoa(n + 1)
	}
	return s
}

// jsonStringField returns the string value of field in an already-decoded JSON
// object, or "" when m is nil or the field is absent/not a string.
func jsonStringField(m map[string]any, field string) string {
	if v, ok := m[field].(string); ok {
		return v
	}
	return ""
}

// formatReadFileArgsMap formats read arguments as path[:start][:end|+max].
func formatReadFileArgsMap(m map[string]any) string {
	path := jsonStringField(m, "path")
	start := jsonIntField(m, "start_line")
	end := jsonIntField(m, "end_line")
	maxLines := jsonIntField(m, "max_lines")
	if start == "" && end == "" && maxLines == "" {
		return path
	}
	parts := []string{path}
	if start != "" {
		parts = append(parts, start)
	} else {
		parts = append(parts, "1")
	}
	if end != "" {
		parts = append(parts, end)
	} else if maxLines != "" {
		parts = append(parts, "+"+maxLines)
	}
	return strings.Join(parts, ":")
}

// jsonIntField returns the formatted number/string value of an integer field
// from an already-decoded JSON object, or "" when absent or non-numeric.
func jsonIntField(m map[string]any, field string) string {
	switch v := m[field].(type) {
	case float64:
		if v == float64(int(v)) {
			return fmt.Sprintf("%d", int(v))
		}
		return fmt.Sprintf("%g", v)
	case string:
		return v
	}
	return ""
}

// formatDuration returns a concise human-readable duration string.
// Sub-second values show two decimals; seconds and up show one decimal.
func formatDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%.2fs", d.Seconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}
