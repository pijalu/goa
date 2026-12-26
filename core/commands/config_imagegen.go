// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/tools/imagegen"
	"github.com/pijalu/goa/tui"
)

// Setters for tools.image_generation.* — the image generation section of the
// config.
//
// Every knob the tool reads is settable here, because a knob the user can only
// reach by hand-editing YAML is a knob /config claims does not exist: the section
// has a switch, a model set, a destination policy and the per-call limits, and
// all of them are part of the same documented block. Values are validated at the
// same bounds the config validator uses, so /config can never persist a value the
// next load rejects.
var imageGenSetters = map[string]configSetter{
	"tools.image_generation.enabled":                  setImageGenEnabled,
	"tools.image_generation.auto_detect":              setImageGenAutoDetect,
	"tools.image_generation.models":                   setImageGenModels,
	"tools.image_generation.disabled_models":          setImageGenDisabledModels,
	"tools.image_generation.output_dir":               setImageGenOutputDir,
	"tools.image_generation.save_root":                setImageGenSaveRoot,
	"tools.image_generation.overwrite":                setImageGenOverwrite,
	"tools.image_generation.default_aspect":           setImageGenAspect,
	"tools.image_generation.default_resolution":       setImageGenResolution,
	"tools.image_generation.max_outputs":              setImageGenMaxOutputs,
	"tools.image_generation.max_input_images":         setImageGenMaxInputImages,
	"tools.image_generation.max_input_bytes":          setImageGenMaxInputBytes,
	"tools.image_generation.timeout_seconds":          setImageGenTimeout,
	"tools.image_generation.download_timeout_seconds": setImageGenDownloadTimeout,
	"tools.image_generation.jail":                     setImageGenJail,
	"tools.image_generation.image_cost_usd":           setImageGenCost,
}

// imageGenSetters is merged into the package-level configSetters table so
// tools.image_generation.* is settable through the same path as every other key
// (/config set, the key completion and the menu all read that one table). Kept in
// this file so the whole image section — keys, bounds and wording — sits
// together.
func init() {
	for key, setter := range imageGenSetters {
		configSetters[key] = setter
	}
}

// setImageGenEnabled is the master switch. false is written as an explicit
// false, not as "removed": the tri-state pointer exists exactly so a higher
// cascade layer can turn the tool off against a default of on.
func setImageGenEnabled(cfg *config.Config, value string) error {
	v, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("must be true or false (got %q)", value)
	}
	cfg.Tools.ImageGeneration.Enabled = &v
	return nil
}

func setImageGenAutoDetect(cfg *config.Config, value string) error {
	v, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("must be true or false (got %q)", value)
	}
	cfg.Tools.ImageGeneration.AutoDetect = &v
	return nil
}

// setImageGenModels replaces the ordered model set. An empty value clears it,
// which is how the documented "detect from the configured providers" mode is
// expressed; entries are validated with the same parser the tool uses.
func setImageGenModels(cfg *config.Config, value string) error {
	refs, err := splitImageGenList(value)
	if err != nil {
		return err
	}
	cfg.Tools.ImageGeneration.Models = refs
	return nil
}

func setImageGenDisabledModels(cfg *config.Config, value string) error {
	patterns, err := splitImageGenList(value)
	if err != nil {
		return err
	}
	cfg.Tools.ImageGeneration.DisabledModels = patterns
	return nil
}

// splitImageGenList parses a comma/space separated list, returning nil for an
// empty value so "clear the list" and "not stated" stay distinguishable from
// "one empty entry".
func splitImageGenList(value string) ([]string, error) {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || r == '\n' || r == ';'
	})
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		entry := strings.TrimSpace(field)
		if entry == "" {
			continue
		}
		out = append(out, entry)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// setImageGenOutputDir sets the destination directory. The jail rule that judges
// it (absolute path vs project root) is enforced by Config.Validate on the
// candidate copy applyConfigSet builds, so it is not duplicated here: one rule,
// one wording.
func setImageGenOutputDir(cfg *config.Config, value string) error {
	cfg.Tools.ImageGeneration.OutputDir = strings.TrimSpace(value)
	return nil
}

func setImageGenSaveRoot(cfg *config.Config, value string) error {
	return setImageGenEnum(value, []string{"project", "session"},
		func(v string) { cfg.Tools.ImageGeneration.SaveRoot = v })
}

func setImageGenOverwrite(cfg *config.Config, value string) error {
	return setImageGenEnum(value, []string{"ask", "always", "never"},
		func(v string) { cfg.Tools.ImageGeneration.Overwrite = v })
}

func setImageGenAspect(cfg *config.Config, value string) error {
	v := strings.TrimSpace(value)
	if v != "" && !images.ValidAspect(v) {
		return fmt.Errorf("must be one of %s (got %q)", strings.Join(images.Aspects, ", "), value)
	}
	cfg.Tools.ImageGeneration.DefaultAspect = v
	return nil
}

func setImageGenResolution(cfg *config.Config, value string) error {
	v := strings.ToUpper(strings.TrimSpace(value))
	if v != "" && !images.ValidResolution(v) {
		return fmt.Errorf("must be one of %s (got %q)", strings.Join(images.Resolutions, ", "), value)
	}
	cfg.Tools.ImageGeneration.DefaultResolution = v
	return nil
}

// setImageGenEnum applies a closed-set string value, accepting an empty value as
// "back to the built-in default".
func setImageGenEnum(value string, allowed []string, apply func(string)) error {
	v := strings.TrimSpace(value)
	if v == "" {
		apply("")
		return nil
	}
	for _, candidate := range allowed {
		if candidate == v {
			apply(v)
			return nil
		}
	}
	return fmt.Errorf("must be one of %s (got %q)", strings.Join(allowed, ", "), value)
}

func setImageGenMaxOutputs(cfg *config.Config, value string) error {
	return setImageGenIntIn(value, 1, config.ImageGenMaxOutputsCeiling(),
		func(v int) { cfg.Tools.ImageGeneration.MaxOutputs = v })
}

func setImageGenMaxInputImages(cfg *config.Config, value string) error {
	return setImageGenIntIn(value, 0, 64,
		func(v int) { cfg.Tools.ImageGeneration.MaxInputImages = v })
}

func setImageGenMaxInputBytes(cfg *config.Config, value string) error {
	return setImageGenIntIn(value, 0, 1<<32,
		func(v int) { cfg.Tools.ImageGeneration.MaxInputBytes = v })
}

func setImageGenTimeout(cfg *config.Config, value string) error {
	return setImageGenIntIn(value, 5, 3600,
		func(v int) { cfg.Tools.ImageGeneration.TimeoutSeconds = v })
}

func setImageGenDownloadTimeout(cfg *config.Config, value string) error {
	return setImageGenIntIn(value, 0, 3600,
		func(v int) { cfg.Tools.ImageGeneration.DownloadTimeoutSeconds = v })
}

// setImageGenIntIn parses a bounded integer, sharing one wording for the range
// error so the /config menu and /config set report the bound identically.
func setImageGenIntIn(value string, min, max int, apply func(int)) error {
	v, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("must be an integer (got %q)", value)
	}
	if v < min || v > max {
		return fmt.Errorf("must be between %d and %d (got %d)", min, max, v)
	}
	apply(v)
	return nil
}

// setImageGenJail is a tri-state: "inherit" clears the override (the bash jail
// decides), "on"/"off" state it for image paths only. Clearing matters: writing
// false where the user meant "follow bash" would silently widen the jail.
func setImageGenJail(cfg *config.Config, value string) error {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "inherit", "":
		cfg.Tools.ImageGeneration.Jail = nil
		return nil
	case "on", "true", "yes":
		v := true
		cfg.Tools.ImageGeneration.Jail = &v
		return nil
	case "off", "false", "no":
		v := false
		cfg.Tools.ImageGeneration.Jail = &v
		return nil
	default:
		return fmt.Errorf("must be inherit, on or off (got %q)", value)
	}
}

func setImageGenCost(cfg *config.Config, value string) error {
	v, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return fmt.Errorf("must be a number (got %q)", value)
	}
	if v < 0 {
		return fmt.Errorf("must not be negative (got %g)", v)
	}
	cfg.Tools.ImageGeneration.ImageCostUSD = v
	return nil
}

// The /config → Image generation page.
//
// generate_image is a configurable tool, so it already shows up in /config →
// Tools. It also gets its own page because a tool is more than its switch: the
// model set, the destination policy and the per-call limits decide what a call
// does, and a knob reachable only by hand-editing YAML is a knob the menu claims
// does not exist. The page is the whole documented `tools.image_generation`
// block, and its switch goes through the same ApplyToolToggle primitive as every
// other tool row — so switching it on registers the tool and switching it off
// unregisters it, live.

// imageGenToolName is the configurable tool this page configures, taken from the
// tool package so the page, /tools and /docs cannot spell it differently.
const imageGenToolName = imagegen.ToolImageGen

// imageGenRow is one knob on the page: how to render it, and how to edit it.
// Render and edit derive from the SAME table so a row can never be displayed
// without being editable, or editable under a key the page does not show.
type imageGenRow struct {
	// value is the row id the selector reports and the tests address.
	value string
	label string
	// desc renders the value the tool will actually use (defaults resolved, the
	// gate explained), never the raw zero value.
	desc func(ctx core.Context) string
	// key is the tools.image_generation.* path the config setter already knows;
	// empty means the row is not a plain value edit (the enable switch).
	key string
	// prompt is the edit prompt. Empty with a key means "pick from choices".
	prompt string
	// choices makes the edit a picker; empty makes it a free-text input.
	choices []string
	// current is the value the edit starts from.
	current func(cfg *config.Config) string
}

// imageGenRows is the page, in display order.
var imageGenRows = []imageGenRow{
	{value: "enabled", label: "Enabled", desc: imageGenEnabledDesc},
	{
		value: "models", label: "Model set", desc: imageGenModelSetDesc,
		key: imageGenModelsKey,
		current: func(cfg *config.Config) string {
			return strings.Join(cfg.Tools.ImageGeneration.Models, ", ")
		},
	},
	{
		value: "disabled_models", label: "Disabled models", desc: imageGenDisabledModelsDesc,
		key: imageGenDisabledKey,
		current: func(cfg *config.Config) string {
			return strings.Join(cfg.Tools.ImageGeneration.DisabledModels, ", ")
		},
	},
	{
		value: "auto_detect", label: "Auto-detect models", desc: imageGenAutoDetectDesc,
		key: "tools.image_generation.auto_detect", choices: []string{"true", "false"},
		current: func(cfg *config.Config) string {
			return boolToString(cfg.Tools.ImageGeneration.AutoDetectOrDefault())
		},
	},
	{
		value: "output_dir", label: "Output directory", desc: imageGenOutputDirDesc,
		key:    "tools.image_generation.output_dir",
		prompt: "Output directory (relative to the project, or absolute inside the jail; empty = default):",
		current: func(cfg *config.Config) string {
			return cfg.Tools.ImageGeneration.OutputDir
		},
	},
	{
		value: "save_root", label: "Save root", desc: imageGenSaveRootDesc,
		key: "tools.image_generation.save_root", choices: []string{"project", "session"},
		current: func(cfg *config.Config) string {
			return cfg.Tools.ImageGeneration.SaveRoot
		},
	},
	{
		value: "overwrite", label: "Overwrite policy", desc: imageGenOverwriteDesc,
		key: "tools.image_generation.overwrite", choices: []string{"ask", "always", "never"},
		current: func(cfg *config.Config) string {
			return cfg.Tools.ImageGeneration.Overwrite
		},
	},
	{
		value: "aspect", label: "Default aspect ratio", desc: imageGenAspectDesc,
		key: "tools.image_generation.default_aspect", choices: images.Aspects,
		current: func(cfg *config.Config) string {
			return cfg.Tools.ImageGeneration.DefaultAspect
		},
	},
	{
		value: "resolution", label: "Default resolution", desc: imageGenResolutionDesc,
		key: "tools.image_generation.default_resolution", choices: images.Resolutions,
		current: func(cfg *config.Config) string {
			return cfg.Tools.ImageGeneration.DefaultResolution
		},
	},
	{
		value: "max_outputs", label: "Max images per call", desc: imageGenMaxOutputsDesc,
		key:    "tools.image_generation.max_outputs",
		prompt: "Max images per call (1-N; empty = default):",
		current: func(cfg *config.Config) string {
			return strconv.Itoa(cfg.Tools.ImageGeneration.MaxOutputs)
		},
	},
	{
		value: "max_input_images", label: "Max input images per call", desc: imageGenMaxInputImagesDesc,
		key:    "tools.image_generation.max_input_images",
		prompt: "Max input (reference/edit) images per call (empty = default):",
		current: func(cfg *config.Config) string {
			return strconv.Itoa(cfg.Tools.ImageGeneration.MaxInputImages)
		},
	},
	{
		value: "timeout", label: "Provider timeout (seconds)", desc: imageGenTimeoutDesc,
		key:    "tools.image_generation.timeout_seconds",
		prompt: "Provider call timeout in seconds (empty = default):",
		current: func(cfg *config.Config) string {
			return strconv.Itoa(cfg.Tools.ImageGeneration.TimeoutSeconds)
		},
	},
	{
		value: "jail", label: "Path jail", desc: imageGenJailDesc,
		key: "tools.image_generation.jail", choices: []string{"inherit", "on", "off"},
		current: func(cfg *config.Config) string {
			return imageGenJailValue(cfg.Tools.ImageGeneration.Jail)
		},
	},
	{
		value: "cost", label: "Image price (USD)", desc: imageGenCostDesc,
		key:    "tools.image_generation.image_cost_usd",
		prompt: "Price per generated image in USD (0 = unknown):",
		current: func(cfg *config.Config) string {
			return strconv.FormatFloat(cfg.Tools.ImageGeneration.ImageCostUSD, 'g', -1, 64)
		},
	},
}

// imageGenRowByValue finds a row by id.
func imageGenRowByValue(value string) (imageGenRow, bool) {
	for _, row := range imageGenRows {
		if row.value == value {
			return row, true
		}
	}
	return imageGenRow{}, false
}

// imageGenLabel is the /config root row: the switch, and — when it is on but the
// host gate is closed — that the tool still is not offered. A root row that said
// only "on" would send the user to a tool the model cannot see.
func imageGenLabel(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	if !getToolEnabled(ctx.Config, imageGenToolName) {
		return "off"
	}
	if reason := ToolGateReasonText(ctx, imageGenToolName); reason != "" {
		return "on · blocked: " + reason
	}
	return "on · " + imageGenModelSetLabel(ctx.Config)
}

// imageGenEnabledDesc renders the switch row: the flag and, if the flag is on but
// the tool is still not offered, why (ToolGateReasonText is the host's answer).
func imageGenEnabledDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	if !getToolEnabled(ctx.Config, imageGenToolName) {
		return boolLabel(false)
	}
	if reason := ToolGateReasonText(ctx, imageGenToolName); reason != "" {
		return boolLabel(true) + " · blocked: " + reason
	}
	return boolLabel(true)
}

// imageGenModelSetLabel names the model set the config selects: the explicit list
// when one is set, else what discovery would walk. Config-only — credentials and
// the network are the host's, so this stays cheap and stable.
func imageGenModelSetLabel(cfg *config.Config) string {
	refs := cfg.Tools.ImageGeneration.Models
	if len(refs) > 0 {
		return strings.Join(refs, ", ")
	}
	if !cfg.Tools.ImageGeneration.AutoDetectOrDefault() {
		return "none (auto-detect is off)"
	}
	providers := imagegen.ImageCapableProviders(cfg)
	if len(providers) == 0 {
		return "none (no image-capable provider)"
	}
	return "auto · " + strings.Join(providers, ", ")
}

func imageGenModelSetDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	return imageGenModelSetLabel(ctx.Config)
}

func imageGenDisabledModelsDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	patterns := ctx.Config.Tools.ImageGeneration.DisabledModels
	if len(patterns) == 0 {
		return "none"
	}
	return "disabled: " + strings.Join(patterns, ", ")
}

func imageGenAutoDetectDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	return boolLabel(ctx.Config.Tools.ImageGeneration.AutoDetectOrDefault()) + " (fills the set from the configured providers)"
}

func imageGenOutputDirDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	return valueOrDefault(ctx.Config.Tools.ImageGeneration.OutputDir, config.DefaultImageGenOutputDir)
}

func imageGenSaveRootDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	return valueOrDefault(ctx.Config.Tools.ImageGeneration.SaveRoot, config.DefaultImageGenSaveRoot)
}

func imageGenOverwriteDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	return valueOrDefault(ctx.Config.Tools.ImageGeneration.Overwrite, config.DefaultImageGenOverwrite)
}

func imageGenAspectDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	return valueOrDefault(ctx.Config.Tools.ImageGeneration.DefaultAspect, config.DefaultImageGenAspect)
}

func imageGenResolutionDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	return valueOrDefault(ctx.Config.Tools.ImageGeneration.DefaultResolution, config.DefaultImageGenResolution)
}

func imageGenMaxOutputsDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	return countOrDefault(ctx.Config.Tools.ImageGeneration.MaxOutputs, config.DefaultImageGenMaxOutputs)
}

func imageGenMaxInputImagesDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	return countOrDefault(ctx.Config.Tools.ImageGeneration.MaxInputImages, config.DefaultImageGenMaxInputImages)
}

func imageGenTimeoutDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	return countOrDefault(ctx.Config.Tools.ImageGeneration.TimeoutSeconds,
		int(config.DefaultImageGenTimeout/time.Second))
}

// imageGenJailDesc renders the image-path jail: an unset value inherits the live
// bash jail state ("on (inherit: bash jail)" / "off (inherit: bash jail)"), which
// is a third state and must not read as "off".
func imageGenJailDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	switch imageGenJailValue(ctx.Config.Tools.ImageGeneration.Jail) {
	case "inherit":
		live := liveBashJailEnabled(ctx.ToolRegistry, ctx.Config.Tools.Bash.Jail)
		return boolLabel(live) + " (inherit: bash jail)"
	case "on":
		return "on (image paths confined)"
	default:
		return "off (image paths unconfined)"
	}
}

// imageGenJailValue maps the tri-state pointer to its editable spelling.
func imageGenJailValue(jail *bool) string {
	if jail == nil {
		return "inherit"
	}
	if *jail {
		return "on"
	}
	return "off"
}

func imageGenCostDesc(ctx core.Context) string {
	if ctx.Config == nil {
		return "unknown"
	}
	cost := ctx.Config.Tools.ImageGeneration.ImageCostUSD
	if cost <= 0 {
		return "unknown (no price configured)"
	}
	return fmt.Sprintf("$%g per image", cost)
}

// valueOrDefault renders a string knob, naming the built-in default when unset.
func valueOrDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback + " (default)"
	}
	return value
}

// countOrDefault renders an int knob, naming the built-in default when unset.
func countOrDefault(value, fallback int) string {
	if value <= 0 {
		return strconv.Itoa(fallback) + " (default)"
	}
	return strconv.Itoa(value)
}

// openImageGen is the /config → Image generation entry point.
func (m *configMenu) openImageGen() { m.open(m.settingImageGen) }

func (m *configMenu) settingImageGen() {
	m.current = m.settingImageGen
	m.ctx.SelectOption("Image generation:", imageGenItems(m.ctx), "", func(selected string, ok bool) {
		if !ok {
			m.back()
			return
		}
		m.handleImageGenSetting(selected)
	})
}

// imageGenItems renders the page from imageGenRows. An inherited jail row also
// carries the bare "on"/"off" CompactDescription so narrow selectors keep the
// live value instead of truncating the inherit suffix.
func imageGenItems(ctx core.Context) []tui.SelectorItem {
	out := make([]tui.SelectorItem, 0, len(imageGenRows))
	for _, row := range imageGenRows {
		item := tui.SelectorItem{Value: row.value, Label: row.label, Description: row.desc(ctx)}
		if row.value == "jail" && ctx.Config != nil && imageGenJailValue(ctx.Config.Tools.ImageGeneration.Jail) == "inherit" {
			item.CompactDescription = boolLabel(liveBashJailEnabled(ctx.ToolRegistry, ctx.Config.Tools.Bash.Jail))
		}
		out = append(out, item)
	}
	return out
}

func (m *configMenu) handleImageGenSetting(selected string) {
	row, ok := imageGenRowByValue(selected)
	if !ok {
		m.settingImageGen()
		return
	}
	if row.key == "" {
		// The enable switch is not a value edit: it registers/unregisters the
		// tool, so it must go through ApplyToolToggle rather than a config write.
		m.toggleImageGen()
		m.settingImageGen()
		return
	}
	m.editImageGenRow(row)
}

// toggleImageGen flips the tool's ONE switch through the shared primitive, so the
// live registry and the running agent's tool set follow the flag.
func (m *configMenu) toggleImageGen() {
	viewCtx := liveMenuViewContext(m.ctx)
	next := !getToolEnabled(viewCtx.Config, imageGenToolName)
	outcome, err := ApplyToolToggle(viewCtx, imageGenToolName, next)
	m.reportToolToggle(imageGenToolName, next, outcome, err)
	// Enabling can be blocked by the gate: say why instead of leaving the row
	// reading "on" while the model has no tool.
	afterCtx := liveMenuViewContext(m.ctx)
	if next && ToolGateReasonText(afterCtx, imageGenToolName) != "" {
		m.ctx.UpdateSelectorItems(imageGenItems(afterCtx))
	}
}

// editImageGenRow asks for the row's value — a dynamic dropdown for the model
// set and disable lists, a picker when the knob is a closed set, a text input
// otherwise — and applies it through the config setter, which validates and
// persists it to the project layer.
func (m *configMenu) editImageGenRow(row imageGenRow) {
	switch row.value {
	case "disabled_models":
		m.openImageGenDisabledList(row)
		return
	case "models":
		m.openImageGenModelSetList(row)
		return
	}
	current := row.current(m.ctx.Config)
	if len(row.choices) > 0 {
		m.ctx.SelectOption(row.label+":", imageGenChoiceItems(row.choices), current, func(v string, ok bool) {
			if ok && v != "" {
				m.applySet(row.key, v)
			}
			m.settingImageGen()
		})
		return
	}
	m.ctx.ShowInput(row.prompt, current, func(v string, ok bool) {
		if ok {
			m.applySet(row.key, v)
		}
		m.settingImageGen()
	})
}

// imageGenChoiceItems renders a closed-set knob's values.
func imageGenChoiceItems(choices []string) []tui.SelectorItem {
	out := make([]tui.SelectorItem, 0, len(choices))
	for _, choice := range choices {
		out = append(out, tui.SelectorItem{Value: choice, Label: choice})
	}
	return out
}

// Dynamic dropdown editing for the two list-valued image generation knobs
// (models and disabled_models). Selecting a provider/model toggle updates its
// canonical pattern in disabled_models and reopens the dropdown so several
// toggles can be made in one visit; Escape returns to the Image generation page.
const (
	imageGenModelsKey           = "tools.image_generation.models"
	imageGenDisabledKey         = "tools.image_generation.disabled_models"
	imageGenEnableAllValue      = "__enable_all__"
	imageGenAutoDetectModelsVal = "__auto_detect_models__"
	imageGenTogglePrefix        = "toggle:"
	imageGenModelSetPrefix      = "model:"
)

func (m *configMenu) openImageGenDisabledList(row imageGenRow) {
	cfg := m.ctx.Config
	items := imageGenDisabledToggleItems(cfg, imageGenConfigCredentials(cfg), imageGenDisabledPatterns(cfg))
	m.ctx.SelectOption("Enable / disable providers and models", items, "", func(v string, ok bool) {
		m.handleDisabledToggleChoice(row, v, ok)
	})
}

func (m *configMenu) handleDisabledToggleChoice(row imageGenRow, v string, ok bool) {
	if !ok {
		m.settingImageGen()
		return
	}
	if v == imageGenEnableAllValue {
		m.applySet(imageGenDisabledKey, "")
		m.openImageGenDisabledList(row)
		return
	}
	raw, found := strings.CutPrefix(v, imageGenTogglePrefix)
	if !found {
		m.openImageGenDisabledList(row)
		return
	}
	m.toggleImageGenDisabledAndReopen(row, raw)
}

func (m *configMenu) toggleImageGenDisabledAndReopen(row imageGenRow, raw string) {
	canonical, valid := canonicalDisablePatternString(raw)
	if !valid {
		m.flash(fmt.Sprintf("Invalid image disable pattern %q", raw))
		m.openImageGenDisabledList(row)
		return
	}
	next := toggleImageGenDisabledPattern(imageGenDisabledPatterns(m.ctx.Config), canonical)
	m.applySet(imageGenDisabledKey, strings.Join(next, ", "))
	m.openImageGenDisabledList(row)
}

func (m *configMenu) openImageGenModelSetList(row imageGenRow) {
	cfg := m.ctx.Config
	items := imageGenModelSetDropdownItems(cfg, imageGenConfigCredentials(cfg))
	m.ctx.SelectOption("Model set — select provider/model or auto-detect", items, "", func(v string, ok bool) {
		m.handleModelSetChoice(row, v, ok)
	})
}

func (m *configMenu) handleModelSetChoice(row imageGenRow, v string, ok bool) {
	if !ok {
		m.settingImageGen()
		return
	}
	if v == imageGenAutoDetectModelsVal {
		m.applySet(imageGenModelsKey, "")
		m.settingImageGen()
		return
	}
	chosen, found := strings.CutPrefix(v, imageGenModelSetPrefix)
	if !found {
		m.openImageGenModelSetList(row)
		return
	}
	if _, err := images.ParseModelRef(chosen); err != nil {
		m.flash(fmt.Sprintf("Invalid image model reference %q", chosen))
		m.openImageGenModelSetList(row)
		return
	}
	m.applySet(imageGenModelsKey, chosen)
	m.settingImageGen()
}

func imageGenDisabledPatterns(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	return cfg.Tools.ImageGeneration.DisabledModels
}

// canonicalDisablePatternString normalizes a disable pattern to its canonical
// config spelling: bare "provider" for a whole provider ("provider/*" folds to
// the same form), "provider/model" for one model.
func canonicalDisablePatternString(raw string) (string, bool) {
	p, err := images.ParseDisablePattern(raw)
	if err != nil {
		return "", false
	}
	if p.Model == "" {
		return p.Provider, true
	}
	return p.Provider + "/" + p.Model, true
}

// toggleImageGenDisabledPattern toggles canonical membership in the pattern
// list: matching canonical entries are removed, otherwise target is appended.
// Unparseable fragments and duplicates are dropped so the result always
// validates through images.ParseDisablePatterns.
func toggleImageGenDisabledPattern(existing []string, canonical string) []string {
	target, ok := canonicalDisablePatternString(canonical)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(existing)+1)
	found := false
	for _, entry := range existing {
		c, valid := canonicalDisablePatternString(entry)
		if !valid {
			continue
		}
		if c == target {
			found = true
			continue
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if !found {
		out = append(out, target)
	}
	return out
}

func imageGenProviderDisabled(patterns []images.DisablePattern, provider string) bool {
	for _, p := range patterns {
		if p.Model == "" && strings.EqualFold(p.Provider, provider) {
			return true
		}
	}
	return false
}

func imageGenProviderToggleItem(provider string, patterns []images.DisablePattern) tui.SelectorItem {
	state := "enabled"
	if imageGenProviderDisabled(patterns, provider) {
		state = "disabled"
	}
	return tui.SelectorItem{
		Value:       imageGenTogglePrefix + provider,
		Label:       "Provider " + provider + " — all models",
		Description: "whole provider · " + state,
	}
}

func imageGenModelToggleItem(provider, model string, patterns []images.DisablePattern) tui.SelectorItem {
	ref := images.ModelRefSpec{Provider: provider, Model: model}
	state := "enabled"
	if images.AnyMatches(patterns, ref) {
		state = "disabled"
	}
	return tui.SelectorItem{
		Value:       imageGenTogglePrefix + ref.String(),
		Label:       ref.String(),
		Description: "model · " + state,
	}
}

func parseDisablePatternsLenient(raw []string) []images.DisablePattern {
	out := make([]images.DisablePattern, 0, len(raw))
	for _, entry := range raw {
		if p, err := images.ParseDisablePattern(entry); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// imageGenDisabledToggleItems builds the provider & model enable/disable
// dropdown: bulk enable-all first, then per-provider whole-provider toggles and
// per-model toggles sorted deterministically by provider and model id.
func imageGenDisabledToggleItems(cfg *config.Config, creds imagegen.Credentials, patterns []string) []tui.SelectorItem {
	items := []tui.SelectorItem{{
		Value:       imageGenEnableAllValue,
		Label:       "Enable all providers and models",
		Description: "Clear " + imageGenDisabledKey,
	}}
	parsed := parseDisablePatternsLenient(patterns)
	providers := imageGenToggleProviders(cfg)
	models := imageGenCandidateModels(cfg, creds, providers)
	for _, provider := range providers {
		items = append(items, imageGenProviderToggleItem(provider, parsed))
		for _, model := range models[provider] {
			items = append(items, imageGenModelToggleItem(provider, model, parsed))
		}
	}
	return items
}

// imageGenModelSetDropdownItems lists the explicit Auto-detect / clear entry
// first, then candidate provider/model refs that write tools.image_generation.models.
func imageGenModelSetDropdownItems(cfg *config.Config, creds imagegen.Credentials) []tui.SelectorItem {
	items := []tui.SelectorItem{{
		Value:       imageGenAutoDetectModelsVal,
		Label:       "Auto-detect image models (clear model set)",
		Description: "Clear " + imageGenModelsKey + " to use provider auto-detection",
	}}
	providers := imageGenToggleProviders(cfg)
	byProvider := imageGenCandidateModels(cfg, creds, providers)
	for _, provider := range providers {
		for _, model := range byProvider[provider] {
			if item, ok := imageGenModelSetItem(provider + "/" + model); ok {
				items = append(items, item)
			}
		}
	}
	return items
}

func imageGenModelSetItem(ref string) (tui.SelectorItem, bool) {
	if _, err := images.ParseModelRef(ref); err != nil {
		return tui.SelectorItem{}, false
	}
	return tui.SelectorItem{
		Value:       imageGenModelSetPrefix + ref,
		Label:       ref,
		Description: "Set model set to this model (entry 0 default)",
	}, true
}

// imageGenToggleProviders is the sorted union of image-capable providers and
// providers referenced by models or disabled_models (invalid fragments skipped).
func imageGenToggleProviders(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	set := map[string]bool{}
	for _, id := range imagegen.ImageCapableProviders(cfg) {
		if id != "" {
			set[id] = true
		}
	}
	addModelRefProviders(set, cfg.Tools.ImageGeneration.Models)
	for _, p := range parseDisablePatternsLenient(cfg.Tools.ImageGeneration.DisabledModels) {
		if p.Provider != "" {
			set[p.Provider] = true
		}
	}
	return sortedStringSetKeys(set)
}

func addModelRefProviders(set map[string]bool, raw []string) {
	for _, entry := range raw {
		if ref, err := images.ParseModelRef(entry); err == nil && ref.Provider != "" {
			set[ref.Provider] = true
		}
	}
}

func sortedStringSetKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// imageGenCandidateModels returns sorted model ids per listed provider, merged
// from explicit models, cfg.Models, disable patterns naming a model, static
// route defaults, and imagegen.Evaluate's resolved set.
func imageGenCandidateModels(cfg *config.Config, creds imagegen.Credentials, providers []string) map[string][]string {
	sets := make(map[string]map[string]bool, len(providers))
	for _, p := range providers {
		sets[p] = map[string]bool{}
	}
	addExplicitModelCandidates(sets, cfg)
	addDisabledModelCandidates(sets, cfg)
	addConfiguredModelCandidates(sets, cfg)
	addRouteDefaultCandidates(sets, cfg)
	addEvaluatedModelCandidates(sets, cfg, creds)
	out := make(map[string][]string, len(providers))
	for _, p := range providers {
		out[p] = sortedStringSetKeys(sets[p])
	}
	return out
}

func addExplicitModelCandidates(sets map[string]map[string]bool, cfg *config.Config) {
	if cfg == nil {
		return
	}
	for _, entry := range cfg.Tools.ImageGeneration.Models {
		if ref, err := images.ParseModelRef(entry); err == nil {
			if set, ok := sets[ref.Provider]; ok && ref.Model != "" {
				set[ref.Model] = true
			}
		}
	}
}

func addDisabledModelCandidates(sets map[string]map[string]bool, cfg *config.Config) {
	for _, p := range parseDisablePatternsLenient(imageGenDisabledPatterns(cfg)) {
		if set, ok := sets[p.Provider]; ok && p.Model != "" {
			set[p.Model] = true
		}
	}
}

func addConfiguredModelCandidates(sets map[string]map[string]bool, cfg *config.Config) {
	if cfg == nil {
		return
	}
	for _, model := range cfg.Models {
		if set, ok := sets[model.ProviderID]; ok {
			if id := strings.TrimSpace(model.ID); id != "" {
				set[id] = true
			}
		}
	}
}

func addRouteDefaultCandidates(sets map[string]map[string]bool, cfg *config.Config) {
	if cfg == nil {
		return
	}
	for _, pr := range cfg.Providers {
		set, ok := sets[pr.ID]
		if !ok {
			continue
		}
		endpoint := pr.BaseURL
		if endpoint == "" {
			endpoint = pr.Endpoint
		}
		for _, route := range images.DetectRoutes(images.ProviderSignature{Name: pr.ID, API: pr.API, Endpoint: endpoint}) {
			if route.DefaultModel != "" {
				set[route.DefaultModel] = true
			}
		}
	}
}

func addEvaluatedModelCandidates(sets map[string]map[string]bool, cfg *config.Config, creds imagegen.Credentials) {
	if cfg == nil {
		return
	}
	for _, ref := range imagegen.Evaluate(cfg, creds).Set.Refs {
		if set, ok := sets[ref.Provider]; ok && ref.Model != "" {
			set[ref.Model] = true
		}
	}
}

// imageGenConfigCredentials resolves inline config api_keys so imagegen.Evaluate
// (which filters refs without a credential) can populate candidate refs without
// depending on network or auth-store state; static route defaults and cfg.Models
// above already cover providers whose keys come from env or OAuth.
func imageGenConfigCredentials(cfg *config.Config) imagegen.Credentials {
	return imagegen.CredentialsFunc(func(providerID string) (imagegen.Credential, bool) {
		if cfg == nil {
			return imagegen.Credential{}, false
		}
		for _, p := range cfg.Providers {
			if strings.EqualFold(p.ID, providerID) && p.APIKey != "" {
				return imagegen.Credential{APIKey: p.APIKey}, true
			}
		}
		return imagegen.Credential{}, false
	})
}
