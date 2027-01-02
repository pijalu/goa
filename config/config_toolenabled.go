// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import "gopkg.in/yaml.v3"

// ToolEnabledConfig holds the 20 `tools.enabled` switches. Sources of truth for
// shipped defaults: `config/configs/default.yaml`, `tools/registry.go`
// `ConfigurableTools()` Default fields, pinned by `config/tools_default_mirror_test.go`.
//
// Default-enabled configurable tools (ConfigurableTools() Default:true):
//   - In `tools.enabled` (this struct): `bg_exec`, `webfetch`, `lsp`, `mcp`,
//     `goal` (all `true`), and `ask_user_question` (inverted
//     `clarify_disabled: false`).
//   - Outside `tools.enabled`: `generate_image` via
//     `tools.image_generation.enabled: true` (additionally gated by having an
//     image-capable provider configured).
//
// All other 15 ConfigurableTools() entries ship Default:false: the 14 opt-IN
// fields of this struct (`delegate_to`, `memento`, `terminals`,
// `request_review`, `ssh_bash`, `verify`, `python`, `run_code`, `agent`,
// `agent_swarm`, `goa`, `todo_list`, `schedule`, `session`) plus `smartsearch`
// at `tools.smartsearch.enabled: false` (outside this struct; restart-only).
//
// Per-tool notes:
//   - `delegate_to`: `tools.enabled.delegate_to` defaults to false; effective
//     availability also follows agent-driven session state
//     (`cfgOn || (sessionOn && !explicitOff)`, internal/app/agent_driven_reconcile.go).
//     When enabled it is a direct non-deferred tool; team `delegation: off` denies calls.
//   - `goal`: defaults to true; the goal tool is always registered, even when
//     `tools.enabled.goal: false` (registerGoalTools). The false flag blocks ONLY
//     autonomous `create` when no goal exists (`--goal` also permits create).
//     All other goal actions and `create` while a goal exists keep working (newGoalTool).
//   - `ask_user_question`: enabled when `clarify_disabled` is false (default);
//     registered in interactive (non-headless) sessions only.
//   - `request_review`: `tools.enabled.request_review` defaults to false, also
//     reconciled with agent-driven session state (`cfgOn || (sessionOn && !explicitOff)`).
//     Deferred-eligible (behind the `tool` proxy when withheld). Team `review: gated`
//     runs internal gates without needing this tool.
//
// Direct vs deferred across all 22 ConfigurableTools() entries (when enabled/registered):
//   - Direct (non-deferred — do NOT implement `Deferred()`, 8 tools): `agent`,
//     `agent_swarm`, `goa`, `run_code`, `delegate_to`, `goal`, `ask_user_question`,
//     and `mcp`. They always appear in the declared tool list, never behind the
//     `tool` proxy search (though `tool` `exec` can also dispatch them).
//   - Deferred-eligible (implement `Deferred() bool` returning true, 14 tools):
//     `webfetch`, `lsp`, `smartsearch`, `generate_image`, `verify`, `python`,
//     `bg_exec`, `memento`, `terminals`, `request_review`, `ssh_bash`, `todo_list`,
//     and the family flags `schedule` (`schedule_create`/`schedule_delete`/
//     `schedule_list`) and `session` (`session_search`/`session_event_read`).
//     They sit behind the `tool` proxy whenever at least two deferred-eligible
//     tools are in the candidate set (`agentic.PartitionWithheld`,
//     `WithholdThreshold = 2`). On a fresh install the default deferred-eligible
//     set (`bg_exec`, `webfetch`, `lsp`, `run_skill`, plus `generate_image`
//     with an image-capable provider) already reaches that threshold.
type ToolEnabledConfig struct {
	BGExec        bool `yaml:"bg_exec"`
	DelegateTo    bool `yaml:"delegate_to"`
	Goal          bool `yaml:"goal"`
	Memento       bool `yaml:"memento"`
	Terminals     bool `yaml:"terminals"`
	RequestReview bool `yaml:"request_review"`
	SSHBash       bool `yaml:"ssh_bash"`
	WebFetch      bool `yaml:"webfetch"`
	// Verify controls the `verify` tool (run the test suite). Opt-IN: defaults
	// to false in the embedded default config; enable with `tools.enabled.verify: true`.
	Verify bool `yaml:"verify"`
	// PythonEnabled controls the embedded `python` gpython tool. Opt-IN:
	// defaults to false; enable with `tools.enabled.python: true`.
	PythonEnabled bool `yaml:"python"`
	// RunCode controls the `run_code` code-mode dispatch tool (gap TL7): a
	// Python program that performs multiple tool sub-calls through the same
	// guarded permission/jail path as direct calls. Opt-IN: defaults to false
	// (set in the embedded default config). Direct non-deferred tool when enabled
	// (RunCodeTool has no Deferred()).
	RunCode bool `yaml:"run_code"`
	// Agent controls the `agent` sub-agent tool. Opt-IN: defaults to false in
	// the embedded default config; when enabled it is a direct non-deferred tool.
	Agent bool `yaml:"agent"`
	// AgentSwarm controls the `agent_swarm` tool. Opt-IN: defaults to false
	// in the embedded default config; direct non-deferred tool when enabled.
	AgentSwarm bool `yaml:"agent_swarm"`
	// Goa controls the `goa` slash-command tool. Opt-IN: defaults to false
	// (set in the embedded default config). Direct non-deferred tool when enabled.
	Goa bool `yaml:"goa"`
	// LSP controls the `lsp` code-navigation tool (gopls definition/references/
	// hover/symbols). Opt-OUT: defaults to true (set in the embedded default
	// config) so the model gets precise navigation unless the user disables it
	// or the project has no language server.
	LSP bool `yaml:"lsp"`
	// Todo controls the standalone `todo_list` tool ("todo should be
	// available outside of goal"). Opt-IN: defaults to false (the embedded
	// default config ships it off — goal todos cover tracking while a goal is
	// active); enable with `tools.enabled.todo_list: true` or /tools. When a
	// goal is active the tool is linked to the goal's own todo list.
	Todo bool `yaml:"todo_list"`
	// ClarifyDisabled, when true, removes the ask_user_question tool from the
	// model's toolset (interactive sessions; headless never registers it). It is
	// an inverted flag: default.yaml explicitly states `clarify_disabled: false`
	// and the Go zero value is also false, both leaving ask_user_question ENABLED
	// by default (ConfigurableTools Default: true, Invert: true). Other flags
	// are not uniformly opt-IN either: goal, lsp, mcp, and webfetch also default
	// to true while most others default to false.
	ClarifyDisabled bool `yaml:"clarify_disabled"`
	// AgentMCP controls the `mcp` tool (drive MCP servers through the
	// agent-mcp daemon/library: list tools, call tools, read resources,
	// prompts, connect servers via config_add). Opt-OUT: defaults to true
	// (set in the embedded default config) with its schema declared directly
	// in the model's tool surface; disable with `tools.enabled.mcp: false`.
	AgentMCP bool `yaml:"mcp"`
	// Schedule gates the schedule_create/schedule_delete/schedule_list tool
	// family (persistent reminders stored in <project>/.goa/schedule/jobs.json,
	// surviving restarts and sessions within the project). Opt-IN: defaults to
	// false per the minimal default tool set; enable with
	// `tools.enabled.schedule: true` or /tools.
	Schedule bool `yaml:"schedule"`
	// Session gates the session_search/session_event_read tool family
	// (read-only recall over prior sessions). Opt-IN: defaults to false per
	// the minimal default tool set; enable with `tools.enabled.session: true`
	// or /tools.
	Session bool `yaml:"session"`
	// set records which fields were explicitly present in YAML so deep merges
	// can override earlier layers only for those keys.
	set map[string]bool
}

// UnmarshalYAML implements yaml.Unmarshaler and records which keys were set.
func (t *ToolEnabledConfig) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return nil
	}
	type raw ToolEnabledConfig
	var r raw
	if err := node.Decode(&r); err != nil {
		return err
	}
	*t = ToolEnabledConfig(r)
	t.set = make(map[string]bool)
	for i := 0; i < len(node.Content); i += 2 {
		t.set[node.Content[i].Value] = true
	}
	return nil
}

// SetEnabled sets the named tool flag and marks it as explicitly configured.
func (t *ToolEnabledConfig) SetEnabled(name string, value bool) {
	if ptr := t.fieldPtr(name); ptr != nil {
		*ptr = value
	}
	if t.set == nil {
		t.set = make(map[string]bool)
	}
	t.set[name] = true
}

// GetEnabled returns the enabled flag for a known tool name, or false for
// unknown names.
func (t *ToolEnabledConfig) GetEnabled(name string) bool {
	if ptr := t.fieldPtr(name); ptr != nil {
		return *ptr
	}
	return false
}

// fieldPtr returns a pointer to the boolean field for the given tool name.
func (t *ToolEnabledConfig) fieldPtr(name string) *bool {
	fields := map[string]*bool{
		"bg_exec":          &t.BGExec,
		"delegate_to":      &t.DelegateTo,
		"goal":             &t.Goal,
		"memento":          &t.Memento,
		"terminals":        &t.Terminals,
		"request_review":   &t.RequestReview,
		"ssh_bash":         &t.SSHBash,
		"webfetch":         &t.WebFetch,
		"verify":           &t.Verify,
		"python":           &t.PythonEnabled,
		"run_code":         &t.RunCode,
		"agent":            &t.Agent,
		"agent_swarm":      &t.AgentSwarm,
		"goa":              &t.Goa,
		"lsp":              &t.LSP,
		"todo_list":        &t.Todo,
		"clarify_disabled": &t.ClarifyDisabled,
		"mcp":              &t.AgentMCP,
		"schedule":         &t.Schedule,
		"session":          &t.Session,
	}
	return fields[name]
}

// ApplyTo copies explicitly set flags from t into target.
func (t *ToolEnabledConfig) ApplyTo(target *ToolEnabledConfig) {
	if t.set == nil || target == nil {
		return
	}
	for name := range t.set {
		if srcPtr := t.fieldPtr(name); srcPtr != nil {
			if dstPtr := target.fieldPtr(name); dstPtr != nil {
				*dstPtr = *srcPtr
			}
		}
	}
	if target.set == nil {
		target.set = make(map[string]bool)
	}
	for k := range t.set {
		target.set[k] = true
	}
}

// EditConfig controls edit tool behavior.
