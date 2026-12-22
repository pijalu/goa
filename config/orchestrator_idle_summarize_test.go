// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"testing"

	"github.com/pijalu/goa/internal"
	"gopkg.in/yaml.v3"
)

func intPtrOrch(v int) *int { return &v }

// TestOrchestratorIdleSummarizeSeconds_MergeCloneAndYAML pins pointer semantics:
// nil inherits (default 300s in runtime resolution), explicit 0 disables, merge
// and Clone never alias the pointer.
func TestOrchestratorIdleSummarizeSeconds_MergeCloneAndYAML(t *testing.T) {
	var yamlCfg OrchestratorConfig
	if err := yaml.Unmarshal([]byte("defaults:\n  idle_summarize_seconds: 0\n"), &yamlCfg); err != nil {
		t.Fatalf("yaml unmarshal: %v", err)
	}
	if yamlCfg.Defaults.IdleSummarizeSeconds == nil || *yamlCfg.Defaults.IdleSummarizeSeconds != 0 {
		t.Fatalf("explicit YAML 0 must decode as pointer to 0, got %+v", yamlCfg.Defaults.IdleSummarizeSeconds)
	}

	base := &Config{Orchestrator: OrchestratorConfig{Defaults: OrchestratorDefaultsConfig{IdleSummarizeSeconds: intPtrOrch(300)}}}
	over := &Config{Orchestrator: OrchestratorConfig{Defaults: OrchestratorDefaultsConfig{IdleSummarizeSeconds: intPtrOrch(0)}}}
	base.mergeOrchestrator(over)
	if got := base.Orchestrator.Defaults.IdleSummarizeSeconds; got == nil || *got != 0 {
		t.Fatalf("merge explicit 0 lost: %v", got)
	}
	*over.Orchestrator.Defaults.IdleSummarizeSeconds = 999
	if *base.Orchestrator.Defaults.IdleSummarizeSeconds != 0 {
		t.Fatal("merge aliased source pointer")
	}

	cloned := base.Orchestrator.Clone()
	*cloned.Defaults.IdleSummarizeSeconds = 77
	if *base.Orchestrator.Defaults.IdleSummarizeSeconds != 0 {
		t.Fatal("Clone aliased IdleSummarizeSeconds pointer")
	}

	// Unset override leaves inherited non-nil value untouched.
	inherited := &Config{Orchestrator: OrchestratorConfig{Defaults: OrchestratorDefaultsConfig{IdleSummarizeSeconds: intPtrOrch(120)}}}
	inherited.mergeOrchestrator(&Config{})
	if got := inherited.Orchestrator.Defaults.IdleSummarizeSeconds; got == nil || *got != 120 {
		t.Fatalf("nil override must inherit 120, got %v", got)
	}
}

// TestOrchestratorIdleSummarizeSeconds_Validation rejects negative values while
// accepting 0 (disable), positive values, and nil (default).
func TestOrchestratorIdleSummarizeSeconds_Validation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		val     *int
		wantErr bool
	}{
		{"nil default", nil, false},
		{"explicit zero disables", intPtrOrch(0), false},
		{"positive 300", intPtrOrch(300), false},
		{"negative rejected", intPtrOrch(-1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &Config{Orchestrator: OrchestratorConfig{Defaults: OrchestratorDefaultsConfig{IdleSummarizeSeconds: tc.val}}}
			var ve internal.ValidationError
			c.validateOrchestrator(&ve)
			if ve.HasErrors() != tc.wantErr {
				t.Fatalf("validateOrchestrator HasErrors = %v, want %v (%s)", ve.HasErrors(), tc.wantErr, ve.Error())
			}
		})
	}
}
