// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/docs"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tools/ask"
	"github.com/pijalu/goa/tools/imagegen"
	lsptool "github.com/pijalu/goa/tools/lsp"
	"github.com/pijalu/goa/tools/swarm"
	"github.com/pijalu/goa/tools/todo"
	"gopkg.in/yaml.v3"
)

// These tests pin the embedded docs' exposure/default tables and TOOLS.md
// exposure claims against the real Deferred() method sets of the runtime tool
// structs and against the embedded default.yaml switches. Every read goes
// through the embedded docs FS / embedded default.yaml, and each test runs
// from a temp working directory outside the repository so it cannot
// accidentally read a source checkout's docs/ directory.

// toolExposureSamples maps each of the 22 ConfigurableTools() names to one or
// more concrete runtime tool instances. Family toggles list every member so
// the test also catches a family member gaining/losing Deferred().
func toolExposureSamples() map[string][]any {
	return map[string][]any{
		"agent":             {&multiagent.AgentTool{}},
		"agent_swarm":       {&swarm.AgentSwarmTool{}},
		"goa":               {&core.GoaCommandTool{}},
		"verify":            {&tools.VerifyTool{}},
		"ask_user_question": {&ask.AskUserQuestionTool{}},
		"python":            {&tools.PythonTool{}},
		"run_code":          {&tools.RunCodeTool{}},
		"bg_exec":           {&tools.BGExecTool{}},
		"delegate_to":       {&multiagent.DelegateTool{}},
		"goal":              {tools.NewGoalTools(nil, nil)[0]},
		"lsp":               {&lsptool.Tool{}},
		"memento":           {&tools.MementoTool{}},
		"terminals":         {&tools.TerminalsTool{}},
		"request_review":    {&multiagent.RequestReviewTool{}},
		"smartsearch":       {&tools.SmartSearchTool{}},
		"generate_image":    {&imagegen.Tool{}},
		"ssh_bash":          {&tools.SSHBashTool{}},
		"todo_list":         {&todo.TodoListTool{}},
		"mcp":               {&tools.AgentMCPTool{}},
		"schedule":          {&tools.ScheduleCreateTool{}, &tools.ScheduleDeleteTool{}, &tools.ScheduleListTool{}},
		"session":           {&tools.SessionSearchTool{}, &tools.SessionEventReadTool{}},
		"webfetch":          {&tools.WebFetchTool{}},
	}
}

// sampleDeferredExpected returns the Deferred() method-set expectation for one
// configurable tool's sample struct(s): true when the struct implements
// interface{ Deferred() bool } (all such methods must also report true).
func sampleDeferredExpected(t *testing.T, name string, samples []any) bool {
	t.Helper()
	if len(samples) == 0 {
		t.Fatalf("no sample structs provided for %q", name)
	}
	want := false
	for i, s := range samples {
		d, implements := s.(interface{ Deferred() bool })
		if i == 0 {
			want = implements
		} else if implements != want {
			t.Errorf("family %q members disagree on Deferred() implementation", name)
		}
		if implements && !d.Deferred() {
			t.Errorf("%s implements Deferred() bool but returns false on zero value; docs exposure rule assumes constant true", name)
		}
	}
	return want
}

// parseExposureCell classifies a table's Exposure / notes cell. To stay
// unambiguous every cell must START with either "Direct (non-deferred)" or
// "Deferred-eligible" and must not assert the opposite mode.
func parseExposureCell(raw string) (deferred bool, ok bool) {
	cell := strings.TrimSpace(strings.ReplaceAll(raw, "**", ""))
	switch {
	case strings.HasPrefix(cell, "Direct (non-deferred)"):
		return false, !strings.Contains(cell, "Deferred-eligible")
	case strings.HasPrefix(cell, "Deferred-eligible"):
		return true, !strings.Contains(strings.ToLower(cell), "direct")
	default:
		return false, false
	}
}

func toolExposureTableCells(t *testing.T) map[string]string {
	t.Helper()
	doc := selfdocConfigDoc(t)
	sec := selfdocSliceFrom(doc, "### Tool enable defaults (tools.enabled)\n", "\n### ", "\n## ")
	if sec == "" {
		t.Fatal("Tool enable defaults section missing from embedded CONFIGURATION")
	}
	cells := make(map[string]string)
	for _, line := range strings.Split(sec, "\n") {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) != 6 {
			t.Fatalf("malformed 4-column tool defaults row (got %d pipe parts): %s", len(parts), line)
		}
		name := selfdocFirstBacktick(parts[1])
		if _, dup := cells[name]; dup {
			t.Fatalf("duplicate tool defaults row for %q", name)
		}
		cells[name] = parts[4]
	}
	return cells
}

func assertToolExposureMatchesCode(t *testing.T) {
	t.Helper()
	ctList := tools.ConfigurableTools()
	if len(ctList) != 22 {
		t.Errorf("ConfigurableTools() has %d entries, want 22 — update docs table and sample map together", len(ctList))
	}
	samples := toolExposureSamples()
	if len(samples) != len(ctList) {
		t.Errorf("sample map covers %d names, ConfigurableTools() has %d", len(samples), len(ctList))
	}
	cells := toolExposureTableCells(t)
	if len(cells) != len(ctList) {
		t.Errorf("Exposure table has %d rows, ConfigurableTools() has %d", len(cells), len(ctList))
	}
	for _, ct := range ctList {
		members, inSamples := samples[ct.Name]
		cell, inDoc := cells[ct.Name]
		assertOneToolExposure(t, ct.Name, cell, inDoc, members, inSamples)
	}
}

func assertOneToolExposure(t *testing.T, name, cell string, inDoc bool, members []any, inSamples bool) {
	t.Helper()
	if !inSamples {
		t.Errorf("ConfigurableTool %q missing from test sample map", name)
	}
	if !inDoc {
		t.Errorf("ConfigurableTool %q missing from Exposure table", name)
	}
	if !inSamples || !inDoc {
		return
	}
	wantDeferred := sampleDeferredExpected(t, name, members)
	gotDeferred, ok := parseExposureCell(cell)
	if !ok {
		t.Errorf("tool %q Exposure cell %s must start with %q or %q and not contradict itself",
			name, strings.TrimSpace(cell), "Direct (non-deferred)", "Deferred-eligible")
		return
	}
	if gotDeferred != wantDeferred {
		t.Errorf("tool %q Exposure cell says deferred=%v, but runtime struct Deferred() method set says deferred=%v (cell: %s)",
			name, gotDeferred, wantDeferred, strings.TrimSpace(cell))
	}
}

func TestToolExposureDocsMatchDeferredMethodSet(t *testing.T) {
	t.Chdir(t.TempDir()) // run outside repo cwd: docs must come from embedded FS

	// Default/path columns stay pinned to ConfigurableTools() and default.yaml.
	defaultRows := selfdocToolDefaultRows(t)
	assertSelfdocToolDefaultsMatchRegistry(t, defaultRows)
	assertSelfdocToolDefaultsMatchEmbedded(t, defaultRows)

	// Exposure column pinned to real Deferred() method sets for all 22 entries.
	assertToolExposureMatchesCode(t)
}

func yamlMapAtPath(t *testing.T, root map[string]any, path ...string) map[string]any {
	t.Helper()
	cur := root
	for _, key := range path {
		next, ok := cur[key].(map[string]any)
		if !ok {
			t.Fatalf("expected YAML mapping at key %q (got %T)", key, cur[key])
		}
		cur = next
	}
	return cur
}

func TestConfigDocsToolEnabledMapMatchesDefaultYAML(t *testing.T) {
	t.Chdir(t.TempDir()) // outside repo cwd

	docsEnabled := yamlMapAtPath(t, selfdocConfigStructureMap(t), "tools", "enabled")

	raw, err := config.DefaultConfigYAML()
	if err != nil {
		t.Fatalf("DefaultConfigYAML: %v", err)
	}
	var embedded map[string]any
	if err := yaml.Unmarshal([]byte(raw), &embedded); err != nil {
		t.Fatalf("parse embedded default.yaml: %v", err)
	}
	wantEnabled := yamlMapAtPath(t, embedded, "tools", "enabled")

	if !reflect.DeepEqual(docsEnabled, wantEnabled) {
		t.Errorf("docs Config File Structure tools.enabled map differs from embedded default.yaml tools.enabled:\ndocs: %v\nyaml: %v",
			docsEnabled, wantEnabled)
	}
	if len(docsEnabled) != 20 {
		t.Errorf("tools.enabled map has %d switches, want 20 (19 tool switches + clarify_disabled)", len(docsEnabled))
	}
}

func assertToolsDocSectionContains(t *testing.T, sec, label string, must []string) {
	t.Helper()
	if sec == "" {
		t.Errorf("TOOLS.md section missing for %s", label)
		return
	}
	for _, m := range must {
		if !strings.Contains(sec, m) {
			t.Errorf("TOOLS.md %s section missing %q", label, m)
		}
	}
}

func assertToolsDocSectionOmits(t *testing.T, sec, label string, forbidden []string) {
	t.Helper()
	for _, bad := range forbidden {
		if strings.Contains(sec, bad) {
			t.Errorf("TOOLS.md %s section still contains stale claim %q", label, bad)
		}
	}
}

func TestToolDocsDefaultExposureAndPersistenceClaims(t *testing.T) {
	t.Chdir(t.TempDir()) // outside repo cwd

	runCode := selfdocToolSection(t, "### `run_code`")
	assertToolsDocSectionOmits(t, runCode, "run_code", []string{"**Withheld:**"})
	assertToolsDocSectionContains(t, runCode, "run_code", []string{"`tools.enabled.run_code`", "false", "non-deferred"})

	goalSec := selfdocToolSection(t, "### `goal`")
	assertToolsDocSectionContains(t, goalSec, "goal", []string{"`tools.enabled.goal`", "non-deferred", "no goal"})

	rrSec := selfdocToolSection(t, "### `request_review`")
	assertToolsDocSectionOmits(t, rrSec, "request_review", []string{"`webfetch` + `lsp` + `mcp`"})

	schedSec := selfdocSliceFrom(selfdocToolsDoc(t), "### `schedule_create`", "\n## ")
	assertToolsDocSectionOmits(t, schedSec, "schedule family", []string{"not across sessions", "session-local"})
	assertToolsDocSectionContains(t, schedSec, "schedule family", []string{".goa/schedule/jobs.json", "restart"})

	cfgDoc := selfdocConfigDoc(t)
	para := selfdocSliceFrom(cfgDoc, "**Direct vs deferred (`tool` proxy)**", "\n\n")
	assertToolsDocSectionContains(t, para, "CONFIGURATION Direct vs deferred paragraph", []string{
		"`run_code`", "`webfetch`", "`lsp`", "`run_skill`", "`generate_image`",
	})

	summary := selfdocSliceFrom(selfdocToolsDoc(t), "## Default-enabled tools\n", "\n## ")
	assertToolsDocSectionContains(t, summary, "Default-enabled tools summary", []string{
		"`ask_user_question`", "`goal`", "`lsp`", "`mcp`", "`webfetch`", "`generate_image`",
		"clarify_disabled", "tools.image_generation.enabled",
	})
}

func selfdocToolsDoc(t *testing.T) string {
	t.Helper()
	s, err := docs.Get("TOOLS")
	if err != nil {
		t.Fatalf("docs.Get(TOOLS): %v", err)
	}
	return s
}
