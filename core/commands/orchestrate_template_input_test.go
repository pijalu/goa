// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"sort"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
)

func TestParseOrchestrateInputTemplateForms(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want OrchestrateInput
	}{
		{
			name: "literal :template:xyz alone",
			args: []string{":template:xyz"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz"},
		},
		{
			name: "new :template:xyz",
			args: []string{"new", ":template:xyz"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz"},
		},
		{
			name: "new template:xyz",
			args: []string{"new", "template:xyz"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz"},
		},
		{
			name: "new template=xyz",
			args: []string{"new", "template=xyz"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz"},
		},
		{
			name: "new :template:xyz topology:fanout",
			args: []string{"new", ":template:xyz", "topology:fanout"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz", Topology: "fanout"},
		},
		{
			name: "explicit topology before template marker",
			args: []string{"new", "topology=fanout", ":template:xyz", "objective=Build it", "name=custom.id", "goal=g1"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz", Topology: "fanout", Objective: "Build it", Name: "custom.id", Goal: "g1"},
		},
		{
			name: "bare template marker before options",
			args: []string{":template:My-Review.1", "topology:fanout", "objective=Do it"},
			want: OrchestrateInput{Subcommand: "new", Template: "My-Review.1", Topology: "fanout", Objective: "Do it"},
		},
		{
			name: "template key case insensitive id case sensitive",
			args: []string{"new", "Template:Kimi-Review"},
			want: OrchestrateInput{Subcommand: "new", Template: "Kimi-Review"},
		},
		// Router splits on ':' globally, so literal markers arrive as tokens.
		{
			name: "router split ::template:xyz",
			args: []string{"", "template", "xyz"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz"},
		},
		{
			name: "router split :template:xyz",
			args: []string{"template", "xyz"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz"},
		},
		{
			name: "router split new:template:xyz",
			args: []string{"new", "template", "xyz"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz"},
		},
		{
			name: "router split new::template:xyz",
			args: []string{"new", "", "template", "xyz"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz"},
		},
		{
			name: "router split colon subcommand with space before marker",
			args: []string{"new ", "template", "xyz", "topology", "fanout"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz", Topology: "fanout"},
		},
		{
			name: "router split topology and template in reverse order",
			args: []string{"new", "topology", "fanout", "template", "xyz"},
			want: OrchestrateInput{Subcommand: "new", Topology: "fanout", Template: "xyz"},
		},
		{
			name: "router split marker with comma separated pairs in token",
			args: []string{"new", "template", "xyz,topology=fanout"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz", Topology: "fanout"},
		},
		{
			name: "marker embedded in objective value unchanged",
			args: []string{"new", "objective=Explain :template:xyz and template:foo, then stop"},
			want: OrchestrateInput{Subcommand: "new", Objective: "Explain :template:xyz and template:foo, then stop"},
		},
		{
			name: "objective after marker containing marker-like text",
			args: []string{"new", ":template:xyz", "objective=Document template:other literally"},
			want: OrchestrateInput{Subcommand: "new", Template: "xyz", Objective: "Document template:other literally"},
		},
		{
			name: "steer message containing literal marker unchanged",
			args: []string{"steer", "id=coder-1", "message=see :template:xyz for info"},
			want: OrchestrateInput{Subcommand: "steer", ID: "coder-1", Message: "see :template:xyz for info"},
		},
		// Existing parsing conventions remain intact.
		{
			name: "legacy topology key=value and objective commas",
			args: []string{"new", "topology=pipeline", "objective=Build auth, add tests"},
			want: OrchestrateInput{Subcommand: "new", Topology: "pipeline", Objective: "Build auth, add tests"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseOrchestrateInput(tc.args)
			if err != nil {
				t.Fatalf("parseOrchestrateInput(%q) error: %v", tc.args, err)
			}
			if got != tc.want {
				t.Errorf("parseOrchestrateInput(%q) = %+v, want %+v", tc.args, got, tc.want)
			}
		})
	}
}

func TestParseOrchestrateInputTemplateErrors(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"empty literal marker id", []string{":template:"}},
		{"empty new literal marker id", []string{"new", ":template:"}},
		{"empty template colon id", []string{"new", "template:"}},
		{"empty template equals id", []string{"new", "template="}},
		{"bare template missing value", []string{"new", "template"}},
		{"bare template followed by option", []string{"new", "template", "topology=fanout"}},
		{"literal :template missing second colon and id", []string{"new", ":template"}},
		{"extra component on literal marker", []string{"new", ":template:xyz:extra"}},
		{"extra component on key colon form", []string{"new", "template:xyz:extra"}},
		{"router split extra trailing component", []string{"", "template", "xyz", "extra"}},
		{"plural malformed marker", []string{"new", ":templates:xyz"}},
		{"invalid template id whitespace", []string{"new", "template:has space"}},
		{"invalid template id leading dash", []string{"new", ":template:-lead"}},
		{"duplicate literal markers", []string{"new", ":template:a", ":template:b"}},
		{"duplicate same id twice", []string{"new", ":template:a", "template:a"}},
		{"conflicting colon and equals forms", []string{"new", "template:xyz", "template=xyz"}},
		{"duplicate router split tokens", []string{"new", "template", "a", "template", "b"}},
		{"resume literal marker", []string{"resume", ":template:xyz"}},
		{"resume template colon", []string{"resume", "template:xyz"}},
		{"resume template equals", []string{"resume", "template=xyz"}},
		{"resume router split template", []string{"resume", "template", "xyz"}},
		{"list literal marker", []string{"list", ":template:xyz"}},
		{"list template equals", []string{"list", "template=xyz"}},
		{"status literal marker", []string{"status", ":template:xyz"}},
		{"status template colon", []string{"status", "template:xyz"}},
		{"delete literal marker", []string{"delete", ":template:xyz", "id=x"}},
		{"steer template colon", []string{"steer", "template:xyz", "message=hi"}},
		{"tab literal marker", []string{"tab", ":template:xyz"}},
		{"browser literal marker", []string{"browser", ":template:xyz"}},
		{"unknown subcommand with template marker", []string{"bogus", ":template:xyz"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := parseOrchestrateInput(tc.args); err == nil {
				t.Fatalf("parseOrchestrateInput(%q) = %+v, want error", tc.args, got)
			}
		})
	}
}

func TestOrchestrateRouterAliasAndColonTemplateForms(t *testing.T) {
	reg := core.NewCommandRegistry()
	cmd := &OrchestrateCommand{Builder: &fakeBuilder{}, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
	if err := reg.Register(cmd); err != nil {
		t.Fatalf("register: %v", err)
	}
	router := core.NewCommandRouter(reg, core.NewDocEngine(reg))

	cases := []struct {
		input       string
		wantCmdName string
		want        OrchestrateInput
	}{
		{"/orchestrate:template:xyz", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "xyz"}},
		{"/orchestrate::template:xyz", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "xyz"}},
		{"/orchestrate:new:template:xyz", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "xyz"}},
		{"/orchestrate:new:template=xyz,topology=fanout", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "xyz", Topology: "fanout"}},
		{"/orch:template:xyz", "orch", OrchestrateInput{Subcommand: "new", Template: "xyz"}},
		{"/orchestration:template:xyz", "orchestration", OrchestrateInput{Subcommand: "new", Template: "xyz"}},
		{"/orchestration:new:template=xyz,topology=fanout", "orchestration", OrchestrateInput{Subcommand: "new", Template: "xyz", Topology: "fanout"}},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			res := router.Parse(tc.input)
			if res == nil || res.Command == nil {
				t.Fatalf("router.Parse(%q) did not resolve a command (res=%+v)", tc.input, res)
			}
			if res.Command.Name() != "orchestrate" || res.CmdName != tc.wantCmdName {
				t.Errorf("resolved command = %q (CmdName %q), want orchestrate (%q)", res.Command.Name(), res.CmdName, tc.wantCmdName)
			}
			got, err := parseOrchestrateInput(res.Args)
			if err != nil {
				t.Fatalf("parseOrchestrateInput(%q) error: %v", res.Args, err)
			}
			if got != tc.want {
				t.Errorf("parsed args %q = %+v, want %+v", res.Args, got, tc.want)
			}
		})
	}
}

func TestOrchestrateCommandAliasMetadataAndHelp(t *testing.T) {
	cmd := &OrchestrateCommand{}
	aliases := cmd.Aliases()
	wantAliases := []string{"orch", "orchestration"}
	if len(aliases) != len(wantAliases) {
		t.Fatalf("Aliases() = %v, want %v", aliases, wantAliases)
	}
	for i, a := range wantAliases {
		if aliases[i] != a {
			t.Errorf("Aliases()[%d] = %q, want %q", i, aliases[i], a)
		}
	}

	long := cmd.LongHelp()
	for _, want := range []string{":template:xyz", ":template:", "orchestration", "active session model"} {
		if !strings.Contains(long, want) {
			t.Errorf("LongHelp missing %q", want)
		}
	}

	ctx := core.Context{}
	var buf strings.Builder
	ctx.OutputBuffer = &buf
	if err := cmd.usage(ctx); err != nil {
		t.Fatalf("usage: %v", err)
	}
	for _, want := range []string{":template:", "active session model"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("usage output missing %q; got:\n%s", want, buf.String())
		}
	}
}

func TestOrchestrateTemplateCompletions(t *testing.T) {
	ctx := core.Context{Config: &config.Config{Orchestrator: config.OrchestratorConfig{
		Templates: map[string]config.OrchestratorTemplate{
			"zeta":  {Topology: "hub"},
			"alpha": {Topology: "fanout"},
			"beta":  {Topology: "pipeline"},
		},
	}}}
	cmd := &OrchestrateCommand{}

	t.Run("root offers literal form and sorted IDs", func(t *testing.T) {
		comps := cmd.CompleteArgs(ctx, "")
		vals := orchCompletionValues(comps)
		if !sort.StringsAreSorted(vals) {
			t.Errorf("completions not sorted: %v", vals)
		}
		for _, want := range []string{"new", ":template:", ":template:alpha", ":template:beta", ":template:zeta"} {
			if !orchContainsString(vals, want) {
				t.Errorf("root completions missing %q: %v", want, vals)
			}
		}
	})

	t.Run("literal prefix returns literal template entries sorted", func(t *testing.T) {
		got := orchCompletionValues(cmd.CompleteArgs(ctx, ":template:"))
		want := []string{":template:", ":template:alpha", ":template:beta", ":template:zeta"}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("CompleteArgs(:template:) = %v, want %v", got, want)
		}
	})

	t.Run("template: prefix returns template entries sorted", func(t *testing.T) {
		got := orchCompletionValues(cmd.CompleteArgs(ctx, "template:"))
		want := []string{"template:", "template:alpha", "template:beta", "template:zeta"}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("CompleteArgs(template:) = %v, want %v", got, want)
		}
	})

	t.Run("new subcommand scope offers template: and literal forms", func(t *testing.T) {
		for _, p := range []string{"new:", "new"} {
			comps := cmd.CompleteArgs(ctx, p)
			vals := orchCompletionValues(comps)
			hasTemplateKey := false
			for _, v := range vals {
				if strings.Contains(v, "template:") {
					hasTemplateKey = true
				}
			}
			if !hasTemplateKey {
				t.Errorf("CompleteArgs(%q) missing template: form: %v", p, vals)
			}
		}
	})

	t.Run("nil config still offers literal template form", func(t *testing.T) {
		got := orchCompletionValues((&OrchestrateCommand{}).CompleteArgs(core.Context{}, ":template:"))
		if len(got) != 1 || got[0] != ":template:" {
			t.Errorf("nil config completions = %v, want [:template:]", got)
		}
	})
}

func orchCompletionValues(comps []core.ArgCompletion) []string {
	out := make([]string, 0, len(comps))
	for _, c := range comps {
		out = append(out, c.Value)
	}
	return out
}

func orchContainsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
