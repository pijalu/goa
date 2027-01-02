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

func TestClassifyHomeDefaultEntriesSplitsToolingLayers(t *testing.T) {
	// tools.enabled.* toggles persist to the project layer, so a home copy
	// shadows tooling; execution.max_tool_calls and the providers sequence
	// are home-layer settings (customizations) and must not be offered for
	// removal.
	entries := []homeDefaultEntry{
		{key: "tools.enabled.mcp", home: "false", def: "true", differs: true},
		{key: "tools.enabled.webfetch", home: "true", def: "true"},
		{key: "tools.enabled.goal", home: "true", def: "true"},
		{key: "execution.max_tool_calls", home: "400", def: "200", differs: true},
		{key: "execution.activity_timeout", home: "120s", def: "3m", differs: true},
		{key: "providers", home: "[{id: p}]", def: "[]", differs: true},
	}
	shadowDiff, shadowPins, customizations := classifyHomeDefaultEntries(entries)
	if got := keysOf(shadowDiff); got != "tools.enabled.mcp" {
		t.Errorf("shadowDiffering = %q, want tools.enabled.mcp", got)
	}
	if got := keysOf(shadowPins); got != "tools.enabled.goal tools.enabled.webfetch" {
		t.Errorf("shadowPins = %q, want the two project-layer pins", got)
	}
	if got := keysOf(customizations); got != "execution.activity_timeout execution.max_tool_calls providers" {
		t.Errorf("customizations = %q, want home-layer keys kept", got)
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
	// tools.strip_ansi is a home-layer setting, so all three stated keys are
	// customizations; no key shadows tooling.
	got := keysOf(entries)
	want := "models providers tools.strip_ansi"
	if got != want {
		t.Fatalf("got keys %q, want %q", got, want)
	}
	shadowDiff, shadowPins, customizations := classifyHomeDefaultEntries(entries)
	if len(shadowDiff)+len(shadowPins) != 0 || len(customizations) != 3 {
		t.Fatalf("classification = %v / %v / %v, want all three as customizations", keysOf(shadowDiff), keysOf(shadowPins), keysOf(customizations))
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
	// mcp shadows the project-layer toggle and differs; accept its removal.
	if err := runDoctorConsole(root, strings.NewReader("y\n"), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	out := output.String()
	for _, want := range []string{
		"Home keys shadowing tooling-managed settings in " + filepath.Join(home, ".goa", "config.yaml"),
		"tools.enabled.mcp",
		"Remove tools.enabled.mcp (home: false, shipped default: true)? (y/N)",
		"Removed 1 of 1 differing key(s).",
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
		t.Fatalf("accepted statement still present or customizations removed:\n%s", data)
	}
}

func TestRunDoctorConsoleDeclinedHomeStatementKept(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	writeDoctorHomeToolPins(t, home, "tools:\n  enabled:\n    mcp: false\n")
	var output bytes.Buffer
	// Bare Enter: the default answer N keeps the shadowing key; EOF stops.
	if err := runDoctorConsole(root, strings.NewReader("\n"), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	out := output.String()
	if !strings.Contains(out, "Removed 0 of 1 differing key(s).") {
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
	// EOF at the first differing prompt stops before the stale-pin prompt.
	if err := runDoctorConsole(root, strings.NewReader(""), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	out := output.String()
	if !strings.Contains(out, "Removed 0 of 1 differing key(s).") {
		t.Fatalf("unexpected output:\n%s", out)
	}
	if strings.Contains(out, "Also remove") {
		t.Fatalf("stale-pin prompt must not run after EOF:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(home, ".goa", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "mcp: false") || !strings.Contains(string(data), "webfetch: true") {
		t.Fatalf("EOF must keep both keys:\n%s", data)
	}
}

func TestRunDoctorConsolePrunesStalePinsOnConfirm(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	// No differing key: only project-layer pins (webfetch, goal).
	writeDoctorHomeToolPins(t, home, "tools:\n  enabled:\n    webfetch: true\n    goal: true\n")
	var output bytes.Buffer
	if err := runDoctorConsole(root, strings.NewReader("y\n"), &output); err != nil {
		t.Fatalf("runDoctorConsole: %v", err)
	}
	out := output.String()
	for _, want := range []string{
		"2 home key(s) equal the shipped default yet shadow tooling-managed keys",
		"Also remove all 2 stale pin(s) (home keys equal to the shipped default)? (y/N)",
		"Removed 2 stale pin(s).",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	data, err := os.ReadFile(filepath.Join(home, ".goa", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "webfetch") || strings.Contains(string(data), "goal") || !strings.Contains(string(data), "providers") {
		t.Fatalf("stale pins must be gone, customizations kept:\n%s", data)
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
