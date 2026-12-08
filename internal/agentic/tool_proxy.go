// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

// ToolProxy is implemented by a tool that displaces another tool call: the
// model calls the proxy by name, and the proxy executes a DIFFERENT tool named
// in its own arguments (the core `tool` primitive is the only implementation —
// bugs.md B57).
//
// The agent boundary treats such a call as transparent: the outer hop is not
// hooked, confirmed, or annotated — the inner call named in the arguments is.
// Without that, every proxy dispatch would fire tool-call:pre/post and a
// confirmation prompt twice (once for `tool`, once for the real tool), and the
// loop controller would read the proxy's hints instead of the inner tool's, so
// a one-shot tool reached through the proxy would lose its one-shot semantics.
//
// A proxy is NOT a way around the guarded pipeline: the inner call re-enters
// executeToolWithResult → runTool with its own name and arguments, so guard
// policy, solo policy, confirmation, jail, hooks, and registry lookup all run
// for the tool that actually executes.
//
// History is unaffected by the transparency: the emitted call is the outer one,
// its result pairs with the outer ToolCallID, and the conversation stays
// append-only (Hard Rule 7). Projection is display- and hint-level only.
type ToolProxy interface {
	Tool
	// ProxyTarget reports the tool name and arguments this call actually
	// executes. ok is false when the call is not a dispatch at all (a discovery
	// request such as `tool{operation:"search"}`), in which case the call is
	// treated as an ordinary tool call.
	ProxyTarget(name, input string) (innerName, innerArguments string, ok bool)
}

// proxyTarget resolves the inner call a proxy tool displaces, if any. A tool
// that is not registered or does not implement ToolProxy answers false, so the
// caller keeps the ordinary (non-transparent) path.
func (a *Agent) proxyTarget(name, input string) (string, string, bool) {
	if a.reg == nil {
		return "", "", false
	}
	tool, ok := a.reg.Get(name)
	if !ok {
		return "", "", false
	}
	proxy, ok := tool.(ToolProxy)
	if !ok {
		return "", "", false
	}
	innerName, innerArgs, ok := proxy.ProxyTarget(name, input)
	if !ok || innerName == "" || innerName == name {
		return "", "", false
	}
	return innerName, innerArgs, true
}

// projectToolCallEvent rewrites an EventToolCall to name the tool that actually
// executes: a proxy dispatch surfaces the INNER tool name and arguments, which
// is what observers (TUI, logs, plugin streams) must render. The emitted call
// is preserved in EmittedToolName/EmittedToolInput so history reconstruction
// keeps what the model sent (append-only transcript pairing by ToolCallID).
//
// The ToolCallID is never touched: the projected event still identifies the
// outer call, so the matching result finds it.
func (a *Agent) projectToolCallEvent(ev OutputEvent) OutputEvent {
	innerName, innerArgs, ok := a.proxyTarget(ev.ToolName, ev.ToolInput)
	if !ok {
		return ev
	}
	ev.EmittedToolName = ev.ToolName
	ev.EmittedToolInput = ev.ToolInput
	ev.ToolName = innerName
	ev.ToolInput = innerArgs
	return ev
}
