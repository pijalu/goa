// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"github.com/pijalu/goa/internal/testenv"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tools/imagegen"
	"github.com/pijalu/goa/tui"
)

// Tests for the /config → Image generation page: the root row, the page shape,
// and the two edit paths (the enable switch, which must register/unregister live,
// and the value rows, which must validate + persist through the config setter).

// imageGenTestConfig returns a config plus a real cascade loader rooted in a temp
// project, so persistence assertions read the real project config file.
func imageGenTestConfig(t *testing.T) (*config.Config, *config.CascadeLoader, string) {
	t.Helper()
	home := t.TempDir()
	proj := t.TempDir()
	testenv.Home(t, home)
	t.Setenv("USERPROFILE", home)
	goaDir := filepath.Join(proj, ".goa")
	if err := os.MkdirAll(goaDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	projectConfig := filepath.Join(goaDir, "config.yaml")
	if err := os.WriteFile(projectConfig, []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("seed project config: %v", err)
	}
	loader := config.NewCascadeLoader(proj, "", nil)
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	return cfg, loader, projectConfig
}

// readProjectConfig returns the project config file's text.
func readProjectConfig(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read project config: %v", err)
	}
	return string(data)
}

// TestImageGenRootRowIsListed proves the page is reachable from /config root and
// that its summary states the switch.
func TestImageGenRootRowIsListed(t *testing.T) {
	cfg := &config.Config{}
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	ctx.Config = cfg

	menu := newConfigMenu(*ctx)
	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	var row *tui.SelectorItem
	for i := range sr.options {
		if sr.options[i].Value == "image_generation" {
			row = &sr.options[i]
			break
		}
	}
	if row == nil {
		t.Fatal("no image_generation row in /config root")
	}
	if row.Label != "Image generation" {
		t.Errorf("row label = %q, want %q", row.Label, "Image generation")
	}
	// generate_image is on by default, so an unconfigured install must read "on",
	// not "off" — "not stated" is not "disabled".
	if !strings.HasPrefix(row.Description, "on") {
		t.Errorf("row description = %q, want it to start with on", row.Description)
	}
}

// TestImageGenRootRowShowsGateReason proves the root row does not claim "on" while
// the host gate keeps the tool out of the registry.
func TestImageGenRootRowShowsGateReason(t *testing.T) {
	cfg := &config.Config{}
	ctx, _, _, _ := newMenuTestContext(t, cfg)
	ctx.Config = cfg
	ctx.ToolGateReason = func(string) string { return "no configured provider can serve images" }

	label := imageGenLabel(*ctx)
	if !strings.Contains(label, "blocked") || !strings.Contains(label, "no configured provider") {
		t.Fatalf("imageGenLabel = %q, want it to name the gate reason", label)
	}
}

// TestImageGenPageRendersEveryRow proves the page shows exactly the table and that
// every row is editable: a rendered-but-not-editable row is a knob the menu
// advertises and cannot change.
func TestImageGenPageRendersEveryRow(t *testing.T) {
	cfg := &config.Config{}
	ctx, _, _, _ := newMenuTestContext(t, cfg)
	ctx.Config = cfg

	items := imageGenItems(*ctx)
	if len(items) != len(imageGenRows) {
		t.Fatalf("page has %d rows, table has %d", len(items), len(imageGenRows))
	}
	assertImageGenItemsFollowTable(t, items)
	for _, row := range imageGenRows {
		assertImageGenRowEditable(t, row)
	}
}

// assertImageGenItemsFollowTable proves the rendered page is the table, in order,
// with no duplicated or unlabelled row.
func assertImageGenItemsFollowTable(t *testing.T, items []tui.SelectorItem) {
	t.Helper()
	seen := map[string]bool{}
	for i, item := range items {
		if seen[item.Value] {
			t.Errorf("duplicate row value %q", item.Value)
		}
		seen[item.Value] = true
		if item.Label == "" {
			t.Errorf("row %q has no label", item.Value)
		}
		if item.Description == "" {
			t.Errorf("row %q has no description", item.Value)
		}
		if item.Value != imageGenRows[i].value {
			t.Errorf("row %d = %q, want %q (render order must follow the table)", i, item.Value, imageGenRows[i].value)
		}
	}
}

// assertImageGenRowEditable proves a row can be changed from the menu and that the
// key it writes is one the config setter knows — otherwise the edit is a silent
// no-op that looks like a working knob.
func assertImageGenRowEditable(t *testing.T, row imageGenRow) {
	t.Helper()
	// The enable switch is the one row whose edit is the toggle primitive, not a
	// value write.
	if row.value == "enabled" {
		if row.key != "" {
			t.Errorf("enabled row must not be a value edit")
		}
		return
	}
	if row.key == "" || !strings.HasPrefix(row.key, "tools.image_generation.") {
		t.Errorf("row %q has no tools.image_generation.* key", row.value)
		return
	}
	if row.current == nil {
		t.Errorf("row %q has no current-value accessor", row.value)
	}
	if row.value == "models" || row.value == "disabled_models" {
		assertImageGenListRowDropdown(t, row)
	} else if len(row.choices) == 0 && row.prompt == "" {
		t.Errorf("row %q has neither choices nor a prompt", row.value)
	}
	if _, ok := configSetters[row.key]; !ok {
		t.Errorf("row %q edits %q, which has no config setter", row.value, row.key)
	}
}

// assertImageGenListRowDropdown pins list-valued model rows to dropdown editing.
func assertImageGenListRowDropdown(t *testing.T, row imageGenRow) {
	t.Helper()
	if row.prompt != "" {
		t.Errorf("row %q must use dropdown editing, not a free-text prompt", row.value)
	}
}

// TestImageGenPageDescribesConfiguredValues proves the rows show the values the
// tool would actually use, defaults included.
func TestImageGenPageDescribesConfiguredValues(t *testing.T) {
	cfg := &config.Config{}
	cfg.Tools.ImageGeneration.Models = []string{"openai/gpt-image-1", "openrouter/google/gemini-2.5-flash-image"}
	cfg.Tools.ImageGeneration.OutputDir = "art"
	cfg.Tools.ImageGeneration.TimeoutSeconds = 90
	ctx, _, _, _ := newMenuTestContext(t, cfg)
	ctx.Config = cfg

	byValue := map[string]string{}
	for _, item := range imageGenItems(*ctx) {
		byValue[item.Value] = item.Description
	}
	if !strings.Contains(byValue["models"], "openai/gpt-image-1") {
		t.Errorf("models row = %q, want the configured set", byValue["models"])
	}
	if byValue["output_dir"] != "art" {
		t.Errorf("output_dir row = %q, want art", byValue["output_dir"])
	}
	if byValue["timeout"] != "90" {
		t.Errorf("timeout row = %q, want 90", byValue["timeout"])
	}
	// Unset knobs must name their default instead of rendering a zero value.
	if !strings.Contains(byValue["overwrite"], "ask") {
		t.Errorf("overwrite row = %q, want the ask default", byValue["overwrite"])
	}
	if !strings.Contains(byValue["aspect"], "1:1") {
		t.Errorf("aspect row = %q, want the 1:1 default", byValue["aspect"])
	}
	if !strings.Contains(byValue["max_outputs"], "default") {
		t.Errorf("max_outputs row = %q, want the default named", byValue["max_outputs"])
	}
}

// TestImageGenPageToggleRegistersLiveAndPersists drives the switch through the menu:
// turning it off must unregister the tool, turning it back on must register it
// through the factory, and both must persist tools.image_generation.enabled into
// the project config file.
func TestImageGenPageToggleRegistersLiveAndPersists(t *testing.T) {
	cfg, loader, projectConfig := imageGenTestConfig(t)
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	ctx.Config = cfg
	ctx.ConfigSaver = loader

	registry := tools.NewToolRegistry()
	built := 0
	ctx.ToolRegistry = registry
	ctx.ToolFactory = func(name string) (agentic.Tool, bool) {
		if name != imagegen.ToolImageGen {
			return nil, false
		}
		built++
		return &probeTool{name: imagegen.ToolImageGen, description: "images"}, true
	}
	registry.Register(&probeTool{name: imagegen.ToolImageGen, description: "images"})

	menu := newConfigMenu(*ctx)
	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	sr.onSel("image_generation", true)
	if sr.title != "Image generation:" {
		t.Fatalf("page title = %q, want %q", sr.title, "Image generation:")
	}

	// OFF: the flag flips, the tool leaves the live registry, and the value lands
	// in the project config file where a reload finds it again.
	sr.onSel("enabled", true)
	assertImageGenEnabledState(t, cfg, registry, false)
	assertProjectConfigStates(t, projectConfig, "enabled: false")
	assertImageGenSurvivesReload(t, loader, false)

	// ON: the factory builds the tool, it is registered, and the value persists.
	sr.onSel("image_generation", true)
	sr.onSel("enabled", true)
	assertImageGenEnabledState(t, cfg, registry, true)
	if built == 0 {
		t.Fatal("enable did not construct the tool through the factory")
	}
	assertProjectConfigStates(t, projectConfig, "enabled: true")
	assertImageGenSurvivesReload(t, loader, true)
}

// assertImageGenEnabledState proves the in-memory flag and the live registry agree
// with the requested switch position.
func assertImageGenEnabledState(t *testing.T, cfg *config.Config, registry *tools.ToolRegistry, want bool) {
	t.Helper()
	if got := getToolEnabled(cfg, imagegen.ToolImageGen); got != want {
		t.Errorf("flag in memory = %v, want %v", got, want)
	}
	_, registered := registry.Get(imagegen.ToolImageGen)
	if registered != want {
		t.Errorf("registered = %v, want %v", registered, want)
	}
}

// assertProjectConfigStates proves the project config file carries each fragment.
func assertProjectConfigStates(t *testing.T, projectConfig string, fragments ...string) {
	t.Helper()
	text := readProjectConfig(t, projectConfig)
	for _, fragment := range fragments {
		if !strings.Contains(text, fragment) {
			t.Errorf("project config missing %q:\n%s", fragment, text)
		}
	}
}

// assertImageGenSurvivesReload proves the switch position is what a fresh cascade
// load of the same project reports.
func assertImageGenSurvivesReload(t *testing.T, loader *config.CascadeLoader, want bool) {
	t.Helper()
	reloaded, err := loader.Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := reloaded.Tools.ImageGeneration.ImageGenEnabled(); got != want {
		t.Errorf("reloaded enabled = %v, want %v", got, want)
	}
}

// TestImageGenPageToggleReportsClosedGate proves the switch says WHY the tool is
// still not offered when its gate is closed, instead of a bare "on" that the model
// cannot see.
func TestImageGenPageToggleReportsClosedGate(t *testing.T) {
	_, loader, _ := imageGenTestConfig(t)
	if err := loader.SaveProjectField(
		[]string{"tools", "image_generation", "enabled"}, false); err != nil {
		t.Fatalf("seed: %v", err)
	}
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	ctx.Config = cfg
	ctx.ConfigSaver = loader
	// The gate is closed and no factory can build the tool: the surface must report
	// the gate, not "restart to apply".
	ctx.ToolGateReason = func(string) string { return "no image-capable provider is configured" }
	ctx.ToolRegistry = tools.NewToolRegistry()

	menu := newConfigMenu(*ctx)
	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	sr.onSel("image_generation", true)
	sr.onSel("enabled", true)

	if !getToolEnabled(cfg, imagegen.ToolImageGen) {
		t.Fatal("flag should be on after the toggle")
	}
	// The page row must now read blocked, with the reason.
	var enabledRow string
	for _, item := range imageGenItems(*ctx) {
		if item.Value == "enabled" {
			enabledRow = item.Description
		}
	}
	if !strings.Contains(enabledRow, "blocked") || !strings.Contains(enabledRow, "no image-capable provider") {
		t.Fatalf("enabled row = %q, want the gate reason", enabledRow)
	}
}

// TestImageGenPageEditsPersistToProjectConfig drives one free-text row and one
// picker row through the page: both must apply to the live config and persist to
// the project layer.
func TestImageGenPageEditsPersistToProjectConfig(t *testing.T) {
	cfg, loader, projectConfig := imageGenTestConfig(t)
	ctx, sr, ir, _ := newMenuTestContext(t, cfg)
	ctx.Config = cfg
	ctx.ConfigSaver = loader

	menu := newConfigMenu(*ctx)
	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	sr.onSel("image_generation", true)

	// Free-text row: output directory.
	sr.onSel("output_dir", true)
	if !strings.HasPrefix(ir.prompt, "Output directory") {
		t.Fatalf("input prompt = %q, want the output directory prompt", ir.prompt)
	}
	ir.onSub("art/generated", true)
	if cfg.Tools.ImageGeneration.OutputDir != "art/generated" {
		t.Fatalf("output_dir = %q, want art/generated", cfg.Tools.ImageGeneration.OutputDir)
	}

	// Picker row: save root.
	sr.onSel("save_root", true)
	if sr.title != "Save root:" {
		t.Fatalf("picker title = %q, want Save root:", sr.title)
	}
	sr.onSel("session", true)
	if cfg.Tools.ImageGeneration.SaveRoot != "session" {
		t.Fatalf("save_root = %q, want session", cfg.Tools.ImageGeneration.SaveRoot)
	}

	text := readProjectConfig(t, projectConfig)
	for _, want := range []string{"output_dir: art/generated", "save_root: session"} {
		if !strings.Contains(text, want) {
			t.Errorf("project config missing %q:\n%s", want, text)
		}
	}
	reloaded, err := loader.Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Tools.ImageGeneration.OutputDir != "art/generated" {
		t.Errorf("output_dir did not survive reload: %q", reloaded.Tools.ImageGeneration.OutputDir)
	}
	if reloaded.Tools.ImageGeneration.SaveRoot != "session" {
		t.Errorf("save_root did not survive reload: %q", reloaded.Tools.ImageGeneration.SaveRoot)
	}
}

// TestImageGenPageRejectsInvalidValue proves a rejected value is reported and not
// persisted: the setter's bounds are the menu's bounds.
func TestImageGenPageRejectsInvalidValue(t *testing.T) {
	cfg, loader, projectConfig := imageGenTestConfig(t)
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	ctx.Config = cfg
	ctx.ConfigSaver = loader

	menu := newConfigMenu(*ctx)
	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	sr.onSel("image_generation", true)
	sr.onSel("max_outputs", true)
	// The picker for a free-text row goes through ShowInput; use the setter
	// directly through the same path the page uses.
	menu.applySet("tools.image_generation.max_outputs", "99")
	if cfg.Tools.ImageGeneration.MaxOutputs == 99 {
		t.Fatal("out-of-range max_outputs was applied")
	}
	if text := readProjectConfig(t, projectConfig); strings.Contains(text, "max_outputs") {
		t.Fatalf("rejected value was persisted:\n%s", text)
	}
}

// TestImageGenJailIsTriState proves the jail row distinguishes "inherit" from an
// explicit false: writing false where the user meant "follow bash" would silently
// widen the jail.
func TestImageGenJailIsTriState(t *testing.T) {
	cfg := &config.Config{}
	ctx, _, _, _ := newMenuTestContext(t, cfg)
	ctx.Config = cfg

	if got := imageGenJailDesc(*ctx); !strings.Contains(got, "inherit") {
		t.Fatalf("unset jail desc = %q, want inherit", got)
	}
	if err := applyConfigSet(*ctx, "tools.image_generation.jail", "off"); err != nil {
		t.Fatalf("applyConfigSet: %v", err)
	}
	if cfg.Tools.ImageGeneration.Jail == nil || *cfg.Tools.ImageGeneration.Jail {
		t.Fatal("jail off must be an explicit false, not nil")
	}
	if err := applyConfigSet(*ctx, "tools.image_generation.jail", "inherit"); err != nil {
		t.Fatalf("applyConfigSet: %v", err)
	}
	if cfg.Tools.ImageGeneration.Jail != nil {
		t.Fatal("jail inherit must clear the override")
	}

	// After clearing to inherit, the desc must still contain "inherit" AND carry
	// the live bash jail value rather than the stale config flag.
	cfg.Tools.Bash.Jail = false
	ctx.ToolRegistry = newFakeJailToolRegistry(map[string]agentic.Tool{"bash": &tools.BashTool{Jail: true}})
	got := imageGenJailDesc(*ctx)
	if !strings.Contains(got, "inherit") || got != "on (inherit: bash jail)" {
		t.Fatalf("unset jail desc with live bash jail on / cfg off = %q, want %q", got, "on (inherit: bash jail)")
	}
}

func TestImageGenJailLiveInheritHints(t *testing.T) {
	on := true
	off := false

	cases := []struct {
		name        string
		jail        *bool
		cfgBashJail bool
		registry    core.ToolRegistry
		wantDesc    string
		wantCompact string
	}{
		{
			name: "inherit live on beats cfg off", jail: nil, cfgBashJail: false,
			registry: fakeBashJailRegistry(true),
			wantDesc: "on (inherit: bash jail)", wantCompact: "on",
		},
		{
			name: "inherit live off beats cfg on", jail: nil, cfgBashJail: true,
			registry: fakeBashJailRegistry(false),
			wantDesc: "off (inherit: bash jail)", wantCompact: "off",
		},
		{
			name: "inherit nil registry falls back to cfg on", jail: nil, cfgBashJail: true,
			registry: nil,
			wantDesc: "on (inherit: bash jail)", wantCompact: "on",
		},
		{
			name: "inherit nil registry falls back to cfg off", jail: nil, cfgBashJail: false,
			registry: nil,
			wantDesc: "off (inherit: bash jail)", wantCompact: "off",
		},
		{
			name: "inherit missing bash tool falls back to cfg on", jail: nil, cfgBashJail: true,
			registry: newFakeJailToolRegistry(nil),
			wantDesc: "on (inherit: bash jail)", wantCompact: "on",
		},
		{
			name: "inherit missing bash tool falls back to cfg off", jail: nil, cfgBashJail: false,
			registry: newFakeJailToolRegistry(nil),
			wantDesc: "off (inherit: bash jail)", wantCompact: "off",
		},
		{
			name: "inherit non-BashTool under bash falls back to cfg off", jail: nil, cfgBashJail: false,
			registry: newFakeJailToolRegistry(map[string]agentic.Tool{"bash": &tools.TerminalsTool{}}),
			wantDesc: "off (inherit: bash jail)", wantCompact: "off",
		},
		{
			name: "explicit on ignores live bash jail", jail: &on, cfgBashJail: false,
			registry: fakeBashJailRegistry(false),
			wantDesc: "on (image paths confined)", wantCompact: "",
		},
		{
			name: "explicit off ignores live bash jail", jail: &off, cfgBashJail: true,
			registry: fakeBashJailRegistry(true),
			wantDesc: "off (image paths unconfined)", wantCompact: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.Tools.Bash.Jail = tc.cfgBashJail
			cfg.Tools.ImageGeneration.Jail = tc.jail
			ctx, _, _, _ := newMenuTestContext(t, cfg)
			ctx.Config = cfg
			ctx.ToolRegistry = tc.registry

			assertImageGenJailHints(t, *ctx, tc.wantDesc, tc.wantCompact, tc.jail == nil)
		})
	}

	ctx, _, _, _ := newMenuTestContext(t, &config.Config{})
	ctx.Config = nil
	if got := imageGenJailDesc(*ctx); got != "unknown" {
		t.Fatalf("nil config imageGenJailDesc() = %q, want unknown", got)
	}
}

func fakeBashJailRegistry(jail bool) core.ToolRegistry {
	return newFakeJailToolRegistry(map[string]agentic.Tool{"bash": &tools.BashTool{Jail: jail}})
}

func assertImageGenJailHints(t *testing.T, ctx core.Context, wantDesc, wantCompact string, wantInherit bool) {
	t.Helper()
	gotDesc := imageGenJailDesc(ctx)
	if gotDesc != wantDesc {
		t.Errorf("imageGenJailDesc() = %q, want %q", gotDesc, wantDesc)
	}
	if hasInherit := strings.Contains(gotDesc, "inherit"); hasInherit != wantInherit {
		t.Errorf("imageGenJailDesc() = %q, want 'inherit' presence = %v", gotDesc, wantInherit)
	}
	for _, it := range imageGenItems(ctx) {
		if it.Value != "jail" {
			continue
		}
		if it.Description != wantDesc || it.CompactDescription != wantCompact {
			t.Errorf("jail row hints = (%q, %q), want (%q, %q)", it.Description, it.CompactDescription, wantDesc, wantCompact)
		}
		return
	}
	t.Fatal("jail row missing from imageGenItems")
}

// TestImageGenJailRenderedSelectorHints verifies through real tui.Selector
// rendering that wide terminals show "<state> (inherit: bash jail)" and narrow
// terminals fall back to CompactDescription ("on"/"off") rather than mangling
// the value with a mid-hint ellipsis.
func TestImageGenJailRenderedSelectorHints(t *testing.T) {
	for _, tc := range []struct {
		liveJail bool
		wantFull string
		wantMini string
	}{
		{liveJail: true, wantFull: "on (inherit: bash jail)", wantMini: "on"},
		{liveJail: false, wantFull: "off (inherit: bash jail)", wantMini: "off"},
	} {
		cfg := &config.Config{}
		cfg.Tools.Bash.Jail = !tc.liveJail // deliberately opposite the live tool
		ctx, _, _, _ := newMenuTestContext(t, cfg)
		ctx.ToolRegistry = newFakeJailToolRegistry(map[string]agentic.Tool{"bash": &tools.BashTool{Jail: tc.liveJail}})

		var jailItem tui.SelectorItem
		for _, it := range imageGenItems(*ctx) {
			if it.Value == "jail" {
				jailItem = it
			}
		}
		sel := tui.NewSelector("Image generation:", []tui.SelectorItem{jailItem}, "", make(chan string, 1))
		wideRow := renderedJailRow(t, sel.Render(80))
		narrowRow := renderedJailRow(t, sel.Render(30))
		t.Logf("liveJail=%v wide(80)=%q narrow(30)=%q", tc.liveJail, wideRow, narrowRow)

		if !strings.Contains(wideRow, tc.wantFull) || strings.Contains(wideRow, "…") {
			t.Errorf("wide(80) jail row = %q, want clean %q", wideRow, tc.wantFull)
		}
		if !strings.Contains(narrowRow, tc.wantMini) || strings.Contains(narrowRow, "…") || strings.Contains(narrowRow, "inherit") {
			t.Errorf("narrow(30) jail row = %q, want compact %q without ellipsis/inherit", narrowRow, tc.wantMini)
		}
	}
}

func renderedJailRow(t *testing.T, lines []string) string {
	t.Helper()
	for _, line := range lines {
		plain := ansi.Strip(line)
		if strings.Contains(plain, "Path jail") {
			return strings.TrimSpace(plain)
		}
	}
	t.Fatalf("Path jail row not found in rendered selector: %v", lines)
	return ""
}
