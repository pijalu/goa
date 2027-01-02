// SPDX-License-Identifier: GPL-3.0-or-later
package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/testenv"
	"os"
	"path/filepath"
)

func TestHomeDefaultEntriesTableUnderlinesDifferingRows(t *testing.T) {
	entries := []homeDefaultEntry{
		{key: "tools.enabled.mcp", home: "false", def: "true", differs: true},
		{key: "tools.enabled.webfetch", home: "true", def: "true", differs: false},
		{key: "tools.enabled.goal", home: "true", def: "true", differs: false},
	}
	styled := homeDefaultEntriesTable(entries, true)
	plain := homeDefaultEntriesTable(entries, false)

	if !strings.Contains(styled, ansi.Underline) || !strings.Contains(styled, ansi.UnderlineReset) {
		t.Fatalf("styled table must underline differing rows:\n%q", styled)
	}
	lines := strings.Split(strings.TrimRight(styled, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("styled table must have header + 3 rows, got %d:\n%s", len(lines), styled)
	}
	if strings.Contains(lines[0], ansi.Underline) {
		t.Errorf("header must not be underlined:\n%q", lines[0])
	}
	if !strings.HasPrefix(lines[1], ansi.Underline) || !strings.HasSuffix(lines[1], ansi.UnderlineReset) {
		t.Errorf("differing row must be fully underlined:\n%q", lines[1])
	}
	if strings.Contains(lines[2], ansi.Underline) || strings.Contains(lines[3], ansi.Underline) {
		t.Errorf("pin rows must stay plain:\n%q / %q", lines[2], lines[3])
	}
	if strings.Contains(plain, ansi.Underline) {
		t.Fatalf("unstyled table must not contain underline codes:\n%q", plain)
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
