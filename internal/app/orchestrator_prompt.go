// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"text/template"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/prompts"
)

// coordinatorReadOnlyCandidates are pool tool names considered read-only
// inspection tools for a coordinator when role allowed_tools is not set.
// Mutating or code-execution tools (bash, edit, write, python, ...) are
// deliberately excluded: implementation belongs to delegated specialists.
var coordinatorReadOnlyCandidates = []string{
	"glob", "grep", "lsp", "read", "read_media_file", "search", "smartsearch", "webfetch",
}

// toolsForRole resolves the pool-level AllowedTools list for an orchestration
// role. A coordinator without explicit allowed_tools gets only the read-only
// inspection tools present in poolTools (orchestration tools delegate/rework/
// ask_user are attached to the coordinator handle directly, outside the pool).
// An explicit allowed_tools list is always honored verbatim. Specialists keep
// their configured allowed_tools (nil/empty = unrestricted pool tools).
func toolsForRole(allowed, poolTools []string, isCoordinator bool) []string {
	if len(allowed) > 0 {
		return append([]string(nil), allowed...)
	}
	if !isCoordinator {
		return nil
	}
	inPool := make(map[string]bool, len(poolTools))
	for _, name := range poolTools {
		inPool[name] = true
	}
	out := make([]string, 0, len(coordinatorReadOnlyCandidates))
	for _, name := range coordinatorReadOnlyCandidates {
		if inPool[name] {
			out = append(out, name)
		}
	}
	return out
}

// defaultRoleFocus returns built-in per-role guidance keyed by canonical role
// name. Custom role instructions (inline prompt or role file) are appended
// separately by hub_specialist.md so they never overwrite this focus.
func defaultRoleFocus(role string) string {
	role = config.CanonicalOrchestratorRoleName(role)
	switch role {
	case "executor", "coder":
		return "## Role focus\n\nYou implement the code changes assigned by the coordinator. Read the relevant files before editing, make focused changes that follow existing project conventions, and verify your work with the project's build, lint, and test commands. Do not expand scope into unrelated refactors."
	case "reviewer":
		return "## Role focus\n\nYou review code and verify claims against the actual repository state. Use your tools to inspect changed files and run non-mutating checks; report concrete defects with exact file paths, symbols, and reasoning. Do not rewrite the implementation yourself unless explicitly asked."
	case "planner":
		return "## Role focus\n\nYou analyze requirements and the existing codebase to produce an actionable implementation plan: exact files to touch, key symbols, step order, risks, and verification criteria. Ground every step in files you actually read."
	case "tester", "qa":
		return "## Role focus\n\nYou validate behavior against the objective: identify the relevant test suites and checks, run them, and report exact commands, pass/fail results, and minimal reproduction steps for every failure."
	default:
		return "## Role focus\n\nYou are a domain specialist. Complete only the task delegated to you, stay within its stated scope and constraints, and use your tools to produce concrete, verifiable results."
	}
}

// roleDescription summarizes a role for tool descriptions and roster listings:
// the first line of its configured prompt when set, else a built-in summary.
func roleDescription(role string, prompt string) string {
	if trimmed := strings.TrimSpace(prompt); trimmed != "" {
		line := firstLineRunes(trimmed, 140)
		line = strings.TrimSpace(strings.TrimLeft(line, "#"))
		if line != "" {
			return line
		}
	}
	switch config.CanonicalOrchestratorRoleName(role) {
	case "orchestrator":
		return "coordinates the team, delegates work, and synthesizes results"
	case "executor", "coder":
		return "implements assigned code changes and verifies them"
	case "reviewer":
		return "reviews changes against the objective and reports concrete issues"
	case "planner":
		return "investigates the codebase and produces an implementation plan"
	case "tester", "qa":
		return "runs tests and reports exact results and failures"
	default:
		return "specialist role (no custom prompt set)"
	}
}

// specialistRoleRoster renders a deterministic `- role: description` roster of
// all configured specialist roles (every role except coordinator).
func specialistRoleRoster(roles map[string]config.OrchestratorRole, coordinator string) string {
	norm := config.NormalizeOrchestratorRoles(roles)
	coordinator = config.CanonicalOrchestratorRoleName(coordinator)
	names := make([]string, 0, len(norm))
	for name := range norm {
		if name == coordinator {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for i, name := range names {
		if i > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "- %s: %s", name, roleDescription(name, norm[name].Prompt))
	}
	return b.String()
}

// coordinatorPromptSpec carries the inputs for the coordinator system prompt.
type coordinatorPromptSpec struct {
	Role         string
	PromptDir    string
	InlinePrompt string
	Roles        map[string]config.OrchestratorRole
	BaseContext  string
}

// orchestratorSystemPrompt renders the static system prompt for the
// request-receiving (coordinator) role: hub workflow + handoff contract from
// hub_orchestrator.md, the coordinator's OWN role instructions (inline prompt or
// role file), and the base project/tool context. Never uses specialistSystemPrompt
// so coordinator instructions never leak into specialist prompts and vice versa.
func orchestratorSystemPrompt(spec coordinatorPromptSpec) string {
	role := config.CanonicalOrchestratorRoleName(spec.Role)
	instructions := roleInstructions(role, spec.PromptDir, spec.InlinePrompt)
	data := map[string]any{
		"Coordinator":  role,
		"Role":         role,
		"Objective":    "",
		"Roles":        specialistRoleRoster(spec.Roles, role),
		"Instructions": instructions,
	}
	tplText, loadErr := prompts.LoadOrchestratePrompt("hub_orchestrator", spec.PromptDir)
	rendered := ""
	if loadErr == nil {
		if t, err := template.New("hub_orchestrator").Parse(tplText); err == nil {
			var buf strings.Builder
			if err := t.Execute(&buf, data); err == nil {
				rendered = strings.TrimSpace(buf.String())
			}
		}
	}
	if rendered == "" {
		rendered = "You are the coordinator (\"" + role + "\") of a multi-agent coding team. Plan the work, delegate implementation to specialists with self-contained briefs via `delegate`, revise via `rework`, ask clarifying questions via `ask_user`, review results, and finish with an honest evidence-based summary. Do not finalize while required sub-tasks remain."
	}
	// Guarantee the role's own prompt reaches the model even when a user
	// override of hub_orchestrator.md omits the {{.Instructions}} placeholder.
	if instructions != "" && !strings.Contains(tplText, ".Instructions") {
		rendered += "\n\nYour role instructions:\n\n" + instructions
	}
	if base := strings.TrimSpace(spec.BaseContext); base != "" {
		rendered += "\n\n" + base
	}
	return rendered
}

// defaultWorkspaceScope builds the minimal fallback workspace scope block used
// when no full base prompt builder is wired (unit tests, custom hosts).
func defaultWorkspaceScope() string {
	wd, err := os.Getwd()
	if err != nil || wd == "" {
		return ""
	}
	return fmt.Sprintf("<workspace_scope>\nWorking directory: %s\nAll relative file paths resolve against this directory.\n</workspace_scope>", wd)
}

// buildOrchestratorBaseContext assembles the shared project/tool context given
// to every orchestration role: tool usage rules, AGENTS.md project context, and
// working-directory scope. Excludes the interactive coder mode prompt so role
// prompts (not a fixed mode persona) define each role's behavior. Computed once
// per agent creation so the system prompt is byte-identical across turns.
func buildOrchestratorBaseContext(subs *subsystems) string {
	if subs == nil {
		return defaultWorkspaceScope()
	}
	var parts []string
	if tu := strings.TrimSpace(buildToolUsageSection(subs)); tu != "" {
		parts = append(parts, tu)
	}
	if len(subs.contextFiles) > 0 {
		parts = append(parts, renderContextFiles(subs.contextFiles))
	}
	dir := subs.projectDir
	if dir == "" {
		if wd, err := os.Getwd(); err == nil {
			dir = wd
		}
	}
	if dir != "" {
		parts = append(parts, fmt.Sprintf("<workspace_scope>\nWorking directory: %s\nAll relative file paths resolve against this directory. Keep changes within this directory unless the user explicitly asks otherwise.\n</workspace_scope>", dir))
	}
	return strings.Join(parts, "\n\n")
}
