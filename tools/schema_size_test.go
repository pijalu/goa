// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools_test

import (
	"encoding/json"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tools/ask"
	"github.com/pijalu/goa/tools/goal"
	"github.com/pijalu/goa/tools/swarm"
	"github.com/pijalu/goa/tools/todo"
)

// Build-time context guard (recontext, specs/recontext-plan.md): tool schema
// text is sent to the LLM with EVERY request, so its size is capped here.
// This is a CI check only — Goa never refuses to run at runtime because
// context grew; user-added tools/skills may legitimately add context.
//
// If this test fails because you intentionally grew a description, shrink it
// first; raise a ceiling only with a recontext-plan update and a measured
// justification.
//
// defaultToolSet mirrors the tools registered at runtime (internal/app
// bootstrap.go + subsystems.go) plus every config-toggleable tool that can be
// enabled without code changes, so the guard is an upper bound on the default
// per-request payload. Tools registered unconditionally (agent, goa, goal,
// todo_list) are included; tools that are never registered as agent tools
// (plan, plan_mode, task_outcome — worker/plan-mode only) are excluded.
// Dynamic tool namespaces (MCP servers, user skills via skill_runner) are
// intentionally unguarded — they vary per project.

const (
	// maxToolDescriptionChars caps each tool's Schema().Description. The goal
	// tool is the sole exception (its description is the goal-system spec).
	maxToolDescriptionChars = 500
	// maxGoalDescriptionChars caps the goal tool description (spec-grade).
	maxGoalDescriptionChars = 3600
	// maxToolProxyDescriptionChars caps the core `tool` proxy description. Its
	// text is constant (no live catalog — see tools/tool.go rule on the wire
	// surface), so the bound is a plain description budget.
	maxToolProxyDescriptionChars = 600
	// maxToolSchemaJSONBytes caps the total JSON payload (description +
	// parameter schema) of each non-goal tool, so parameter-schema bloat is
	// bounded too — the per-description cap alone does not catch it.
	maxToolSchemaJSONBytes = 2500
	// maxGoalSchemaJSONBytes caps the goal tool's total JSON payload; its
	// parameter surface (11 actions) is inherently larger than other tools.
	maxGoalSchemaJSONBytes = 5000
	// maxToolProxySchemaJSONBytes caps the proxy's total JSON payload
	// (description + the four-field parameter schema). The catalog it serves
	// rides in a search RESULT, never here.
	maxToolProxySchemaJSONBytes = 1400
	// maxTotalSchemaJSONBytes caps the combined JSON payload of the default
	// tool set (descriptions + parameter schemas).
	//
	// Back to 22000: the ceiling now guards the DECLARED payload, the only one
	// the request ships. The core `tool` primitive (bugs.md B57) is always
	// declared (~1.0KB) and it REPLACED the retired loader schema (~0.6KB)
	// plus the eager schemas of every withheld tool, so the old number holds.
	maxTotalSchemaJSONBytes = 22000
)

func defaultToolSet() []agentic.Tool {
	list := []agentic.Tool{
		&tools.ReadFileTool{},
		&tools.WriteFileTool{},
		&tools.EditFileTool{},
		&tools.SearchTool{},
		&tools.LSPTool{},
		&tools.BashTool{},
		&tools.TerminalsTool{},
		&tools.PythonTool{},
		&tools.WebFetchTool{},
		&tools.AgentMCPTool{},
		&tools.BGExecTool{},
		&tools.MementoTool{},
		&tools.ReadMediaFileTool{},
		&tools.SmartSearchTool{},
		&tools.SSHBashTool{},
		&tools.VerifyTool{},
		&ask.AskUserQuestionTool{},
		&goal.GoalTool{},
		&swarm.AgentSwarmTool{},
		&todo.TodoListTool{},
		// Registered unconditionally at runtime (subsystems.go / bootstrap.go).
		&multiagent.AgentTool{},
		&core.GoaCommandTool{},
		// Session query tools are always registered (registerSessionQueryTools).
		&tools.SessionSearchTool{},
		&tools.SessionEventReadTool{},
		// Agent-driven tools are config-toggleable without code changes
		// (registerAgentDrivenTools).
		&multiagent.RequestReviewTool{},
		&multiagent.DelegateTool{},
	}
	// The `tool` proxy is registered last at runtime (it reads the live
	// registry), so mirror that here: build a registry over the whole set and
	// append the proxy.
	reg := tools.NewToolRegistry()
	for _, t := range list {
		reg.Register(t)
	}
	return append(list, tools.NewToolMetaTool(reg, 0))
}

func TestToolDescriptionSizeCeilings(t *testing.T) {
	for _, tl := range defaultToolSet() {
		s := tl.Schema()
		ceiling := maxToolDescriptionChars
		switch s.Name {
		case "goal":
			ceiling = maxGoalDescriptionChars
		case tools.ToolMetaName:
			// The proxy is the one tool whose description is deliberately
			// larger: it must teach both operations without embedding state.
			ceiling = maxToolProxyDescriptionChars
		}
		if len(s.Description) > ceiling {
			t.Errorf("tool %q description = %d chars, ceiling %d — tool descriptions are sent with every LLM request; keep them dense",
				s.Name, len(s.Description), ceiling)
		}
		if len(s.Description) == 0 {
			t.Errorf("tool %q has an empty description", s.Name)
		}
	}
}

func TestPerToolSchemaJSONCeiling(t *testing.T) {
	for _, tl := range defaultToolSet() {
		s := tl.Schema()
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("marshal %s: %v", s.Name, err)
		}
		ceiling := maxToolSchemaJSONBytes
		switch s.Name {
		case "goal":
			ceiling = maxGoalSchemaJSONBytes
		case tools.ToolMetaName:
			// The proxy carries four properties (operation/query/name/args).
			ceiling = maxToolProxySchemaJSONBytes
		}
		if len(b) > ceiling {
			t.Errorf("tool %q schema = %d JSON bytes total, ceiling %d — description AND parameter schema ship with every LLM request; keep both dense",
				s.Name, len(b), ceiling)
		}
	}
}

func TestTotalToolSchemaJSONCeiling(t *testing.T) {
	total := schemaBytes(t, wireSchemas(t))
	if total > maxTotalSchemaJSONBytes {
		t.Errorf("wire tool schemas = %d JSON bytes total, ceiling %d — this payload ships with every LLM request",
			total, maxTotalSchemaJSONBytes)
	}
	t.Logf("wire tool schemas: %d JSON bytes (~%d tokens)", total, total/4)
}

// wireSchemas returns the schemas the provider request actually declares for
// the default tool set: everything that is not withheld. It is the payload the
// total ceiling guards.
func wireSchemas(t *testing.T) []agentic.ToolSchema {
	t.Helper()
	return agentic.NewToolRegistry(defaultToolSet()).Schemas()
}

// schemaBytes is the combined marshalled size of schemas.
func schemaBytes(t *testing.T, schemas []agentic.ToolSchema) int {
	t.Helper()
	total := 0
	for _, s := range schemas {
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("marshal %s: %v", s.Name, err)
		}
		total += len(b)
	}
	return total
}

// TestWithheldToolSchemaCeiling asserts that the partition is real: tools
// marked Deferred keep their schemas off the wire surface, so the per-request
// payload is the declared block alone (plus the constant `tool` proxy), and
// every withheld tool stays reachable through that proxy. The declared payload
// must be measurably smaller than the full set — the point of withholding.
func TestWithheldToolSchemaCeiling(t *testing.T) {
	full := 0
	for _, tl := range defaultToolSet() {
		full += schemaBytes(t, []agentic.ToolSchema{tl.Schema()})
	}

	// Build the agentic registry over the same set: enough tools declare
	// Deferred, so the partition must withhold them.
	reg := agentic.NewToolRegistry(defaultToolSet())

	// Verify withholding actually activated: at least one schema is off the
	// wire surface.
	first := reg.Schemas()
	if len(first) >= len(defaultToolSet()) {
		t.Fatalf("withholding did not activate: partitioned view has %d schemas, full set %d (deferred count < threshold)",
			len(first), len(defaultToolSet()))
	}

	partitioned := schemaBytes(t, first)

	// The partitioned view must be measurably smaller (goal: drop the ~22KB
	// full payload toward the declared core set). Use a clear relative margin
	// so the guard is about the win, not a fixed number that drifts as
	// descriptions evolve.
	const minRelativeDrop = 0.15
	if partitioned > int(float64(full)*(1-minRelativeDrop)) {
		t.Errorf("withheld partition = %d JSON bytes vs full %d (drop %.1f%%) — withholding requires a measurable drop (≥%.0f%%)",
			partitioned, full, 100*float64(full-partitioned)/float64(full), 100*minRelativeDrop)
	}
	t.Logf("full tool schemas: %d JSON bytes; partitioned (declared): %d bytes (drop %.1f%%)",
		full, partitioned, 100*float64(full-partitioned)/float64(full))
}
