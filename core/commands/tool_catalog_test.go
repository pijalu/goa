// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tools"
)

// stateByName indexes ConfigurableToolStates by tool name.
func stateByName(t *testing.T, states []ToolState) map[string]ToolState {
	t.Helper()
	out := make(map[string]ToolState, len(states))
	for _, st := range states {
		if _, dup := out[st.Name]; dup {
			t.Fatalf("duplicate tool state for %q", st.Name)
		}
		out[st.Name] = st
	}
	return out
}

// statesForCfg runs the catalog over cfg with no registry and no gate hook.
func statesForCfg(t *testing.T, cfg *config.Config) map[string]ToolState {
	t.Helper()
	return stateByName(t, ConfigurableToolStates(core.Context{Config: cfg}))
}

// TestConfigurableToolStatesCatalogOrderAndMirror pins the read-side catalog:
// every configurable tool in canonical catalog order, one row each, with the
// Enabled value produced by the shared getToolEnabled resolver (never a second
// copy of the inverted/opt-out rules).
func TestConfigurableToolStatesCatalogOrderAndMirror(t *testing.T) {
	cfg := &config.Config{}
	states := ConfigurableToolStates(core.Context{Config: cfg})

	wantNames := tools.ConfigurableToolNames()
	if len(states) != len(wantNames) {
		t.Fatalf("ConfigurableToolStates returned %d rows, want %d", len(states), len(wantNames))
	}
	for i, want := range wantNames {
		if states[i].Name != want {
			t.Fatalf("row %d name = %q, want %q (canonical catalog order)", i, states[i].Name, want)
		}
		if states[i].Description == "" {
			t.Errorf("row %q has empty description", want)
		}
		if got, wantEnabled := states[i].Enabled, getToolEnabled(cfg, want); got != wantEnabled {
			t.Errorf("row %q Enabled = %v, want getToolEnabled %v", want, got, wantEnabled)
		}
		if states[i].Available {
			t.Errorf("row %q Available = true with no registry", want)
		}
		if states[i].GateReason != "" {
			t.Errorf("row %q GateReason = %q with no gate hook", want, states[i].GateReason)
		}
		if wantRestart := states[i].Enabled; states[i].RestartRequired != wantRestart {
			t.Errorf("row %q RestartRequired = %v, want %v (enabled tool absent from registry)", want, states[i].RestartRequired, wantRestart)
		}
	}
}

// TestConfigurableToolStatesZeroConfigDefaults pins the zero-config answer per
// tool: plain bool flags read false, the inverted ask_user_question switch reads
// true, and generate_image falls back to its catalog Default because its
// *bool switch is unset.
func TestConfigurableToolStatesZeroConfigDefaults(t *testing.T) {
	want := map[string]bool{
		"agent":             false,
		"agent_swarm":       false,
		"goa":               false,
		"verify":            false,
		"ask_user_question": true,
		"python":            false,
		"run_code":          false,
		"bg_exec":           false,
		"delegate_to":       false,
		"goal":              false,
		"lsp":               false,
		"memento":           false,
		"terminals":         false,
		"request_review":    false,
		"smartsearch":       false,
		"generate_image":    true,
		"ssh_bash":          false,
		"todo_list":         false,
		"mcp":               false,
		"schedule":          false,
		"session":           false,
		"webfetch":          false,
	}
	got := statesForCfg(t, &config.Config{})
	for name, wantEnabled := range want {
		st, ok := got[name]
		if !ok {
			t.Fatalf("missing state for %q", name)
		}
		if st.Enabled != wantEnabled {
			t.Errorf("%s Enabled = %v, want %v", name, st.Enabled, wantEnabled)
		}
	}
}

// TestConfigurableToolStatesExplicitFlags covers the inverted clarify_disabled
// switch, the image-generation section path, the smartsearch section path, and
// ordinary tools.enabled.<name> switches in one config.
func TestConfigurableToolStatesExplicitFlags(t *testing.T) {
	off := false
	cfg := &config.Config{}
	cfg.Tools.Enabled.Agent = true
	cfg.Tools.Enabled.Goal = true
	cfg.Tools.Enabled.WebFetch = true
	cfg.Tools.Enabled.AgentMCP = true
	cfg.Tools.SmartSearch.Enabled = true
	cfg.Tools.Enabled.ClarifyDisabled = true // inverted: disables ask_user_question
	cfg.Tools.ImageGeneration.Enabled = &off // section switch wins over Default

	got := statesForCfg(t, cfg)
	cases := map[string]bool{
		"agent":             true,
		"goal":              true,
		"webfetch":          true,
		"mcp":               true,
		"smartsearch":       true,
		"ask_user_question": false, // clarify_disabled=true → off
		"generate_image":    false, // tools.image_generation.enabled=false
		"python":            false,
		"session":           false,
	}
	for name, wantEnabled := range cases {
		if got[name].Enabled != wantEnabled {
			t.Errorf("%s Enabled = %v, want %v", name, got[name].Enabled, wantEnabled)
		}
	}

	// Flipping the inverted switch back on restores ask_user_question and the
	// image-generation pointer to nil restores its catalog Default.
	cfg.Tools.Enabled.ClarifyDisabled = false
	cfg.Tools.ImageGeneration.Enabled = nil
	got2 := statesForCfg(t, cfg)
	if !got2["ask_user_question"].Enabled {
		t.Error("ask_user_question should be enabled when clarify_disabled is false")
	}
	if !got2["generate_image"].Enabled {
		t.Error("generate_image should fall back to its Default true when the switch is unset")
	}
}

// TestConfigurableToolStatesAvailabilityAndRestart covers registry-derived
// availability, the family rule (all members must be registered), and the
// RestartRequired distinction between "enabled but absent" and "disabled".
func TestConfigurableToolStatesAvailabilityAndRestart(t *testing.T) {
	cfg := &config.Config{}
	cfg.Tools.Enabled.Agent = true
	cfg.Tools.Enabled.Schedule = true
	assertToolStatesPartialFamily(t, cfg)
	assertToolStatesFullFamily(t, cfg)
}

// assertToolStatesPartialFamily checks registry-derived availability: a
// registered tool is available, an incomplete family needs a restart, and a
// disabled+absent tool is neither available nor restart-bound.
func assertToolStatesPartialFamily(t *testing.T, cfg *config.Config) {
	t.Helper()
	// agent registered; schedule family missing two of three members.
	partial := newFakeJailToolRegistry(map[string]agentic.Tool{
		"agent":           &probeTool{name: "agent"},
		"schedule_create": &probeTool{name: "schedule_create"},
	})
	got := stateByName(t, ConfigurableToolStates(core.Context{Config: cfg, ToolRegistry: partial}))

	if st := got["agent"]; !st.Available || st.RestartRequired {
		t.Errorf("agent: Available=%v RestartRequired=%v, want true/false", st.Available, st.RestartRequired)
	}
	if st := got["schedule"]; st.Available || !st.RestartRequired {
		t.Errorf("schedule partial family: Available=%v RestartRequired=%v, want false/true", st.Available, st.RestartRequired)
	}
	if st := got["python"]; st.Enabled || st.Available || st.RestartRequired {
		t.Errorf("disabled+absent tool must be Available=false RestartRequired=false, got %+v", st)
	}
}

// assertToolStatesFullFamily checks registering every family member makes the
// family available, while a config-disabled tool never reports enabled.
func assertToolStatesFullFamily(t *testing.T, cfg *config.Config) {
	t.Helper()
	// Registering the remaining family members makes the family available.
	full := newFakeJailToolRegistry(map[string]agentic.Tool{
		"schedule_create":    &probeTool{name: "schedule_create"},
		"schedule_delete":    &probeTool{name: "schedule_delete"},
		"schedule_list":      &probeTool{name: "schedule_list"},
		"session_search":     &probeTool{name: "session_search"},
		"session_event_read": &probeTool{name: "session_event_read"},
	})
	gotFull := stateByName(t, ConfigurableToolStates(core.Context{Config: cfg, ToolRegistry: full}))
	if st := gotFull["schedule"]; !st.Available || st.RestartRequired {
		t.Errorf("schedule full family: Available=%v RestartRequired=%v, want true/false", st.Available, st.RestartRequired)
	}
	// session is disabled by config: registered members never report enabled.
	if st := gotFull["session"]; st.Enabled || !st.Available || st.RestartRequired {
		t.Errorf("session disabled tool: %+v, want Enabled=false Available=true RestartRequired=false", st)
	}
}

// TestConfigurableToolStatesGateReason covers the host gate: an enabled tool
// whose live gate is closed reports the reason and is NOT told to restart, the
// gate hook is only consulted for enabled tools, and a disabled tool never
// carries a gate reason.
func TestConfigurableToolStatesGateReason(t *testing.T) {
	cfg := &config.Config{}
	var asked []string
	gate := gateSpy(&asked)
	assertGateReasonOnEnabledTool(t, cfg, gate, &asked)
	assertGateReasonClearedWhenDisabled(t, gate)
	assertGateReasonWithRegisteredTool(t, cfg, gate)
}

// gateSpy records every tool name the host gate hook is consulted for and
// reports a closed gate for generate_image.
func gateSpy(asked *[]string) func(string) string {
	return func(name string) string {
		*asked = append(*asked, name)
		if name == "generate_image" {
			return "no image-capable provider configured"
		}
		return ""
	}
}

// assertGateReasonOnEnabledTool checks the gate reason is reported for the
// enabled tool and the hook is asked only about enabled tools.
func assertGateReasonOnEnabledTool(t *testing.T, cfg *config.Config, gate func(string) string, asked *[]string) {
	t.Helper()
	// Zero config: only ask_user_question (inverted) and generate_image
	// (pointer-nil Default) are enabled.
	got := stateByName(t, ConfigurableToolStates(core.Context{Config: cfg, ToolGateReason: gate}))

	if st := got["generate_image"]; !st.Enabled || st.Available || st.GateReason != "no image-capable provider configured" || st.RestartRequired {
		t.Errorf("gated generate_image = %+v, want Enabled=true Available=false GateReason set RestartRequired=false", st)
	}
	if st := got["agent"]; st.Enabled || st.GateReason != "" {
		t.Errorf("disabled tool must not carry a gate reason: %+v", st)
	}
	for _, name := range *asked {
		if name == "agent" || name == "python" {
			t.Errorf("gate hook must only be consulted for enabled tools, asked %q", name)
		}
	}
	if len(*asked) != 2 {
		t.Errorf("gate hook asked for %v, want exactly the 2 enabled tools", *asked)
	}
}

// assertGateReasonClearedWhenDisabled checks disabling the gated tool clears
// the reason instead of reporting a gate.
func assertGateReasonClearedWhenDisabled(t *testing.T, gate func(string) string) {
	t.Helper()
	off := false
	cfgOff := &config.Config{}
	cfgOff.Tools.ImageGeneration.Enabled = &off
	gotOff := stateByName(t, ConfigurableToolStates(core.Context{Config: cfgOff, ToolGateReason: gate}))
	if st := gotOff["generate_image"]; st.Enabled || st.GateReason != "" || st.RestartRequired {
		t.Errorf("disabled gated tool = %+v, want Enabled=false GateReason=\"\" RestartRequired=false", st)
	}
}

// assertGateReasonWithRegisteredTool checks the gate reason still describes the
// host configuration when the tool is registered, without demanding a restart.
func assertGateReasonWithRegisteredTool(t *testing.T, cfg *config.Config, gate func(string) string) {
	t.Helper()
	reg := newFakeJailToolRegistry(map[string]agentic.Tool{
		"generate_image": &probeTool{name: "generate_image"},
	})
	gotReg := stateByName(t, ConfigurableToolStates(core.Context{Config: cfg, ToolRegistry: reg, ToolGateReason: gate}))
	if st := gotReg["generate_image"]; !st.Available || st.GateReason == "" || st.RestartRequired {
		t.Errorf("registered gated tool = %+v, want Available=true GateReason set RestartRequired=false", st)
	}
}
