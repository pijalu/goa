// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal"
)

func TestNormalizeOrchestratorRoles(t *testing.T) {
	in := map[string]OrchestratorRole{
		"Orchestrator": {Model: "m1", Provider: "p1"},
		"Executor":     {Model: "m2", Provider: "p2", AllowedTools: []string{"read"}},
	}
	out := NormalizeOrchestratorRoles(in)
	if len(out) != 2 {
		t.Fatalf("expected 2 normalized roles, got %v", out)
	}
	if out["orchestrator"].Model != "m1" || out["executor"].Model != "m2" || out["executor"].Provider != "p2" {
		t.Fatalf("unexpected normalized map: %+v", out)
	}
	// Original map untouched.
	if _, ok := in["Orchestrator"]; !ok {
		t.Fatal("NormalizeOrchestratorRoles mutated input map")
	}
	if out == nil || NormalizeOrchestratorRoles(nil) != nil {
		t.Fatal("nil roles must stay nil")
	}
	// Exact lowercase key wins if both spellings exist.
	both := NormalizeOrchestratorRoles(map[string]OrchestratorRole{
		"executor": {Model: "exact"},
		"Executor": {Model: "mixed"},
	})
	if both["executor"].Model != "exact" || len(both) != 1 {
		t.Fatalf("expected exact lowercase binding to win, got %+v", both)
	}
}

func TestValidateRoles_CaseInsensitiveDuplicatesRejected(t *testing.T) {
	var ve internal.ValidationError
	validateRoles(&ve, "orchestrator.roles", map[string]OrchestratorRole{
		"orchestrator": {Model: "m"},
		"Orchestrator": {Model: "m"},
		"Executor":     {Model: "m"},
	}, nil, true)
	if !ve.HasErrors() || !strings.Contains(ve.Error(), "duplicate") {
		t.Fatalf("expected duplicate role name validation error, got: %v", ve.Error())
	}

	// Single mixed-case roles remain valid (user configs already carry them).
	ve = internal.ValidationError{}
	validateRoles(&ve, "orchestrator.roles", map[string]OrchestratorRole{
		"Orchestrator": {Model: "m"},
		"Executor":     {Model: "m"},
	}, nil, true)
	if ve.HasErrors() {
		t.Fatalf("mixed-case non-duplicate roles must validate cleanly, got: %v", ve.Error())
	}

	// Fanout/pipeline managed-role checks treat "Orchestrator" as the orchestrator role.
	if hasManagedOrchestratorRole(map[string]OrchestratorRole{"Orchestrator": {Model: "m"}}) {
		t.Fatal("capitalized Orchestrator alone must not count as a managed role")
	}
}
