// SPDX-License-Identifier: GPL-3.0-or-later
package app

import (
	"bytes"
	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/testenv"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func doctorFixture(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	project := filepath.Join(root, "project")
	testenv.Home(t, home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GOA_HOME", home)
	for _, path := range []string{filepath.Join(home, ".goa", "config.yaml"), filepath.Join(project, ".goa", "config.local.yaml")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	homePath := filepath.Join(home, ".goa", "config.yaml")
	localPath := filepath.Join(project, ".goa", "config.local.yaml")
	if err := os.WriteFile(homePath, []byte("providers:\n  - id: p\n    name: Test\n    api: openai\n    base_url: https://example.invalid/v1\nmodels:\n  - id: live\n    provider_id: p\n    model: live\ncontext_compression:\n  per_model:\n    ghost:\n      strategy: summarize\n    live:\n      strategy: truncate\norchestrator:\n  pool:\n    max_agents_per_model:\n      ghost-cap: 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(localPath, []byte("context_compression:\n  per_model:\n    ghost-local:\n      strategy: summarize\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return project, homePath, localPath
}

func TestRunDoctorConsoleConfirmsEachStaleModelConfig(t *testing.T) {
	project, homePath, localPath := doctorFixture(t)
	var output bytes.Buffer
	if err := runDoctorConsole(project, strings.NewReader("y\ny\nn\n"), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	text := output.String()
	if !strings.Contains(text, "Remove config for model ghost") || !strings.Contains(text, "(y/N)") {
		t.Fatalf("missing per-model confirmation: %s", text)
	}
	homeData, err := os.ReadFile(homePath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(homeData), "ghost:") || strings.Contains(string(homeData), "ghost-cap:") || !strings.Contains(string(homeData), "live:") {
		t.Fatalf("approved stale entry or valid entry mishandled:\n%s", homeData)
	}
	localData, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(localData), "ghost-local:") {
		t.Fatalf("declined entry was removed:\n%s", localData)
	}
}

func TestRunDoctorConsoleNoStaleModelConfig(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	project := filepath.Join(root, "project")
	testenv.Home(t, home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GOA_HOME", home)
	var output bytes.Buffer
	if err := runDoctorConsole(project, strings.NewReader(""), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	if !strings.Contains(output.String(), "No stale model-specific configuration") {
		t.Fatalf("unexpected output: %s", output.String())
	}
}

// writeDoctorHomeToolPins writes a home config.yaml that pins the given
// tools.enabled switches (raw YAML body), plus a minimal valid provider/model
// so the cascade loader stays happy.
func writeDoctorHomeToolPins(t *testing.T, homeDir, body string) {
	t.Helper()
	path := filepath.Join(homeDir, ".goa", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	base := "providers:\n  - id: p\n    name: Test\n    api: openai\n    base_url: https://example.invalid/v1\nmodels:\n  - id: live\n    provider_id: p\n    model: live\n"
	if err := os.WriteFile(path, []byte(base+body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCollectStaleToolSwitchesDetectsHomePins(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	loader := config.NewCascadeLoader(root, "", nil)
	writeDoctorHomeToolPins(t, home, "tools:\n  enabled:\n    mcp: false\n    webfetch: true\n")

	stale, err := collectStaleToolSwitches(loader)
	if err != nil {
		t.Fatalf("collectStaleToolSwitches: %v", err)
	}
	if len(stale) != 2 {
		t.Fatalf("got %d stale switches, want 2: %+v", len(stale), stale)
	}
	if stale[0].key != "tools.enabled.mcp" || stale[0].home != "false" || stale[0].def != "true" {
		t.Errorf("mcp entry = %+v, want key tools.enabled.mcp home false default true", stale[0])
	}
	if stale[1].key != "tools.enabled.webfetch" || stale[1].home != "true" || stale[1].def != "true" {
		t.Errorf("webfetch entry = %+v, want key tools.enabled.webfetch home true default true", stale[1])
	}
	for _, e := range stale {
		want := []string{"tools", "enabled"}
		want = append(want, strings.TrimPrefix(e.key, "tools.enabled."))
		if strings.Join(e.path, ".") != strings.Join(want, ".") {
			t.Errorf("path = %v, want %v", e.path, want)
		}
	}
}

func TestCollectStaleToolSwitchesSkipsUnstatedKeys(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	loader := config.NewCascadeLoader(root, "", nil)
	writeDoctorHomeToolPins(t, home, "tools:\n  strip_ansi: false\n")

	stale, err := collectStaleToolSwitches(loader)
	if err != nil {
		t.Fatalf("collectStaleToolSwitches: %v", err)
	}
	if len(stale) != 0 {
		t.Fatalf("got %d stale switches, want 0: %+v", len(stale), stale)
	}
}

func TestCollectStaleToolSwitchesNoHomeConfig(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	loader := config.NewCascadeLoader(root, "", nil)

	stale, err := collectStaleToolSwitches(loader)
	if err != nil {
		t.Fatalf("collectStaleToolSwitches: %v", err)
	}
	if len(stale) != 0 {
		t.Fatalf("got %d stale switches without a home config, want 0: %+v", len(stale), stale)
	}
}

func TestRunDoctorConsoleRemovesAcceptedToolSwitchPin(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	writeDoctorHomeToolPins(t, home, "tools:\n  enabled:\n    mcp: false\n")
	var output bytes.Buffer
	if err := runDoctorConsole(root, strings.NewReader("y\n"), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	out := output.String()
	for _, want := range []string{
		"Stale tool-switch pins in " + filepath.Join(home, ".goa", "config.yaml"),
		"tools.enabled.mcp",
		"Remove tools.enabled.mcp (home: false, shipped default: true)? (y/N)",
		"Removed 1 stale tool-switch pin(s).",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	data, err := os.ReadFile(filepath.Join(home, ".goa", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "mcp") {
		t.Fatalf("accepted pin still in home config:\n%s", data)
	}
}

func TestRunDoctorConsoleDeclinedToolSwitchPinKept(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	writeDoctorHomeToolPins(t, home, "tools:\n  enabled:\n    mcp: false\n")
	var output bytes.Buffer
	// Bare Enter: the default answer N keeps the pin.
	if err := runDoctorConsole(root, strings.NewReader("\n"), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	out := output.String()
	if !strings.Contains(out, "Removed 0 stale tool-switch pin(s).") {
		t.Fatalf("unexpected output:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(home, ".goa", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "mcp: false") {
		t.Fatalf("declined pin must stay in home config:\n%s", data)
	}
}

func TestRunDoctorConsoleToolSwitchPinEOFStops(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	writeDoctorHomeToolPins(t, home, "tools:\n  enabled:\n    mcp: false\n    webfetch: true\n")
	var output bytes.Buffer
	// EOF right away: one prompt, no removals, no hang, no error.
	if err := runDoctorConsole(root, strings.NewReader(""), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	if !strings.Contains(output.String(), "Removed 0 stale tool-switch pin(s).") {
		t.Fatalf("unexpected output:\n%s", output.String())
	}
	data, err := os.ReadFile(filepath.Join(home, ".goa", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "mcp: false") {
		t.Fatalf("EOF must keep the pin:\n%s", data)
	}
}
