// SPDX-License-Identifier: GPL-3.0-or-later
package app

import (
	"bytes"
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
