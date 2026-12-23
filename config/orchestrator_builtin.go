// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

// ModelMain is the role model sentinel that binds a role to the active session
// model at run start. Keeping it out of persisted role resolutions lets the
// same template follow whichever model the user selected for the session.
const ModelMain = "main"

// BuiltinDefaultTemplateID is the template ID of the shipped built-in template.
const BuiltinDefaultTemplateID = "default"

// BuiltinOrchestratorTemplate returns the shipped hub template
// (orchestrator -> executor -> reviewer) bound to the session's main model.
// Prompts specialize each role while the framework's system prompts keep the
// tool, delegation, and STATUS handoff contracts.
func BuiltinOrchestratorTemplate() OrchestratorTemplate {
	return OrchestratorTemplate{
		Topology:  OrchestratorTopologyHub,
		EntryRole: "orchestrator",
		Roles: map[string]OrchestratorRole{
			"orchestrator": {
				Model: ModelMain,
				Prompt: "Own the user objective end to end as coordinator. " +
					"Clarify scope from the repository first, break the objective into concrete, ordered work items, " +
					"and delegate implementation to the executor role rather than editing code yourself. " +
					"After each implementation handoff, delegate verification and review to the reviewer role with the exact scope and acceptance criteria. " +
					"If review or tests report STATUS: ISSUES, send the specific findings back to executor with rework instructions and re-review. " +
					"Only report completion to the user once executor verification and reviewer checks agree that acceptance criteria are met, " +
					"or report STATUS: BLOCKED with the exact blocker when progress is impossible.",
			},
			"executor": {
				Model: ModelMain,
				Prompt: "Implement the concrete task delegated by the orchestrator in the workspace. " +
					"Follow existing code conventions and keep changes scoped to the delegated acceptance criteria. " +
					"Run focused tests and build/static checks covering your changes and fix failures you introduce before finishing. " +
					"Report exact files and symbols changed, the exact verification commands and their results, and any remaining risks in your STATUS handoff. " +
					"Never mark STATUS: PASS when required checks were skipped or failing without explaining why.",
			},
			"reviewer": {
				Model:        ModelMain,
				AllowedTools: []string{"read", "grep", "glob", "search", "lsp", "smartsearch", "webfetch"},
				Prompt: "Review the implementation against the delegated objective and acceptance criteria using read-only inspection only. " +
					"Do not edit, create, or delete files and do not run mutating commands. " +
					"Inspect the changed code, check for logic bugs, missing edge cases, regressions, and missing tests, and verify that executor's reported checks cover the change. " +
					"Report STATUS: PASS (or APPROVE) only when no blocking issues remain; otherwise report STATUS: ISSUES (or CHANGES_REQUESTED) " +
					"with a complete, prioritized list of findings (file/symbol, problem, suggested fix) so executor can address every item.",
			},
		},
	}
}

// EffectiveOrchestratorTemplates returns a fresh catalog containing user
// templates (deep-cloned) plus the built-in "default" template unless the user
// already defines a template with that ID. It never mutates oCfg.
func EffectiveOrchestratorTemplates(oCfg OrchestratorConfig) map[string]OrchestratorTemplate {
	out := make(map[string]OrchestratorTemplate, len(oCfg.Templates)+1)
	for id, tmpl := range oCfg.Templates {
		out[id] = tmpl.Clone()
	}
	if _, exists := oCfg.Templates[BuiltinDefaultTemplateID]; !exists {
		out[BuiltinDefaultTemplateID] = BuiltinOrchestratorTemplate()
	}
	return out
}

// ResolveEntryRole returns the canonical hub role that receives the user
// request. Callers pass the resolved role map for a run; oCfg.Defaults.EntryRole
// carries the template's entry_role when a template set one (otherwise the
// global defaults.entry_role). When the configured role is absent from roles,
// it falls back to "orchestrator".
func ResolveEntryRole(oCfg OrchestratorConfig, roles map[string]OrchestratorRole) string {
	want := CanonicalOrchestratorRoleName(oCfg.Defaults.EntryRole)
	if want != "" {
		for name := range roles {
			if CanonicalOrchestratorRoleName(name) == want {
				return want
			}
		}
	}
	return "orchestrator"
}
