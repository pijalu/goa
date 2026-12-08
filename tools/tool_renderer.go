// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"fmt"
	"strings"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/tuirender"
)

// ToolMetaRenderer renders the core `tool` proxy: the call line projects the
// INNER tool name and its arguments, so a proxied call reads like the call the
// model meant rather than an opaque `tool {...}`. Projection is display-only —
// the history keeps the call as emitted, and its result still matches the outer
// tool_call_id (append-only conversation rule).
type ToolMetaRenderer struct{}

var _ tuirender.ToolRenderer = (*ToolMetaRenderer)(nil)

// NewToolMetaRenderer creates the proxy renderer.
func NewToolMetaRenderer() *ToolMetaRenderer { return &ToolMetaRenderer{} }

// RenderCall renders the projected call line.
func (r *ToolMetaRenderer) RenderCall(args map[string]any, ctx tuirender.RenderContext) string {
	op := strings.ToLower(strings.TrimSpace(stringArg(args, "operation")))
	switch op {
	case "exec":
		return r.renderExec(args)
	case "search", "":
		return r.renderSearch(args)
	default:
		return rToolTitle("tool") + " " + rWarning(op)
	}
}

// renderExec projects "tool exec NAME {args}" onto the inner tool's own name.
func (r *ToolMetaRenderer) renderExec(args map[string]any) string {
	name := strings.TrimSpace(stringArg(args, "name"))
	if name == "" {
		name = "?"
	}
	detail := compactArgs(args["args"])
	line := rToolTitle(name)
	if detail != "" {
		line += " " + rMuted(detail)
	}
	return line
}

// renderSearch renders a discovery call.
func (r *ToolMetaRenderer) renderSearch(args map[string]any) string {
	query := strings.TrimSpace(stringArg(args, "query"))
	head := rToolTitle("tool") + " " + rMuted("search")
	if query == "" {
		return head + " " + rMuted("(catalog)")
	}
	return head + " " + rMuted(truncateOneLine(query, 100))
}

// RenderResult renders the proxy result body.
func (r *ToolMetaRenderer) RenderResult(output string, ctx tuirender.RenderContext) string {
	if output == "" {
		return ""
	}
	if ctx.Expanded {
		return output
	}
	lines := strings.Split(output, "\n")
	maxLines := previewLinesFromCtx(ctx, r.PreviewLines())
	if len(lines) <= maxLines {
		return output
	}
	return strings.Join(lines[:maxLines], "\n") + fmt.Sprintf("\n… %d more lines", len(lines)-maxLines)
}

// PreviewLines returns the collapsed line budget.
func (r *ToolMetaRenderer) PreviewLines() int { return 6 }

// HideResultWhenCollapsed keeps catalog/schema replies visible: they are the
// answer to the call, not incidental noise.
func (r *ToolMetaRenderer) HideResultWhenCollapsed() bool { return false }

// compactArgs renders the inner args slot on one line.
func compactArgs(raw any) string {
	if raw == nil {
		return ""
	}
	var s string
	switch v := raw.(type) {
	case string:
		s = strings.TrimSpace(v)
	case map[string]any, []any:
		s = fmt.Sprintf("%v", v)
	default:
		s = fmt.Sprintf("%v", v)
	}
	if s == "" || s == "{}" || s == "map[]" {
		return ""
	}
	return truncateOneLine(s, 120)
}

// truncateOneLine collapses whitespace and cuts to n visible columns.
func truncateOneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if ansi.Width(s) > n {
		return ansi.Truncate(s, n-3) + "..."
	}
	return s
}
