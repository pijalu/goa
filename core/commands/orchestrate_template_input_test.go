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
		{"invalid template id comma", []string{"new", "template:has,comma"}},
		{"invalid template id leading space", []string{"new", "template: leading"}},
		{"invalid template id trailing space", []string{"new", "template:trailing "}},
		{"invalid template id inner tab", []string{"new", "template:has\ttab"}},
		{"invalid template id equals", []string{"new", "template=has=eq"}},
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

	for _, tc := range orchAliasCases() {
		run := orchAliasRun{router: router, tc: tc}
		t.Run(tc.input, run.test)
	}
}

// orchAliasCase is one router-level template form with its expected parse.
type orchAliasCase struct {
	input       string
	wantCmdName string
	want        OrchestrateInput
}

// orchAliasRun binds one alias case to the shared command router.
type orchAliasRun struct {
	router *core.CommandRouter
	tc     orchAliasCase
}

func (r orchAliasRun) test(t *testing.T) {
	res := r.router.Parse(r.tc.input)
	if res == nil || res.Command == nil {
		t.Fatalf("router.Parse(%q) did not resolve a command (res=%+v)", r.tc.input, res)
	}
	if res.Command.Name() != "orchestrate" || res.CmdName != r.tc.wantCmdName {
		t.Errorf("resolved command = %q (CmdName %q), want orchestrate (%q)", res.Command.Name(), res.CmdName, r.tc.wantCmdName)
	}
	got, err := parseOrchestrateInput(res.Args)
	if err != nil {
		t.Fatalf("parseOrchestrateInput(%q) error: %v", res.Args, err)
	}
	if got != r.tc.want {
		t.Errorf("parsed args %q = %+v, want %+v", res.Args, got, r.tc.want)
	}
}

func orchAliasCases() []orchAliasCase {
	return []orchAliasCase{
		{"/orchestrate:template:xyz", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "xyz"}},
		{"/orchestrate::template:xyz", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "xyz"}},
		{"/orchestrate:new:template:xyz", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "xyz"}},
		{"/orchestrate:new:template=xyz,topology=fanout", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "xyz", Topology: "fanout"}},
		{"/orch:template:xyz", "orch", OrchestrateInput{Subcommand: "new", Template: "xyz"}},
		{"/orchestration:template:xyz", "orchestration", OrchestrateInput{Subcommand: "new", Template: "xyz"}},
		{"/orchestration:new:template=xyz,topology=fanout", "orchestration", OrchestrateInput{Subcommand: "new", Template: "xyz", Topology: "fanout"}},
		{"/orchestrate:template:My orchestrator", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "My orchestrator"}},
		{"/orchestrate:template:My orchestrator,topology=fanout", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "My orchestrator", Topology: "fanout"}},
		{"/orchestrate::template:My orchestrator", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "My orchestrator"}},
		{"/orchestrate:new:template:My orchestrator", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "My orchestrator"}},
		{"/orchestrate:template=My orchestrator", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "My orchestrator"}},
		{"/orchestrate:new:template=My orchestrator,topology=pipeline", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "My orchestrator", Topology: "pipeline"}},
		{"/orchestrate:template:Équipe QA,topology=fanout", "orchestrate", OrchestrateInput{Subcommand: "new", Template: "Équipe QA", Topology: "fanout"}},
	}
}

func TestOrchestrateCommandAliasMetadataAndHelp(t *testing.T) {
	cmd := &OrchestrateCommand{}
	aliases := cmd.Aliases()
	wantAliases := []string{"orch", "orchestration", "orchestrator"}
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

func TestParseOrchestrateInputSpacedTemplateForms(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want OrchestrateInput
	}{
		{"bare key=value", []string{"new", "template=My orchestrator"}, OrchestrateInput{Subcommand: "new", Template: "My orchestrator"}},
		{"bare colon token", []string{"new", "template:Refactor v2"}, OrchestrateInput{Subcommand: "new", Template: "Refactor v2"}},
		{"literal marker token", []string{"new", ":template:My orchestrator"}, OrchestrateInput{Subcommand: "new", Template: "My orchestrator"}},
		{"bare key plus spaced value", []string{"new", "template", "My orchestrator"}, OrchestrateInput{Subcommand: "new", Template: "My orchestrator"}},
		{"router split comma tail", []string{"template", "My orchestrator,topology=fanout"}, OrchestrateInput{Subcommand: "new", Template: "My orchestrator", Topology: "fanout"}},
		{"spaced id plus separate topology key", []string{"template", "My orchestrator", "topology=fanout"}, OrchestrateInput{Subcommand: "new", Template: "My orchestrator", Topology: "fanout"}},
		{"unicode letters and space", []string{"template=Équipe QA"}, OrchestrateInput{Subcommand: "new", Template: "Équipe QA"}},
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

	for _, bad := range []string{"has,comma", " leading", "trailing ", ":leading", "a=b", "a/b", "bad$id", "-lead"} {
		if _, err := parseOrchestrateInput([]string{"template", bad}); err == nil {
			t.Errorf("router-split template %q accepted, want error", bad)
		}
	}
}

func TestOrchestrateSpacedTemplateCompletions(t *testing.T) {
	ctx := core.Context{Config: &config.Config{Orchestrator: config.OrchestratorConfig{
		Templates: map[string]config.OrchestratorTemplate{
			"My orchestrator":   {Topology: "hub"},
			"My orchestrator 2": {Topology: "fanout"},
			"Équipe QA":         {Topology: "hub"},
		},
	}}}
	cases := []struct {
		prefix string
		want   []string
	}{
		{"template:My ", []string{"template:My orchestrator", "template:My orchestrator 2"}},
		{"template:my orchestrator", []string{"template:My orchestrator", "template:My orchestrator 2"}},
		{"template:My orchestrator 2", []string{"template:My orchestrator 2"}},
		{"new:template:My ", []string{"new:template:My orchestrator", "new:template:My orchestrator 2"}},
		{"template:", []string{"template:My orchestrator", "template:My orchestrator 2", "template:default", "template:Équipe QA"}},
	}
	for _, tc := range cases {
		got := orchestrateArgCompletions(ctx, tc.prefix)
		var vals []string
		for _, c := range got {
			vals = append(vals, c.Value)
		}
		if len(vals) != len(tc.want) {
			t.Errorf("orchestrateArgCompletions(%q) = %v, want %v", tc.prefix, vals, tc.want)
			continue
		}
		for i := range vals {
			if vals[i] != tc.want[i] {
				t.Errorf("orchestrateArgCompletions(%q)[%d] = %q, want %q", tc.prefix, i, vals[i], tc.want[i])
			}
		}
	}
}

// orchCompletionFixture carries the config and command shared by the template
// completion subtests.
type orchCompletionFixture struct {
	ctx core.Context
	cmd *OrchestrateCommand
}

func newOrchCompletionFixture() *orchCompletionFixture {
	return &orchCompletionFixture{
		ctx: core.Context{Config: &config.Config{Orchestrator: config.OrchestratorConfig{
			Templates: map[string]config.OrchestratorTemplate{
				"zeta":  {Topology: "hub"},
				"alpha": {Topology: "fanout"},
				"beta":  {Topology: "pipeline"},
			},
		}}},
		cmd: &OrchestrateCommand{},
	}
}

// assertClean enforces the B1 contract on any completion list: no `::`
// separators, no leading `:`, no bare `template:` / `:template:` placeholders,
// no duplicate values, and every template entry names an existing template ID.
func (f *orchCompletionFixture) assertClean(t *testing.T, label string, comps []core.ArgCompletion, wantOnlyTemplates bool) {
	t.Helper()
	assertCleanOrchTemplateCompletions(t, f.ctx.Config, label, comps, wantOnlyTemplates)
}

func TestOrchestrateTemplateCompletions(t *testing.T) {
	f := newOrchCompletionFixture()
	t.Run("root offers clean subcommands and template:<id> entries", f.subtestRoot)
	t.Run("template, template:, and legacy colon forms return only existing templates", f.subtestTemplateForms)
	t.Run("template ID prefix filters to matching existing templates", f.subtestTemplateIDPrefix)
	t.Run("new subcommand scope offers clean new:template:<id> forms", f.subtestNewScope)
	t.Run("nil config and empty user catalog propose only built-in template entry and no placeholders", f.subtestEmptyCatalog)
	t.Run("parser still accepts legacy and space-separated template forms", f.subtestParserForms)
}

func (f *orchCompletionFixture) subtestRoot(t *testing.T) {
	comps := f.cmd.CompleteArgs(f.ctx, "")
	vals := orchCompletionValues(comps)
	if !sort.StringsAreSorted(vals) {
		t.Errorf("completions not sorted: %v", vals)
	}
	f.assertClean(t, "root", comps, false)
	for _, want := range []string{"new", "manage", "list", "resume", "delete", "steer", "tab", "browser", "template:alpha", "template:beta", "template:default", "template:zeta"} {
		if !orchContainsString(vals, want) {
			t.Errorf("root completions missing %q: %v", want, vals)
		}
	}
}

func (f *orchCompletionFixture) subtestTemplateForms(t *testing.T) {
	want := []string{"template:alpha", "template:beta", "template:default", "template:zeta"}
	for _, p := range []string{"template", "template:", ":template:", ":template", "::template:"} {
		comps := f.cmd.CompleteArgs(f.ctx, p)
		f.assertClean(t, p, comps, true)
		got := orchCompletionValues(comps)
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("CompleteArgs(%q) = %v, want %v", p, got, want)
		}
	}
}

func (f *orchCompletionFixture) subtestTemplateIDPrefix(t *testing.T) {
	got := orchCompletionValues(f.cmd.CompleteArgs(f.ctx, "template:al"))
	if len(got) != 1 || got[0] != "template:alpha" {
		t.Errorf("CompleteArgs(template:al) = %v, want [template:alpha]", got)
	}
	if got := f.cmd.CompleteArgs(f.ctx, "template:unknown"); len(got) != 0 {
		t.Errorf("unknown template prefix must return no entries, got %v", got)
	}
}

func (f *orchCompletionFixture) subtestNewScope(t *testing.T) {
	got := orchCompletionValues(f.cmd.CompleteArgs(f.ctx, "new:"))
	want := []string{"new:template:alpha", "new:template:beta", "new:template:default", "new:template:zeta"}
	f.assertClean(t, "new:", f.cmd.CompleteArgs(f.ctx, "new:"), true)
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("CompleteArgs(new:) = %v, want %v", got, want)
	}
	gotNew := orchCompletionValues(f.cmd.CompleteArgs(f.ctx, "new"))
	f.assertClean(t, "new", f.cmd.CompleteArgs(f.ctx, "new"), false)
	if !orchContainsString(gotNew, "new") || !orchContainsString(gotNew, "new:template:alpha") {
		t.Errorf("CompleteArgs(new) missing new or new:template:alpha: %v", gotNew)
	}
}

// emptyCatalogTemplateScope reports whether the prefix p is template-scoped.
func emptyCatalogTemplateScope(p string) bool {
	return p == "template" || strings.Contains(p, "template:")
}

// assertEmptyCatalogEntry rejects any non-built-in template entry.
func assertEmptyCatalogEntry(t *testing.T, p string, c core.ArgCompletion) {
	t.Helper()
	if !strings.Contains(c.Value, "template") {
		return
	}
	wantBuiltin := "template:default"
	if p == "new:" {
		wantBuiltin = "new:template:default"
	}
	if c.Value != wantBuiltin {
		t.Errorf("empty user catalog proposed non-built-in template entry %q for %q", c.Value, p)
	}
}

func (f *orchCompletionFixture) assertEmptyCatalogContext(t *testing.T, cctx core.Context) {
	t.Helper()
	for _, p := range []string{"", "template", "template:", ":template:", "new:"} {
		comps := f.cmd.CompleteArgs(cctx, p)
		f.assertClean(t, "empty catalog "+p, comps, emptyCatalogTemplateScope(p))
		for _, c := range comps {
			assertEmptyCatalogEntry(t, p, c)
		}
	}
}

func (f *orchCompletionFixture) subtestEmptyCatalog(t *testing.T) {
	for _, cctx := range []core.Context{{}, {Config: &config.Config{}}} {
		f.assertEmptyCatalogContext(t, cctx)
	}
}

func (f *orchCompletionFixture) subtestParserForms(t *testing.T) {
	for _, args := range [][]string{
		{":template:alpha"}, {"template:alpha"}, {"template", "alpha"},
		{"new", "template:alpha"}, {"new", ":template:alpha"}, {"new", "template", "alpha"},
		{"", "template", "alpha"},
	} {
		in, err := parseOrchestrateInput(args)
		if err != nil || in.Subcommand != "new" || in.Template != "alpha" {
			t.Errorf("parseOrchestrateInput(%q) = %+v err=%v, want new template alpha", args, in, err)
		}
	}
}

func assertCleanOrchTemplateCompletions(t *testing.T, cfg *config.Config, label string, comps []core.ArgCompletion, wantOnlyTemplates bool) {
	t.Helper()
	seen := map[string]bool{}
	for _, c := range comps {
		assertCleanOrchCompletionValue(t, cfg, label, c, wantOnlyTemplates, seen)
	}
}

func assertCleanOrchCompletionValue(t *testing.T, cfg *config.Config, label string, c core.ArgCompletion, wantOnlyTemplates bool, seen map[string]bool) {
	t.Helper()
	v := c.Value
	if strings.Contains(v, "::") || strings.HasPrefix(v, ":") {
		t.Errorf("%s: unclean value %q (must have no `::` and no leading colon)", label, v)
	}
	if v == "template:" || v == ":template:" || v == "template" {
		t.Errorf("%s: bare placeholder row %q must not be proposed", label, v)
	}
	if strings.Contains(c.Description, "select an orchestration template") || strings.Contains(c.Description, "select a template for") {
		t.Errorf("%s: placeholder description on %q: %q", label, v, c.Description)
	}
	if seen[v] {
		t.Errorf("%s: duplicate value %q", label, v)
	}
	seen[v] = true
	if strings.Contains(v, "template:") {
		assertOrchTemplateCompletionID(t, cfg, label, v)
	} else if wantOnlyTemplates {
		t.Errorf("%s: non-template entry %q proposed under template scope", label, v)
	}
}

func assertOrchTemplateCompletionID(t *testing.T, cfg *config.Config, label, v string) {
	t.Helper()
	id := strings.TrimPrefix(strings.TrimPrefix(v, "new:"), "template:")
	if _, ok := cfg.Orchestrator.Templates[id]; !ok && id != config.BuiltinDefaultTemplateID {
		t.Errorf("%s: proposed template ID %q from %q does not exist", label, id, v)
	}
	if !strings.HasPrefix(v, "template:") && !strings.HasPrefix(v, "new:template:") {
		t.Errorf("%s: unexpected template value form %q", label, v)
	}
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
