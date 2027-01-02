// SPDX-License-Identifier: GPL-3.0-or-later
package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/testenv"
)

func TestHomeDefaultEntriesTableAlignedAndTruncated(t *testing.T) {
	entries := []homeDefaultEntry{
		{key: "tools.enabled.mcp", home: "false", def: "true"},
		{key: "context_compression.per_model.glm-5-3-flash.thresholds.hard_percent", home: "20", def: "<unset>"},
		{key: "k", home: "a-very-long-home-value-exceeding-the-cap", def: "b"},
	}
	table := homeDefaultEntriesTable(entries)
	lines := strings.Split(strings.TrimRight(table, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("want header + 3 rows, got %d lines:\n%s", len(lines), table)
	}
	defPos := strings.Index(lines[0], "SHIPPED DEFAULT")
	if defPos <= 0 {
		t.Fatalf("header missing SHIPPED DEFAULT column:\n%s", table)
	}
	for i, line := range lines {
		prefix, pos := make([]rune, 0, defPos), 0
		for len(prefix) < defPos && pos < len(line) {
			r, size := utf8.DecodeRuneInString(line[pos:])
			prefix = append(prefix, r)
			pos += size
		}
		if len(prefix) != defPos || !strings.HasSuffix(string(prefix), "  ") {
			t.Errorf("line %d: def column must start after aligned padding (prefix %q):\n%s", i, string(prefix), table)
		}
	}
	if !strings.Contains(lines[1], "tools.enabled.mcp") || strings.Contains(lines[1], "…") {
		t.Errorf("short cells must render untruncated:\n%s", table)
	}
	if !strings.Contains(lines[2], "…") {
		t.Errorf("long key must truncate with ellipsis:\n%s", table)
	}
	if !strings.Contains(lines[3], "…") {
		t.Errorf("long value must truncate with ellipsis:\n%s", table)
	}
	if !strings.Contains(lines[2], "<unset>") {
		t.Errorf("home-only default must render as <unset>:\n%s", table)
	}
}

func TestCollectHomeDefaultEntriesDetectsHomeOnlyKeys(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	loader := config.NewCascadeLoader(root, "", nil)
	writeDoctorHomeToolPins(t, home, "custom_root:\n  nested: 7\n")

	entries, err := collectHomeDefaultEntries(loader)
	if err != nil {
		t.Fatalf("collectHomeDefaultEntries: %v", err)
	}
	byKey := map[string]homeDefaultEntry{}
	for _, e := range entries {
		byKey[e.key] = e
	}
	got, ok := byKey["custom_root.nested"]
	if !ok {
		t.Fatalf("home-only key not detected: %v", keysOf(entries))
	}
	if got.home != "7" || got.def != "<unset>" || !got.differs {
		t.Errorf("home-only entry = %+v, want home 7 def <unset> differs", got)
	}
}

func TestCollectHomeDefaultEntriesIgnoresEmptyHomeConfig(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	loader := config.NewCascadeLoader(root, "", nil)
	path := filepath.Join(home, ".goa", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := collectHomeDefaultEntries(loader)
	if err != nil {
		t.Fatalf("collectHomeDefaultEntries: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("got %d entries for an empty home config, want 0: %+v", len(entries), entries)
	}
}

func TestCollectHomeDefaultEntriesComparesSequencesAsWholeValues(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	testenv.Home(t, home)
	loader := config.NewCascadeLoader(root, "", nil)
	// providers is stated in both home and the shipped default; a home
	// sequence must be listed once, compared whole against the default list.
	writeDoctorHomeToolPins(t, home, "")

	entries, err := collectHomeDefaultEntries(loader)
	if err != nil {
		t.Fatalf("collectHomeDefaultEntries: %v", err)
	}
	byKey := map[string]homeDefaultEntry{}
	for _, e := range entries {
		byKey[e.key] = e
	}
	providers, ok := byKey["providers"]
	if !ok {
		t.Fatalf("providers not detected: %v", keysOf(entries))
	}
	if providers.home == providers.def || !providers.differs {
		t.Errorf("providers entry = %+v, want differing whole-value compare", providers)
	}
	if providers.def != "[]" {
		t.Errorf("providers default should render the shipped (empty) list, got %q", providers.def)
	}
}
