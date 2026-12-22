// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/event"
)

func TestResolveOrchestrateConfig_NormalizesRoleCase(t *testing.T) {
	cfg := &config.Config{}
	cfg.Orchestrator.Templates = map[string]config.OrchestratorTemplate{
		"normal": {
			Topology: "hub",
			Roles: map[string]config.OrchestratorRole{
				"Orchestrator": {Model: "m1"},
				"Executor":     {Model: "m2"},
			},
		},
	}
	res, err := resolveTemplateOrchestrateConfig(cfg, "normal", "")
	if err != nil {
		t.Fatalf("resolveTemplateOrchestrateConfig: %v", err)
	}
	if _, ok := res.Config.Roles["orchestrator"]; !ok {
		t.Fatalf("template resolve missing lowercase orchestrator key: %v", res.Config.Roles)
	}
	if _, ok := res.Config.Roles["executor"]; !ok {
		t.Fatalf("template resolve missing lowercase executor key: %v", res.Config.Roles)
	}

	legacyCfg := &config.Config{ActiveModel: "m1"}
	legacyCfg.Orchestrator.Roles = map[string]config.OrchestratorRole{
		"Orchestrator": {Model: "m1"},
		"Executor":     {Model: "m2"},
	}
	lres, err := resolveLegacyOrchestrateConfig(legacyCfg, "")
	if err != nil {
		t.Fatalf("resolveLegacyOrchestrateConfig: %v", err)
	}
	if _, ok := lres.Config.Roles["orchestrator"]; !ok {
		t.Fatalf("legacy resolve missing lowercase orchestrator key: %v", lres.Config.Roles)
	}
	if hasNonOrchestratorRole(map[string]config.OrchestratorRole{"Orchestrator": {Model: "m1"}}) {
		t.Fatal("capitalized Orchestrator alone must not count as a non-orchestrator role")
	}
}

func TestOrchestrateStructureValidation_RejectsCaseDuplicates(t *testing.T) {
	cfg := &config.Config{}
	tmpl := config.OrchestratorTemplate{
		Topology: "hub",
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m1"},
			"Orchestrator": {Model: "m2"},
		},
	}
	err := validateOrchestrateTemplateStructure(cfg, "dup", tmpl)
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected duplicate role error, got %v", err)
	}
}

func TestEmitAgentFinished_IncludesFailureReason(t *testing.T) {
	bus := event.MakeBus(8, 8, 64, 8)
	ctx := core.Context{EventBus: bus}

	emitAgentFinished(ctx, orchestrator.Event{
		Type: orchestrator.EventAgentFinished, Role: "executor",
		Payload: map[string]any{"outcome": "crashed", "error": "LLM request failed: MissingSessionID"},
	})
	emitAgentFinished(ctx, orchestrator.Event{
		Type: orchestrator.EventAgentFinished, Role: "executor",
		Payload: map[string]any{"outcome": "ok"},
	})
	got := drainInterAgent(bus)
	if len(got) != 2 {
		t.Fatalf("expected 2 markers, got %d", len(got))
	}
	if !strings.Contains(got[0].Content, "MissingSessionID") {
		t.Fatalf("crashed marker omitted error reason: %q", got[0].Content)
	}
	if strings.Contains(got[1].Content, ":") {
		t.Fatalf("ok marker should stay concise: %q", got[1].Content)
	}
}
