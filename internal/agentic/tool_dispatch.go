// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"context"
	"fmt"
)

// ToolDispatcher re-enters the agent's guarded tool pipeline for one nested
// tool sub-call (gap TL7 run_code code-mode dispatch). It is the exact same
// entry point a direct tool call traverses — executeToolWithResult → runTool —
// including guard policy, solo policy, user confirmation, registry lookup, and
// tool execution, so a nested sub-call can never bypass the permission/jail
// path used for direct calls.
type ToolDispatcher func(ctx context.Context, name, input, callID string) (ToolResult, error)

type toolDispatcherCtxKey struct{}

// WithToolDispatcher returns a context carrying a nested tool dispatcher.
// The agent injects it into the execution context of a nested-capable tool
// (run_code) so sub-calls re-enter the complete guarded pipeline.
func WithToolDispatcher(ctx context.Context, d ToolDispatcher) context.Context {
	return context.WithValue(ctx, toolDispatcherCtxKey{}, d)
}

// ToolDispatcherFrom returns the nested tool dispatcher carried by ctx, if any.
func ToolDispatcherFrom(ctx context.Context) (ToolDispatcher, bool) {
	d, ok := ctx.Value(toolDispatcherCtxKey{}).(ToolDispatcher)
	return d, ok
}

// DefaultToolDepth is the fallback cap on nested tool-proxy hops. A chain is
// tool(exec) → inner tool → (nested dispatch) → tool(exec) → …; the cap stops
// runaway recursion through run_code or any other nested-capable tool, which the
// per-call self-name refusal (dispatchSubCalls) cannot see. The configured value
// (tools.tool.max_chain_depth) overrides it; 0 means "use this default".
const DefaultToolDepth = 4

type toolDepthCtxKey struct{}

// WithToolDepth returns a context carrying the current tool-proxy chain depth.
// A proxy tool must set depth+1 on the context it hands to the nested
// dispatcher: dispatchSubCalls forwards that context into the inner tool, so
// the depth travels with the chain instead of living in mutable state.
func WithToolDepth(ctx context.Context, depth int) context.Context {
	return context.WithValue(ctx, toolDepthCtxKey{}, depth)
}

// ToolDepthFrom returns the tool-proxy chain depth carried by ctx (0 when the
// call is not nested).
func ToolDepthFrom(ctx context.Context) int {
	depth, _ := ctx.Value(toolDepthCtxKey{}).(int)
	return depth
}

// CheckToolDepth enforces the proxy chain cap carried by ctx: it returns nil
// while the chain is still below limit and a refusal error once it is not, so a
// proxy tool refuses to extend the chain instead of recursing. limit <= 0 means
// DefaultToolDepth. The refusal names the cap so the model stops nesting.
func CheckToolDepth(ctx context.Context, limit int) error {
	if limit <= 0 {
		limit = DefaultToolDepth
	}
	if depth := ToolDepthFrom(ctx); depth >= limit {
		return fmt.Errorf("tool chain-depth cap reached (%d): refusing further nested dispatch", limit)
	}
	return nil
}
