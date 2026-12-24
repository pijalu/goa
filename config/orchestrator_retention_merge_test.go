// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"path/filepath"
	"testing"
)

func loadRetentionCascade(t *testing.T, homeYAML, projectYAML string) (*Config, *LoadReport) {
	t.Helper()
	home := t.TempDir()
	project := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GOA_HOME", home)
	if homeYAML != "" {
		writeConfig(t, filepath.Join(home, ".goa", "config.yaml"), homeYAML)
	}
	if projectYAML != "" {
		writeConfig(t, filepath.Join(project, ".goa", "config.yaml"), projectYAML)
	}
	cfg, rep, err := NewCascadeLoader(project, "", nil).LoadWithReport()
	if err != nil {
		t.Fatalf("LoadWithReport: %v", err)
	}
	return cfg, rep
}

func TestOrchestratorRetentionMergesFromUserLayer(t *testing.T) {
	cases := []struct {
		name        string
		homeYAML    string
		projectYAML string
		wantEnabled bool
		wantDays    int
	}{
		{
			name:        "omitted retention keeps embedded default",
			homeYAML:    "logging:\n  level: info\n",
			wantEnabled: true,
			wantDays:    7,
		},
		{
			name:        "explicit enabled false overrides embedded true and keeps embedded days",
			homeYAML:    "orchestrator:\n  retention:\n    enabled: false\n",
			wantEnabled: false,
			wantDays:    7,
		},
		{
			name:        "explicit days zero overrides embedded seven",
			homeYAML:    "orchestrator:\n  retention:\n    days: 0\n",
			wantEnabled: true,
			wantDays:    0,
		},
		{
			name:        "project overrides only days and preserves home enabled false",
			homeYAML:    "orchestrator:\n  retention:\n    enabled: false\n    days: 30\n",
			projectYAML: "orchestrator:\n  retention:\n    days: 14\n",
			wantEnabled: false,
			wantDays:    14,
		},
		{
			name:        "project explicit enabled true overrides home enabled false and days zero",
			homeYAML:    "orchestrator:\n  retention:\n    enabled: false\n    days: 0\n",
			projectYAML: "orchestrator:\n  retention:\n    enabled: true\n    days: 3\n",
			wantEnabled: true,
			wantDays:    3,
		},
	}
	for _, tc := range cases {
		cfg, rep := loadRetentionCascade(t, tc.homeYAML, tc.projectYAML)
		if rep.UsedDefaults {
			t.Errorf("%s: cascade fell back to defaults: %v", tc.name, rep.FallbackErr)
			continue
		}
		got := cfg.Orchestrator.Retention
		if got.Enabled != tc.wantEnabled || got.Days != tc.wantDays {
			t.Errorf("%s: retention = {Enabled:%v Days:%d}, want {Enabled:%v Days:%d}",
				tc.name, got.Enabled, got.Days, tc.wantEnabled, tc.wantDays)
		}
	}

	// Reload round-trip through CascadeLoader must keep the user override too.
	home := t.TempDir()
	project := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GOA_HOME", home)
	cl := NewCascadeLoader(project, "", nil)
	if err := cl.SaveHomeField([]string{"orchestrator", "retention", "enabled"}, false); err != nil {
		t.Fatalf("SaveHomeField enabled=false: %v", err)
	}
	if err := cl.SaveHomeField([]string{"orchestrator", "retention", "days"}, 0); err != nil {
		t.Fatalf("SaveHomeField days=0: %v", err)
	}
	reloaded, err := cl.Load()
	if err != nil {
		t.Fatalf("reload after SaveHomeField: %v", err)
	}
	if reloaded.Orchestrator.Retention.Enabled || reloaded.Orchestrator.Retention.Days != 0 {
		t.Errorf("reloaded retention after enabled=false days=0 = %+v, want enabled=false days=0", reloaded.Orchestrator.Retention)
	}
}
