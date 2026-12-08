// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools_test

import (
	"testing"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tools"
)

// ProxyTarget is the contract the agent boundary uses to treat a proxy dispatch
// as transparent (hooks/confirmation/hints resolve on the inner tool). It must
// resolve ONLY an exec call, and it must hand over the inner tool's arguments
// verbatim — a projection that renamed or truncated them would describe a
// different call than the one that runs.
func TestToolMetaTool_ProxyTarget(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)

	cases := []struct {
		name     string
		input    string
		wantName string
		wantArgs string
		wantOK   bool
	}{
		{
			name:     "exec object args",
			input:    `{"operation":"exec","name":"echo","args":{"text":"x"}}`,
			wantName: "echo",
			wantArgs: `{"text":"x"}`,
			wantOK:   true,
		},
		{
			name:     "exec JSON-string args",
			input:    `{"operation":"exec","name":"echo","args":"{\"text\":\"y\"}"}`,
			wantName: "echo",
			wantArgs: `{"text":"y"}`,
			wantOK:   true,
		},
		{
			name:     "exec without args",
			input:    `{"operation":"exec","name":"free"}`,
			wantName: "free",
			wantArgs: `{}`,
			wantOK:   true,
		},
		{
			name:   "search is not a dispatch",
			input:  `{"operation":"search","query":"echo"}`,
			wantOK: false,
		},
		{
			name:   "self-recursion is not a dispatch",
			input:  `{"operation":"exec","name":"tool","args":{}}`,
			wantOK: false,
		},
		{
			name:   "missing name is not a dispatch",
			input:  `{"operation":"exec"}`,
			wantOK: false,
		},
		{
			name:   "malformed input is not a dispatch",
			input:  `{"operation":`,
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name, args, ok := tr.ProxyTarget("tool", tc.input)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (name=%q args=%q)", ok, tc.wantOK, name, args)
			}
			if !tc.wantOK {
				return
			}
			if name != tc.wantName {
				t.Errorf("inner name = %q, want %q", name, tc.wantName)
			}
			if args != tc.wantArgs {
				t.Errorf("inner args = %q, want %q", args, tc.wantArgs)
			}
		})
	}
}

// The compiled interface is what the agentic boundary type-asserts, so a compile
// failure here (rather than a silent behaviour change) is the alarm.
var _ agentic.ToolProxy = (*tools.ToolMetaTool)(nil)
