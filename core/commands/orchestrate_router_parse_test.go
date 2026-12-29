// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"reflect"
	"testing"

	"github.com/pijalu/goa/core"
)

// TestOrchestrateTemplateFormsThroughCommandRouter exercises real slash lines
// through core.CommandRouter.Parse (not pre-split args) so parser/router
// boundary bugs cannot hide behind unit-level argument slices.
func TestOrchestrateTemplateFormsThroughCommandRouter(t *testing.T) {
	reg := core.NewCommandRegistry()
	if err := reg.Register(&OrchestrateCommand{}); err != nil {
		t.Fatalf("register orchestrate: %v", err)
	}
	router := core.NewCommandRouter(reg, nil)

	for _, tc := range orchestrateRouterCases() {
		t.Run(tc.input, tc.run(router))
	}
}

type orchestrateRouterCase struct {
	input string
	args  []string
	tmpl  string
}

func orchestrateRouterCases() []orchestrateRouterCase {
	return []orchestrateRouterCase{
		{"/orchestrate :template:xyz", []string{"template", "xyz"}, "xyz"},
		{"/orchestrate:new:template:xyz", []string{"new", "template", "xyz"}, "xyz"},
		{"/orchestrate::template:xyz", []string{"", "template", "xyz"}, "xyz"},
		{"/orchestrate:template:xyz", []string{"template", "xyz"}, "xyz"},
		{"/orchestrate new :template:xyz", []string{"new", "template", "xyz"}, "xyz"},
		{"/orchestrate new template:xyz", []string{"new", "template", "xyz"}, "xyz"},
		{"/orchestration :template:xyz", []string{"template", "xyz"}, "xyz"},
		{"/orch :template:xyz", []string{"template", "xyz"}, "xyz"},
	}
}

func (c orchestrateRouterCase) run(router *core.CommandRouter) func(*testing.T) {
	return func(t *testing.T) {
		res := router.Parse(c.input)
		if res == nil || res.Command == nil {
			t.Fatalf("Parse(%q) did not resolve a command (res=%+v)", c.input, res)
		}
		if !reflect.DeepEqual(res.Args, c.args) {
			t.Errorf("Parse(%q).Args = %#v, want %#v", c.input, res.Args, c.args)
		}
		assertOrchestrateRouterTemplate(t, res.Args, c.tmpl)
	}
}

func assertOrchestrateRouterTemplate(t *testing.T, args []string, wantTemplate string) {
	t.Helper()
	in, err := parseOrchestrateInput(args)
	if err != nil {
		t.Fatalf("parseOrchestrateInput(%#v): %v", args, err)
	}
	if in.Subcommand != "new" || in.Template != wantTemplate {
		t.Fatalf("parseOrchestrateInput(%#v) = %+v, want Subcommand=new Template=%q", args, in, wantTemplate)
	}
}
