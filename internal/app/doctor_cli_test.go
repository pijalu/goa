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

func TestCollectHomeDefaultEntriesDetectsStatedKeysAndDifferences(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	loader := config.NewCascadeLoader(root, "", nil)
	writeDoctorHomeToolPins(t, home, "tools:\n  enabled:\n    mcp: false\n    webfetch: true\n")

	entries, err := collectHomeDefaultEntries(loader)
	if err != nil {
		t.Fatalf("collectHomeDefaultEntries: %v", err)
	}
	byKey := map[string]homeDefaultEntry{}
	for _, e := range entries {
		byKey[e.key] = e
	}
	if len(entries) != 4 {
		t.Fatalf("got %d entries (%v), want 4 stated keys", len(entries), keysOf(entries))
	}
	mcp, ok := byKey["tools.enabled.mcp"]
	if !ok || mcp.home != "false" || mcp.def != "true" || !mcp.differs {
		t.Errorf("mcp entry = %+v, want home false default true differs", mcp)
	}
	webfetch, ok := byKey["tools.enabled.webfetch"]
	if !ok || webfetch.home != "true" || webfetch.def != "true" || webfetch.differs {
		t.Errorf("webfetch entry = %+v, want home true default true pin (no diff)", webfetch)
	}
	if _, ok := byKey["providers"]; !ok {
		t.Errorf("providers sequence not detected as a stated key: %v", keysOf(entries))
	}
	if mcp.key != "tools.enabled.mcp" || strings.Join(mcp.path, ".") != "tools.enabled.mcp" {
		t.Errorf("mcp path = %v, want tools.enabled.mcp", mcp.path)
	}
}

func TestCollectHomeDefaultEntriesListsOnlyStatedKeys(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	loader := config.NewCascadeLoader(root, "", nil)
	writeDoctorHomeToolPins(t, home, "tools:\n  strip_ansi: false\n")

	entries, err := collectHomeDefaultEntries(loader)
	if err != nil {
		t.Fatalf("collectHomeDefaultEntries: %v", err)
	}
	got := keysOf(entries)
	want := "models providers tools.strip_ansi"
	if got != want {
		t.Fatalf("got keys %q, want %q", got, want)
	}
}

func TestCollectHomeDefaultEntriesNoHomeConfig(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	loader := config.NewCascadeLoader(root, "", nil)

	entries, err := collectHomeDefaultEntries(loader)
	if err != nil {
		t.Fatalf("collectHomeDefaultEntries: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("got %d entries without a home config, want 0: %+v", len(entries), entries)
	}
}

func TestRunDoctorConsoleRemovesAcceptedHomeStatement(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	writeDoctorHomeToolPins(t, home, "tools:\n  enabled:\n    mcp: false\n")
	var output bytes.Buffer
	// Sorted stated keys: models, providers, tools.enabled.mcp — accept only the last.
	if err := runDoctorConsole(root, strings.NewReader("n\nn\ny\n"), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	out := output.String()
	for _, want := range []string{
		"Home config statements in " + filepath.Join(home, ".goa", "config.yaml"),
		"underlined rows differ",
		"tools.enabled.mcp",
		"Remove tools.enabled.mcp (home: false, shipped default: true)? (y/N)",
		"Removed 1 home config statement(s).",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	data, err := os.ReadFile(filepath.Join(home, ".goa", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "mcp") || !strings.Contains(string(data), "providers") {
		t.Fatalf("accepted statement still present or declined statements removed:\n%s", data)
	}
}

func TestRunDoctorConsoleDeclinedHomeStatementKept(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	writeDoctorHomeToolPins(t, home, "tools:\n  enabled:\n    mcp: false\n")
	var output bytes.Buffer
	// Bare Enter: the default answer N keeps the statement; EOF stops the rest.
	if err := runDoctorConsole(root, strings.NewReader("\n"), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	out := output.String()
	if !strings.Contains(out, "Removed 0 home config statement(s).") {
		t.Fatalf("unexpected output:\n%s", out)
	}
	if !strings.Contains(out, "A home config may be a deliberate general override") {
		t.Fatalf("missing deliberate-override hint:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(home, ".goa", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "mcp: false") {
		t.Fatalf("declined statement must stay in home config:\n%s", data)
	}
}

func TestRunDoctorConsoleHomeStatementEOFStops(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	writeDoctorHomeToolPins(t, home, "tools:\n  enabled:\n    mcp: false\n    webfetch: true\n")
	var output bytes.Buffer
	// EOF right away: one prompt, no removals, no hang, no error.
	if err := runDoctorConsole(root, strings.NewReader(""), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	if !strings.Contains(output.String(), "Removed 0 home config statement(s).") {
		t.Fatalf("unexpected output:\n%s", output.String())
	}
	data, err := os.ReadFile(filepath.Join(home, ".goa", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "mcp: false") {
		t.Fatalf("EOF must keep the statement:\n%s", data)
	}
}

// keysOf renders the sorted entry keys space-separated for assertions.
func keysOf(entries []homeDefaultEntry) string {
	keys := make([]string, len(entries))
	for i, e := range entries {
		keys[i] = e.key
	}
	return strings.Join(keys, " ")
}
