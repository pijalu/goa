// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
)

func assertTrueCLI(t *testing.T, cond bool, format string, args ...any) {
	t.Helper()
	if !cond {
		t.Fatalf(format, args...)
	}
}

func configCLITempHomeWork(t *testing.T) (home, work string) {
	t.Helper()
	base := t.TempDir()
	home = filepath.Join(base, "home")
	work = filepath.Join(base, "work")
	assertTrueCLI(t, os.MkdirAll(home, 0o755) == nil, "mkdir %s failed", home)
	assertTrueCLI(t, os.MkdirAll(work, 0o755) == nil, "mkdir %s failed", work)
	return home, work
}

func runConfigCLIOut(home, work string, args ...string) (int, string, string) {
	var out, errBuf bytes.Buffer
	code := runConfigCLI(args, home, work, &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func mustSetConfigCLI(t *testing.T, home, work string, kv ...string) string {
	t.Helper()
	code, out, errOut := runConfigCLIOut(home, work, append([]string{"set"}, kv...)...)
	ok := code == 0 && errOut == "" && strings.HasPrefix(out, "set "+kv[0]+" = ")
	assertTrueCLI(t, ok, "goa config set %v: code=%d stdout=%q stderr=%q", kv, code, out, errOut)
	return strings.TrimSuffix(out, "\n")
}

func mustGetConfigCLI(t *testing.T, home, work string, args ...string) string {
	t.Helper()
	code, out, errOut := runConfigCLIOut(home, work, append([]string{"get"}, args...)...)
	assertTrueCLI(t, code == 0 && errOut == "", "goa config get %v: code=%d stdout=%q stderr=%q", args, code, out, errOut)
	return strings.TrimSuffix(out, "\n")
}

func writeCLITestFile(t *testing.T, path, content string) {
	t.Helper()
	assertTrueCLI(t, os.MkdirAll(filepath.Dir(path), 0o755) == nil, "mkdir %s failed", filepath.Dir(path))
	assertTrueCLI(t, os.WriteFile(path, []byte(content), 0o600) == nil, "write %s failed", path)
}

func readCLITestFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	assertTrueCLI(t, err == nil, "read %s: %v", path, err)
	return string(b)
}

func assertFileNotCreatedCLI(t *testing.T, path string) {
	t.Helper()
	_, err := os.Stat(path)
	assertTrueCLI(t, os.IsNotExist(err), "expected %s to not exist (stat err=%v)", path, err)
}

func assertFileUnchangedCLI(t *testing.T, path, before string) {
	t.Helper()
	after := readCLITestFile(t, path)
	assertTrueCLI(t, after == before, "%s changed:\nbefore:\n%s\nafter:\n%s", path, before, after)
}

func TestConfigSetCLIHandlerWorksOutsideRepoWithIsolatedHome(t *testing.T) {
	home, work := configCLITempHomeWork(t)
	_, goModErr := os.Stat(filepath.Join(work, "go.mod"))
	assertTrueCLI(t, os.IsNotExist(goModErr), "test work dir %s must be outside a Go repository", work)
	projFile := filepath.Join(work, ".goa", "config.yaml")
	homeFile := filepath.Join(home, ".goa", "config.yaml")

	confirm := mustSetConfigCLI(t, home, work, "tools.enabled.goa", "true")
	assertTrueCLI(t, confirm == "set tools.enabled.goa = true ("+projFile+")", "confirmation = %q", confirm)
	assertTrueCLI(t, strings.Contains(readCLITestFile(t, projFile), "goa: true"), "project config missing goa toggle")
	assertFileNotCreatedCLI(t, homeFile)
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "tools.enabled.goa") == "true", "get tools.enabled.goa mismatch")

	mustSetConfigCLI(t, home, work, "tools.enabled.ask_user_question", "false")
	assertTrueCLI(t, strings.Contains(readCLITestFile(t, projFile), "clarify_disabled: true"), "missing inverted clarify_disabled flag")
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "tools.enabled.ask_user_question") == "false", "get ask_user_question mismatch")

	mustSetConfigCLI(t, home, work, "execution.auto_heal_tool_calls", "false")
	assertTrueCLI(t, strings.Contains(readCLITestFile(t, projFile), "auto_heal_tool_calls: false"), "project missing auto_heal_tool_calls")
	assertFileNotCreatedCLI(t, homeFile)

	projBefore := readCLITestFile(t, projFile)
	mustSetConfigCLI(t, home, work, "tools.agent.model", "main")
	assertFileUnchangedCLI(t, projFile, projBefore)
	assertTrueCLI(t, strings.Contains(readCLITestFile(t, homeFile), "model: main"), "home config missing tools.agent.model")
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "tools.agent.model") == "main", "get tools.agent.model mismatch")
}

func TestConfigCLITeamActiveWritesProjectLocalAndClearsOverride(t *testing.T) {
	home, work := configCLITempHomeWork(t)
	homeFile := filepath.Join(home, ".goa", "config.yaml")
	localFile := filepath.Join(work, ".goa", "config.local.yaml")
	writeCLITestFile(t, homeFile, `teams:
  active: home-team
  definitions:
    home-team:
      main: {model: main}
      review: "off"
    qa-pair:
      main: {model: main}
      review: "off"
`)
	homeBefore := readCLITestFile(t, homeFile)

	confirm := mustSetConfigCLI(t, home, work, "teams.active", "qa-pair")
	assertTrueCLI(t, strings.Contains(confirm, localFile), "confirmation %q must name local file %s", confirm, localFile)
	assertTrueCLI(t, strings.Contains(readCLITestFile(t, localFile), "active: qa-pair"), "local missing active: qa-pair")
	assertFileUnchangedCLI(t, homeFile, homeBefore)
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "teams.active") == "qa-pair", "get teams.active != qa-pair")

	mustSetConfigCLI(t, home, work, "teams.active", "")
	assertTrueCLI(t, !strings.Contains(readCLITestFile(t, localFile), "qa-pair"), "clearing teams.active must remove local override")
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "teams.active") == "home-team", "lower layer teams.active not revealed")
}

func TestConfigCLISetVerbatimValuesAndJoin(t *testing.T) {
	home, work := configCLITempHomeWork(t)
	mustSetConfigCLI(t, home, work, "orchestrator.roles.coder", `{"model":"main","prompt":"init"}`)
	spaced := "Review  changes  and run tests"
	mustSetConfigCLI(t, home, work, "orchestrator.roles.coder.prompt", spaced)
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "orchestrator.roles.coder.prompt") == spaced, "single-arg value not verbatim")

	mustSetConfigCLI(t, home, work, "orchestrator.roles.coder.prompt", "three", "word", "value")
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "orchestrator.roles.coder.prompt") == "three word value", "multi-token join mismatch")

	mustSetConfigCLI(t, home, work, "orchestrator.roles.tester", `{"model": "main", "prompt": "a  b: c"}`)
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "orchestrator.roles.tester.prompt") == "a  b: c", "JSON role prompt mismatch")
}

func TestConfigCLIWholeMapEntryWritesHighestDefiningLayer(t *testing.T) {
	home, work := configCLITempHomeWork(t)
	projFile := filepath.Join(work, ".goa", "config.yaml")
	homeFile := filepath.Join(home, ".goa", "config.yaml")
	writeCLITestFile(t, projFile, `orchestrator:
  roles:
    reviewer:
      model: main
      prompt: orig prompt
      thinking_level: low
`)
	mustSetConfigCLI(t, home, work, "orchestrator.roles.reviewer.prompt", "changed  proj prompt")
	projAfter := readCLITestFile(t, projFile)
	assertTrueCLI(t, strings.Contains(projAfter, "changed  proj prompt") && strings.Contains(projAfter, "thinking_level: low"),
		"project whole-entry update lost sibling fields or prompt: %s", projAfter)
	assertFileNotCreatedCLI(t, homeFile)
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "orchestrator.roles.reviewer.prompt") == "changed  proj prompt", "get role prompt mismatch")
}

func seedConfigCLIGetLayers(t *testing.T) (home, work string) {
	t.Helper()
	home, work = configCLITempHomeWork(t)
	writeCLITestFile(t, filepath.Join(home, ".goa", "config.yaml"), `active_model: m-json
providers:
  - id: p-secret
    endpoint: https://p.example.invalid/v1
    api_key: super-secret-marker-xyz
models:
  - id: m-json
    provider: p-secret
    model: remote-m-json
execution:
  auto_heal_tool_calls: false
`)
	writeCLITestFile(t, filepath.Join(work, ".goa", "config.yaml"), `execution:
  auto_heal_tool_calls: true
`)
	return home, work
}

func TestConfigCLIGetFormatsAndNonSecretBare(t *testing.T) {
	home, work := seedConfigCLIGetLayers(t)
	code, out, errOut := runConfigCLIOut(home, work, "get", "active_model")
	assertTrueCLI(t, code == 0 && out == "m-json\n" && errOut == "", "get active_model = code %d out %q err %q", code, out, errOut)
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "execution.auto_heal_tool_calls") == "true", "project auto_heal override mismatch")

	code, out, errOut = runConfigCLIOut(home, work, "get", "no.such.key.xyz")
	assertTrueCLI(t, code == 1 && out == "" && strings.Contains(errOut, "unknown config key: no.such.key.xyz"),
		"unknown key = code %d out %q err %q", code, out, errOut)

	code, out, errOut = runConfigCLIOut(home, work, "get")
	bareOK := code == 0 && errOut == "" && strings.Contains(out, "settable config key") && strings.Contains(out, "Top-level sections")
	assertTrueCLI(t, bareOK, "bare get = code %d out %q err %q", code, out, errOut)
	assertTrueCLI(t, !strings.Contains(out, "super-secret-marker-xyz"), "bare get leaked API key secret")
}

func TestConfigCLIGetJSONFlagPositions(t *testing.T) {
	home, work := seedConfigCLIGetLayers(t)
	for _, args := range [][]string{
		{"--json", "get", "active_model"},
		{"get", "--json", "active_model"},
		{"get", "active_model", "--json"},
	} {
		code, out, errOut := runConfigCLIOut(home, work, args...)
		var decoded string
		unmarshalErr := json.Unmarshal([]byte(out), &decoded)
		ok := code == 0 && errOut == "" && unmarshalErr == nil && decoded == "m-json" && strings.TrimSpace(out) == `"m-json"`
		assertTrueCLI(t, ok, "get --json (%v) = code %d out %q err %q", args, code, out, errOut)
	}

	code, out, errOut := runConfigCLIOut(home, work, "get", "execution.auto_heal_tool_calls", "--json")
	var flagVal bool
	boolOK := code == 0 && json.Unmarshal([]byte(out), &flagVal) == nil && flagVal && errOut == ""
	assertTrueCLI(t, boolOK, "get --json bool = code %d out %q err %q", code, out, errOut)
}

func TestConfigCLISetRejectsInvalidWithoutTouchingFiles(t *testing.T) {
	home, work := configCLITempHomeWork(t)
	homeFile := filepath.Join(home, ".goa", "config.yaml")
	projFile := filepath.Join(work, ".goa", "config.yaml")
	localFile := filepath.Join(work, ".goa", "config.local.yaml")
	writeCLITestFile(t, homeFile, "active_model: keep-me\n")
	writeCLITestFile(t, projFile, "execution:\n  auto_heal_tool_calls: true\n")
	writeCLITestFile(t, localFile, "execution:\n  mode: confirm\n")

	for _, tc := range []struct{ key, val string }{
		{"thinking_levels.main_agent", "bogus-level"},
		{"teams.active", "missing-team-xyz"},
		{"tools.enabled.nonexistent_tool_xyz", "true"},
		{"no.such.key.xyz", "1"},
	} {
		code, out, errOut := runConfigCLIOut(home, work, "set", tc.key, tc.val)
		assertTrueCLI(t, code == 1 && out == "" && strings.TrimSpace(errOut) != "",
			"invalid set %s %q = code %d out %q err %q", tc.key, tc.val, code, out, errOut)
		assertFileUnchangedCLI(t, homeFile, "active_model: keep-me\n")
		assertFileUnchangedCLI(t, projFile, "execution:\n  auto_heal_tool_calls: true\n")
		assertFileUnchangedCLI(t, localFile, "execution:\n  mode: confirm\n")
	}

	for _, args := range [][]string{{"set"}, {"set", "active_model"}} {
		code, out, errOut := runConfigCLIOut(home, work, args...)
		assertTrueCLI(t, code == 1 && out == "" && strings.TrimSpace(errOut) != "",
			"missing-arg %v = code %d out %q err %q", args, code, out, errOut)
	}
	assertFileUnchangedCLI(t, homeFile, "active_model: keep-me\n")
}

func TestConfigCLIDroppedLayerRefusedAndFilesUnchanged(t *testing.T) {
	home, work := configCLITempHomeWork(t)
	homeFile := filepath.Join(home, ".goa", "config.yaml")
	projFile := filepath.Join(work, ".goa", "config.yaml")
	writeCLITestFile(t, homeFile, "{{{{: [broken\n")
	writeCLITestFile(t, projFile, "execution:\n  auto_heal_tool_calls: false\n")
	homeBefore := readCLITestFile(t, homeFile)
	projBefore := readCLITestFile(t, projFile)

	for _, args := range [][]string{
		{"get", "active_model"},
		{"get"},
		{"set", "execution.auto_heal_tool_calls", "true"},
	} {
		code, out, errOut := runConfigCLIOut(home, work, args...)
		assertTrueCLI(t, code == 1 && out == "" && strings.TrimSpace(errOut) != "",
			"dropped-layer %v = code %d out %q err %q", args, code, out, errOut)
	}
	assertFileUnchangedCLI(t, homeFile, homeBefore)
	assertFileUnchangedCLI(t, projFile, projBefore)
}

func TestConfigCLIFallbackDefaultsRefused(t *testing.T) {
	home, work := configCLITempHomeWork(t)
	homeFile := filepath.Join(home, ".goa", "config.yaml")
	writeCLITestFile(t, homeFile, "thinking_levels:\n  main_agent: bogus-level\n")
	homeBefore := readCLITestFile(t, homeFile)

	code, out, errOut := runConfigCLIOut(home, work, "get", "thinking_levels.default")
	assertTrueCLI(t, code == 1 && out == "" && strings.TrimSpace(errOut) != "",
		"fallback get must not report defaults: code %d out %q err %q", code, out, errOut)
	code, out, errOut = runConfigCLIOut(home, work, "set", "active_model", "whatever")
	assertTrueCLI(t, code == 1 && out == "" && strings.TrimSpace(errOut) != "",
		"fallback set must refuse: code %d out %q err %q", code, out, errOut)
	assertFileUnchangedCLI(t, homeFile, homeBefore)
}

func TestConfigCLIExplicitConfigRedirectTerminatorAndHomeFlag(t *testing.T) {
	home, work := configCLITempHomeWork(t)
	exp := filepath.Join(t.TempDir(), "explicit.yaml")
	projFile := filepath.Join(work, ".goa", "config.yaml")
	homeFile := filepath.Join(home, ".goa", "config.yaml")

	code, out, errOut := runConfigCLIOut(home, work, "--config", exp, "set", "execution.auto_heal_tool_calls", "true")
	assertTrueCLI(t, code == 0 && errOut == "" && strings.Contains(out, exp), "--config set = code %d out %q err %q", code, out, errOut)
	assertTrueCLI(t, strings.Contains(readCLITestFile(t, exp), "auto_heal_tool_calls: true"), "explicit config missing write")
	assertFileNotCreatedCLI(t, projFile)
	assertFileNotCreatedCLI(t, homeFile)
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "execution.auto_heal_tool_calls", "-config="+exp) == "true", "explicit get mismatch")

	mustSetConfigCLI(t, home, work, "tools.image_generation.output_dir", "--", "--weird-dir")
	assertTrueCLI(t, mustGetConfigCLI(t, home, work, "tools.image_generation.output_dir") == "--weird-dir", "-- terminator value mismatch")

	altHome := t.TempDir()
	code, out, errOut = runConfigCLIOut(home, work, "--home", altHome, "set", "thinking_levels.default", "low")
	assertTrueCLI(t, code == 0 && errOut == "", "--home set failed: code %d out %q err %q", code, out, errOut)
	assertTrueCLI(t, strings.Contains(readCLITestFile(t, filepath.Join(altHome, ".goa", "config.yaml")), "default: low"), "--home override did not write altHome")
	assertFileNotCreatedCLI(t, homeFile)
}

func TestConfigCLISchemaAndJSON(t *testing.T) {
	home, work := configCLITempHomeWork(t)
	code, out, errOut := runConfigCLIOut(home, work, "schema")
	schemaOK := code == 0 && errOut == "" && strings.Contains(out, "orchestrator.roles.*") && strings.Contains(out, "e.g.")
	assertTrueCLI(t, schemaOK, "schema = code %d err %q (len out %d)", code, errOut, len(out))

	code, out, errOut = runConfigCLIOut(home, work, "schema", "--json")
	var specs []config.ConfigKeySpec
	jsonOK := code == 0 && errOut == "" && json.Unmarshal([]byte(out), &specs) == nil && len(specs) >= 10 && specs[0].Pattern != ""
	assertTrueCLI(t, jsonOK, "schema --json invalid: code %d err %q count %d", code, errOut, len(specs))
}

func TestConfigCLIHelpAndUsageExitCodes(t *testing.T) {
	home, work := configCLITempHomeWork(t)
	for _, args := range [][]string{{"help"}, {"--help"}, {"-h"}} {
		code, out, errOut := runConfigCLIOut(home, work, args...)
		ok := code == 0 && errOut == "" && strings.Contains(out, "goa config get") && strings.Contains(out, "goa config set") && strings.Contains(out, "goa config schema")
		assertTrueCLI(t, ok, "help %v = code %d out %q err %q", args, code, out, errOut)
	}
	var wrapOut, wrapErr bytes.Buffer
	rc := RunConfigCLI([]string{"help"}, home, work, &wrapOut, &wrapErr)
	assertTrueCLI(t, rc == 0 && wrapOut.String() != "" && wrapErr.String() == "", "RunConfigCLI wrapper = rc %d", rc)
	u, ok := cliUnitByName("config")
	assertTrueCLI(t, ok && u.Body() == configCLIUsage, "cliUnits config entry missing or body mismatch (ok=%v)", ok)

	for _, args := range [][]string{nil, {"frobnicate"}} {
		code, out, errOut := runConfigCLIOut(home, work, args...)
		assertTrueCLI(t, code == 1 && out == "" && strings.Contains(errOut, "goa config"),
			"usage error %v = code %d out %q err %q", args, code, out, errOut)
	}
}

func TestDispatchEarlyCLIDispatchRules(t *testing.T) {
	for _, args := range [][]string{nil, {"--help"}, {"--prompt", "config"}, {"mcp", "list"}, {"server"}, {"help", "config"}} {
		var out, errBuf bytes.Buffer
		handled, code := DispatchEarlyCLI(args, &out, &errBuf)
		assertTrueCLI(t, !handled && code == 0, "DispatchEarlyCLI(%v) = (%v, %d), want (false, 0)", args, handled, code)
	}

	var helpOut, helpErr bytes.Buffer
	handled, code := DispatchEarlyCLI([]string{"config", "--help"}, &helpOut, &helpErr)
	assertTrueCLI(t, handled && code == 0 && strings.Contains(helpOut.String(), "goa config set"),
		"DispatchEarlyCLI config --help = (%v, %d) out=%q", handled, code, helpOut.String())

	home := t.TempDir()
	exp := filepath.Join(t.TempDir(), "early-explicit.yaml")
	var out, errBuf bytes.Buffer
	handled, code = DispatchEarlyCLI([]string{"--home", home, "--config", exp, "config", "set", "execution.auto_heal_tool_calls", "true"}, &out, &errBuf)
	assertTrueCLI(t, handled && code == 0, "DispatchEarlyCLI pre-verb flags config set = (%v, %d) err=%q", handled, code, errBuf.String())
	assertTrueCLI(t, strings.Contains(readCLITestFile(t, exp), "auto_heal_tool_calls: true"), "early --config file missing write")
	_, homeStatErr := os.Stat(filepath.Join(home, ".goa"))
	assertTrueCLI(t, os.IsNotExist(homeStatErr), "explicit --config write must not create files under home dir %s", home)
}
