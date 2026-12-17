// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package prompts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestLoadOrchestrateRolePrompt pins the per-role instruction file loader
// (orchestrate/roles/<role>.md under the user prompts dir): a present file is
// returned with its license header stripped, a missing file and an empty
// prompts dir are errors (the caller falls back to the inline role prompt),
// and a role name carrying a path separator or ".." is rejected so a config
// key cannot escape the roles directory.
func TestLoadOrchestrateRolePrompt(t *testing.T) {
	dir := t.TempDir()
	body := "<!-- SPDX-License-Identifier: GPL-3.0-or-later -->\nRun the suite twice and diff.\n"
	writeRolePromptFile(t, dir, "roles/tester.md", body)

	got, err := LoadOrchestrateRolePrompt("tester", dir)
	if err != nil {
		t.Fatalf("LoadOrchestrateRolePrompt: %v", err)
	}
	if strings.Contains(got, "SPDX") || !strings.Contains(got, "Run the suite twice") {
		t.Errorf("role prompt = %q, want license stripped and body kept", got)
	}

	assertRolePromptRejected(t, "absent", dir, "a missing role file must be an error so the caller can fall back")
	assertRolePromptRejected(t, "tester", "", "an empty prompts dir must be an error")
	for _, bad := range []string{"../secret", "a/b", `a\b`, "..", ""} {
		assertRolePromptRejected(t, bad, dir, "role name must be rejected (path traversal)")
	}

	// A traversal attempt must not read a file outside the roles directory.
	writeRolePromptFile(t, dir, "leak.md", "LEAK")
	got, err = LoadOrchestrateRolePrompt("../leak", dir)
	if err == nil || strings.Contains(got, "LEAK") {
		t.Errorf("traversal read outside roles/: got %q err %v", got, err)
	}
}

// writeRolePromptFile creates <dir>/orchestrate/<rel> (parents included) with body.
func writeRolePromptFile(t *testing.T, dir, rel, body string) {
	t.Helper()
	full := filepath.Join(dir, "orchestrate", rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// assertRolePromptRejected fails when LoadOrchestrateRolePrompt accepts role.
func assertRolePromptRejected(t *testing.T, role, dir, why string) {
	t.Helper()
	if _, err := LoadOrchestrateRolePrompt(role, dir); err == nil {
		t.Errorf("LoadOrchestrateRolePrompt(%q): %s", role, why)
	}
}
