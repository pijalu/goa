// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/docs"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/app"
)

// In-process early-dispatch checks (no `go build` here so unit tests stay fast
// and do not create crash.log or repo artifacts). Real compiled-binary checks
// run in validation scripts outside the unit-test hot path.

type dispatchOutsideEnv struct {
	workDir string
	homeDir string
}

func TestDispatchEarlyCLIRoutesConfigRecipesOutsideRepo(t *testing.T) {
	mainSrc, dispatchSrc := readMainDispatchSources(t)
	assertMainRunsEarlyDispatchBeforeAppMain(t, mainSrc, dispatchSrc)

	workDir := t.TempDir()
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("GOA_HOME", homeDir)
	internal.SetGoaHome(homeDir)
	t.Cleanup(func() { internal.SetGoaHome("") })

	seedDispatchHomeFixture(t, homeDir)
	t.Chdir(workDir)

	env := dispatchOutsideEnv{workDir: workDir, homeDir: homeDir}
	t.Run("home_flag_after_config_set_project", func(t *testing.T) { checkDispatchProjectSet(t, env) })
	t.Run("home_flag_before_config_set_project", func(t *testing.T) { checkDispatchPreFlagSet(t, env) })
	t.Run("teams_active_persists_local_layer", func(t *testing.T) { checkDispatchTeamsActiveLocal(t, env) })
	t.Run("model_binding_persists_home_layer", func(t *testing.T) { checkDispatchModelHome(t, env) })
	t.Run("default_home_without_flag_uses_isolated_home", func(t *testing.T) {
		checkDispatchDefaultHome(t, env)
	})
	t.Run("explicit_config_parity_with_run_config_cli", func(t *testing.T) {
		checkDispatchExplicitParity(t, env)
	})
	t.Run("no_crash_log_or_repo_files_created", func(t *testing.T) {
		assertDispatchCleanWorkDir(t, env)
	})
}

func readMainDispatchSources(t *testing.T) (string, string) {
	t.Helper()
	mainPath, err := filepath.Abs("main.go")
	if err != nil {
		t.Fatalf("abs main.go: %v", err)
	}
	dispatchPath, err := filepath.Abs("dispatch.go")
	if err != nil {
		t.Fatalf("abs dispatch.go: %v", err)
	}
	mb, err := os.ReadFile(mainPath)
	if err != nil {
		t.Fatalf("read main.go: %v", err)
	}
	db, err := os.ReadFile(dispatchPath)
	if err != nil {
		t.Fatalf("read dispatch.go: %v", err)
	}
	return string(mb), string(db)
}

func assertMainRunsEarlyDispatchBeforeAppMain(t *testing.T, mainSrc, dispatchSrc string) {
	t.Helper()
	earlyIdx := strings.Index(mainSrc, "dispatchEarlyCLI(os.Args[1:], os.Stdout, os.Stderr)")
	mainIdx := strings.Index(mainSrc, "app.Main()")
	if earlyIdx < 0 || mainIdx < 0 || earlyIdx > mainIdx {
		t.Fatalf("main.go must call dispatchEarlyCLI before app.Main(): early=%d main=%d", earlyIdx, mainIdx)
	}
	if !strings.Contains(dispatchSrc, "app.DispatchEarlyCLI(args, stdout, stderr)") {
		t.Error("cmd/goa dispatchEarlyCLI must delegate to app.DispatchEarlyCLI")
	}
}

func seedDispatchHomeFixture(t *testing.T, homeDir string) {
	t.Helper()
	cfg, err := docs.Get("CONFIGURATION")
	if err != nil {
		t.Fatalf("Get CONFIGURATION: %v", err)
	}
	heading := "### Example providers and models (fixture for recipes)"
	hi := strings.Index(cfg, heading)
	if hi < 0 {
		t.Fatalf("missing fixture heading %q", heading)
	}
	rest := cfg[hi+len(heading):]
	fstart := strings.Index(rest, "```yaml\n")
	if fstart < 0 {
		t.Fatal("fixture yaml fence missing")
	}
	body := rest[fstart+len("```yaml\n"):]
	fend := strings.Index(body, "\n```")
	if fend < 0 {
		t.Fatal("fixture yaml fence unclosed")
	}
	gdir := filepath.Join(homeDir, ".goa")
	if err := os.MkdirAll(gdir, 0o755); err != nil {
		t.Fatalf("mkdir home .goa: %v", err)
	}
	if err := os.WriteFile(filepath.Join(gdir, "config.yaml"), []byte(body[:fend]), 0o644); err != nil {
		t.Fatalf("seed home config.yaml: %v", err)
	}
}

func runEarlyDispatch(t *testing.T, args ...string) (bool, int, string, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	handled, code := dispatchEarlyCLI(args, &out, &errBuf)
	return handled, code, out.String(), errBuf.String()
}

func assertEarlyOK(t *testing.T, args ...string) string {
	t.Helper()
	handled, code, out, errOut := runEarlyDispatch(t, args...)
	if !handled || code != 0 || errOut != "" {
		t.Fatalf("dispatchEarlyCLI(%q) = handled=%v code=%d stderr=%q, want handled exit 0 empty stderr", args, handled, code, errOut)
	}
	return out
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func assertPathMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("expected %s to not exist (stat err=%v)", path, err)
	}
}

func checkDispatchProjectSet(t *testing.T, env dispatchOutsideEnv) {
	out := assertEarlyOK(t, "config", "set", "tools.enabled.goa", "true", "--home", env.homeDir)
	if !strings.Contains(out, "set tools.enabled.goa = true") {
		t.Errorf("unexpected set stdout %q", out)
	}
	proj := readFileString(t, filepath.Join(env.workDir, ".goa", "config.yaml"))
	if !strings.Contains(proj, "goa: true") {
		t.Errorf("project config missing tools.enabled.goa toggle:\n%s", proj)
	}
	if got := assertEarlyOK(t, "--home", env.homeDir, "config", "get", "tools.enabled.goa"); got != "true\n" {
		t.Errorf("get tools.enabled.goa = %q, want %q", got, "true\n")
	}
}

func checkDispatchPreFlagSet(t *testing.T, env dispatchOutsideEnv) {
	assertEarlyOK(t, "--home", env.homeDir, "config", "set", "tools.enabled.agent", "true")
	proj := readFileString(t, filepath.Join(env.workDir, ".goa", "config.yaml"))
	if !strings.Contains(proj, "agent: true") {
		t.Errorf("project config missing tools.enabled.agent toggle:\n%s", proj)
	}
	if got := assertEarlyOK(t, "config", "get", "tools.enabled.agent", "--home", env.homeDir); got != "true\n" {
		t.Errorf("get tools.enabled.agent = %q, want true\\n", got)
	}
}

func checkDispatchTeamsActiveLocal(t *testing.T, env dispatchOutsideEnv) {
	assertEarlyOK(t, "--home", env.homeDir, "config", "set", "teams.active", "qa-team")
	localPath := filepath.Join(env.workDir, ".goa", "config.local.yaml")
	local := readFileString(t, localPath)
	if !strings.Contains(local, "active: qa-team") {
		t.Errorf("local config missing teams.active override:\n%s", local)
	}
	proj := readFileString(t, filepath.Join(env.workDir, ".goa", "config.yaml"))
	if strings.Contains(proj, "active: qa-team") {
		t.Errorf("teams.active must not be written to project config.yaml:\n%s", proj)
	}
	if got := assertEarlyOK(t, "config", "get", "teams.active", "--home", env.homeDir); got != "qa-team\n" {
		t.Errorf("get teams.active = %q, want qa-team\\n", got)
	}
}

func checkDispatchModelHome(t *testing.T, env dispatchOutsideEnv) {
	assertEarlyOK(t, "--home", env.homeDir, "config", "set", "tools.agent.model", "fast-model")
	home := readFileString(t, filepath.Join(env.homeDir, ".goa", "config.yaml"))
	if !strings.Contains(home, "fast-model") {
		t.Errorf("home config missing tools.agent.model binding")
	}
	if got := assertEarlyOK(t, "config", "get", "tools.agent.model", "--json", "--home", env.homeDir); got != "\"fast-model\"\n" {
		t.Errorf("get tools.agent.model --json = %q, want \"fast-model\"\\n", got)
	}
}

func checkDispatchDefaultHome(t *testing.T, env dispatchOutsideEnv) {
	assertEarlyOK(t, "config", "set", "tools.agent.thinking_level", "low")
	home := readFileString(t, filepath.Join(env.homeDir, ".goa", "config.yaml"))
	if !strings.Contains(home, "thinking_level: low") {
		t.Errorf("default-home set did not write home config.yaml:\n%s", home)
	}
	if got := assertEarlyOK(t, "config", "get", "tools.agent.thinking_level"); got != "low\n" {
		t.Errorf("default-home get = %q, want low\\n", got)
	}
}

func checkDispatchExplicitParity(t *testing.T, env dispatchOutsideEnv) {
	dir := t.TempDir()
	expA := filepath.Join(dir, "a.yaml")
	expB := filepath.Join(dir, "b.yaml")

	handledA, codeA, outA, errA := runEarlyDispatch(t, "--config", expA, "config", "set", "execution.auto_heal_tool_calls", "true")
	var outB, errB bytes.Buffer
	codeDirect := app.RunConfigCLI([]string{"set", "execution.auto_heal_tool_calls", "true", "--config", expB}, env.homeDir, env.workDir, &outB, &errB)
	if !handledA || codeA != 0 || codeDirect != 0 || errA != "" || errB.String() != "" {
		t.Fatalf("set parity mismatch: early=(%v,%d,%q) direct=(%d,%q)", handledA, codeA, errA, codeDirect, errB.String())
	}
	if strings.ReplaceAll(outA, expA, "<P>") != strings.ReplaceAll(outB.String(), expB, "<P>") {
		t.Errorf("set stdout parity mismatch: %q vs %q", outA, outB.String())
	}
	if gotA, gotB := readFileString(t, expA), readFileString(t, expB); gotA != gotB {
		t.Errorf("explicit config files differ after set:\nA: %s\nB: %s", gotA, gotB)
	}

	_, _, getEarly, getEarlyErr := runEarlyDispatch(t, "config", "get", "execution.auto_heal_tool_calls", "--config", expA)
	outB.Reset()
	errB.Reset()
	codeDirect = app.RunConfigCLI([]string{"get", "execution.auto_heal_tool_calls", "--config", expA}, env.homeDir, env.workDir, &outB, &errB)
	if codeDirect != 0 || getEarly != outB.String() || getEarlyErr != "" || errB.String() != "" {
		t.Errorf("get parity mismatch: early=%q/%q direct=%q/%q", getEarly, getEarlyErr, outB.String(), errB.String())
	}
}

func assertDispatchCleanWorkDir(t *testing.T, env dispatchOutsideEnv) {
	t.Helper()
	assertPathMissing(t, filepath.Join(env.workDir, "crash.log"))
	assertPathMissing(t, filepath.Join(env.workDir, ".goa", "crash.log"))
	assertPathMissing(t, filepath.Join(env.homeDir, "crash.log"))
	assertPathMissing(t, filepath.Join(env.homeDir, ".goa", "crash.log"))
	assertPathMissing(t, filepath.Join(env.workDir, "go.mod"))
	assertPathMissing(t, filepath.Join(env.workDir, "docs"))
	err := filepath.WalkDir(env.workDir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "crash.log" {
			t.Errorf("unexpected crash.log created at %s", path)
		}
		return err
	})
	if err != nil {
		t.Fatalf("walk workDir: %v", err)
	}
}
