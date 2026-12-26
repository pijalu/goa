// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/pijalu/goa/internal"
	"gopkg.in/yaml.v3"
)

// ErrNoProjectDir reports that no project directory is configured, so the
// project config layer cannot be changed. Callers use it (via errors.Is) to
// decide on a home-layer fallback instead of treating the save as failed —
// a missing project is an expected state, not an error to surface
// (bugs.md: model changes must fall back to ~/.goa only when the project
// .goa cannot be changed).
var ErrNoProjectDir = errors.New("no project directory configured")

// Loader is the interface for configuration loading.
type Loader interface {
	// Load returns the merged configuration.
	Load() (*Config, error)
}

// ConfigProvider provides access to the current config.
type ConfigProvider interface {
	Config() *Config
}

// ConfigSaver persists configuration changes back to disk.
type ConfigSaver interface {
	// Save writes the given config to ~/.goa/config.yaml.
	Save(cfg *Config) error

	// SaveProjectConfig persists the mode configuration (active major mode and
	// per-mode autonomy) to .goa/config.yaml in the project directory. The save
	// is field-scoped: existing on-disk settings are preserved, and a newly
	// created file contains only the mode section — never a dump of the merged
	// in-memory config (that would bake embedded defaults and home-layer values
	// into the project layer, where they shadow later home-config edits).
	SaveProjectConfig(cfg *Config) error

	// SaveHomeProvidersAndModels updates providers, models, active_provider, and
	// active_model in ~/.goa/config.yaml without overwriting other home settings.
	SaveHomeProvidersAndModels(cfg *Config) error

	// SaveProjectProvidersAndModels is deprecated: use SaveProjectActiveModel.
	// It persists only active_provider and active_model. Provider definitions and
	// model catalogs are global state and must never be copied into a project.
	SaveProjectProvidersAndModels(cfg *Config) error

	// SaveProjectActiveModel persists ONLY active_provider and active_model into
	// .goa/config.yaml in the project directory, creating the file when missing.
	// This is the per-project "last used model" pin (Bug6): project is the
	// highest-precedence cascade layer, so each project keeps its own last-used
	// pair while home retains the global fallback. Providers/models catalogs are
	// deliberately untouched — the pin references them, it does not duplicate
	// them.
	//
	// Returns ErrNoProjectDir when no project directory is configured (the
	// project layer cannot exist), and a wrapped error when the project file
	// cannot be written. Implementations must never create a relative ".goa"
	// in an arbitrary CWD as a side effect. Callers that need the switch to
	// survive restart regardless of layer fall back to the home layer on any
	// error from this method (see commands.persistModelSwitch).
	SaveProjectActiveModel(cfg *Config) error

	// SaveHomeField updates a single scalar field in ~/.goa/config.yaml without
	// overwriting other settings. The path is a sequence of nested YAML keys.
	SaveHomeField(path []string, value any) error

	// SaveProjectField updates a single scalar field in .goa/config.yaml in the
	// project directory without overwriting other settings. The path is a sequence
	// of nested YAML keys. Missing intermediate maps are created automatically.
	SaveProjectField(path []string, value any) error

	// SaveProjectFieldValue writes an arbitrary value (including maps and slices)
	// at the given path in .goa/config.yaml, preserving other settings.
	SaveProjectFieldValue(path []string, value any) error

	// SaveHomeFieldValue writes an arbitrary value (including maps and slices)
	// at the given path in ~/.goa/config.yaml, preserving other settings.
	SaveHomeFieldValue(path []string, value any) error

	// SaveLocalFieldValue writes an arbitrary value (including maps and slices)
	// at the given path in .goa/config.local.yaml — the project LOCAL layer
	// (gitignored, per-developer). Use for project-scoped, per-developer
	// settings such as teams.active: they must neither leak across projects
	// (home layer) nor dirty the committed project config.
	SaveLocalFieldValue(path []string, value any) error

	// DeleteProjectField removes the key at the given path from .goa/config.yaml.
	DeleteProjectField(path []string) error

	// DeleteHomeField removes the key at the given path from ~/.goa/config.yaml.
	DeleteHomeField(path []string) error

	// Reload re-reads config from all cascade layers and returns the result.
	Reload() (*Config, error)
}

// CascadeLoader implements a multi-source configuration cascade:
// embedded defaults → ~/.goa/config.yaml → .goa/config.yaml → .goa/config.local.yaml
// → env vars (GOA_*) → CLI flags
type CascadeLoader struct {
	homeDir        string
	projectDir     string
	configPath     string // explicit --config path (overrides cascade for file)
	cliOverrides   map[string]string
	diagnosticSink func(Diagnostic)
	// writeMu serializes every config-file read-modify-write cycle (Save*,
	// editConfigFile). All writers mutate the same home/project config.yaml
	// on disk; without exclusion, a concurrent field-scoped write (skill
	// toggle) and a snapshot write (model switch, /goal:settings) interleave
	// and silently lose entries (skills re-enable spontaneously).
	writeMu sync.Mutex
}

func NewCascadeLoader(projectDir, explicitConfigPath string, cliFlags map[string]string) *CascadeLoader {
	homeDir, _ := internal.GoaHome()
	return &CascadeLoader{
		homeDir:      homeDir,
		projectDir:   projectDir,
		configPath:   explicitConfigPath,
		cliOverrides: cliFlags,
	}
}

// SetDiagnosticSink routes loader diagnostics to the supplied sink; nil preserves stderr output.
func (cl *CascadeLoader) SetDiagnosticSink(sink func(Diagnostic)) { cl.diagnosticSink = sink }

// LayerProblem describes a config layer that could not be loaded and was
// skipped: the cascade continues with the remaining layers and the embedded
// defaults supply everything the layer would have set.
type LayerProblem struct {
	Source string
	Err    error
}

func (p LayerProblem) Error() string {
	return fmt.Sprintf("%s: %v", p.Source, p.Err)
}

// LoadReport describes every self-healing step applied while loading the
// cascade, so the UI can tell the user exactly what happened to their
// configuration (bugs.md 2026-09-26: goa always aims to start, self-healing
// with user guidance).
type LoadReport struct {
	// Healed lists every value corrected in memory during the load (bare stall
	// values, contradictory stall pairs), one record per corrected key: the
	// offending value, why it was wrong and what goa used instead. The files on
	// disk are untouched until the user accepts the repair
	// (CascadeLoader.RepairLayerFile), so an unaccepted heal is reported again on
	// the next start.
	Healed []Heal
	// Dropped lists layers that could not be loaded at all and were skipped.
	Dropped []LayerProblem
	// FallbackErr is the merged-config validation failure that forced the defaults fallback.
	FallbackErr error
	// UsedDefaults is true when the merged config was invalid and goa started
	// on the default configuration instead.
	UsedDefaults bool

	Diagnostics []Diagnostic
}

// Empty reports whether loading needed no self-healing at all.
func (r *LoadReport) Empty() bool {
	return len(r.Healed) == 0 && len(r.Dropped) == 0 && r.FallbackErr == nil && !r.UsedDefaults
}

// HealedSources lists the distinct config files carrying at least one healed
// value, in report order — the files a user acceptance must rewrite to make the
// heal converge.
func (r *LoadReport) HealedSources() []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range r.Healed {
		if h.Source == "" || seen[h.Source] {
			continue
		}
		seen[h.Source] = true
		out = append(out, h.Source)
	}
	return out
}

// FallbackProblemSummary condenses a report's fallback/drop problems into one
// log-worthy line (the watcher, the bootstrap warning and the TUI banner use
// it).
func FallbackProblemSummary(rep *LoadReport) string {
	if rep == nil {
		return "cascade load returned no report"
	}
	if rep.UsedDefaults && rep.FallbackErr != nil {
		return "falling back to defaults: " + rep.FallbackErr.Error()
	}
	if rep.UsedDefaults {
		return "falling back to defaults"
	}
	if len(rep.Dropped) > 0 {
		parts := make([]string, 0, len(rep.Dropped))
		for _, p := range rep.Dropped {
			parts = append(parts, p.Error())
		}
		return "ignored: " + strings.Join(parts, "; ")
	}
	if rep.FallbackErr != nil {
		return rep.FallbackErr.Error()
	}
	return "cascade load reported a fallback or dropped-layer problem"
}

// Load implements the full configuration cascade.
func (cl *CascadeLoader) Load() (*Config, error) {
	cfg, _, err := cl.LoadWithReport()
	return cfg, err
}

// LoadWithReport loads the cascade and reports every self-healing step. A
// layer that cannot be loaded is DROPPED (its keys fall back to the
// remaining layers and the defaults) and the load proceeds; when even the
// merged result fails validation, goa falls back to the default
// configuration instead of refusing to start. The returned error is non-nil
// only when goa cannot start at all (e.g. the embedded defaults themselves
// are broken).
func (cl *CascadeLoader) LoadWithReport() (*Config, *LoadReport, error) {
	rep := &LoadReport{}
	cfg, err := cl.loadCascade(true, rep)
	if err == nil {
		return cfg, rep, nil
	}
	// The merged config is invalid even after the layer heals: start on the
	// defaults (flags/env still apply) and let the UI offer a repair.
	rep.FallbackErr = err
	rep.UsedDefaults = true
	cfg, err = cl.loadCascade(false, rep)
	if err != nil {
		return nil, rep, err
	}
	return cfg, rep, nil
}

func (cl *CascadeLoader) loadCascade(useLayers bool, rep *LoadReport) (*Config, error) {
	cfg, err := cl.loadDefaults()
	if err != nil {
		return nil, err
	}

	if useLayers {
		cl.mergeHomeLayer(cfg, rep)
		cl.mergeProjectLayers(cfg, rep)
	}

	// Fetch remote provider registries before env interpolation so that
	// registry-provided values can still use env references.
	if err := cl.loadRegistries(cfg); err != nil {
		return nil, fmt.Errorf("registry: %w", err)
	}

	if err := cl.normalizeWithReport(cfg, rep); err != nil {
		return nil, err
	}

	if err := cfg.Validate(); err != nil {
		if useLayers && cl.recoverInvalidTeamsOnly(cfg, rep) {
			if verr := cfg.Validate(); verr == nil {
				return cfg, nil
			}
		}
		return nil, err
	}
	return cfg, nil
}

// normalize applies every in-memory transformation the cascade performs on a
// merged config: env interpolation, env/CLI overrides, legacy migrations and
// the dangling-reference sanitizers. The saver's default baseline runs the SAME
// pipeline (see defaultSaveDocument), so derived values — mode.defaults.coder
// from a legacy execution.mode, for instance — are recognised as defaults and
// never persisted as if the user had chosen them.
func (cl *CascadeLoader) normalize(cfg *Config) error {
	return cl.normalizeWithReport(cfg, nil)
}

func (cl *CascadeLoader) normalizeWithReport(cfg *Config, rep *LoadReport) error {
	if err := cl.interpolateEnv(cfg); err != nil {
		return fmt.Errorf("env interpolation: %w", err)
	}
	cl.applyEnvOverrides(cfg)
	cl.applyCLIOverrides(cfg)

	// Canonicalize server.ui after all layers/env/flags applied; empty falls
	// back to the blocks default, unknown non-empty values fail cfg.Validate().
	cfg.Server.UI = normalizeServerUI(cfg.Server.UI)
	if cfg.Server.UI == "" {
		cfg.Server.UI = "blocks"
	}

	// Migrate deprecated active_profile to mode.default.major. This runs after
	// CLI/env overrides so that legacy configs are upgraded without losing the
	// user's explicit --profile flag.
	if cfg.ActiveProfile != "" {
		if cfg.Mode.Default.Major == "" || cfg.Mode.Default.Major == internal.MajorCoder {
			cfg.Mode.Default.Major = internal.MajorMode(cfg.ActiveProfile)
		}
		cfg.ActiveProfile = ""
	}

	// Migrate old execution.mode to mode.defaults (M13)
	migrateLegacyMode(cfg)

	// Convert deprecated ProviderConfig.DefaultModel into explicit ModelConfig entries.
	cfg.migrateProviderDefaultModels()

	// Drop selector sentinel values ("__add__" etc.) persisted by older versions.
	cfg.sanitizeSelectorSentinels()

	// Drop a dangling teams.active (team definition removed after the
	// selection was persisted — e.g. deleted in another layer or by hand).
	// Starting with no active team is identical to /team:off, so heal
	// instead of failing validation and refusing to start.
	report := func(message string) { cl.ReportDiagnostic(rep, DiagnosticWarning, message) }
	cfg.sanitizeDanglingActiveTeam(report)

	// Drop stale context_compression.per_model overrides (model deleted after
	// the override was persisted). A dangling override is inert at runtime,
	// so heal instead of failing validation and refusing to start.
	cfg.sanitizeDanglingCompressionModels(report)

	// Clear dangling model references in team member definitions and
	// orchestrator roles/pool (model deleted after the reference was
	// persisted). An empty model falls back to the active model at activation
	// time, so heal instead of failing validation and refusing to start.
	cfg.sanitizeDanglingModelRefs(report)

	// Heal narrow cross-field team review/gate/quorum/delegation/turn_budget
	// inconsistencies in memory (never touching member models or providers)
	// and record them in LoadReport so user layers are never discarded.
	cl.healTeamReviewFieldsWithReport(cfg, rep)

	return nil
}

func (cl *CascadeLoader) loadDefaults() (*Config, error) {
	cfg := &Config{}
	defaults, err := DefaultConfigYAML()
	if err != nil {
		return nil, &internal.ConfigError{Key: "embedded", Err: err}
	}
	if err := yaml.Unmarshal([]byte(defaults), cfg); err != nil {
		return nil, &internal.ConfigError{Key: "embedded", Err: fmt.Errorf("unmarshal embedded defaults: %w", err)}
	}
	// The embedded layer OWNS whatever skills.enabled list it ships (e.g. the
	// default-on telegram skill): mark it as default-provided so lower layers
	// can replace it with an explicit pin and the registry can apply it
	// embedded-scoped instead of as a global allowlist.
	cfg.Skills.EnabledFromDefaults = len(cfg.Skills.Enabled) > 0
	homeConfigPath := filepath.Join(cl.homeDir, ".goa", "config.yaml")
	_, err = os.Stat(homeConfigPath)
	cfg.FirstRun = os.IsNotExist(err)
	cfg.ConfigDir = filepath.Join(cl.homeDir, ".goa")
	return cfg, nil
}

// mergeHomeLayer merges ~/.goa/config.yaml into the cascade. A layer that
// cannot be loaded (unreadable, unparseable, or structurally broken) is
// DROPPED with a visible warning and recorded in the report — its keys fall
// back to the defaults and the UI offers a repair (bugs.md 2026-09-26: goa
// must start, self-healing with user guidance).
func (cl *CascadeLoader) mergeHomeLayer(cfg *Config, rep *LoadReport) {
	homeConfigPath := filepath.Join(cl.homeDir, ".goa", "config.yaml")
	if _, err := os.Stat(homeConfigPath); os.IsNotExist(err) {
		return // no home config
	}
	rep.Healed = append(rep.Healed, cl.mergeFile(cfg, homeConfigPath, rep)...)
}

// mergeProjectLayers merges the project and local cascade layers
// (.goa/config.yaml, .goa/config.local.yaml), or the explicit --config file.
// Broken layers are dropped and reported like the home layer.
func (cl *CascadeLoader) mergeProjectLayers(cfg *Config, rep *LoadReport) {
	if cl.configPath != "" {
		rep.Healed = append(rep.Healed, cl.mergeFile(cfg, cl.configPath, rep)...)
		return
	}

	projectPath := filepath.Join(cl.projectDir, ".goa", "config.yaml")
	rep.Healed = append(rep.Healed, cl.mergeProjectFile(cfg, projectPath, rep)...)

	localPath := filepath.Join(cl.projectDir, ".goa", "config.local.yaml")
	rep.Healed = append(rep.Healed, cl.mergeProjectFile(cfg, localPath, rep)...)
}

// dropLayer records an unloadable layer: warn on stderr and remember it for
// the startup report.
func (cl *CascadeLoader) dropLayer(rep *LoadReport, path string, err error) {
	wrapped := &internal.ConfigError{Key: path, Err: err}
	rep.Dropped = append(rep.Dropped, LayerProblem{Source: path, Err: wrapped})
	message := fmt.Sprintf("ignoring invalid config %s: %v — defaults apply for its settings", path, err)
	cl.ReportDiagnostic(rep, DiagnosticWarning, message)
}

func (cl *CascadeLoader) mergeProjectFile(cfg *Config, path string, rep *LoadReport) []Heal {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // file is optional
		}
		cl.dropLayer(rep, path, err)
		return nil
	}
	layer := &Config{}
	if err := yaml.Unmarshal(data, layer); err != nil {
		cl.dropLayer(rep, path, fmt.Errorf("unmarshal: %w", err))
		return nil
	}
	report := func(message string) { cl.ReportDiagnostic(rep, DiagnosticWarning, message) }
	heals := sanitizeBareStallDurations(&layer.Execution, path, report)
	heals = append(heals, sanitizeActivityPairLayer(&layer.Execution, path, report)...)
	cfg.DeepMerge(layer)
	return heals
}

// Config returns the current config (used by ConfigProvider interface).
// For CascadeLoader, this calls Load() each time to get fresh state.
// In production, this is replaced by a cached reference.
func (cl *CascadeLoader) Config() *Config {
	cfg, err := cl.Load()
	if err != nil {
		// Return an empty config on error rather than nil
		return &Config{}
	}
	return cfg
}

// mergeFile reads a YAML file and deep-merges it into the config. Unloadable
// files are dropped (recorded in rep) instead of failing the whole cascade.
func (cl *CascadeLoader) mergeFile(cfg *Config, path string, rep *LoadReport) []Heal {
	data, err := os.ReadFile(path)
	if err != nil {
		cl.dropLayer(rep, path, err)
		return nil
	}
	layer := &Config{}
	if err := yaml.Unmarshal(data, layer); err != nil {
		cl.dropLayer(rep, path, fmt.Errorf("unmarshal: %w", err))
		return nil
	}
	report := func(message string) { cl.ReportDiagnostic(rep, DiagnosticWarning, message) }
	heals := sanitizeBareStallDurations(&layer.Execution, path, report)
	heals = append(heals, sanitizeActivityPairLayer(&layer.Execution, path, report)...)
	cfg.DeepMerge(layer)
	return heals
}

// Save writes the given config to ~/.goa/config.yaml.
// Reload re-reads config from all cascade layers and returns the result.
func (cl *CascadeLoader) Reload() (*Config, error) {
	return cl.Load()
}

func (cl *CascadeLoader) Save(cfg *Config) error {
	cl.writeMu.Lock()
	defer cl.writeMu.Unlock()
	configDir := filepath.Join(cl.homeDir, ".goa")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}

	// Create a copy without ephemeral fields
	saveCfg := cfg.DeepCopy()
	saveCfg.FirstRun = false
	saveCfg.ConfigDir = ""
	saveCfg.Models = persistableModels(saveCfg.Models)
	// Preserve on-disk skill lists: a stale in-memory snapshot must not
	// resurrect a skill the user disabled (skills re-enable bug) nor copy a
	// project layer's sticky state into the home file.
	if en, dis, st, stOff, ok := skillListsOnDisk(cl.HomeConfigPath()); ok {
		saveCfg.Skills.Enabled = en
		saveCfg.Skills.Disabled = dis
		saveCfg.Skills.Sticky = st
		saveCfg.Skills.StickyOff = stOff
	}
	// Heal bare stall values in memory exactly like the loader would at
	// startup: Save() must land a loadable file or fail — never persist the
	// poison (bugs.md 2026-09-26).
	sanitizeBareStallDurations(&saveCfg.Execution, cl.HomeConfigPath())

	// Only real user choices are persisted: values equal to the shipped
	// defaults are pruned so a later default change still reaches this install
	// (bugs.md: mcp tool pinned off by an old snapshot). See
	// loader_save_prune.go.
	data, err := cl.marshalConfigDelta(saveCfg)
	if err != nil {
		return err
	}

	prev, hadPrev := existingConfigBytes(cl.HomeConfigPath())
	if err := os.WriteFile(cl.HomeConfigPath(), data, 0644); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	if err := validateConfigBytes(data, "home"); err != nil {
		rollbackConfigFile(cl.HomeConfigPath(), prev, hadPrev)
		return fmt.Errorf("%w; the previous home config was restored", err)
	}

	return nil
}

// SaveProjectActiveModel persists ONLY active_provider and active_model into
// the project's .goa/config.yaml (created when missing). See the interface
// doc: this is the per-project last-used-model pin. Returns ErrNoProjectDir
// when no project directory is configured — a relative ".goa" in an arbitrary
// CWD must never be created as a side effect, and callers use the sentinel to
// fall back to the home layer (bugs.md: home only when project unchangeable).
//
// An empty active value CLEARS the pin instead of being skipped: a pin whose
// model was removed from the configuration must not be resurrected by the
// next load (project is the highest-precedence layer, so a stale pin always
// wins over home). Deleting the key drops the project back to the home pin
// or the usage-based boot default.
func (cl *CascadeLoader) SaveProjectActiveModel(cfg *Config) error {
	if cl.projectDir == "" {
		return ErrNoProjectDir
	}
	if err := cl.pinProjectField("active_provider", cfg.ActiveProvider); err != nil {
		return err
	}
	return cl.pinProjectField("active_model", cfg.ActiveModel)
}

// pinProjectField writes value into the project config under key, or removes
// the key when value is empty (deleteYamlNode no-ops when the key is absent,
// so clearing is idempotent).
func (cl *CascadeLoader) pinProjectField(key, value string) error {
	if value != "" {
		return cl.SaveProjectField([]string{key}, value)
	}
	return cl.DeleteProjectField([]string{key})
}

// SaveHomeProvidersAndModels updates providers, models, active_provider, and
// active_model in ~/.goa/config.yaml without overwriting other home settings.
// It reads the existing home file (if any), applies the provider/model fields
// from cfg, and writes the merged result back.
func (cl *CascadeLoader) SaveHomeProvidersAndModels(cfg *Config) error {
	cl.writeMu.Lock()
	defer cl.writeMu.Unlock()
	configDir := filepath.Join(cl.homeDir, ".goa")
	if err := os.MkdirAll(configDir, 0755); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	pathYaml := filepath.Join(configDir, "config.yaml")

	homeCfg := &Config{}
	data, err := os.ReadFile(pathYaml)
	if err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("read home config: %w", err)
		}
	} else {
		if err := yaml.Unmarshal(data, homeCfg); err != nil {
			return fmt.Errorf("unmarshal home config: %w", err)
		}
	}

	homeCfg.ActiveProvider = cfg.ActiveProvider
	homeCfg.ActiveModel = cfg.ActiveModel
	homeCfg.Providers = cfg.Providers
	homeCfg.Models = persistableModels(cfg.Models)

	saveCfg := homeCfg.DeepCopy()
	saveCfg.FirstRun = false
	saveCfg.ConfigDir = ""
	// Heal bare stall values in memory exactly like the loader would at
	// startup, so the write lands loadable instead of being refused (or
	// persisting the poison) when the file carried a hand-edited "60".
	sanitizeBareStallDurations(&saveCfg.Execution, pathYaml)

	out, err := yaml.Marshal(saveCfg)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	prev, hadPrev := existingConfigBytes(pathYaml)
	if err := os.WriteFile(pathYaml, out, 0644); err != nil {
		return fmt.Errorf("write home config: %w", err)
	}
	// Same backstop as field writes: a provider catalog carrying an
	// unparseable duration must not poison the home file (bugs.md 2026-09-26).
	if err := validateConfigBytes(out, "home"); err != nil {
		rollbackConfigFile(pathYaml, prev, hadPrev)
		return fmt.Errorf("%w; the previous home config was restored", err)
	}
	return nil
}

// SaveProjectProvidersAndModels is retained for compatibility with older
// callers. Provider definitions and model catalogs belong to the home layer;
// only the intentional project selection may be pinned here. Field-scoped
// writes preserve every explicit project override already present on disk.
//
// Deprecated: use SaveProjectActiveModel.
func (cl *CascadeLoader) SaveProjectProvidersAndModels(cfg *Config) error {
	return cl.SaveProjectActiveModel(cfg)
}
