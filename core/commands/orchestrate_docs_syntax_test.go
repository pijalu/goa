// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"html"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/core"
)

// Tests in this file lock documented /orchestrate syntax and template semantics
// to the REAL command router (core.CommandRouter.Parse) and parseOrchestrateInput,
// so help and docs cannot document forms that the router or parser rejects.

type orchDocWant struct {
	sub  string
	tmpl string
	topo string
	obj  string
	id   string
	msg  string
	conf bool
}

func newOrchestrateDocRouter(t *testing.T) *core.CommandRouter {
	t.Helper()
	reg := core.NewCommandRegistry()
	if err := reg.Register(&OrchestrateCommand{}); err != nil {
		t.Fatalf("register orchestrate: %v", err)
	}
	return core.NewCommandRouter(reg, nil)
}

func parseOrchestrateDocLine(t *testing.T, router *core.CommandRouter, line string) (OrchestrateInput, error) {
	t.Helper()
	res := router.Parse(line)
	if res == nil || res.Command == nil {
		t.Fatalf("router.Parse(%q) did not resolve a registered command (res=%+v)", line, res)
	}
	if res.CmdName != "orchestrate" && res.Command.Name() != "orchestrate" {
		t.Fatalf("router.Parse(%q) resolved command %q, want orchestrate", line, res.CmdName)
	}
	return parseOrchestrateInput(res.Args)
}

func assertOrchDocWant(t *testing.T, label string, in OrchestrateInput, err error, w orchDocWant) {
	t.Helper()
	if err != nil {
		t.Errorf("%s failed parse: %v", label, err)
		return
	}
	if in.Subcommand != w.sub || in.Template != w.tmpl || in.Topology != w.topo ||
		in.Objective != w.obj || in.ID != w.id || in.Message != w.msg || in.Confirm != w.conf {
		t.Errorf("%s parsed as %+v, want %+v", label, in, w)
	}
}

func assertOrchSubTmpl(t *testing.T, label string, in OrchestrateInput, err error, sub, tmpl string) {
	t.Helper()
	if err != nil || in.Subcommand != sub || in.Template != tmpl {
		t.Errorf("%s -> in=%+v err=%v, want sub=%q tmpl=%q", label, in, err, sub, tmpl)
	}
}

func orchestrateHelpExpectedTable() map[string]orchDocWant {
	return map[string]orchDocWant{
		"/orchestrate:template:review":  {sub: "new", tmpl: "review"},
		"/orchestrate :template:review": {sub: "new", tmpl: "review"},
		"/orchestrate:new:template=review,topology=fanout,objective=Refactor auth layer": {
			sub: "new", tmpl: "review", topo: "fanout", obj: "Refactor auth layer",
		},
		"/orchestrate:new:topology=fanout,objective=Refactor auth layer": {
			sub: "new", topo: "fanout", obj: "Refactor auth layer",
		},
		"/orchestrate:resume:id=happy.hare":                     {sub: "resume", id: "happy.hare"},
		"/orchestrate:delete:id=happy.hare,confirm=true":        {sub: "delete", id: "happy.hare", conf: true},
		"/orchestrate:steer:id=all,message=consider edge cases": {sub: "steer", id: "all", msg: "consider edge cases"},
		"/orchestrate:steer:id=coder-1,message=use bcrypt":      {sub: "steer", id: "coder-1", msg: "use bcrypt"},
		// Additional forms shown in the Template selection and Actions sections:
		"/orchestrate::template:xyz":     {sub: "new", tmpl: "xyz"},
		"/orchestrate:template=xyz":      {sub: "new", tmpl: "xyz"},
		"/orchestrate new :template:xyz": {sub: "new", tmpl: "xyz"},
		"/orchestrate new template:xyz":  {sub: "new", tmpl: "xyz"},
		"/orchestrate:new:template:xyz":  {sub: "new", tmpl: "xyz"},
		"/orchestrate:template:xyz,topology=fanout,objective=<text>": {
			sub: "new", tmpl: "xyz", topo: "fanout", obj: "<text>",
		},
		"/orchestrate:list":    {sub: "list"},
		"/orchestrate:browser": {sub: "browser"},
	}
}

func assertHelpExamplesSection(t *testing.T, long string, expected map[string]orchDocWant, router *core.CommandRouter) {
	t.Helper()
	_, exPart, ok := strings.Cut(long, "\nExamples:\n")
	if !ok {
		t.Fatal("orchestrate.long.md missing 'Examples:' section")
	}
	exBody, _, ok := strings.Cut(exPart, "\nAliases:")
	if !ok {
		t.Fatal("orchestrate.long.md missing 'Aliases:' trailer after Examples:")
	}
	exCount := 0
	for _, rawLine := range strings.Split(exBody, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		exCount++
		w, known := expected[line]
		if !known {
			t.Errorf("Examples: line %q is not covered by expected table in this test", line)
			continue
		}
		in, err := parseOrchestrateDocLine(t, router, line)
		assertOrchDocWant(t, "help Examples: "+line, in, err, w)
	}
	if exCount != 8 {
		t.Errorf("help Examples: has %d commands, want 8", exCount)
	}
}

func assertHelpStandaloneCommands(t *testing.T, long string, expected map[string]orchDocWant, router *core.CommandRouter) {
	t.Helper()
	for cmd, w := range expected {
		if strings.Contains(cmd, "<text>") {
			continue
		}
		if !strings.Contains(long, cmd) {
			t.Errorf("orchestrate.long.md does not contain tested command %q", cmd)
		}
		in, err := parseOrchestrateDocLine(t, router, cmd)
		assertOrchDocWant(t, "documented command "+cmd, in, err, w)
	}
}

func assertHelpTabAndTemplateForms(t *testing.T, router *core.CommandRouter) {
	t.Helper()
	for _, tabKey := range []string{"stats", "conversation", "1", "2"} {
		line := "/orchestrate:tab:" + tabKey
		in, err := parseOrchestrateDocLine(t, router, line)
		if err != nil || in.Subcommand != "tab" {
			t.Errorf("tab selector %q -> in=%+v err=%v, want subcommand=tab", line, in, err)
		}
	}
	for _, line := range []string{
		"/orchestrate:template:xyz",
		"/orchestrate:template=xyz",
		"/orchestrate::template:xyz",
		"/orchestrate :template:xyz",
		"/orchestrate new :template:xyz",
		"/orchestrate new template:xyz",
		"/orchestrate:new:template:xyz",
		"/orchestrate:new:template=xyz,objective=Build it",
		"/orchestrate:template:xyz,topology=fanout,objective=Build it",
		"/orchestrate:new:template=xyz,topology=fanout,objective=Build it",
	} {
		in, err := parseOrchestrateDocLine(t, router, line)
		assertOrchSubTmpl(t, "template form "+line, in, err, "new", "xyz")
	}
}

func TestOrchestrateLongHelpExamplesAllParseThroughRouter(t *testing.T) {
	long := (&OrchestrateCommand{}).LongHelp()
	router := newOrchestrateDocRouter(t)
	expected := orchestrateHelpExpectedTable()

	assertHelpExamplesSection(t, long, expected, router)
	assertHelpStandaloneCommands(t, long, expected, router)
	assertHelpTabAndTemplateForms(t, router)
}

func TestOrchestrateDocumentedErrorAndCaveatClaims(t *testing.T) {
	router := newOrchestrateDocRouter(t)

	// Space-only subcommands documented as unsupported must NOT resolve via router.
	for _, line := range []string{
		"/orchestrate new hub Research X",
		"/orchestrate list",
		"/orchestrate resume happy.hare",
		"/orchestrate steer all hi",
	} {
		res := router.Parse(line)
		if res != nil && res.Command != nil {
			t.Errorf("space-only form %q unexpectedly resolved to %v (docs say unsupported)", line, res.Command.Name())
		}
	}

	// Parse-level errors documented in help must return non-nil errors.
	for _, line := range []string{
		"/orchestrate:template:",
		"/orchestrate:new:template:",
		"/orchestrate:template:bad$id",
		"/orchestrate:template:-lead",
		"/orchestrate:template:xyz:extra",
		"/orchestrate:new:template=xyz,template=xyz",
		"/orchestrate:new:template:xyz:template=xyz",
		"/orchestrate:resume:template:xyz",
		"/orchestrate:resume:id=abc:template=xyz",
		"/orchestrate:delete:template:xyz",
		"/orchestrate:steer:template:xyz,message=hi",
		"/orchestrate:list:template:xyz",
		"/orchestrate:tab:template:xyz",
		"/orchestrate:browser:template:xyz",
	} {
		in, err := parseOrchestrateDocLine(t, router, line)
		if err == nil {
			t.Errorf("documented error form %q unexpectedly parsed as %+v", line, in)
		}
	}

	// The documented router caveat: ':template:' inside an inline objective is
	// split on ':' by the router and treated as a template option.
	in, err := parseOrchestrateDocLine(t, router, "/orchestrate:new:objective=Explain :template:foo")
	if err != nil || in.Template != "foo" {
		t.Errorf("router caveat check: in=%+v err=%v, want Template=foo (documented reason to use Objective prompt)", in, err)
	}
}

func readOrchestrateDocs(t *testing.T) map[string]string {
	t.Helper()
	docs := map[string]string{}
	for _, rel := range []string{
		"ORCHESTRATOR.md", "CONFIGURATION.md", "COMMANDS.md", "USER-GUIDE.md", "WEBUI.md", "HOTKEYS.md",
	} {
		docs[rel] = readHelpDocForTest(t, filepath.Join("../../docs", rel))
	}
	return docs
}

func assertOrchestrateHelpNotStale(t *testing.T) {
	t.Helper()
	helpFiles := map[string]string{
		"orchestrate.long.md": (&OrchestrateCommand{}).LongHelp(),
		"config.long.md":      (&ConfigCommand{}).LongHelp(),
	}
	for name, body := range helpFiles {
		for _, bad := range []string{
			"stats/all/<agent>",
			"one tab per agent, and an All tab",
			"Cycle tabs with Ctrl+x",
			"steer <role>:",
			"steer all:",
		} {
			if strings.Contains(body, bad) {
				t.Errorf("help %s still contains stale claim %q", name, bad)
			}
		}
	}
	cfgHelp := helpFiles["config.long.md"]
	if !strings.Contains(cfgHelp, "Orchestrator") || !strings.Contains(cfgHelp, "Templates") ||
		!strings.Contains(cfgHelp, "default_template") {
		t.Errorf("config.long.md should document /config → Orchestrator → Templates menu")
	}
	if !strings.Contains(helpFiles["orchestrate.long.md"], "/orchestrate:template:xyz,topology=fanout,objective=<text>") {
		t.Errorf("orchestrate.long.md missing documented comma-tail marker form")
	}
}

func assertDocsForbiddenAbsent(t *testing.T, docs map[string]string) {
	t.Helper()
	forbiddenByDoc := map[string][]string{
		"ORCHESTRATOR.md": {
			`/orchestrate new fanout goal`, `/orchestrate steer <`, `/orchestrate:steer <`,
			`Add ` + "`goal <objective>`", `Write it to exactly one of`,
		},
		"COMMANDS.md": {
			`/orchestrate new hub "`, `/orchestrate new fanout "`, `/orchestrate new fanout goal`,
			`/orchestrate resume run-`, `/orchestrate steer all "`, "  /orchestrate list\n",
			"  /orchestrate list\r\n",
		},
		"USER-GUIDE.md": {
			`/orchestrate new hub "`, `/orchestrate new fanout "`, `/orchestrate new fanout goal`,
			`/orchestrate resume <run-id>`, "\n/orchestrate steer ", `/orch new hub`,
			"Conversation and Stats tabs", "Most recently started agent",
			"GOA_ORCHESTRATOR_ROLES_*",
		},
		"HOTKEYS.md": {
			"Switch orchestrator tab (Conversation ↔ Stats)",
		},
		"CONFIGURATION.md": {
			"GOA_ORCHESTRATOR_ROLES_*",
		},
		"WEBUI.md": {},
	}
	for name, bads := range forbiddenByDoc {
		for _, bad := range bads {
			if strings.Contains(docs[name], bad) {
				t.Errorf("docs/%s contains stale syntax/semantics %q", name, bad)
			}
		}
	}
}

func assertDocsRequiredPresent(t *testing.T, docs map[string]string) {
	t.Helper()
	for _, required := range []struct{ doc, substr string }{
		{"CONFIGURATION.md", "default_template"},
		{"CONFIGURATION.md", ":template:"},
		{"CONFIGURATION.md", "Orchestrator and named templates"},
		{"ORCHESTRATOR.md", ":template:<id>"},
		{"ORCHESTRATOR.md", "default_template"},
		{"ORCHESTRATOR.md", "Template selection syntax"},
		{"ORCHESTRATOR.md", "Selection matrix"},
		{"ORCHESTRATOR.md", "Ctrl+x"},
		{"WEBUI.md", "Orchestration and templates in WebUI"},
		{"COMMANDS.md", "/orchestrate:template:<id>"},
	} {
		if !strings.Contains(docs[required.doc], required.substr) {
			t.Errorf("docs/%s missing required documented content %q", required.doc, required.substr)
		}
	}
}

func assertDocsQuotedExamplesParse(t *testing.T, docs map[string]string) {
	t.Helper()
	router := newOrchestrateDocRouter(t)
	for _, tc := range []struct {
		doc, snippet, sub, tmpl string
	}{
		{"ORCHESTRATOR.md", "/orchestrate:template:build-review", "new", "build-review"},
		{"ORCHESTRATOR.md", "/orchestrate :template:build-review", "new", "build-review"},
		{"ORCHESTRATOR.md", "/orchestrate:new:template=build-review,objective=Build X", "new", "build-review"},
		{"ORCHESTRATOR.md", "/orchestrate:new:objective=Research X and summarize", "new", ""},
		{"ORCHESTRATOR.md", "/orchestrate:steer:id=all,message=Consider edge cases", "steer", ""},
		{"COMMANDS.md", "/orchestrate:template:review", "new", "review"},
		{"COMMANDS.md", "/orchestrate :template:review", "new", "review"},
		{"COMMANDS.md", "/orchestrate:new:template=review,objective=Review auth layer", "new", "review"},
		{"COMMANDS.md", "/orchestrate:resume:id=happy.hare", "resume", ""},
		{"COMMANDS.md", "/orchestrate:steer:id=all,message=consider edge cases", "steer", ""},
		{"USER-GUIDE.md", "/orchestrate:template:review", "new", "review"},
		{"USER-GUIDE.md", "/orchestrate :template:review", "new", "review"},
		{"USER-GUIDE.md", "/orchestrate new :template:review", "new", "review"},
		{"USER-GUIDE.md", "/orchestrate:new:template=review,objective=Review auth", "new", "review"},
		{"USER-GUIDE.md", "/orch:template:review", "new", "review"},
		{"USER-GUIDE.md", "/orch:resume:id=happy.hare", "resume", ""},
		{"USER-GUIDE.md", "/orchestrate:steer:id=orchestrator,message=staying on scope", "steer", ""},
		{"WEBUI.md", "/orchestrate:template:<id>", "new", "<id>"},
	} {
		if !strings.Contains(docs[tc.doc], tc.snippet) {
			t.Errorf("docs/%s missing quoted example %q", tc.doc, tc.snippet)
		}
		line := strings.ReplaceAll(tc.snippet, "<id>", "review")
		in, err := parseOrchestrateDocLine(t, router, line)
		wantTmpl := strings.ReplaceAll(tc.tmpl, "<id>", "review")
		assertOrchSubTmpl(t, "docs/"+tc.doc+" example "+line, in, err, tc.sub, wantTmpl)
	}
}

func TestOrchestrateHelpAndDocsHaveNoStaleSyntaxOrTabsClaims(t *testing.T) {
	assertOrchestrateHelpNotStale(t)
	docs := readOrchestrateDocs(t)
	assertDocsForbiddenAbsent(t, docs)
	assertDocsRequiredPresent(t, docs)
	assertDocsQuotedExamplesParse(t, docs)
}

func extractOrchDemoCommands(body string) []string {
	const openTag, closeTag = `<span class="prompt">`, `</span>`
	var cmds []string
	for _, line := range strings.Split(body, "\n") {
		rest := line
		for strings.Contains(rest, openTag) {
			_, after, _ := strings.Cut(rest, openTag)
			cmd, tail, ok := strings.Cut(after, closeTag)
			if !ok {
				break
			}
			rest = tail
			cmd = strings.TrimSpace(html.UnescapeString(cmd))
			if strings.HasPrefix(cmd, "/orch") {
				cmds = append(cmds, cmd)
			}
		}
	}
	return cmds
}

func TestOrchestrateDemoScriptUsesSupportedSyntax(t *testing.T) {
	body := readHelpDocForTest(t, filepath.Join("../../docs/demos", "record-orchestrator-demo.sh"))
	badForms := []string{
		`/orchestrate new `, `/orchestrate list`, `/orchestrate resume `,
		`/orchestrate steer `, `/orchestrate tab `, "Switch tabs with <code>Ctrl+x</code>",
		"tab bar appears above the input line", "targets the most recently started",
	}
	for _, bad := range badForms {
		if strings.Contains(body, bad) {
			t.Errorf("demo script contains stale syntax/claim %q", bad)
		}
	}
	router := newOrchestrateDocRouter(t)
	for _, cmd := range extractOrchDemoCommands(body) {
		if strings.Contains(cmd, "\\") {
			continue
		}
		if _, err := parseOrchestrateDocLine(t, router, cmd); err != nil {
			t.Errorf("demo prompt command %q failed parse: %v", cmd, err)
		}
	}
}

func TestOrchestrateDemoHTMLUsesSupportedSyntax(t *testing.T) {
	body := readHelpDocForTest(t, filepath.Join("../../docs/demos", "orchestrator-demo.html"))
	for _, bad := range []string{"/orchestrate:resume:&lt;", "/orchestrate resume", "agent's tab"} {
		if strings.Contains(body, bad) {
			t.Errorf("orchestrator-demo.html contains stale syntax/claim %q", bad)
		}
	}
	router := newOrchestrateDocRouter(t)
	for _, cmd := range extractOrchDemoCommands(body) {
		if strings.Contains(cmd, "<") {
			continue
		}
		if _, err := parseOrchestrateDocLine(t, router, cmd); err != nil {
			t.Errorf("demo html command %q failed parse: %v", cmd, err)
		}
	}
}

func readHelpDocForTest(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}
