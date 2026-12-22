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

	cases := []struct {
		input string
		args  []string
		tmpl  string
	}{
		{"/orchestrate :template:xyz", []string{"template", "xyz"}, "xyz"},
		{"/orchestrate:new:template:xyz", []string{"new", "template", "xyz"}, "xyz"},
		{"/orchestrate::template:xyz", []string{"", "template", "xyz"}, "xyz"},
		{"/orchestrate:template:xyz", []string{"template", "xyz"}, "xyz"},
		{"/orchestrate new :template:xyz", []string{"new", "template", "xyz"}, "xyz"},
		{"/orchestrate new template:xyz", []string{"new", "template", "xyz"}, "xyz"},
		{"/orchestration :template:xyz", []string{"template", "xyz"}, "xyz"},
		{"/orch :template:xyz", []string{"template", "xyz"}, "xyz"},
	}

	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			res := router.Parse(tc.input)
			if res == nil || res.Command == nil {
				t.Fatalf("Parse(%q) did not resolve a command (res=%+v)", tc.input, res)
			}
			if !reflect.DeepEqual(res.Args, tc.args) {
				t.Errorf("Parse(%q).Args = %#v, want %#v", tc.input, res.Args, tc.args)
			}
			in, err := parseOrchestrateInput(res.Args)
			if err != nil {
				t.Fatalf("parseOrchestrateInput(%#v): %v", res.Args, err)
			}
			if in.Subcommand != "new" || in.Template != tc.tmpl {
				t.Fatalf("parseOrchestrateInput(%#v) = %+v, want Subcommand=new Template=%q", res.Args, in, tc.tmpl)
			}
		})
	}
}
