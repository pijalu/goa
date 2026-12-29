// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/docs"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tools/swarm"
	"gopkg.in/yaml.v3"
)

// These tests machine-check the embedded self-service configuration docs and
// tool docs against real in-process execution paths (GoaCommandTool wired with
// strict live callbacks, CascadeLoader on temp dirs, and RunConfigCLI). No
// `go build` and no network calls belong here; real binary runs happen in the
// validation scripts outside the unit-test package budget.

const selfdocSelfServiceHeading = "## Model self-service configuration\n"

// ---------------------------------------------------------------------------
// Pure extraction helpers
// ---------------------------------------------------------------------------

type selfdocFence struct {
	lang string
	body string
}

type selfdocFenceParser struct {
	out  []selfdocFence
	cur  strings.Builder
	lang string
	open bool
}

func (p *selfdocFenceParser) line(raw string) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "```") {
		if p.open {
			p.cur.WriteString(raw)
			p.cur.WriteByte('\n')
		}
		return
	}
	if p.open {
		p.out = append(p.out, selfdocFence{lang: p.lang, body: strings.TrimRight(p.cur.String(), "\n")})
		p.cur.Reset()
	} else {
		p.lang = strings.TrimSpace(strings.TrimPrefix(trimmed, "```"))
	}
	p.open = !p.open
}

func selfdocFences(src string) []selfdocFence {
	var p selfdocFenceParser
	for _, line := range strings.Split(src, "\n") {
		p.line(line)
	}
	return p.out
}

func selfdocBlocksOfLang(src, lang string) []string {
	var out []string
	for _, f := range selfdocFences(src) {
		if f.lang == lang {
			out = append(out, f.body)
		}
	}
	return out
}

func selfdocConfigDoc(t *testing.T) string {
	t.Helper()
	s, err := docs.Get("CONFIGURATION")
	if err != nil {
		t.Fatalf("docs.Get(CONFIGURATION): %v", err)
	}
	return s
}

func selfdocConfigSection(t *testing.T) string {
	t.Helper()
	s := selfdocSliceFrom(selfdocConfigDoc(t), selfdocSelfServiceHeading, "\n## ")
	if s == "" {
		t.Fatalf("missing %q section in CONFIGURATION.md", strings.TrimSpace(selfdocSelfServiceHeading))
	}
	return s
}

func selfdocSliceFrom(src, startMarker string, stopMarkers ...string) string {
	start := strings.Index(src, startMarker)
	if start < 0 {
		return ""
	}
	rest := src[start+len(startMarker):]
	end := len(rest)
	for _, stop := range stopMarkers {
		if i := strings.Index(rest, stop); i >= 0 && i < end {
			end = i
		}
	}
	return src[start : start+len(startMarker)+end]
}

func selfdocFirstYAMLUnder(headingSection string) string {
	blocks := selfdocBlocksOfLang(headingSection, "yaml")
	if len(blocks) == 0 {
		return ""
	}
	return blocks[0]
}

func selfdocFixtureYAML(t *testing.T) string {
	t.Helper()
	sec := selfdocConfigSection(t)
	sub := selfdocSliceFrom(sec, "### Example providers and models (fixture for recipes)", "\n### ")
	block := selfdocFirstYAMLUnder(sub)
	if block == "" {
		t.Fatal("fixture YAML block missing under fixture heading")
	}
	return block
}

func selfdocDefaultConfig(t *testing.T) *config.Config {
	t.Helper()
	raw, err := config.DefaultConfigYAML()
	if err != nil {
		t.Fatalf("DefaultConfigYAML: %v", err)
	}
	cfg := &config.Config{}
	if err := yaml.Unmarshal([]byte(raw), cfg); err != nil {
		t.Fatalf("unmarshal default.yaml: %v", err)
	}
	return cfg
}

func selfdocMergeLayer(base *config.Config, yamlBody string) (*config.Config, error) {
	layer := &config.Config{}
	if err := yaml.Unmarshal([]byte(yamlBody), layer); err != nil {
		return nil, err
	}
	out := base.DeepCopy()
	out.DeepMerge(layer)
	return out, nil
}

func selfdocFixtureBase(t *testing.T) *config.Config {
	t.Helper()
	base, err := selfdocMergeLayer(selfdocDefaultConfig(t), selfdocFixtureYAML(t))
	if err != nil {
		t.Fatalf("merge fixture YAML: %v", err)
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("fixture base failed Validate(): %v", err)
	}
	return base
}

type selfdocRow struct {
	cmd string
	key string
	exp string
}

func selfdocUnbacktick(s string) string {
	if len(s) >= 2 && strings.HasPrefix(s, "`") && strings.HasSuffix(s, "`") {
		return s[1 : len(s)-1]
	}
	return s
}

func selfdocFirstBacktick(s string) string {
	start := strings.Index(s, "`")
	if start < 0 {
		return ""
	}
	rest := s[start+1:]
	end := strings.Index(rest, "`")
	if end < 0 {
		return ""
	}
	return rest[:end]
}

func selfdocParseRunbookLine(line string) (selfdocRow, bool) {
	parts := strings.Split(line, "|")
	if len(parts) != 5 {
		return selfdocRow{}, false
	}
	var cells [3]string
	for i, raw := range parts[1:4] {
		c := strings.TrimSpace(raw)
		if strings.Trim(c, "-") == "" {
			return selfdocRow{}, false
		}
		cells[i] = selfdocUnbacktick(c)
	}
	return selfdocRow{cmd: cells[0], key: cells[1], exp: cells[2]}, true
}

func selfdocRunbookRows(t *testing.T, section string) []selfdocRow {
	t.Helper()
	const header = "| command | key | expected |"
	idx := strings.Index(section, header)
	if idx < 0 {
		t.Fatalf("runbook header %q missing", header)
	}
	lines := strings.Split(section[idx+len(header):], "\n")[1:]
	var rows []selfdocRow
	seen := make(map[string]bool)
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "|") {
			break
		}
		row, ok := selfdocParseRunbookLine(trim)
		if !ok {
			continue
		}
		if seen[row.cmd] {
			t.Fatalf("duplicate runbook command %q", row.cmd)
		}
		seen[row.cmd] = true
		rows = append(rows, row)
	}
	return rows
}

func selfdocRowsByCmd(rows []selfdocRow) map[string]selfdocRow {
	m := make(map[string]selfdocRow, len(rows))
	for _, r := range rows {
		m[r.cmd] = r
	}
	return m
}

func selfdocCommandStrings(t *testing.T, section string) []string {
	t.Helper()
	var out []string
	for _, body := range selfdocBlocksOfLang(section, "json") {
		if !strings.Contains(body, "command_string") {
			continue
		}
		var v struct {
			CommandString string `json:"command_string"`
		}
		if err := json.Unmarshal([]byte(body), &v); err != nil {
			t.Fatalf("invalid command_string JSON block %q: %v", body, err)
		}
		if strings.TrimSpace(v.CommandString) == "" {
			t.Fatalf("empty command_string in JSON block %q", body)
		}
		out = append(out, v.CommandString)
	}
	return out
}

func selfdocShellCommandLines(body, prefix string, out []string) []string {
	for _, line := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "#") {
			continue
		}
		if strings.HasPrefix(trim, prefix) {
			out = append(out, trim)
		}
	}
	return out
}

func selfdocShConfigCommands(section string) []string {
	var out []string
	for _, f := range selfdocFences(section) {
		if f.lang == "sh" || f.lang == "bash" {
			out = selfdocShellCommandLines(f.body, "goa config", out)
		}
	}
	return out
}

func selfdocStringSet(items []string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, s := range items {
		m[s] = true
	}
	return m
}

func selfdocFilterPrefix(items []string, prefix string) []string {
	var out []string
	for _, s := range items {
		if strings.HasPrefix(s, prefix) {
			out = append(out, s)
		}
	}
	return out
}

func assertSelfdocBijection(t *testing.T, label string, left, right []string) {
	t.Helper()
	leftSet, rightSet := selfdocStringSet(left), selfdocStringSet(right)
	if len(leftSet) != len(left) {
		t.Errorf("%s left side has %d unique entries out of %d", label, len(leftSet), len(left))
	}
	if len(rightSet) != len(right) {
		t.Errorf("%s right side has %d unique entries out of %d", label, len(rightSet), len(right))
	}
	for _, s := range left {
		if !rightSet[s] {
			t.Errorf("%s: %q in examples but missing from verification table", label, s)
		}
	}
	for _, s := range right {
		if !leftSet[s] {
			t.Errorf("%s: %q in verification table but missing from examples", label, s)
		}
	}
}

// ---------------------------------------------------------------------------
// Minimal shell tokenizer for documented `goa config` lines
// ---------------------------------------------------------------------------

type selfdocLexer struct {
	tokens  []string
	cur     strings.Builder
	quote   rune
	escaped bool
	inWord  bool
}

func (l *selfdocLexer) writeRune(r rune) {
	l.cur.WriteRune(r)
	l.inWord = true
}

func (l *selfdocLexer) flush() {
	if l.inWord {
		l.tokens = append(l.tokens, l.cur.String())
		l.cur.Reset()
		l.inWord = false
	}
}

func (l *selfdocLexer) stepQuoted(r rune) {
	if r == l.quote {
		l.quote = 0
		return
	}
	if r == '\\' && l.quote == '"' {
		l.escaped = true
		return
	}
	l.writeRune(r)
}

func (l *selfdocLexer) stepBare(r rune) {
	switch {
	case r == '\\':
		l.escaped = true
		l.inWord = true
	case r == '\'' || r == '"':
		l.quote = r
		l.inWord = true
	case r == ' ' || r == '\t' || r == '\n':
		l.flush()
	default:
		l.writeRune(r)
	}
}

func (l *selfdocLexer) step(r rune) {
	if l.escaped {
		l.writeRune(r)
		l.escaped = false
		return
	}
	if l.quote != 0 {
		l.stepQuoted(r)
		return
	}
	l.stepBare(r)
}

func selfdocShellSplit(t *testing.T, s string) []string {
	t.Helper()
	lex := &selfdocLexer{}
	for _, r := range s {
		lex.step(r)
	}
	lex.flush()
	if lex.escaped || lex.quote != 0 {
		t.Fatalf("unterminated quote or escape in shell line %q", s)
	}
	return lex.tokens
}

// ---------------------------------------------------------------------------
// Real GoaCommandTool harness wired like wireLiveConfigCallbacks
// ---------------------------------------------------------------------------

type selfdocHarness struct {
	cl      *config.CascadeLoader
	homeDir string
	workDir string
	live    *config.Config
	router  *core.CommandRouter
	tool    *core.GoaCommandTool
	baseCtx core.Context
}

func newSelfdocHarness(t *testing.T, seedHomeYAML string) *selfdocHarness {
	t.Helper()
	h := &selfdocHarness{homeDir: t.TempDir(), workDir: t.TempDir()}
	if seedHomeYAML != "" {
		selfdocWriteHomeSeed(t, h.homeDir, seedHomeYAML)
	}
	cl := config.NewCascadeLoader(h.workDir, "", nil)
	cl.SetHomeDir(h.homeDir)
	cl.SetDiagnosticSink(func(config.Diagnostic) {})
	cfg, rep, err := cl.LoadWithReport()
	if err != nil || rep == nil || rep.FallbackErr != nil || rep.UsedDefaults || len(rep.Dropped) > 0 {
		t.Fatalf("initial cascade load failed or fell back: err=%v rep=%+v", err, rep)
	}
	h.cl = cl
	h.live = cfg
	h.baseCtx = h.buildContext(cfg)

	reg := core.NewCommandRegistry()
	if err := commands.RegisterAll(reg); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	h.router = core.NewCommandRouter(reg, nil)
	h.tool = core.NewGoaCommandToolWithContextFn(h.router, func() core.Context {
		run := h.baseCtx
		run.Config = h.live
		return run
	})
	return h
}

func selfdocWriteHomeSeed(t *testing.T, homeDir, yamlBody string) {
	t.Helper()
	gdir := filepath.Join(homeDir, ".goa")
	if err := os.MkdirAll(gdir, 0o755); err != nil {
		t.Fatalf("mkdir home .goa: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gdir, "config.yaml"), []byte(yamlBody), 0o644); err != nil {
		t.Fatalf("seed home config.yaml: %v", err)
	}
}

func (h *selfdocHarness) buildContext(initial *config.Config) core.Context {
	ctx := core.Context{
		Config:         initial,
		ConfigSaver:    h.cl,
		NonInteractive: true,
		ProjectDir:     h.workDir,
		DocsProvider:   &DocsProvider{},
		ToolRegistry:   tools.NewToolRegistry(),
		ToolFactory: func(name string) (agentic.Tool, bool) {
			return selfdocBuildRuntimeTool(h, name)
		},
	}
	ctx.RunOnCommandLoopFunc = func(fn func() error) error { return fn() }
	ctx.LiveConfigSnapshotFunc = func() *config.Config { return h.live }
	ctx.PublishLiveConfigFunc = func(c *config.Config) { h.live = c }
	ctx.SetConfigKeyFunc = func(key, raw string) error {
		run := h.baseCtx
		run.Config = h.live
		return commands.ApplyConfigSetStrict(run, key, raw)
	}
	ctx.ApplyConfigSetFunc = ctx.SetConfigKeyFunc
	ctx.GetConfigKeyFunc = func(key string) (string, error) {
		run := h.baseCtx
		run.Config = h.live
		return commands.GetConfigValue(run, key)
	}
	ctx.ListConfigKeysFunc = func() string {
		return commands.FormatConfigSchema(commands.ConfigSchemaList(), "")
	}
	ctx.ReloadConfigFunc = h.reloadFromDisk
	return ctx
}

func selfdocBuildRuntimeTool(h *selfdocHarness, name string) (agentic.Tool, bool) {
	switch name {
	case "goa":
		if h.tool != nil {
			return h.tool, true
		}
		return core.NewGoaCommandTool(h.router, h.baseCtx), true
	case "agent":
		return &multiagent.AgentTool{}, true
	case "agent_swarm":
		return &swarm.AgentSwarmTool{}, true
	case "delegate_to":
		return &multiagent.DelegateTool{}, true
	case "request_review":
		return &multiagent.RequestReviewTool{}, true
	default:
		return nil, false
	}
}

func (h *selfdocHarness) reloadFromDisk() error {
	fresh, rep, err := h.cl.LoadWithReport()
	if err != nil {
		return err
	}
	if rep == nil || rep.FallbackErr != nil || rep.UsedDefaults || len(rep.Dropped) > 0 {
		return fmt.Errorf("strict reload refused: %s", config.FallbackProblemSummary(rep))
	}
	h.live = fresh
	return nil
}

func selfdocRunGoa(t *testing.T, gt *core.GoaCommandTool, cmd string) (string, error) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"command_string": cmd})
	if err != nil {
		t.Fatalf("marshal command_string: %v", err)
	}
	return gt.Execute(string(body))
}

func selfdocMustGoa(t *testing.T, gt *core.GoaCommandTool, cmd string) string {
	t.Helper()
	out, err := selfdocRunGoa(t, gt, cmd)
	if err != nil {
		t.Fatalf("goa tool %q failed: %v", cmd, err)
	}
	return out
}

func checkSelfdocGoaSetRow(t *testing.T, h *selfdocHarness, row selfdocRow) {
	t.Helper()
	gotSet := selfdocMustGoa(t, h.tool, row.cmd)
	wantSet := "set " + row.key + " = " + row.exp
	if gotSet != wantSet {
		t.Errorf("goa tool %q returned %q, want %q", row.cmd, gotSet, wantSet)
	}
	gotGet := selfdocMustGoa(t, h.tool, "/config:get "+row.key)
	if gotGet != row.exp {
		t.Errorf("after %q, /config:get %s = %q, want %q", row.cmd, row.key, gotGet, row.exp)
	}
	if strings.Contains(gotGet, "(layer:") {
		t.Errorf("goa tool /config:get must return bare FormatConfigValue without layer suffix: %q", gotGet)
	}
}

// ---------------------------------------------------------------------------
// Shared file snapshot / path helpers
// ---------------------------------------------------------------------------

type selfdocFileState struct {
	exists bool
	data   []byte
}

func selfdocReadState(t *testing.T, path string) selfdocFileState {
	t.Helper()
	b, err := os.ReadFile(path)
	if err == nil {
		return selfdocFileState{exists: true, data: b}
	}
	if os.IsNotExist(err) {
		return selfdocFileState{}
	}
	t.Fatalf("read %s: %v", path, err)
	return selfdocFileState{}
}

func selfdocSnapshotPaths(t *testing.T, paths []string) map[string]selfdocFileState {
	t.Helper()
	m := make(map[string]selfdocFileState, len(paths))
	for _, p := range paths {
		m[p] = selfdocReadState(t, p)
	}
	return m
}

func selfdocLayerPaths(cl *config.CascadeLoader) []string {
	return []string{
		cl.PersistFilePath(config.PersistLayerHome),
		cl.PersistFilePath(config.PersistLayerProject),
		cl.PersistFilePath(config.PersistLayerLocal),
	}
}

func assertSelfdocStatesUnchanged(t *testing.T, before map[string]selfdocFileState) {
	t.Helper()
	for path, want := range before {
		got := selfdocReadState(t, path)
		if got.exists != want.exists || !bytes.Equal(got.data, want.data) {
			t.Errorf("file %s changed (before exists=%v, after exists=%v)", path, want.exists, got.exists)
		}
	}
}

func assertSelfdocNoCrashOrRepoFiles(t *testing.T, roots ...string) {
	t.Helper()
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && d.Name() == "crash.log" {
				t.Errorf("unexpected crash.log at %s", path)
			}
			return err
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
}

func selfdocLineNumberOf(content, needle string) int {
	for i, line := range strings.Split(content, "\n") {
		if strings.Contains(line, needle) {
			return i + 1
		}
	}
	return 0
}

// ---------------------------------------------------------------------------
// 1. goa tool command_string round-trips through real GoaCommandTool
// ---------------------------------------------------------------------------

func TestDocumentedGoaToolConfigExamplesRoundTripThroughRealTool(t *testing.T) {
	section := selfdocConfigSection(t)
	rows := selfdocRunbookRows(t, section)
	byCmd := selfdocRowsByCmd(rows)
	jsonCmds := selfdocCommandStrings(t, section)

	t.Run("runbook_covers_every_example_bijectively", func(t *testing.T) {
		assertSelfdocRunbookCoverage(t, section, rows, jsonCmds)
	})

	h := newSelfdocHarness(t, selfdocFixtureYAML(t))
	t.Run("goa_tool_contract", func(t *testing.T) {
		assertSelfdocGoaToolContract(t, h.tool)
	})

	for i, cmd := range jsonCmds {
		row, ok := byCmd[cmd]
		if !ok {
			t.Fatalf("documented command_string %q has no verification table row", cmd)
		}
		t.Run(fmt.Sprintf("goa_set_%02d", i), func(t *testing.T) { checkSelfdocGoaSetRow(t, h, row) })
	}

	t.Run("config_schema_via_goa_tool", func(t *testing.T) {
		out := selfdocMustGoa(t, h.tool, "/config:schema")
		if len(out) < 100 || !strings.Contains(out, "tools.agent") {
			t.Errorf("/config:schema output too short or missing tools.agent keys: %q", out[:minIntSelfdoc(len(out), 200)])
		}
	})
	t.Run("config_reload_via_goa_tool_keeps_persisted_values", func(t *testing.T) {
		beforeReload := h.live
		out := selfdocMustGoa(t, h.tool, "/config:reload")
		if out != "config reloaded successfully" {
			t.Errorf("/config:reload returned %q, want %q", out, "config reloaded successfully")
		}
		assertSelfdocReloadPreservesLiveValues(t, h, beforeReload, rows)
	})
}

func assertSelfdocReloadPreservesLiveValues(t *testing.T, h *selfdocHarness, before *config.Config, rows []selfdocRow) {
	t.Helper()
	checked := make(map[string]bool)
	run := h.baseCtx
	run.Config = before
	for _, row := range rows {
		if !strings.HasPrefix(row.cmd, "/config:set ") || checked[row.key] {
			continue
		}
		checked[row.key] = true
		want, err := commands.GetConfigValue(run, row.key)
		if err != nil {
			t.Errorf("GetConfigValue(%q) before reload failed: %v", row.key, err)
			continue
		}
		got := selfdocMustGoa(t, h.tool, "/config:get "+row.key)
		if got != want {
			t.Errorf("after /config:reload %s = %q, want persisted live value %q", row.key, got, want)
		}
	}
}

func minIntSelfdoc(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func assertSelfdocRunbookCoverage(t *testing.T, section string, rows []selfdocRow, jsonCmds []string) {
	t.Helper()
	if len(rows) == 0 || len(jsonCmds) == 0 {
		t.Fatalf("expected non-empty runbook rows and command_string examples (rows=%d json=%d)", len(rows), len(jsonCmds))
	}
	shCmds := selfdocShConfigCommands(section)
	allCmds := make([]string, 0, len(rows))
	for _, r := range rows {
		allCmds = append(allCmds, r.cmd)
	}
	assertSelfdocBijection(t, "command_string examples vs table /config:set rows", jsonCmds, selfdocFilterPrefix(allCmds, "/config:set"))
	assertSelfdocBijection(t, "sh goa config lines vs table goa config rows", shCmds, selfdocFilterPrefix(allCmds, "goa config"))
	if len(rows) != len(jsonCmds)+len(shCmds) {
		t.Errorf("table has %d rows, want %d json + %d sh = %d", len(rows), len(jsonCmds), len(shCmds), len(jsonCmds)+len(shCmds))
	}
}

func assertSelfdocGoaToolContract(t *testing.T, gt *core.GoaCommandTool) {
	t.Helper()
	sch := gt.Schema().Schema
	req := selfdocToStringSlice(sch["required"])
	if !selfdocStringSet(req)["command_string"] {
		t.Errorf("goa tool schema required = %v, want command_string", req)
	}
	if gt.IsRetryable(errors.New("any error")) {
		t.Error("goa tool IsRetryable must be false")
	}
	if selfdocIsDeferred(gt) {
		t.Error("goa tool must be direct non-deferred")
	}
}

// ---------------------------------------------------------------------------
// 2. Config set commands, allowlist/refusals, pitfalls, human slash format
// ---------------------------------------------------------------------------

func TestDocumentedConfigSetCommandsExecuteAndRoundTripOutsideRepo(t *testing.T) {
	h := newSelfdocHarness(t, selfdocFixtureYAML(t))

	t.Run("allowlisted_noninteractive_commands_admitted", func(t *testing.T) {
		checkSelfdocAllowlistedAdmitted(t, h)
	})
	t.Run("admitted_commands_not_blocked_by_admission_gate", func(t *testing.T) {
		checkSelfdocAdmittedNonConfigForms(t, h)
	})
	denials := []struct {
		name string
		cmd  string
		want string
	}{
		{"lifecycle_quit", "/quit", "command /quit is not allowed from the goa tool (session lifecycle)"},
		{"lifecycle_new", "/new", "command /new is not allowed from the goa tool (session lifecycle)"},
		{"bare_config", "/config", "bare /config opens an interactive menu; use /config:get <key>, /config:set <key> <value>, or /config:schema"},
		{"bare_mode", "/mode", "bare /mode opens a selector and is not supported by the goa tool"},
		{"bare_model", "/model", "bare /model opens a selector and is not supported by the goa tool"},
		{"team_run_denied", "/team:run qa-team fix", "team subcommand /team:run is not supported by the goa tool"},
		{"non_allowlisted_builtin", "/skill", "is not supported by the goa tool; allowed non-interactive commands include"},
		{"non_allowlisted_autonomy", "/autonomy", "is not supported by the goa tool; allowed non-interactive commands include"},
	}
	for _, d := range denials {
		t.Run("deny_"+d.name, func(t *testing.T) { checkSelfdocGoaDenial(t, h.tool, d.cmd, d.want) })
	}

	t.Run("equals_separator_pitfall_rejected_atomically", func(t *testing.T) {
		checkSelfdocEqualsPitfallAtomic(t, h)
	})
	t.Run("unknown_command_returns_router_message_not_tool_error", func(t *testing.T) {
		checkSelfdocUnknownCommandOutput(t, h)
	})
	t.Run("unknown_key_set_refused_atomically", func(t *testing.T) {
		checkSelfdocUnknownKeyAtomic(t, h)
	})
	t.Run("human_slash_config_get_shows_layer_and_file", func(t *testing.T) {
		checkSelfdocHumanSlashGetFormat(t, h)
	})
	t.Run("tools_md_goa_section_json_examples_execute", func(t *testing.T) {
		checkSelfdocToolGoaExamples(t)
	})
}

func checkSelfdocAllowlistedAdmitted(t *testing.T, h *selfdocHarness) {
	t.Helper()
	for _, cmd := range []string{"/config:get active_model", "/config:schema", "/help", "/docs", "/docs CONFIGURATION", "/team:status"} {
		out, err := selfdocRunGoa(t, h.tool, cmd)
		if err != nil {
			t.Errorf("allowlisted command %q failed: %v", cmd, err)
		}
		if strings.TrimSpace(out) == "" {
			t.Errorf("allowlisted command %q returned empty output", cmd)
		}
	}
}

func checkSelfdocAdmittedNonConfigForms(t *testing.T, h *selfdocHarness) {
	t.Helper()
	for _, cmd := range []string{"/mode confirm", "/thinking low", "/model fast-model"} {
		_, err := selfdocRunGoa(t, h.tool, cmd)
		assertSelfdocNotGateRefusal(t, cmd, err)
	}
}

func checkSelfdocEqualsPitfallAtomic(t *testing.T, h *selfdocHarness) {
	t.Helper()
	before := selfdocSnapshotPaths(t, selfdocLayerPaths(h.cl))
	_, err := selfdocRunGoa(t, h.tool, "/config:set tools.agent.model=fast-model")
	if err == nil || !strings.Contains(err.Error(), "unknown config key: tools.agent.model=fast-model") {
		t.Errorf("expected unknown config key error for = separator, got %v", err)
	}
	assertSelfdocStatesUnchanged(t, before)
}

func checkSelfdocUnknownCommandOutput(t *testing.T, h *selfdocHarness) {
	t.Helper()
	out, err := selfdocRunGoa(t, h.tool, "/not_a_registered_cmd_xyz")
	if err != nil || !strings.HasPrefix(out, "Unknown command: /not_a_registered_cmd_xyz.") {
		t.Errorf("unknown command = out %q err %v, want Unknown command router message with nil error", out, err)
	}
}

func checkSelfdocUnknownKeyAtomic(t *testing.T, h *selfdocHarness) {
	t.Helper()
	before := selfdocSnapshotPaths(t, selfdocLayerPaths(h.cl))
	_, err := selfdocRunGoa(t, h.tool, "/config:set not.a.real.key value")
	if err == nil || !strings.Contains(err.Error(), "unknown config key") {
		t.Errorf("expected unknown config key error, got %v", err)
	}
	assertSelfdocStatesUnchanged(t, before)
}

func checkSelfdocHumanSlashGetFormat(t *testing.T, h *selfdocHarness) {
	t.Helper()
	selfdocMustGoa(t, h.tool, "/config:set tools.agent.model fast-model")
	out, err := h.router.Execute(h.baseCtx, h.router.Parse("/config:get tools.agent.model"))
	if err != nil {
		t.Fatalf("slash /config:get failed: %v", err)
	}
	trimmed := strings.TrimRight(out, "\n")
	if !strings.HasPrefix(trimmed, "tools.agent.model = fast-model (layer: ") || !strings.HasSuffix(trimmed, ")") {
		t.Errorf("slash /config:get format = %q, want tools.agent.model = fast-model (layer: ..., file: ...)", trimmed)
	}
}

func checkSelfdocToolGoaExamples(t *testing.T) {
	t.Helper()
	blocks := selfdocBlocksOfLang(selfdocToolSection(t, "### `goa` —"), "json")
	if len(blocks) == 0 {
		t.Fatal("expected json command_string examples in TOOLS.md goa section")
	}
	for i, body := range blocks {
		t.Run(fmt.Sprintf("tools_goa_example_%d", i), func(t *testing.T) { checkSelfdocToolGoaExample(t, body) })
	}
}

func assertSelfdocNotGateRefusal(t *testing.T, cmd string, err error) {
	t.Helper()
	if err == nil {
		return
	}
	for _, marker := range []string{
		"is not supported by the goa tool", "is not allowed from the goa tool",
		"requires interactive selection/input", "team subcommand", "bare /",
	} {
		if strings.Contains(err.Error(), marker) {
			t.Errorf("command %q was refused by goa admission gate: %v", cmd, err)
		}
	}
}

func checkSelfdocGoaDenial(t *testing.T, gt *core.GoaCommandTool, cmd, want string) {
	t.Helper()
	out, err := selfdocRunGoa(t, gt, cmd)
	if err == nil {
		t.Fatalf("goa tool %q expected refusal error %q, got success output %q", cmd, want, out)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("goa tool %q error = %q, want substring %q", cmd, err.Error(), want)
	}
}

func checkSelfdocToolGoaExample(t *testing.T, body string) {
	t.Helper()
	h := newSelfdocHarness(t, selfdocFixtureYAML(t))
	var p struct {
		CommandString string `json:"command_string"`
	}
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatalf("bad goa JSON example: %v", err)
	}
	out, err := h.tool.Execute(body)
	if err != nil {
		t.Fatalf("TOOLS.md goa example %q failed: %v", p.CommandString, err)
	}
	if p.CommandString == "/config:get active_model" && out != "main-model" {
		t.Errorf("/config:get active_model = %q, want fixture main-model", out)
	}
}

// ---------------------------------------------------------------------------
// 3. goa config CLI examples outside a repo via production RunConfigCLI
// ---------------------------------------------------------------------------

type selfdocCLIEnv struct {
	homeDir string
	workDir string
}

func selfdocRunCLI(env selfdocCLIEnv, args ...string) (int, string, string) {
	var out, errBuf bytes.Buffer
	code := RunConfigCLI(args, env.homeDir, env.workDir, &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func TestDocumentedConfigCLIExamplesRoundTripOutsideRepo(t *testing.T) {
	workDir := t.TempDir()
	homeDir := t.TempDir()
	t.Chdir(workDir)
	env := selfdocCLIEnv{homeDir: homeDir, workDir: workDir}
	selfdocWriteHomeSeed(t, homeDir, selfdocFixtureYAML(t))

	section := selfdocConfigSection(t)
	rows := selfdocRunbookRows(t, section)
	byCmd := selfdocRowsByCmd(rows)
	shCmds := selfdocShConfigCommands(section)

	t.Run("cli_lines_match_table_bijectively", func(t *testing.T) {
		assertSelfdocCLITableBijection(t, rows, shCmds)
	})

	for i, line := range shCmds {
		t.Run(fmt.Sprintf("cli_line_%03d", i), func(t *testing.T) {
			checkSelfdocCLILine(t, env, line, byCmd)
		})
	}

	t.Run("get_models_and_providers_lists", func(t *testing.T) { checkSelfdocCLIModelsProviders(t, env) })
	t.Run("json_flag_quotes_strings", func(t *testing.T) { checkSelfdocCLIJSONFlag(t, env) })
	t.Run("schema_commands_work_offline", func(t *testing.T) { checkSelfdocCLISchema(t, env) })
	t.Run("negative_value_is_positional", func(t *testing.T) { checkSelfdocCLINegativeValue(t, env) })
	t.Run("invalid_set_exits_1_without_writing_files", func(t *testing.T) { checkSelfdocCLIInvalidAtomicity(t, env) })
	t.Run("documented_layer_table_matches_files_and_persist_targets", func(t *testing.T) {
		assertSelfdocLayerTableMatchesLoader(t, section)
	})
	t.Run("outside_repo_cwd_has_no_crash_log_or_repo_files", func(t *testing.T) {
		assertOutsideCWD(t, workDir)
		assertSelfdocNoCrashOrRepoFiles(t, workDir, homeDir)
	})
}

func assertSelfdocCLITableBijection(t *testing.T, rows []selfdocRow, shCmds []string) {
	t.Helper()
	var tableCLI []string
	for _, r := range rows {
		if strings.HasPrefix(r.cmd, "goa config ") {
			tableCLI = append(tableCLI, r.cmd)
		}
	}
	assertSelfdocBijection(t, "sh goa config lines vs table", shCmds, tableCLI)
}

func assertOutsideCWD(t *testing.T, workDir string) {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	rcwd, _ := filepath.EvalSymlinks(cwd)
	rwork, _ := filepath.EvalSymlinks(workDir)
	if rcwd != rwork {
		t.Errorf("cwd = %q, want workDir %q", cwd, workDir)
	}
	for _, p := range []string{filepath.Join(workDir, "go.mod"), filepath.Join(workDir, "docs")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("outside workDir must not contain %s (stat err=%v)", p, err)
		}
	}
}

func checkSelfdocCLILine(t *testing.T, env selfdocCLIEnv, line string, byCmd map[string]selfdocRow) {
	t.Helper()
	row, ok := byCmd[line]
	if !ok {
		t.Fatalf("sh line %q has no verification table row", line)
	}
	tokens := selfdocShellSplit(t, line)
	if len(tokens) < 3 || tokens[0] != "goa" || tokens[1] != "config" {
		t.Fatalf("unexpected tokenization of %q: %q", line, tokens)
	}
	code, out, errOut := selfdocRunCLI(env, tokens[2:]...)
	if code != 0 || errOut != "" {
		t.Fatalf("goa %v failed: code=%d stdout=%q stderr=%q", tokens[2:], code, out, errOut)
	}
	assertSelfdocCLIRowReadback(t, env, tokens[2:], line, out, row)
}

func assertSelfdocCLIRowReadback(t *testing.T, env selfdocCLIEnv, args []string, line, out string, row selfdocRow) {
	t.Helper()
	switch args[0] {
	case "get":
		if out != row.exp+"\n" {
			t.Errorf("get stdout = %q, want table expected %q", out, row.exp+"\n")
		}
	case "set":
		code2, getOut, getErr := selfdocRunCLI(env, "get", row.key)
		if code2 != 0 || getErr != "" || getOut != row.exp+"\n" {
			t.Errorf("after %q, get %s = code %d out %q err %q, want %q", line, row.key, code2, getOut, getErr, row.exp+"\n")
		}
	default:
		if strings.TrimSpace(out) == "" {
			t.Errorf("goa config %s returned empty output", strings.Join(args, " "))
		}
	}
}

func checkSelfdocCLIModelsProviders(t *testing.T, env selfdocCLIEnv) {
	for _, tc := range []struct {
		key   string
		wants []string
	}{
		{"models", []string{"main-model", "fast-model", "local"}},
		{"providers", []string{"local", "alt"}},
	} {
		code, out, errOut := selfdocRunCLI(env, "get", tc.key)
		if code != 0 || errOut != "" {
			t.Errorf("goa config get %s failed: code=%d err=%q", tc.key, code, errOut)
		}
		var arr []map[string]any
		if err := json.Unmarshal([]byte(out), &arr); err != nil || len(arr) == 0 {
			t.Errorf("goa config get %s must print a non-empty JSON array: err=%v out=%q", tc.key, err, out)
		}
		for _, want := range tc.wants {
			if !strings.Contains(out, want) {
				t.Errorf("goa config get %s output missing %q: %s", tc.key, want, out)
			}
		}
	}
}

func checkSelfdocCLIJSONFlag(t *testing.T, env selfdocCLIEnv) {
	code, bare, errOut := selfdocRunCLI(env, "get", "tools.agent.model")
	if code != 0 || errOut != "" || bare == "\n" {
		t.Fatalf("bare get tools.agent.model failed: code=%d out=%q err=%q", code, bare, errOut)
	}
	code, quoted, errOut := selfdocRunCLI(env, "get", "tools.agent.model", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("get tools.agent.model --json failed: code=%d err=%q", code, errOut)
	}
	var s string
	if err := json.Unmarshal([]byte(quoted), &s); err != nil {
		t.Fatalf("--json string output %q is not valid JSON string: %v", quoted, err)
	}
	if s+"\n" != bare {
		t.Errorf("--json value %q does not match bare value %q", s, strings.TrimSuffix(bare, "\n"))
	}
}

func checkSelfdocCLISchema(t *testing.T, env selfdocCLIEnv) {
	code, out, errOut := selfdocRunCLI(env, "schema")
	if code != 0 || errOut != "" || !strings.Contains(out, "model") {
		t.Errorf("goa config schema failed: code=%d err=%q out=%q", code, errOut, out)
	}
	code, jout, jerr := selfdocRunCLI(env, "schema", "--json")
	if code != 0 || jerr != "" {
		t.Errorf("goa config schema --json failed: code=%d err=%q", code, jerr)
	}
	var parsed any
	if err := json.Unmarshal([]byte(jout), &parsed); err != nil {
		t.Errorf("schema --json output is not valid JSON: %v", err)
	}
}

func checkSelfdocCLINegativeValue(t *testing.T, env selfdocCLIEnv) {
	code, _, errOut := selfdocRunCLI(env, "set", "goals.default_turn_budget", "-1")
	if code != 0 || errOut != "" {
		t.Fatalf("set goals.default_turn_budget -1 failed: code=%d err=%q", code, errOut)
	}
	code, out, errOut := selfdocRunCLI(env, "get", "goals.default_turn_budget")
	if code != 0 || errOut != "" || out != "-1\n" {
		t.Errorf("get goals.default_turn_budget = %q (code=%d err=%q), want -1\\n", out, code, errOut)
	}
}

func checkSelfdocCLIInvalidAtomicity(t *testing.T, env selfdocCLIEnv) {
	cl := config.NewCascadeLoader(env.workDir, "", nil)
	cl.SetHomeDir(env.homeDir)
	paths := selfdocLayerPaths(cl)
	before := selfdocSnapshotPaths(t, paths)
	code, out, errOut := selfdocRunCLI(env, "set", "orchestrator.roles.coder.thinking_level", "bogus")
	if code != 1 || out != "" || !strings.HasPrefix(errOut, "goa config: ") {
		t.Errorf("invalid set = code=%d stdout=%q stderr=%q, want code=1 empty stdout 'goa config: ...' stderr", code, out, errOut)
	}
	assertSelfdocStatesUnchanged(t, before)
}

// Documented layer table cross-check against CascadeLoader paths and real CLI writes.

func selfdocLayerTableCells(section string) map[string][2]string {
	const header = "| Layer (low → high) | File on disk | Default role |"
	idx := strings.Index(section, header)
	if idx < 0 {
		return nil
	}
	out := make(map[string][2]string)
	for _, line := range strings.Split(section[idx+len(header):], "\n")[1:] {
		trim := strings.TrimSpace(line)
		if !strings.HasPrefix(trim, "|") {
			break
		}
		parts := strings.Split(trim, "|")
		if len(parts) != 5 || strings.Trim(strings.TrimSpace(parts[1]), "-") == "" {
			continue
		}
		name := strings.TrimSpace(parts[1])
		out[name] = [2]string{strings.TrimSpace(parts[2]), strings.TrimSpace(parts[3])}
	}
	return out
}

func assertSelfdocLayerTableMatchesLoader(t *testing.T, section string) {
	t.Helper()
	rows := selfdocLayerTableCells(section)
	if len(rows) == 0 {
		t.Fatal("documented layer table missing from self-service section")
	}
	workDir := t.TempDir()
	homeDir := t.TempDir()
	cl := config.NewCascadeLoader(workDir, "", nil)
	cl.SetHomeDir(homeDir)

	for _, tc := range []struct {
		layer string
		tmpl  string
	}{
		{"home", "<H>/.goa/config.yaml"},
		{"project", "<project>/.goa/config.yaml"},
		{"local", "<project>/.goa/config.local.yaml"},
	} {
		cells, ok := rows[tc.layer]
		if !ok {
			t.Errorf("layer table missing row %q", tc.layer)
			continue
		}
		tmpl := selfdocFirstBacktick(cells[0])
		if tmpl != tc.tmpl {
			t.Errorf("layer %s documented path template = %q, want %q", tc.layer, tmpl, tc.tmpl)
		}
		wantPath := strings.ReplaceAll(tmpl, "<H>", homeDir)
		wantPath = strings.ReplaceAll(wantPath, "<project>", workDir)
		if got := cl.PersistFilePath(tc.layer); got != wantPath {
			t.Errorf("PersistFilePath(%s) = %q, want documented %q", tc.layer, got, wantPath)
		}
	}

	if !strings.Contains(section, "embedded → home → project → local") {
		t.Error("self-service section must document cascade order embedded → home → project → local")
	}
	selfdocCheckPersistRoles(t, rows, homeDir, workDir)
}

func selfdocCheckPersistRoles(t *testing.T, rows map[string][2]string, homeDir, workDir string) {
	t.Helper()
	selfdocWriteHomeSeed(t, homeDir, selfdocFixtureYAML(t))
	env := selfdocCLIEnv{homeDir: homeDir, workDir: workDir}
	cl := config.NewCascadeLoader(workDir, "", nil)
	cl.SetHomeDir(homeDir)
	cases := []struct {
		key      string
		layer    string
		roleFrag string
		cands    []string
	}{
		{"teams.active", config.PersistLayerLocal, "teams.active", []string{"qa-team"}},
		{"tools.enabled.goa", config.PersistLayerProject, "tools.enabled.", []string{"true"}},
		{"tools.image_generation.enabled", config.PersistLayerProject, "tools.image_generation.", []string{"false", "true"}},
		{"tools.agent.model", config.PersistLayerHome, "tools.agent", []string{"fast-model", "main-model"}},
		{"orchestrator.roles.coder.model", config.PersistLayerHome, "orchestrator.roles", []string{"fast-model"}},
		{"multi_agent.coder_model", config.PersistLayerHome, "multi_agent", []string{"fast-model", "review-model"}},
		{"thinking_levels.coder", config.PersistLayerHome, "thinking_levels", []string{"xhigh", "low", "medium"}},
	}
	for i, tc := range cases {
		t.Run(fmt.Sprintf("persist_layer_case_%d", i), func(t *testing.T) {
			checkSelfdocPersistRoleCase(t, env, cl, rows, tc.key, tc.layer, tc.roleFrag, tc.cands)
		})
	}
}

func checkSelfdocPersistRoleCase(t *testing.T, env selfdocCLIEnv, cl *config.CascadeLoader, rows map[string][2]string, key, layer, roleFrag string, cands []string) {
	t.Helper()
	if got := config.PersistLayerForKey(key); got != layer {
		t.Errorf("PersistLayerForKey(%q) = %q, want %q", key, got, layer)
	}
	roleCell := rows[layer][1]
	if !strings.Contains(roleCell, roleFrag) {
		t.Errorf("layer %s role cell %q does not mention %q", layer, roleCell, roleFrag)
	}
	_, cur, _ := selfdocRunCLI(env, "get", key)
	val := selfdocPickDifferent(strings.TrimSuffix(cur, "\n"), cands...)
	code, _, errOut := selfdocRunCLI(env, "set", key, val)
	if code != 0 || errOut != "" {
		t.Fatalf("goa config set %s %s failed: code=%d err=%q", key, val, code, errOut)
	}
	targetFile := cl.PersistFilePath(layer)
	b, err := os.ReadFile(targetFile)
	if err != nil {
		t.Fatalf("expected layer file %s after set: %v", targetFile, err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(b, &m); err != nil {
		t.Fatalf("parse %s: %v", targetFile, err)
	}
	if !selfdocMapPathExists(m, strings.Split(key, ".")) {
		t.Errorf("key %s not found in target layer file %s:\n%s", key, targetFile, string(b))
	}
}

func selfdocPickDifferent(current string, cands ...string) string {
	for _, c := range cands {
		if c != current {
			return c
		}
	}
	return cands[len(cands)-1] + "-other"
}

func selfdocMapPathExists(m map[string]any, segs []string) bool {
	if len(segs) == 0 {
		return false
	}
	v, ok := m[segs[0]]
	if !ok {
		return false
	}
	if len(segs) == 1 {
		return true
	}
	next, ok := v.(map[string]any)
	if !ok {
		return false
	}
	return selfdocMapPathExists(next, segs[1:])
}

// ---------------------------------------------------------------------------
// 4. YAML recipes parse, merge, Validate, and resolve bindings
// ---------------------------------------------------------------------------

func TestDocumentedYAMLRecipesParseMergeAndValidate(t *testing.T) {
	section := selfdocConfigSection(t)
	blocks := selfdocBlocksOfLang(section, "yaml")
	if len(blocks) == 0 {
		t.Fatal("no yaml blocks found in Model self-service configuration")
	}
	def := selfdocDefaultConfig(t)
	fixtureBase := selfdocFixtureBase(t)

	cur := def.DeepCopy()
	for i, b := range blocks {
		t.Run(fmt.Sprintf("sequential_merge_%02d", i), func(t *testing.T) {
			cur = mergeSelfdocSequentialBlock(t, cur, i, b)
		})
	}

	for i, b := range blocks {
		t.Run(fmt.Sprintf("standalone_on_fixture_%02d", i), func(t *testing.T) {
			checkSelfdocStandaloneYAML(t, fixtureBase, b)
		})
	}

	combined := selfdocCombinedYAML(t, section, fixtureBase)
	t.Run("combined_agent_bindings_resolve", func(t *testing.T) {
		checkSelfdocCombinedToolBindings(t, combined)
	})
	t.Run("combined_orchestrator_role_resolves", func(t *testing.T) {
		checkSelfdocCombinedOrchestratorRole(t, combined)
	})
	t.Run("combined_team_resolves", func(t *testing.T) {
		checkSelfdocCombinedTeam(t, combined)
	})
	t.Run("layer_table_cross_check", func(t *testing.T) {
		assertSelfdocLayerTableMatchesLoader(t, section)
	})
}

func mergeSelfdocSequentialBlock(t *testing.T, cur *config.Config, idx int, body string) *config.Config {
	t.Helper()
	merged, err := selfdocMergeLayer(cur, body)
	if err != nil {
		t.Fatalf("yaml unmarshal block %d: %v", idx, err)
	}
	if err := merged.Validate(); err != nil {
		t.Fatalf("sequential yaml block %d failed Validate(): %v", idx, err)
	}
	return merged
}

func checkSelfdocStandaloneYAML(t *testing.T, fixtureBase *config.Config, body string) {
	t.Helper()
	merged, err := selfdocMergeLayer(fixtureBase, body)
	if err != nil {
		t.Fatalf("yaml unmarshal: %v", err)
	}
	if err := merged.Validate(); err != nil {
		t.Fatalf("standalone yaml block on fixture failed Validate(): %v", err)
	}
}

func selfdocCombinedYAML(t *testing.T, section string, fixtureBase *config.Config) *config.Config {
	t.Helper()
	sub := selfdocSliceFrom(section, "### Complete combined YAML example (all 5 toolings)", "\n### ")
	body := selfdocFirstYAMLUnder(sub)
	if body == "" {
		t.Fatal("complete combined YAML block missing")
	}
	merged, err := selfdocMergeLayer(fixtureBase, body)
	if err != nil {
		t.Fatalf("merge combined YAML: %v", err)
	}
	if err := merged.Validate(); err != nil {
		t.Fatalf("combined YAML failed Validate(): %v", err)
	}
	return merged
}

func assertSelfdocBinding(t *testing.T, label string, got config.ModelBinding, want config.ModelBinding) {
	t.Helper()
	if got != want {
		t.Errorf("%s binding = %+v, want %+v", label, got, want)
	}
}

func checkSelfdocCombinedToolBindings(t *testing.T, c *config.Config) {
	t.Helper()
	agExplore, ok := multiagent.ResolveToolRoleBinding(c, c.Tools.Agent, "explore")
	if !ok {
		t.Fatal("ResolveToolRoleBinding(agent, explore) returned ok=false")
	}
	assertSelfdocBinding(t, "tools.agent explore", agExplore, config.ModelBinding{Provider: "local", Model: "review-model", ThinkingLevel: "medium"})

	agCoder, ok := multiagent.ResolveToolRoleBinding(c, c.Tools.Agent, "coder")
	if !ok {
		t.Fatal("ResolveToolRoleBinding(agent, coder) returned ok=false")
	}
	assertSelfdocBinding(t, "tools.agent coder default", agCoder, config.ModelBinding{Provider: "local", Model: "fast-model", ThinkingLevel: "low"})

	swarmCoder, ok := multiagent.ResolveToolRoleBinding(c, c.Tools.AgentSwarm, "coder")
	if !ok {
		t.Fatal("ResolveToolRoleBinding(agent_swarm, coder) returned ok=false")
	}
	assertSelfdocBinding(t, "tools.agent_swarm coder", swarmCoder, config.ModelBinding{Provider: "local", Model: "fast-model", ThinkingLevel: "low"})

	delCoder, ok := multiagent.ResolveToolRoleBindingWithDefault(c, c.Tools.DelegateTo, "coder", c.MultiAgentRoleDefault("coder"))
	if !ok {
		t.Fatal("ResolveToolRoleBindingWithDefault(delegate_to, coder) returned ok=false")
	}
	assertSelfdocBinding(t, "tools.delegate_to coder", delCoder, config.ModelBinding{Provider: "local", Model: "fast-model", ThinkingLevel: "low"})
}

func checkSelfdocCombinedOrchestratorRole(t *testing.T, c *config.Config) {
	t.Helper()
	r, ok := c.Orchestrator.Roles["coder"]
	if !ok {
		t.Fatal("combined YAML missing orchestrator.roles.coder")
	}
	if r.Model != "fast-model" || r.Provider != "local" || r.ThinkingLevel != "high" {
		t.Errorf("orchestrator coder role = %+v, want fast-model/local/high", r)
	}
	if got := c.ResolveProviderPrecedence(r.Provider, r.Model, "", c.ActiveProvider); got != "local" {
		t.Errorf("ResolveProviderPrecedence for coder role = %q, want local", got)
	}
	if got := c.ProviderForModel("fast-model"); got != "local" {
		t.Errorf("ProviderForModel(fast-model) = %q, want local", got)
	}
}

func checkSelfdocCombinedTeam(t *testing.T, c *config.Config) {
	t.Helper()
	if c.Teams.Active != "qa-team" {
		t.Errorf("Teams.Active = %q, want qa-team", c.Teams.Active)
	}
	def, ok := c.Teams.Definitions["qa-team"]
	if !ok {
		t.Fatal("teams.definitions missing qa-team")
	}
	if def.EffectiveReview() != "agent" || def.EffectiveDelegation() != "agent" {
		t.Errorf("team policies review=%q delegation=%q, want agent/agent", def.EffectiveReview(), def.EffectiveDelegation())
	}
	rms, err := def.ResolvedMembers()
	if err != nil {
		t.Fatalf("ResolvedMembers: %v", err)
	}
	want := map[string][2]string{
		"lead":   {"main-model", "medium"},
		"critic": {"review-model", "high"},
	}
	for _, rm := range rms {
		w, tracked := want[rm.Name]
		if !tracked {
			continue
		}
		if rm.Member.Model != w[0] {
			t.Errorf("member %s model = %q, want %q", rm.Name, rm.Member.Model, w[0])
		}
		if got := c.TeamMemberThinking(def, rm); got != w[1] {
			t.Errorf("member %s TeamMemberThinking = %q, want %q", rm.Name, got, w[1])
		}
		if got := c.TeamMemberEffectiveThinking(def, rm); got != w[1] {
			t.Errorf("member %s TeamMemberEffectiveThinking = %q, want %q", rm.Name, got, w[1])
		}
	}
}

// ---------------------------------------------------------------------------
// 5. TOOLS.md schemas, enums, params, and non-archive doc sweeps
// ---------------------------------------------------------------------------

func selfdocToolSection(t *testing.T, headingPrefix string) string {
	t.Helper()
	body, err := docs.Get("TOOLS")
	if err != nil {
		t.Fatalf("docs.Get(TOOLS): %v", err)
	}
	sec := selfdocSliceFrom(body, headingPrefix, "\n### ", "\n## ")
	if sec == "" {
		t.Fatalf("TOOLS.md section %q not found", headingPrefix)
	}
	return sec
}

func selfdocToStringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return append([]string(nil), x...)
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func selfdocIsDeferred(tool any) bool {
	if d, ok := tool.(interface{ Deferred() bool }); ok {
		return d.Deferred()
	}
	return false
}

func assertSelfdocSchemaSurfaceInText(t *testing.T, name, sec string, sch map[string]any) {
	t.Helper()
	props, _ := sch["properties"].(map[string]any)
	if len(props) == 0 {
		t.Fatalf("%s schema has no properties", name)
	}
	for prop := range props {
		if !strings.Contains(sec, prop) {
			t.Errorf("%s doc section does not mention schema property %q", name, prop)
		}
	}
	for _, req := range selfdocToStringSlice(sch["required"]) {
		if _, ok := props[req]; !ok {
			t.Errorf("%s schema required field %q not in properties", name, req)
		}
		if !strings.Contains(sec, req) {
			t.Errorf("%s doc section does not mention required field %q", name, req)
		}
	}
}

func TestToolDocExamplesMatchToolSchemasAndEnums(t *testing.T) {
	agentSec := selfdocToolSection(t, "### `agent` —")
	agentTool := &multiagent.AgentTool{}
	agentSch := agentTool.Schema().Schema
	assertSelfdocSchemaSurfaceInText(t, "agent", agentSec, agentSch)
	agentProps := agentSch["properties"].(map[string]any)
	stEnum := selfdocToStringSlice(agentProps["subagent_type"].(map[string]any)["enum"])
	assertSelfdocEnumSet(t, "agent subagent_type", stEnum, []string{"coder", "explore", "plan"})
	assertSelfdocBacktickedTokensInText(t, "agent subagent_type", agentSec, stEnum)

	swarmSec := selfdocToolSection(t, "### `agent_swarm` —")
	swarmTool := &swarm.AgentSwarmTool{}
	swarmSch := swarmTool.Schema().Schema
	assertSelfdocSchemaSurfaceInText(t, "agent_swarm", swarmSec, swarmSch)
	swarmProps := swarmSch["properties"].(map[string]any)
	swEnum := selfdocToStringSlice(swarmProps["subagent_type"].(map[string]any)["enum"])
	assertSelfdocEnumSet(t, "agent_swarm subagent_type", swEnum, []string{"coder", "explore", "plan"})
	if !strings.Contains(swarmSec, "{{item}}") || !strings.Contains(swarmSec, "prompt_template") {
		t.Error("agent_swarm doc must explain prompt_template and {{item}} placeholder")
	}

	delSec := selfdocToolSection(t, "### `delegate_to` —")
	delTool := &multiagent.DelegateTool{}
	delSch := delTool.Schema().Schema
	assertSelfdocSchemaSurfaceInText(t, "delegate_to", delSec, delSch)
	delProps := delSch["properties"].(map[string]any)
	allowed := delTool.AllowedAgentNames()
	assertSelfdocEnumSet(t, "delegate_to agent enum vs AllowedAgentNames", selfdocToStringSlice(delProps["agent"].(map[string]any)["enum"]), allowed)
	assertSelfdocEnumSet(t, "delegate_to role enum vs AllowedAgentNames", selfdocToStringSlice(delProps["role"].(map[string]any)["enum"]), allowed)
	assertSelfdocBacktickedTokensInText(t, "delegate_to targets", delSec, allowed)
	if _, hasModel := delProps["model"]; hasModel {
		t.Error("delegate_to schema must NOT expose a model parameter")
	}
	if _, hasModel := agentProps["model"]; hasModel {
		t.Error("agent schema must NOT expose a model parameter")
	}

	rrSec := selfdocToolSection(t, "### `request_review`")
	rrTool := &multiagent.RequestReviewTool{}
	assertSelfdocSchemaSurfaceInText(t, "request_review", rrSec, rrTool.Schema().Schema)

	t.Run("deferred_vs_direct_flags_match_docs", func(t *testing.T) {
		assertSelfdocDirectVsDeferred(t)
	})
	t.Run("non_archive_embedded_docs_have_no_stale_keys", func(t *testing.T) {
		assertSelfdocCleanEmbeddedDocsSweep(t)
	})
}

func assertSelfdocEnumSet(t *testing.T, label string, got, want []string) {
	t.Helper()
	gs, ws := selfdocStringSet(got), selfdocStringSet(want)
	if len(gs) != len(got) || len(ws) != len(want) || len(gs) != len(ws) {
		t.Errorf("%s: got enum %v, want %v", label, got, want)
		return
	}
	for _, w := range want {
		if !gs[w] {
			t.Errorf("%s: missing enum value %q in %v", label, w, got)
		}
	}
}

func assertSelfdocBacktickedTokensInText(t *testing.T, label, sec string, tokens []string) {
	t.Helper()
	for _, tok := range tokens {
		if !strings.Contains(sec, "`"+tok+"`") {
			t.Errorf("%s: doc section missing backticked enum value `%s`", label, tok)
		}
	}
}

func assertSelfdocDirectVsDeferred(t *testing.T) {
	t.Helper()
	gt := core.NewGoaCommandTool(nil, core.Context{})
	direct := []struct {
		name string
		tool any
		sec  string
	}{
		{"goa", gt, selfdocToolSection(t, "### `goa` —")},
		{"agent", &multiagent.AgentTool{}, selfdocToolSection(t, "### `agent` —")},
		{"agent_swarm", &swarm.AgentSwarmTool{}, selfdocToolSection(t, "### `agent_swarm` —")},
		{"delegate_to", &multiagent.DelegateTool{}, selfdocToolSection(t, "### `delegate_to` —")},
	}
	for _, d := range direct {
		if selfdocIsDeferred(d.tool) {
			t.Errorf("%s must be non-deferred (direct tool)", d.name)
		}
		if !strings.Contains(d.sec, "non-deferred") && !strings.Contains(d.sec, "direct") {
			t.Errorf("%s doc section should state it is a direct non-deferred tool", d.name)
		}
	}
	rr := &multiagent.RequestReviewTool{}
	if !selfdocIsDeferred(rr) {
		t.Error("request_review must have Deferred() == true")
	}
	if !strings.Contains(selfdocToolSection(t, "### `request_review`"), "Deferred()") {
		t.Error("request_review doc section must mention Deferred() status")
	}
}

func assertSelfdocCleanEmbeddedDocsSweep(t *testing.T) {
	t.Helper()
	entries, err := fs.ReadDir(docs.FS(), ".")
	if err != nil {
		t.Fatalf("read embedded docs FS: %v", err)
	}
	wrongPrefix := regexp.MustCompile(`multiagent\.[a-z]`)
	count := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		count++
		name := strings.TrimSuffix(e.Name(), ".md")
		body, err := docs.Get(name)
		if err != nil {
			t.Errorf("Get(%s) failed: %v", name, err)
			continue
		}
		for _, bad := range []string{`"subagent_type": "reviewer"`, `"subagent_type":"reviewer"`, "multiagent.companion"} {
			if strings.Contains(body, bad) {
				t.Errorf("embedded doc %s contains stale string %q", name, bad)
			}
		}
		if m := wrongPrefix.FindString(body); m != "" {
			t.Errorf("embedded doc %s uses wrong config prefix %q (use multi_agent)", name, m)
		}
	}
	if count == 0 {
		t.Fatal("expected embedded top-level markdown docs")
	}
}

// ---------------------------------------------------------------------------
// 6. JSON schema validation + runtime parameter rules on every example
// ---------------------------------------------------------------------------

type selfdocExampleSpec struct {
	heading string
	tool    agentic.Tool
	check   func(t *testing.T, m map[string]any)
}

func selfdocExampleSpecs() []selfdocExampleSpec {
	return []selfdocExampleSpec{
		{heading: "### `agent` —", tool: &multiagent.AgentTool{}, check: selfdocCheckAgentParams},
		{heading: "### `agent_swarm` —", tool: &swarm.AgentSwarmTool{}, check: selfdocCheckSwarmParams},
		{heading: "### `delegate_to` —", tool: &multiagent.DelegateTool{}, check: selfdocCheckDelegateParams},
		{heading: "### `request_review`", tool: &multiagent.RequestReviewTool{}, check: selfdocCheckContentParam},
		{heading: "### `goa` —", tool: core.NewGoaCommandTool(nil, core.Context{}), check: selfdocCheckGoaParam},
	}
}

func TestToolDocExamplesValidateAgainstToolSchemas(t *testing.T) {
	for _, spec := range selfdocExampleSpecs() {
		blocks := selfdocBlocksOfLang(selfdocToolSection(t, spec.heading), "json")
		if len(blocks) == 0 {
			t.Fatalf("no json examples in TOOLS.md section %q", spec.heading)
		}
		for i, body := range blocks {
			t.Run(fmt.Sprintf("%s_example_%d", spec.tool.Schema().Name, i), func(t *testing.T) {
				checkSelfdocExampleAgainstSchema(t, spec, body)
			})
		}
	}
}

func checkSelfdocExampleAgainstSchema(t *testing.T, spec selfdocExampleSpec, body string) {
	t.Helper()
	sch := spec.tool.Schema().Schema
	if verr := agentic.Validate(sch, body); verr != nil {
		t.Fatalf("example fails %s JSON schema: %v\n%s", spec.tool.Schema().Name, verr, body)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("unmarshal example: %v", err)
	}
	props, _ := sch["properties"].(map[string]any)
	for key := range m {
		if _, ok := props[key]; !ok {
			t.Errorf("example sets key %q not declared in %s schema properties", key, spec.tool.Schema().Name)
		}
	}
	for _, req := range selfdocToStringSlice(sch["required"]) {
		if v, ok := m[req]; !ok || v == nil {
			t.Errorf("example missing required key %q", req)
		}
	}
	spec.check(t, m)
}

type selfdocParams map[string]any

func (p selfdocParams) str(key string) string {
	s, _ := p[key].(string)
	return s
}

func selfdocValidSubagentType(st string) bool {
	switch st {
	case "coder", "explore", "plan":
		return true
	default:
		return false
	}
}

func selfdocCheckAgentParams(t *testing.T, m map[string]any) {
	t.Helper()
	p := selfdocParams(m)
	if strings.TrimSpace(p.str("prompt")) == "" || strings.TrimSpace(p.str("description")) == "" {
		t.Errorf("agent example requires non-blank prompt and description: %v", m)
	}
	if st := p.str("subagent_type"); st != "" && !selfdocValidSubagentType(st) {
		t.Errorf("agent example invalid subagent_type %q", st)
	}
	if _, ok := m["model"]; ok {
		t.Error("agent example must not set model parameter")
	}
}

func selfdocCheckSwarmItems(t *testing.T, m map[string]any) []string {
	t.Helper()
	raw, ok := m["items"].([]any)
	if !ok || len(raw) == 0 || len(raw) > 128 {
		t.Fatalf("agent_swarm items must be array of 1..128 items, got %v", m["items"])
	}
	items := make([]string, 0, len(raw))
	for _, v := range raw {
		s, _ := v.(string)
		trim := strings.TrimSpace(s)
		if trim == "" {
			t.Errorf("agent_swarm items must not contain blank strings")
		}
		items = append(items, trim)
	}
	return items
}

func selfdocCheckSwarmTemplate(t *testing.T, tmpl string, items []string) {
	t.Helper()
	trim := strings.TrimSpace(tmpl)
	if trim == "" || !strings.Contains(trim, "{{item}}") {
		t.Fatalf("agent_swarm prompt_template must be non-blank and contain {{item}}, got %q", tmpl)
	}
	seen := make(map[string]bool, len(items))
	for _, it := range items {
		expanded := strings.ReplaceAll(trim, "{{item}}", it)
		if seen[expanded] {
			t.Errorf("agent_swarm items expand to duplicate prompt %q", expanded)
		}
		seen[expanded] = true
	}
}

func selfdocCheckSwarmParams(t *testing.T, m map[string]any) {
	t.Helper()
	p := selfdocParams(m)
	if strings.TrimSpace(p.str("task")) == "" {
		t.Error("agent_swarm task must be non-blank")
	}
	if st := p.str("subagent_type"); st != "" && !selfdocValidSubagentType(st) {
		t.Errorf("agent_swarm invalid subagent_type %q", st)
	}
	items := selfdocCheckSwarmItems(t, m)
	selfdocCheckSwarmTemplate(t, p.str("prompt_template"), items)
}

func selfdocCheckDelegateParams(t *testing.T, m map[string]any) {
	t.Helper()
	p := selfdocParams(m)
	if strings.TrimSpace(p.str("task")) == "" {
		t.Error("delegate_to task must be non-blank")
	}
	ag, ro := p.str("agent"), p.str("role")
	if ag == "" && ro == "" {
		t.Error("delegate_to example must set agent or role")
	}
	if ag != "" && ro != "" && ag != ro {
		t.Errorf("delegate_to example sets mismatched agent=%q and role=%q", ag, ro)
	}
	target := ag
	if target == "" {
		target = ro
	}
	allowed := (&multiagent.DelegateTool{}).AllowedAgentNames()
	if !selfdocStringSet(allowed)[target] {
		t.Errorf("delegate_to target %q not in built-in allowed names %v (docs examples use built-ins)", target, allowed)
	}
	if _, ok := m["model"]; ok {
		t.Error("delegate_to example must not set model parameter")
	}
}

func selfdocCheckContentParam(t *testing.T, m map[string]any) {
	t.Helper()
	if strings.TrimSpace(selfdocParams(m).str("content")) == "" {
		t.Error("request_review content must be non-blank")
	}
}

func selfdocCheckGoaParam(t *testing.T, m map[string]any) {
	t.Helper()
	cmd := selfdocParams(m).str("command_string")
	if !strings.HasPrefix(strings.TrimSpace(cmd), "/") {
		t.Errorf("goa command_string must start with /, got %q", cmd)
	}
}

// ---------------------------------------------------------------------------
// 7–10. CONFIGURATION.md schema keys, tools.enabled defaults, thinking levels
// ---------------------------------------------------------------------------

func selfdocYAMLTags(tp reflect.Type) []string {
	var tags []string
	for i := 0; i < tp.NumField(); i++ {
		tag := strings.Split(tp.Field(i).Tag.Get("yaml"), ",")[0]
		if tag == "" || tag == "-" {
			continue
		}
		tags = append(tags, tag)
	}
	return tags
}

func selfdocConfigStructureMap(t *testing.T) map[string]any {
	t.Helper()
	doc := selfdocConfigDoc(t)
	sub := selfdocSliceFrom(doc, "## Config File Structure\n", "\n## ")
	block := selfdocFirstYAMLUnder(sub)
	if block == "" {
		t.Fatal("Config File Structure main YAML block missing")
	}
	var m map[string]any
	if err := yaml.Unmarshal([]byte(block), &m); err != nil {
		t.Fatalf("Config File Structure YAML block does not parse: %v", err)
	}
	return m
}

func assertSelfdocStructTagsInMap(t *testing.T, label string, m map[string]any, tp reflect.Type) {
	t.Helper()
	tags := selfdocYAMLTags(tp)
	if len(tags) == 0 {
		t.Fatalf("%s has no yaml tags", label)
	}
	for _, tag := range tags {
		if _, ok := m[tag]; !ok {
			t.Errorf("%s map missing yaml tag key %q (struct %s)", label, tag, tp.Name())
		}
	}
	tagSet := selfdocStringSet(tags)
	for key := range m {
		if !tagSet[key] {
			t.Errorf("%s map has key %q not present as yaml tag on %s", label, key, tp.Name())
		}
	}
}

func assertSelfdocThinkingAndMultiAgentKeys(t *testing.T) {
	t.Helper()
	root := selfdocConfigStructureMap(t)
	if _, bad := root["multiagent"]; bad {
		t.Error("Config File Structure must use multi_agent (with underscore), never multiagent")
	}
	tl, ok := root["thinking_levels"].(map[string]any)
	if !ok {
		t.Fatal("Config File Structure missing thinking_levels map")
	}
	ma, ok := root["multi_agent"].(map[string]any)
	if !ok {
		t.Fatal("Config File Structure missing multi_agent map")
	}
	assertSelfdocStructTagsInMap(t, "thinking_levels", tl, reflect.TypeOf(config.ThinkingLevelConfig{}))
	assertSelfdocStructTagsInMap(t, "multi_agent", ma, reflect.TypeOf(config.MultiAgentConfig{}))
}

type selfdocToolDefaultRow struct {
	name string
	def  bool
	path string
}

func selfdocToolDefaultRows(t *testing.T) []selfdocToolDefaultRow {
	t.Helper()
	doc := selfdocConfigDoc(t)
	sec := selfdocSliceFrom(doc, "### Tool enable defaults (tools.enabled)\n", "\n### ", "\n## ")
	if sec == "" {
		t.Fatal("Tool enable defaults section missing")
	}
	var rows []selfdocToolDefaultRow
	for _, line := range strings.Split(sec, "\n") {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) < 5 {
			t.Fatalf("malformed tool defaults row: %s", line)
		}
		defStr := selfdocFirstBacktick(parts[2])
		rows = append(rows, selfdocToolDefaultRow{
			name: selfdocFirstBacktick(parts[1]),
			def:  selfdocParseBoolToken(t, defStr),
			path: selfdocFirstBacktick(parts[3]),
		})
	}
	return rows
}

func selfdocParseBoolToken(t *testing.T, s string) bool {
	t.Helper()
	switch s {
	case "true":
		return true
	case "false":
		return false
	default:
		t.Fatalf("expected backticked true/false default, got %q", s)
		return false
	}
}

func assertSelfdocToolDefaultsMatchRegistry(t *testing.T, rows []selfdocToolDefaultRow) {
	t.Helper()
	ctList := tools.ConfigurableTools()
	if len(rows) != len(ctList) {
		t.Errorf("tool defaults table has %d rows, ConfigurableTools() has %d", len(rows), len(ctList))
	}
	byName := make(map[string]selfdocToolDefaultRow, len(rows))
	for _, r := range rows {
		if _, dup := byName[r.name]; dup {
			t.Errorf("duplicate tool defaults row %q", r.name)
		}
		byName[r.name] = r
	}
	var docFlagPaths []string
	for _, r := range rows {
		if strings.HasPrefix(r.path, "tools.enabled.") {
			docFlagPaths = append(docFlagPaths, strings.TrimPrefix(r.path, "tools.enabled."))
		}
	}
	for _, ct := range ctList {
		r, ok := byName[ct.Name]
		if !ok {
			t.Errorf("ConfigurableTool %q missing from doc defaults table", ct.Name)
			continue
		}
		if r.def != ct.Default || r.path != ct.FlagPath() {
			t.Errorf("row %q: doc default=%v path=%q; code Default=%v FlagPath=%q", ct.Name, r.def, r.path, ct.Default, ct.FlagPath())
		}
	}
	wantTags := selfdocYAMLTags(reflect.TypeOf(config.ToolEnabledConfig{}))
	assertSelfdocBijection(t, "ToolEnabledConfig yaml tags vs tools.enabled.* table paths", wantTags, docFlagPaths)
}

func assertSelfdocToolDefaultsMatchEmbedded(t *testing.T, rows []selfdocToolDefaultRow) {
	t.Helper()
	defCfg := selfdocDefaultConfig(t)
	for _, r := range rows {
		stored, stated := config.BoolFlag(defCfg, r.path)
		if !stated {
			t.Errorf("embedded default config has no bool flag at documented path %q", r.path)
			continue
		}
		ct, found := tools.ConfigurableToolByName(r.name)
		if !found {
			t.Errorf("tool %q not in ConfigurableTools()", r.name)
			continue
		}
		enabled := ct.FlagValue(stored)
		if enabled != r.def || enabled != ct.Default {
			t.Errorf("%s: stored %s=%v -> enabled %v, doc default %v, registry Default %v", r.name, r.path, stored, enabled, r.def, ct.Default)
		}
	}
}

func TestConfigDocsSchemaKeysAndToolDefaultsMatchCode(t *testing.T) {
	assertSelfdocThinkingAndMultiAgentKeys(t)
	rows := selfdocToolDefaultRows(t)
	assertSelfdocToolDefaultsMatchRegistry(t, rows)
	assertSelfdocToolDefaultsMatchEmbedded(t, rows)
	assertSelfdocThinkingVocabulary(t)
}

func TestConfigDocsThinkingLevelsAndMultiAgentKeysMatchStructTags(t *testing.T) {
	assertSelfdocThinkingAndMultiAgentKeys(t)
	assertSelfdocThinkingVocabulary(t)
}

func assertSelfdocThinkingVocabulary(t *testing.T) {
	t.Helper()
	valid := []string{"off", "minimal", "low", "medium", "high", "xhigh"}
	fixture := selfdocFixtureBase(t)
	for _, v := range valid {
		cand := fixture.DeepCopy()
		cand.ThinkingLevels.Coder = v
		if err := cand.Validate(); err != nil {
			t.Errorf("thinking level %q must be accepted by Config.Validate(), got %v", v, err)
		}
	}
	for _, bad := range []string{"bogus", "ultra", "HIGH"} {
		cand := fixture.DeepCopy()
		cand.ThinkingLevels.Coder = bad
		if err := cand.Validate(); err == nil {
			t.Errorf("thinking level %q must be rejected by Config.Validate()", bad)
		}
	}
	sec := selfdocConfigSection(t)
	lineNo := selfdocLineNumberOf(sec, "`off`, `minimal`, `low`, `medium`, `high`, `xhigh`")
	if lineNo == 0 {
		t.Fatal("thinking-level vocabulary line missing from self-service section")
	}
	lines := strings.Split(sec, "\n")
	vocabLine := lines[lineNo-1]
	gotTokens := selfdocBacktickedTokens(vocabLine)
	assertSelfdocEnumSet(t, "documented thinking-level vocabulary", gotTokens, valid)
}

func selfdocBacktickedTokens(s string) []string {
	var out []string
	for {
		start := strings.Index(s, "`")
		if start < 0 {
			break
		}
		rest := s[start+1:]
		end := strings.Index(rest, "`")
		if end < 0 {
			break
		}
		out = append(out, rest[:end])
		s = rest[end+1:]
	}
	return out
}

func TestToolsEnabledDefaultsInDocsMatchEmbeddedConfig(t *testing.T) {
	rows := selfdocToolDefaultRows(t)
	assertSelfdocToolDefaultsMatchEmbedded(t, rows)

	byName := make(map[string]bool, len(rows))
	for _, r := range rows {
		byName[r.name] = r.def
	}
	wantEnabled := map[string]bool{
		"webfetch": true, "lsp": true, "mcp": true, "goal": true,
		"ask_user_question": true, "generate_image": true,
		"smartsearch": false, "agent": false, "agent_swarm": false,
		"goa": false, "delegate_to": false, "request_review": false,
	}
	for name, want := range wantEnabled {
		got, ok := byName[name]
		if !ok || got != want {
			t.Errorf("documented default for %s = %v (present=%v), want %v", name, got, ok, want)
		}
	}
}

func TestConfigDocsToolEnabledDefaultsMatchEmbeddedConfig(t *testing.T) {
	rows := selfdocToolDefaultRows(t)
	assertSelfdocToolDefaultsMatchEmbedded(t, rows)
	assertSelfdocToolDefaultsMatchRegistry(t, rows)
}

// ---------------------------------------------------------------------------
// 11. goa:// docs readable outside repo via read and webfetch (offline)
// ---------------------------------------------------------------------------

func TestEmbeddedGoaDocsReadableOutsideRepoViaReadAndWebfetch(t *testing.T) {
	workDir := t.TempDir()
	t.Chdir(workDir)
	assertOutsideCWD(t, workDir)

	readTool := &tools.ReadFileTool{}
	webTool := &tools.WebFetchTool{
		Config: tools.WebFetchConfig{
			MaxLinesDefault: 250,
			MaxLinesHard:    8192,
			AllowedSchemes:  []string{"https"},
		},
	}

	cfgBody := selfdocConfigDoc(t)
	cfgLine := selfdocLineNumberOf(cfgBody, "Model self-service configuration (set config without source or UI)")
	if cfgLine == 0 {
		t.Fatal("could not locate self-service lead line in CONFIGURATION")
	}

	readCases := []struct {
		name string
		body string
		want string
	}{
		{"read_config_goaul", fmt.Sprintf(`{"path":"goa://CONFIGURATION","start_line":%d,"end_line":%d}`, cfgLine, cfgLine+2), "Model self-service configuration"},
		{"read_config_md", fmt.Sprintf(`{"path":"goa://CONFIGURATION.md","start_line":%d,"end_line":%d}`, cfgLine, cfgLine+2), "Model self-service configuration"},
		{"read_docs_config", fmt.Sprintf(`{"path":"goa://docs/CONFIGURATION","start_line":%d,"end_line":%d}`, cfgLine, cfgLine+2), "Model self-service configuration"},
		{"read_docs_config_md", fmt.Sprintf(`{"path":"goa://docs/CONFIGURATION.md","start_line":%d,"end_line":%d}`, cfgLine, cfgLine+2), "Model self-service configuration"},
		{"read_teams", `{"path":"goa://TEAMS","start_line":1,"end_line":40}`, "Teams of Agents"},
	}
	for _, tc := range readCases {
		t.Run(tc.name, func(t *testing.T) { checkSelfdocReadGoaCase(t, readTool, tc.body, tc.want) })
	}

	toolsBody, err := docs.Get("TOOLS")
	if err != nil {
		t.Fatal(err)
	}
	goaLine := selfdocLineNumberOf(toolsBody, "### `goa` —")
	if goaLine == 0 {
		t.Fatal("TOOLS goa heading line not found")
	}
	webCases := []struct {
		name string
		body string
		want string
	}{
		{"web_config", fmt.Sprintf(`{"url":"goa://CONFIGURATION","start_line":%d,"end_line":%d}`, cfgLine, cfgLine+2), "Model self-service configuration"},
		{"web_config_md", `{"url":"goa://CONFIGURATION.md","end_line":120}`, "Model self-service configuration"},
		{"web_teams", `{"url":"goa://TEAMS","start_line":1,"end_line":40}`, "Teams of Agents"},
		{"web_tools_goa", fmt.Sprintf(`{"url":"goa://TOOLS.md","start_line":%d,"end_line":%d}`, goaLine, goaLine+4), "### `goa`"},
		{"web_orchestrator", `{"url":"goa://ORCHESTRATOR","start_line":1,"end_line":20}`, "Orchestrator"},
	}
	for _, tc := range webCases {
		t.Run(tc.name, func(t *testing.T) { checkSelfdocWebGoaCase(t, webTool, tc.body, tc.want) })
	}

	t.Run("webfetch_allowed_schemes_still_enforced_for_network_urls", func(t *testing.T) {
		checkSelfdocWebfetchSchemeEnforced(t, webTool)
	})

	for _, badURL := range []string{"goa://NO_SUCH_DOC_XYZ", "goa://docs/NO_SUCH_DOC_XYZ.md"} {
		t.Run("not_found_hints_"+strings.TrimPrefix(badURL, "goa://"), func(t *testing.T) {
			checkSelfdocMissingGoaURL(t, readTool, webTool, badURL)
		})
	}
	assertSelfdocNoCrashOrRepoFiles(t, workDir)
}

func checkSelfdocReadGoaCase(t *testing.T, tool *tools.ReadFileTool, body, want string) {
	t.Helper()
	out, err := tool.Execute(body)
	if err != nil {
		t.Fatalf("read %s failed outside repo: %v", body, err)
	}
	if !strings.Contains(out, want) {
		t.Errorf("read output missing %q:\n%s", want, out)
	}
}

func checkSelfdocWebGoaCase(t *testing.T, tool *tools.WebFetchTool, body, want string) {
	t.Helper()
	out, err := tool.Execute(body)
	if err != nil {
		t.Fatalf("webfetch %s failed outside repo: %v", body, err)
	}
	if !strings.Contains(out, want) {
		t.Errorf("webfetch output missing %q:\n%s", want, out)
	}
}

func checkSelfdocWebfetchSchemeEnforced(t *testing.T, webTool *tools.WebFetchTool) {
	t.Helper()
	_, err := webTool.Execute(`{"url":"http://127.0.0.1:1/must-be-blocked-by-scheme"}`)
	if err == nil {
		t.Error("http:// URL must be rejected by AllowedSchemes without network fetch")
	}
}

func checkSelfdocMissingGoaURL(t *testing.T, readTool *tools.ReadFileTool, webTool *tools.WebFetchTool, badURL string) {
	t.Helper()
	rBody, _ := json.Marshal(map[string]string{"path": badURL})
	_, rErr := readTool.Execute(string(rBody))
	assertSelfdocGoaNotFoundHint(t, "read", rErr)

	wBody, _ := json.Marshal(map[string]string{"url": badURL})
	_, wErr := webTool.Execute(string(wBody))
	assertSelfdocGoaNotFoundHint(t, "webfetch", wErr)
}

func assertSelfdocGoaNotFoundHint(t *testing.T, toolName string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s expected error for unknown goa:// doc, got nil", toolName)
	}
	msg := err.Error()
	for _, want := range []string{"goa://", "<goa_documentation>", "goa://CONFIGURATION"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%s unknown-doc error missing %q: %q", toolName, want, msg)
		}
	}
	if strings.Count(msg, "/docs") != strings.Count(msg, "goa://docs/") || strings.Contains(msg, "try /docs") {
		t.Errorf("%s unknown-doc error must not suggest TUI-only /docs command: %q", toolName, msg)
	}
}
