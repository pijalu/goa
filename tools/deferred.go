// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

// Deferred marker methods: these tools' schemas are kept out of the request's
// tool array so the fixed per-request payload stays small. They remain
// registered and executable — the model reaches them through the core `tool`
// proxy (operation="exec"), whose own schema is constant, so using one never
// changes the request's tool array. See docs/plans/context-usage-tool-skills-
// review.md P1 and bugs.md B57.
//
// The set is the "opt-in-heavy" tool family: tools that are rarely needed on
// every request yet still ship multi-hundred-byte schemas. Core tools
// (read/write/edit/bash/search/ask/goal) stay declared; heavier optional tools,
// including lsp, verify, run_skill, and python, are withheld.

func (*TerminalsTool) Deferred() bool        { return true }
func (*WebFetchTool) Deferred() bool         { return true }
func (*BGExecTool) Deferred() bool           { return true }
func (*MementoTool) Deferred() bool          { return true }
func (*SmartSearchTool) Deferred() bool      { return true }
func (*SSHBashTool) Deferred() bool          { return true }
func (*SessionSearchTool) Deferred() bool    { return true }
func (*SessionEventReadTool) Deferred() bool { return true }
func (*VerifyTool) Deferred() bool           { return true }

// Schedule tools (schedule_create/delete/list): rarely used — reminders are
// created at most a few times per session — yet their schemas ship on every
// request. Withheld per the 2026-08-21 bugs.md feature request; the model runs
// them through the `tool` proxy (name=schedule_create, args={...}). This
// deliberately reverses the 2026-08-17 NOT-A-BUG decision that pinned them
// eager.
func (*ScheduleCreateTool) Deferred() bool { return true }
func (*ScheduleDeleteTool) Deferred() bool { return true }
func (*ScheduleListTool) Deferred() bool   { return true }

// Python joins the withheld set: its schema is one of the heaviest non-goal
// payloads shipped on every request, yet bash covers trivial scripting until
// real Python is needed. The model runs it through the `tool` proxy
// (name=python); the registry still serves it by name like any other tool.
func (*PythonTool) Deferred() bool { return true }

// Note: AgentMCPTool (mcp) deliberately does NOT implement Deferred. It is
// enabled by default (tools.enabled.mcp) and ships its schema directly in the
// default request tool array (user requirement: mcp on by default); opt out
// with tools.enabled.mcp: false or /tools:mcp:off.
