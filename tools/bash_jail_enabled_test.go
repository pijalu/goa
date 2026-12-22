// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"testing"

	"github.com/pijalu/goa/internal/agentic"
)

// narrowToolGetter has ONLY the Get method, proving BashJailEnabled depends on
// the narrow lookup interface rather than the full registry (DIP).
type narrowToolGetter struct {
	byName map[string]agentic.Tool
}

func (g narrowToolGetter) Get(name string) (agentic.Tool, bool) {
	t, ok := g.byName[name]
	return t, ok
}

func TestBashJailEnabled(t *testing.T) {
	cases := []struct {
		name string
		reg  interface {
			Get(string) (agentic.Tool, bool)
		}
		wantEnabled bool
		wantOK      bool
	}{
		{
			name:        "live jail on",
			reg:         narrowToolGetter{byName: map[string]agentic.Tool{"bash": &BashTool{Jail: true}}},
			wantEnabled: true,
			wantOK:      true,
		},
		{
			name:        "live jail off",
			reg:         narrowToolGetter{byName: map[string]agentic.Tool{"bash": &BashTool{Jail: false}}},
			wantEnabled: false,
			wantOK:      true,
		},
		{
			name:        "nil registry",
			reg:         nil,
			wantEnabled: false,
			wantOK:      false,
		},
		{
			name:        "empty registry missing bash",
			reg:         narrowToolGetter{byName: map[string]agentic.Tool{}},
			wantEnabled: false,
			wantOK:      false,
		},
		{
			name:        "nil map registry missing bash",
			reg:         narrowToolGetter{},
			wantEnabled: false,
			wantOK:      false,
		},
		{
			name:        "bash tool stored under another name is not bash",
			reg:         narrowToolGetter{byName: map[string]agentic.Tool{"bash2": &BashTool{Jail: true}}},
			wantEnabled: false,
			wantOK:      false,
		},
		{
			name:        "non-BashTool under bash name",
			reg:         narrowToolGetter{byName: map[string]agentic.Tool{"bash": &TerminalsTool{}}},
			wantEnabled: false,
			wantOK:      false,
		},
		{
			name:        "typed nil *BashTool under bash name",
			reg:         narrowToolGetter{byName: map[string]agentic.Tool{"bash": (*BashTool)(nil)}},
			wantEnabled: false,
			wantOK:      false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotEnabled, gotOK := BashJailEnabled(tc.reg)
			if gotEnabled != tc.wantEnabled || gotOK != tc.wantOK {
				t.Fatalf("BashJailEnabled() = (%v, %v), want (%v, %v)",
					gotEnabled, gotOK, tc.wantEnabled, tc.wantOK)
			}
		})
	}
}

func TestBashJailEnabledWithConcreteRegistry(t *testing.T) {
	reg := NewToolRegistry()
	if enabled, ok := BashJailEnabled(reg); enabled || ok {
		t.Fatalf("empty concrete registry = (%v, %v), want (false, false)", enabled, ok)
	}
	bash := &BashTool{Jail: true}
	reg.Register(bash)
	if enabled, ok := BashJailEnabled(reg); !enabled || !ok {
		t.Fatalf("registered jailed BashTool = (%v, %v), want (true, true)", enabled, ok)
	}
	bash.Jail = false
	if enabled, ok := BashJailEnabled(reg); enabled || !ok {
		t.Fatalf("after live flip = (%v, %v), want (false, true)", enabled, ok)
	}
}
