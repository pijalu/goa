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
	"github.com/pijalu/goa/tui"
)

// fakeJailToolRegistry is a small in-memory core.ToolRegistry for tests that need
// a BashTool whose live Jail field diverges from cfg.Tools.Bash.Jail (e.g. after a
// SOLO autonomy flip).
type fakeJailToolRegistry struct {
	byName map[string]agentic.Tool
}

func newFakeJailToolRegistry(entries map[string]agentic.Tool) *fakeJailToolRegistry {
	copied := make(map[string]agentic.Tool, len(entries))
	for k, v := range entries {
		copied[k] = v
	}
	return &fakeJailToolRegistry{byName: copied}
}

func (r *fakeJailToolRegistry) Get(name string) (agentic.Tool, bool) {
	if r == nil {
		return nil, false
	}
	t, ok := r.byName[name]
	return t, ok
}

func (r *fakeJailToolRegistry) All() []agentic.Tool {
	if r == nil {
		return nil
	}
	out := make([]agentic.Tool, 0, len(r.byName))
	for _, t := range r.byName {
		out = append(out, t)
	}
	return out
}

func (r *fakeJailToolRegistry) Register(tool agentic.Tool) {
	if r.byName == nil {
		r.byName = map[string]agentic.Tool{}
	}
	r.byName[tool.Schema().Name] = tool
}

func (r *fakeJailToolRegistry) Unregister(name string) {
	if r == nil {
		return
	}
	delete(r.byName, name)
}

func sandboxItemByValue(items []tui.SelectorItem, value string) (tui.SelectorItem, bool) {
	for _, it := range items {
		if it.Value == value {
			return it, true
		}
	}
	return tui.SelectorItem{}, false
}

func TestSandboxBashJailRowUsesLiveState(t *testing.T) {
	cases := []struct {
		name      string
		cfgJail   bool
		registry  core.ToolRegistry
		wantLabel string
	}{
		{
			name:      "live bash on beats cfg off",
			cfgJail:   false,
			registry:  newFakeJailToolRegistry(map[string]agentic.Tool{"bash": &tools.BashTool{Jail: true}}),
			wantLabel: "on",
		},
		{
			name:      "live bash off beats cfg on",
			cfgJail:   true,
			registry:  newFakeJailToolRegistry(map[string]agentic.Tool{"bash": &tools.BashTool{Jail: false}}),
			wantLabel: "off",
		},
		{
			name:      "nil registry falls back to cfg on",
			cfgJail:   true,
			registry:  nil,
			wantLabel: "on",
		},
		{
			name:      "nil registry falls back to cfg off",
			cfgJail:   false,
			registry:  nil,
			wantLabel: "off",
		},
		{
			name:      "missing bash tool falls back to cfg on",
			cfgJail:   true,
			registry:  newFakeJailToolRegistry(nil),
			wantLabel: "on",
		},
		{
			name:      "missing bash tool falls back to cfg off",
			cfgJail:   false,
			registry:  newFakeJailToolRegistry(nil),
			wantLabel: "off",
		},
		{
			name:      "non-BashTool under bash falls back to cfg off",
			cfgJail:   false,
			registry:  newFakeJailToolRegistry(map[string]agentic.Tool{"bash": &tools.TerminalsTool{}}),
			wantLabel: "off",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Tools.Bash.Jail = tc.cfgJail
			ctx, sr, _, _ := newMenuTestContext(t, cfg)
			ctx.ToolRegistry = tc.registry

			menu := newConfigMenu(*ctx)
			menu.settingSandbox()

			if sr.title != "Sandbox settings:" {
				t.Fatalf("title = %q, want Sandbox settings:", sr.title)
			}
			item, ok := sandboxItemByValue(sr.options, "bash_jail")
			if !ok {
				t.Fatal("bash_jail row missing from Sandbox settings")
			}
			if item.Description != tc.wantLabel {
				t.Fatalf("bash_jail Description = %q, want %q (live=%v, cfg=%v)",
					item.Description, tc.wantLabel, liveJailForAssert(tc.registry), tc.cfgJail)
			}
		})
	}
}

func liveJailForAssert(reg core.ToolRegistry) interface{} {
	if reg == nil {
		return "<nil registry>"
	}
	t, ok := reg.Get("bash")
	if !ok {
		return "<no bash tool>"
	}
	if b, ok := t.(*tools.BashTool); ok && b != nil {
		return b.Jail
	}
	return "<non-BashTool>"
}

func TestSandboxBashJailToggleUsesLiveBase(t *testing.T) {
	cases := []struct {
		name    string
		cfgJail bool
		bash    *tools.BashTool // nil means register no BashTool
		nilReg  bool
		want    bool
	}{
		{
			name:    "live on cfg off toggles to off (no inversion)",
			cfgJail: false,
			bash:    &tools.BashTool{Jail: true},
			want:    false,
		},
		{
			name:    "live off cfg on toggles to on (no inversion)",
			cfgJail: true,
			bash:    &tools.BashTool{Jail: false},
			want:    true,
		},
		{
			name:    "nil registry toggles cfg off to on",
			cfgJail: false,
			nilReg:  true,
			want:    true,
		},
		{
			name:    "missing bash tool toggles cfg on to off",
			cfgJail: true,
			want:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Tools.Bash.Jail = tc.cfgJail
			ctx, sr, _, _ := newMenuTestContext(t, cfg)
			ctx.ToolRegistry = sandboxToggleTestRegistry(tc.nilReg, tc.bash)

			menu := newConfigMenu(*ctx)
			menu.settingSandbox()
			sr.onSel("bash_jail", true)

			assertSandboxJailAfterToggle(t, cfg, tc.bash, sr.options, tc.want)
		})
	}
}

func sandboxToggleTestRegistry(nilReg bool, bash *tools.BashTool) core.ToolRegistry {
	if nilReg {
		return nil
	}
	entries := map[string]agentic.Tool{}
	if bash != nil {
		entries["bash"] = bash
	}
	return newFakeJailToolRegistry(entries)
}

func assertSandboxJailAfterToggle(t *testing.T, cfg *config.Config, bash *tools.BashTool, items []tui.SelectorItem, want bool) {
	t.Helper()
	if cfg.Tools.Bash.Jail != want {
		t.Fatalf("cfg.Tools.Bash.Jail after toggle = %v, want %v", cfg.Tools.Bash.Jail, want)
	}
	if bash != nil && bash.Jail != want {
		t.Fatalf("live BashTool.Jail after toggle = %v, want %v", bash.Jail, want)
	}
	item, ok := sandboxItemByValue(items, "bash_jail")
	if !ok {
		t.Fatal("bash_jail row missing after toggle refresh")
	}
	if wantLabel := boolLabel(want); item.Description != wantLabel {
		t.Fatalf("bash_jail row Description after toggle = %q, want %q", item.Description, wantLabel)
	}
}
