// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools_test

import (
	"testing"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tools"
)

// TestAgentMCPToolDeclaredWhenWithholdingActive pins the user requirement that
// `mcp` is ON by default in the model's direct tool surface: even when other
// default-enabled tools (lsp, webfetch) trigger schema withholding, mcp's
// schema must be declared directly on the wire rather than withheld behind
// the `tool` proxy.
func TestAgentMCPToolDeclaredWhenWithholdingActive(t *testing.T) {
	set := []agentic.Tool{
		&tools.ReadFileTool{},
		&tools.BashTool{},
		&tools.AgentMCPTool{},
		&tools.WebFetchTool{},
		&tools.LSPTool{},
	}

	declared, withheld := agentic.PartitionWithheld(set)
	if containsString(withheld, "webfetch") || containsString(withheld, "lsp") {
		// Expected: withholding IS active on the default-eligible heavy tools,
		// so this test cannot pass vacuously via the below-threshold branch.
	} else {
		t.Fatalf("precondition: withholding must be active on lsp+webfetch, got withheld=%v", withheld)
	}
	if !containsString(declared, "mcp") {
		t.Errorf("PartitionWithheld declared = %v, want mcp declared directly", declared)
	}
	if containsString(withheld, "mcp") {
		t.Errorf("PartitionWithheld withheld = %v, mcp must not be withheld by default", withheld)
	}

	wire := agentic.NewToolRegistry(set).Schemas()
	found := false
	for _, s := range wire {
		if s.Name == "mcp" {
			found = true
		}
	}
	if !found {
		t.Errorf("wire registry Schemas() = %v, want mcp schema in wire tools array", namesOfSchemas(wire))
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func namesOfSchemas(schemas []agentic.ToolSchema) []string {
	out := make([]string, 0, len(schemas))
	for _, s := range schemas {
		out = append(out, s.Name)
	}
	return out
}
