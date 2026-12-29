// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
	"github.com/pijalu/goa/tools/imagegen"
	"github.com/pijalu/goa/tui"
)

// Tests for dropdown-backed editing of tools.image_generation.models and
// tools.image_generation.disabled_models on /config → Image generation:
// both rows open SelectOption pickers (never ShowInput), persist through the
// real config setter/cascade path, and keep string setters intact.

const imageGenDropdownFixtureYAML = `providers:
  - id: openai
    api: openai-completions
    base_url: "http://127.0.0.1:18081/v1"
    api_key: "test-key-a"
  - id: openrouter
    api: openai-completions
    base_url: "http://127.0.0.1:18082/api/v1"
    api_key: "test-key-b"
models:
  - id: dropdown-gpt-image
    provider: openai
    model: gpt-image-1
  - id: dropdown-or-gemini
    provider: openrouter
    model: google/gemini-3-pro-image
tools:
  image_generation:
    enabled: true
    models:
      - openai/gpt-image-1
      - openrouter/google/gemini-3-pro-image
`

type imageGenDropdownHarness struct {
	cfg           *config.Config
	loader        *config.CascadeLoader
	projectConfig string
	menu          *configMenu
	lastTitle     string
	lastOptions   []tui.SelectorItem
	selectCount   int
	inputPrompts  []string
	sr            *selectRecorder
}

func newImageGenDropdownHarness(t *testing.T, extraImageGenYAML string) *imageGenDropdownHarness {
	t.Helper()
	_, loader, projectConfig := imageGenTestConfig(t)
	yamlText := imageGenDropdownFixtureYAML + extraImageGenYAML
	if err := os.WriteFile(projectConfig, []byte(yamlText), 0o644); err != nil {
		t.Fatalf("seed project config: %v", err)
	}
	loaded, err := loader.Load()
	if err != nil {
		t.Fatalf("load seeded config: %v", err)
	}
	if got := imagegen.ImageCapableProviders(loaded); len(got) < 2 {
		t.Fatalf("fixture image-capable providers = %v, want at least openai and openrouter", got)
	}

	ctx, sr, _, _ := newMenuTestContext(t, loaded)
	ctx.Config = loaded
	ctx.ConfigSaver = loader
	h := &imageGenDropdownHarness{
		cfg: loaded, loader: loader, projectConfig: projectConfig, sr: sr,
	}
	baseSelect := ctx.SelectOptionFunc
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		h.selectCount++
		h.lastTitle = title
		h.lastOptions = options
		baseSelect(title, options, current, onSelected)
	}
	baseInput := ctx.ShowInputFunc
	ctx.ShowInputFunc = func(prompt, current string, onSubmit func(string, bool)) {
		h.inputPrompts = append(h.inputPrompts, prompt)
		baseInput(prompt, current, onSubmit)
	}
	h.menu = newConfigMenu(*ctx)
	return h
}

func (h *imageGenDropdownHarness) reload(t *testing.T) *config.Config {
	t.Helper()
	reloaded, err := h.loader.Load()
	if err != nil {
		t.Fatalf("reload project config: %v", err)
	}
	return reloaded
}

func testImageGenCreds() imagegen.Credentials {
	return imagegen.CredentialsFunc(func(string) (imagegen.Credential, bool) {
		return imagegen.Credential{APIKey: "test-credential"}, true
	})
}

func TestImageGenDisabledModelsUsesDropdownNotFreeText(t *testing.T) {
	h := newImageGenDropdownHarness(t, "")
	row, ok := imageGenRowByValue("disabled_models")
	if !ok {
		t.Fatal("disabled_models row missing from imageGenRows")
	}
	if row.prompt != "" {
		t.Errorf("disabled_models prompt = %q, want empty for dropdown row", row.prompt)
	}

	h.menu.handleImageGenSetting("disabled_models")
	assertDropdownOpened(t, h, "disabled_models")

	items := h.currentOptions(t)
	assertProviderAndModelItems(t, items, "openai", "gpt-image-1")
	assertBulkEnableAllItem(t, items)

	// Disable one model and verify persistence + reopened state.
	modelItem := findItemByLabel(t, h.currentOptions(t), "openai/gpt-image-1")
	h.invokeLast(t, modelItem.Value, true)
	assertStringList(t, "in-memory disabled_models", h.cfg.Tools.ImageGeneration.DisabledModels, []string{"openai/gpt-image-1"})
	assertStringList(t, "reloaded disabled_models", h.reload(t).Tools.ImageGeneration.DisabledModels, []string{"openai/gpt-image-1"})
	afterDisable := findItemByLabel(t, h.currentOptions(t), "openai/gpt-image-1")
	if !strings.Contains(afterDisable.Description, "disabled") {
		t.Errorf("reopened model item description = %q, want disabled", afterDisable.Description)
	}

	// Toggle the same model again: pattern removed, dropdown reopens enabled.
	h.invokeLast(t, afterDisable.Value, true)
	if got := h.cfg.Tools.ImageGeneration.DisabledModels; len(got) != 0 {
		t.Errorf("after re-enable disabled_models = %v, want empty", got)
	}
	if got := h.reload(t).Tools.ImageGeneration.DisabledModels; len(got) != 0 {
		t.Errorf("reloaded after re-enable disabled_models = %v, want empty", got)
	}
	afterEnable := findItemByLabel(t, h.currentOptions(t), "openai/gpt-image-1")
	if !strings.Contains(afterEnable.Description, "enabled") {
		t.Errorf("re-enabled model description = %q, want enabled", afterEnable.Description)
	}

	// Cancel returns to settingImageGen without opening ShowInput.
	h.invokeLast(t, "", false)
	if h.lastTitle != "Image generation:" {
		t.Errorf("after cancel title = %q, want Image generation:", h.lastTitle)
	}
	if len(h.inputPrompts) != 0 {
		t.Errorf("ShowInput called during disabled_models flow: %v", h.inputPrompts)
	}
}

func TestImageGenWholeProviderDisablePatternExcludesProviderModels(t *testing.T) {
	h := newImageGenDropdownHarness(t, "")
	creds := testImageGenCreds()
	assertProviderRefsInSet(t, h.cfg, creds, "openai", "openrouter")

	row, _ := imageGenRowByValue("disabled_models")
	h.menu.editImageGenRow(row)
	assertDropdownOpened(t, h, "disabled_models")

	providerItem := findProviderItem(t, h.currentOptions(t), "openai")
	h.invokeLast(t, providerItem.Value, true)

	assertStringList(t, "provider disabled_models", h.cfg.Tools.ImageGeneration.DisabledModels, []string{"openai"})
	assertStringList(t, "provider reloaded disabled_models", h.reload(t).Tools.ImageGeneration.DisabledModels, []string{"openai"})
	disabledProv := findProviderItem(t, h.currentOptions(t), "openai")
	if !strings.Contains(disabledProv.Description, "disabled") {
		t.Errorf("provider item after disable = %q, want disabled", disabledProv.Description)
	}
	assertProviderAbsentPresent(t, h.reload(t), creds, "openai", "openrouter")

	bulk := findBulkItem(t, h.currentOptions(t))
	h.invokeLast(t, bulk.Value, true)
	if got := h.reload(t).Tools.ImageGeneration.DisabledModels; len(got) != 0 {
		t.Errorf("after Enable all disabled_models = %v, want empty", got)
	}
	assertProviderRefsInSet(t, h.reload(t), creds, "openai", "openrouter")
	if len(h.inputPrompts) != 0 {
		t.Errorf("ShowInput called during provider toggle flow: %v", h.inputPrompts)
	}
}

func TestImageGenModelsRowUsesDropdownForSetAndAutoDetect(t *testing.T) {
	h := newImageGenDropdownHarness(t, "")
	row, ok := imageGenRowByValue("models")
	if !ok {
		t.Fatal("models row missing from imageGenRows")
	}
	if row.prompt != "" {
		t.Errorf("models prompt = %q, want empty for dropdown row", row.prompt)
	}

	h.menu.handleImageGenSetting("models")
	assertDropdownOpened(t, h, "models")
	options := h.currentOptions(t)
	findItemByLabel(t, options, "openai/gpt-image-1")
	target := findItemByLabel(t, options, "openrouter/google/gemini-3-pro-image")
	findAutoDetectItem(t, options)

	// Picking a candidate ref writes it via setImageGenModels and returns to the page.
	h.invokeLast(t, target.Value, true)
	wantSet := []string{"openrouter/google/gemini-3-pro-image"}
	assertStringList(t, "models after pick", h.cfg.Tools.ImageGeneration.Models, wantSet)
	assertStringList(t, "reloaded models after pick", h.reload(t).Tools.ImageGeneration.Models, wantSet)
	if h.lastTitle != "Image generation:" {
		t.Errorf("after models pick title = %q, want Image generation:", h.lastTitle)
	}

	// Re-open and pick Auto-detect: models cleared via setter and persisted.
	h.menu.editImageGenRow(row)
	assertDropdownOpened(t, h, "models")
	auto := findAutoDetectItem(t, h.currentOptions(t))
	h.invokeLast(t, auto.Value, true)
	if got := h.reload(t).Tools.ImageGeneration.Models; len(got) != 0 {
		t.Errorf("models after auto-detect = %v, want empty", got)
	}
	if h.lastTitle != "Image generation:" {
		t.Errorf("after auto-detect title = %q, want Image generation:", h.lastTitle)
	}

	// Esc/cancel on models dropdown changes nothing and returns to the page.
	h.menu.editImageGenRow(row)
	assertDropdownOpened(t, h, "models")
	h.invokeLast(t, "", false)
	if h.lastTitle != "Image generation:" || len(h.inputPrompts) != 0 {
		t.Errorf("models cancel: title=%q inputPrompts=%v", h.lastTitle, h.inputPrompts)
	}
}

func TestImageGenStringSettersRemainFunctional(t *testing.T) {
	cfg := &config.Config{}
	modelSetter := imageGenSetters["tools.image_generation.models"]
	disabledSetter := imageGenSetters["tools.image_generation.disabled_models"]
	if modelSetter == nil || disabledSetter == nil {
		t.Fatal("imageGenSetters missing models or disabled_models")
	}
	if err := modelSetter(cfg, "openai/gpt-image-1, openrouter/google/gemini-2.5-flash-image"); err != nil {
		t.Fatalf("models setter: %v", err)
	}
	if _, err := images.ParseModelRefs(cfg.Tools.ImageGeneration.Models); err != nil {
		t.Errorf("models setter produced invalid refs: %v", err)
	}
	assertStringList(t, "setter models", cfg.Tools.ImageGeneration.Models,
		[]string{"openai/gpt-image-1", "openrouter/google/gemini-2.5-flash-image"})

	if err := disabledSetter(cfg, "openai, openrouter/*"); err != nil {
		t.Fatalf("disabled_models setter: %v", err)
	}
	if _, err := images.ParseDisablePatterns(cfg.Tools.ImageGeneration.DisabledModels); err != nil {
		t.Errorf("disabled_models setter produced invalid patterns: %v", err)
	}
	assertStringList(t, "setter disabled_models", cfg.Tools.ImageGeneration.DisabledModels,
		[]string{"openai", "openrouter/*"})
}

func TestImageGenCanonicalDisablePatternEquivalence(t *testing.T) {
	// Existing "openai/*" is equivalent to bare "openai": toggling the provider
	// removes it instead of appending a duplicate, and a model pattern alone
	// does not mark the whole provider disabled.
	h := newImageGenDropdownHarness(t, `    disabled_models:
      - openai/*
      - openrouter/google/gemini-3-pro-image
`)
	row, _ := imageGenRowByValue("disabled_models")
	h.menu.editImageGenRow(row)
	assertDropdownOpened(t, h, "disabled_models")

	openrouterProv := findProviderItem(t, h.currentOptions(t), "openrouter")
	if strings.Contains(openrouterProv.Description, "disabled") {
		t.Errorf("openrouter provider marked disabled by one model pattern: %q", openrouterProv.Description)
	}
	openaiItem := findProviderItem(t, h.currentOptions(t), "openai")
	h.invokeLast(t, openaiItem.Value, true)
	assertStringList(t, "after toggling openai with preexisting openai/*",
		h.reload(t).Tools.ImageGeneration.DisabledModels, []string{"openrouter/google/gemini-3-pro-image"})
}

// --- helpers ---

func (h *imageGenDropdownHarness) invokeLast(t *testing.T, v string, ok bool) {
	t.Helper()
	if h.sr.onSel == nil {
		t.Fatal("no SelectOption callback registered")
	}
	h.sr.onSel(v, ok)
}

func (h *imageGenDropdownHarness) currentOptions(t *testing.T) []tui.SelectorItem {
	t.Helper()
	if len(h.lastOptions) == 0 {
		t.Fatalf("last SelectOption had no items (title=%q)", h.lastTitle)
	}
	return h.lastOptions
}

func assertDropdownOpened(t *testing.T, h *imageGenDropdownHarness, rowName string) {
	t.Helper()
	if len(h.inputPrompts) != 0 {
		t.Errorf("%s called ShowInput (%v), want SelectOption dropdown only", rowName, h.inputPrompts)
	}
	if h.selectCount == 0 || h.lastTitle == "Image generation:" {
		t.Fatalf("%s did not open a dropdown selector (selectCount=%d, lastTitle=%q)", rowName, h.selectCount, h.lastTitle)
	}
}

func assertBulkEnableAllItem(t *testing.T, items []tui.SelectorItem) {
	t.Helper()
	_ = findBulkItem(t, items)
	if items[0].Value != "__enable_all__" {
		t.Errorf("first dropdown item value = %q, want __enable_all__ first", items[0].Value)
	}
}

func findBulkItem(t *testing.T, items []tui.SelectorItem) tui.SelectorItem {
	t.Helper()
	for _, item := range items {
		if item.Value == "__enable_all__" || strings.Contains(item.Label, "Enable all") {
			return item
		}
	}
	t.Fatalf("no Enable all bulk item in %v", itemLabels(items))
	return tui.SelectorItem{}
}

func findAutoDetectItem(t *testing.T, items []tui.SelectorItem) tui.SelectorItem {
	t.Helper()
	for _, item := range items {
		if item.Value == "__auto_detect_models__" || strings.Contains(item.Label, "Auto-detect") {
			return item
		}
	}
	t.Fatalf("no auto-detect item in %v", itemLabels(items))
	return tui.SelectorItem{}
}

func findItemByLabel(t *testing.T, items []tui.SelectorItem, label string) tui.SelectorItem {
	t.Helper()
	for _, item := range items {
		if item.Label == label {
			return item
		}
	}
	t.Fatalf("item with label %q not found in %v", label, itemLabels(items))
	return tui.SelectorItem{}
}

func findProviderItem(t *testing.T, items []tui.SelectorItem, provider string) tui.SelectorItem {
	t.Helper()
	prefix := "Provider " + provider
	for _, item := range items {
		if strings.HasPrefix(item.Label, prefix) && (len(item.Label) == len(prefix) || item.Label[len(prefix)] == ' ') {
			return item
		}
	}
	t.Fatalf("provider item for %q not found in %v", provider, itemLabels(items))
	return tui.SelectorItem{}
}

func assertProviderAndModelItems(t *testing.T, items []tui.SelectorItem, provider, model string) {
	t.Helper()
	prov := findProviderItem(t, items, provider)
	if !strings.Contains(prov.Description, "enabled") && !strings.Contains(prov.Description, "disabled") {
		t.Errorf("provider item description %q lacks enabled/disabled state", prov.Description)
	}
	mod := findItemByLabel(t, items, provider+"/"+model)
	if !strings.Contains(mod.Description, "enabled") && !strings.Contains(mod.Description, "disabled") {
		t.Errorf("model item description %q lacks enabled/disabled state", mod.Description)
	}
}

func assertStringList(t *testing.T, label string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s = %v, want %v", label, got, want)
	}
}

func assertProviderRefsInSet(t *testing.T, cfg *config.Config, creds imagegen.Credentials, providers ...string) {
	t.Helper()
	refs := imagegen.Evaluate(cfg, creds).Set.Refs
	for _, provider := range providers {
		if countProviderRefs(refs, provider) == 0 {
			t.Fatalf("Evaluate set %v has no refs for %s", refs, provider)
		}
	}
}

func assertProviderAbsentPresent(t *testing.T, cfg *config.Config, creds imagegen.Credentials, absent, present string) {
	t.Helper()
	refs := imagegen.Evaluate(cfg, creds).Set.Refs
	if n := countProviderRefs(refs, absent); n != 0 {
		t.Errorf("Evaluate set still has %d refs for disabled provider %s: %v", n, absent, refs)
	}
	if countProviderRefs(refs, present) == 0 {
		t.Errorf("Evaluate set lost refs for enabled provider %s: %v", present, refs)
	}
}

func countProviderRefs(refs []schema.ImageModelRef, provider string) int {
	n := 0
	for _, ref := range refs {
		if ref.Provider == provider {
			n++
		}
	}
	return n
}

func itemLabels(items []tui.SelectorItem) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.Label)
	}
	return out
}
