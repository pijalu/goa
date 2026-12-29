// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestThinkingLevelsExploreResolvesAndMerges(t *testing.T) {
	var base Config
	if err := yaml.Unmarshal([]byte("thinking_levels:\n  default: medium\n  companion: low\n  planner: high\n"), &base); err != nil {
		t.Fatalf("unmarshal base: %v", err)
	}
	if got := base.GetThinkingLevel("explore"); got != "medium" {
		t.Errorf("explore with no explore override: GetThinkingLevel = %q, want default medium (never companion)", got)
	}
	if got := base.RoleThinkingLevel("explore"); got != "" {
		t.Errorf("unset explore RoleThinkingLevel = %q, want empty (no companion/default substitution)", got)
	}

	var overlay Config
	if err := yaml.Unmarshal([]byte("thinking_levels:\n  explore: xhigh\n"), &overlay); err != nil {
		t.Fatalf("unmarshal overlay: %v", err)
	}
	base.DeepMerge(&overlay)
	if got := base.GetThinkingLevel("explore"); got != "xhigh" {
		t.Errorf("after merging thinking_levels.explore: GetThinkingLevel(explore) = %q, want xhigh", got)
	}
	if got := base.RoleThinkingLevel("explore"); got != "xhigh" {
		t.Errorf("RoleThinkingLevel(explore) = %q, want xhigh", got)
	}
	if got := base.RoleThinkingLevel("plan"); got != "high" {
		t.Errorf("RoleThinkingLevel(plan) alias for planner = %q, want high", got)
	}
}
