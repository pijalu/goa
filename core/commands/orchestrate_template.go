// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"fmt"
	"sort"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal"
)

// Template source labels recorded on resolved orchestration configurations.
const (
	OrchestrateSourceLegacy   = orchestrator.SourceLegacy
	OrchestrateSourceTemplate = orchestrator.SourceTemplate
)

// OrchestrateSnapshotSchemaVersion is the initial resolved-config snapshot
// schema version persisted for new runs.
const OrchestrateSnapshotSchemaVersion = orchestrator.RunSnapshotSchemaVersion

// ResolvedOrchestrateConfig is the pure output of resolving a new run's
// orchestrator configuration. Config is a deep copy that never aliases the
// live template catalog or legacy role maps and omits Templates and
// DefaultTemplate to avoid recursive snapshot growth.
type ResolvedOrchestrateConfig struct {
	Config         config.OrchestratorConfig
	Source         string // "template" or "legacy"
	Template       string // selected template ID ("" for legacy)
	SchemaVersion  int    // snapshot schema version (currently 1)
	Digest         string // hex SHA-256 of canonical resolved execution config JSON
	DefaultedRoles bool   // true when legacy active-model role synthesis was applied
}

// orchestrateTemplateSelection is the pure outcome of new-run template choice.
type orchestrateTemplateSelection struct {
	templateID  string
	useTemplate bool
	needsPicker bool
}

// ResolveOrchestrateConfig applies deterministic new-run selection rules and
// resolves the effective orchestrator configuration without mutating cfg, the
// active session model/provider, or any global state. When interactive is true
// and no explicit template is given, needsPicker is true (even for an empty
// catalog, so the picker can offer Legacy and + New template) and no resolution
// is performed yet.
func ResolveOrchestrateConfig(cfg *config.Config, in OrchestrateInput, interactive bool) (res ResolvedOrchestrateConfig, needsPicker bool, err error) {
	if cfg == nil {
		return ResolvedOrchestrateConfig{}, false, fmt.Errorf("orchestrator configuration is not available")
	}
	sel, err := selectNewRunTemplateSelection(cfg.Orchestrator, in.Template, interactive)
	if err != nil {
		return ResolvedOrchestrateConfig{}, false, err
	}
	if sel.needsPicker {
		return ResolvedOrchestrateConfig{}, true, nil
	}
	res, err = resolveSelectedNewRun(cfg, in.Topology, sel)
	return res, false, err
}

func resolveSelectedNewRun(cfg *config.Config, topologyOverride string, sel orchestrateTemplateSelection) (ResolvedOrchestrateConfig, error) {
	if sel.useTemplate {
		return resolveTemplateOrchestrateConfig(cfg, sel.templateID, topologyOverride)
	}
	return resolveLegacyOrchestrateConfig(cfg, topologyOverride)
}

// selectNewRunTemplateSelection implements the spec selection matrix without
// UI or side effects. It never picks an arbitrary or alphabetical map entry.
func selectNewRunTemplateSelection(oCfg config.OrchestratorConfig, explicitID string, interactive bool) (orchestrateTemplateSelection, error) {
	effective := config.EffectiveOrchestratorTemplates(oCfg)
	if explicitID != "" {
		if _, ok := effective[explicitID]; !ok {
			return orchestrateTemplateSelection{}, unknownOrchestrateTemplateError(explicitID, effective)
		}
		return orchestrateTemplateSelection{templateID: explicitID, useTemplate: true}, nil
	}
	if oCfg.DefaultTemplate != "" {
		if _, ok := effective[oCfg.DefaultTemplate]; !ok {
			return orchestrateTemplateSelection{}, fmt.Errorf("invalid orchestrator.default_template %q: template not found in orchestrator.templates", oCfg.DefaultTemplate)
		}
	}
	if interactive {
		return orchestrateTemplateSelection{needsPicker: true}, nil
	}
	return selectNonInteractiveTemplate(oCfg)
}

func selectNonInteractiveTemplate(oCfg config.OrchestratorConfig) (orchestrateTemplateSelection, error) {
	if oCfg.DefaultTemplate != "" {
		return orchestrateTemplateSelection{templateID: oCfg.DefaultTemplate, useTemplate: true}, nil
	}
	if len(oCfg.Templates) == 0 {
		return orchestrateTemplateSelection{}, nil // legacy no-template behavior
	}
	ids := sortedOrchestratorTemplateIDs(oCfg.Templates)
	return orchestrateTemplateSelection{}, fmt.Errorf(
		"orchestrator templates are configured (%s) but no default_template is set; select one explicitly with :template:<id> or template:<id>",
		strings.Join(ids, ", "))
}

func sortedOrchestratorTemplateIDs(templates map[string]config.OrchestratorTemplate) []string {
	ids := make([]string, 0, len(templates))
	for id := range templates {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func unknownOrchestrateTemplateError(id string, templates map[string]config.OrchestratorTemplate) error {
	ids := sortedOrchestratorTemplateIDs(templates)
	if len(ids) == 0 {
		return fmt.Errorf("unknown template %q (no templates configured in orchestrator.templates)", id)
	}
	return fmt.Errorf("unknown template %q (available: %s)", id, strings.Join(ids, ", "))
}

// resolveTemplateTopology applies topology precedence:
// explicit run override → template topology → legacy default → hub.
func resolveTemplateTopology(candidates ...string) (string, error) {
	chosen := ""
	for _, c := range candidates {
		if strings.TrimSpace(c) != "" {
			chosen = strings.TrimSpace(c)
			break
		}
	}
	if chosen == "" {
		chosen = config.OrchestratorTopologyHub
	}
	switch strings.ToLower(chosen) {
	case config.OrchestratorTopologyHub, config.OrchestratorTopologyFanout, config.OrchestratorTopologyPipeline:
		return strings.ToLower(chosen), nil
	}
	return "", fmt.Errorf("unknown topology %q (use hub, fanout, or pipeline)", chosen)
}

func resolveTemplateOrchestrateConfig(cfg *config.Config, templateID, topologyOverride string) (ResolvedOrchestrateConfig, error) {
	if cfg == nil {
		return ResolvedOrchestrateConfig{}, fmt.Errorf("orchestrator configuration is not available")
	}
	tmpl, ok := config.EffectiveOrchestratorTemplates(cfg.Orchestrator)[templateID]
	if !ok {
		return ResolvedOrchestrateConfig{}, unknownOrchestrateTemplateError(templateID, config.EffectiveOrchestratorTemplates(cfg.Orchestrator))
	}
	tmpl = tmpl.Clone()
	topology, err := resolveTemplateTopology(topologyOverride, tmpl.Topology, cfg.Orchestrator.Defaults.Topology)
	if err != nil {
		return ResolvedOrchestrateConfig{}, err
	}
	if err := validateOrchestrateTemplateForRun(cfg, templateID, tmpl, topology); err != nil {
		return ResolvedOrchestrateConfig{}, err
	}
	if err := resolveTemplateMainModelRoles(cfg, tmpl.Roles); err != nil {
		return ResolvedOrchestrateConfig{}, fmt.Errorf("template %q: %w", templateID, err)
	}

	oCfg := cfg.Orchestrator.Clone()
	oCfg.Templates = nil
	oCfg.DefaultTemplate = ""
	oCfg.Roles = config.NormalizeOrchestratorRoles(tmpl.Roles) // canonical lowercase role keys
	oCfg.Defaults.Topology = topology
	oCfg.Defaults.EntryRole = config.CanonicalOrchestratorRoleName(tmpl.EntryRole)
	if oCfg.Defaults.EntryRole == "" {
		oCfg.Defaults.EntryRole = config.CanonicalOrchestratorRoleName(cfg.Orchestrator.Defaults.EntryRole)
	}

	res := ResolvedOrchestrateConfig{
		Config:        oCfg,
		Source:        OrchestrateSourceTemplate,
		Template:      templateID,
		SchemaVersion: OrchestrateSnapshotSchemaVersion,
	}
	res.Digest = orchestrateConfigDigest(oCfg)
	return res, nil
}

// resolveTemplateMainModelRoles binds every `model: main` role on the cloned
// template to the active session model and provider after validation runs
// (validators accept the ModelMain sentinel so explicit provider overrides on
// main are preserved without catalog-provider match rejection), without
// mutating the stored template or active session config.
func resolveTemplateMainModelRoles(cfg *config.Config, roles map[string]config.OrchestratorRole) error {
	hasMain := false
	for _, role := range roles {
		if role.Model == config.ModelMain {
			hasMain = true
			break
		}
	}
	if !hasMain {
		return nil
	}
	activeModel := strings.TrimSpace(cfg.ActiveModel)
	if activeModel == "" {
		return fmt.Errorf("roles use model %q but the active session model is empty", config.ModelMain)
	}
	provider := cfg.ActiveProvider
	if m := cfg.GetModelByID(activeModel); m != nil && m.ProviderID != "" {
		provider = m.ProviderID
	}
	for name, role := range roles {
		if role.Model != config.ModelMain {
			continue
		}
		role.Model = activeModel
		if role.Provider == "" {
			role.Provider = provider
		}
		roles[name] = role
	}
	return nil
}

func resolveLegacyOrchestrateConfig(cfg *config.Config, topologyOverride string) (ResolvedOrchestrateConfig, error) {
	if cfg == nil {
		return ResolvedOrchestrateConfig{}, fmt.Errorf("orchestrator configuration is not available")
	}
	synth, defaulted := effectiveOrchestratorConfig(cfg)
	oCfg := synth.Clone() // deep copy so legacy maps/slices never alias cfg
	oCfg.Templates = nil
	oCfg.DefaultTemplate = ""

	oCfg.Roles = config.NormalizeOrchestratorRoles(oCfg.Roles)
	topology, err := resolveTemplateTopology(topologyOverride, cfg.Orchestrator.Defaults.Topology)
	if err != nil {
		return ResolvedOrchestrateConfig{}, err
	}
	oCfg.Defaults.Topology = topology
	if len(oCfg.Roles) == 0 {
		return ResolvedOrchestrateConfig{}, fmt.Errorf("no orchestrator.roles configured — define roles in config first")
	}

	res := ResolvedOrchestrateConfig{
		Config:         oCfg,
		Source:         OrchestrateSourceLegacy,
		Template:       "",
		SchemaVersion:  OrchestrateSnapshotSchemaVersion,
		DefaultedRoles: defaulted,
	}
	res.Digest = orchestrateConfigDigest(oCfg)
	return res, nil
}

// validateOrchestrateTemplateForRun checks a selected template's bindings using
// strict config validation when a provider catalog is present, and structural
// validation (never falling back to the active model) otherwise.
func validateOrchestrateTemplateForRun(cfg *config.Config, id string, tmpl config.OrchestratorTemplate, topology string) error {
	tmpl.Topology = topology // evaluate topology-specific rules on effective topology
	if len(cfg.Providers) > 0 {
		return cfg.ValidateOrchestratorTemplate(id, tmpl)
	}
	return validateOrchestrateTemplateStructure(cfg, id, tmpl)
}

func validateOrchestrateTemplateStructure(cfg *config.Config, id string, tmpl config.OrchestratorTemplate) error {
	prefix := "orchestrator.templates." + id
	if len(tmpl.Roles) == 0 {
		return fmt.Errorf("%s.roles: must contain at least one role", prefix)
	}
	if tmpl.EntryRole != "" && !hasTemplateRoleNamed(tmpl.Roles, tmpl.EntryRole) {
		return fmt.Errorf("%s.entry_role: role %q not found in template roles", prefix, tmpl.EntryRole)
	}
	if (tmpl.Topology == config.OrchestratorTopologyFanout || tmpl.Topology == config.OrchestratorTopologyPipeline) &&
		!hasNonOrchestratorRole(tmpl.Roles) {
		return fmt.Errorf("%s.roles: at least one managed role (other than orchestrator) is required for %s", prefix, tmpl.Topology)
	}
	if dup, ok := config.DuplicateOrchestratorRoleName(tmpl.Roles); ok {
		return fmt.Errorf("%s.roles: duplicate role name %q (role names are case-insensitive)", prefix, dup)
	}
	names := make([]string, 0, len(tmpl.Roles))
	for name := range tmpl.Roles {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := validateTemplateRoleForRun(cfg, prefix, name, tmpl.Roles[name]); err != nil {
			return err
		}
	}
	return nil
}

func hasTemplateRoleNamed(roles map[string]config.OrchestratorRole, name string) bool {
	want := config.CanonicalOrchestratorRoleName(name)
	for roleName := range roles {
		if config.CanonicalOrchestratorRoleName(roleName) == want {
			return true
		}
	}
	return false
}

func hasNonOrchestratorRole(roles map[string]config.OrchestratorRole) bool {
	for name := range roles {
		if config.CanonicalOrchestratorRoleName(name) != "orchestrator" {
			return true
		}
	}
	return false
}

func validateTemplateRoleForRun(cfg *config.Config, prefix, name string, role config.OrchestratorRole) error {
	rp := prefix + ".roles." + name
	if name == "" || strings.TrimSpace(name) != name {
		return fmt.Errorf("%s: invalid role name %q", rp, name)
	}
	if role.Model == "" {
		return fmt.Errorf("%s.model: must be set (template roles cannot fall back to the active session model)", rp)
	}
	if err := validateTemplateRoleCatalog(cfg, rp, role); err != nil {
		return err
	}
	if role.ContextWindow < 0 || role.MaxTokens < 0 {
		return fmt.Errorf("%s: context_window and max_tokens must be >= 0", rp)
	}
	if role.ThinkingLevel != "" && !internal.IsValidThinkingLevel(role.ThinkingLevel) {
		return fmt.Errorf("%s.thinking_level: unknown thinking level %q", rp, role.ThinkingLevel)
	}
	return nil
}

func validateTemplateRoleCatalog(cfg *config.Config, rp string, role config.OrchestratorRole) error {
	if len(cfg.Providers) > 0 && role.Provider != "" {
		if p := cfg.GetProviderByID(role.Provider); p == nil {
			return fmt.Errorf("%s.provider: provider %q not found", rp, role.Provider)
		}
	}
	if len(cfg.Models) == 0 || role.Model == config.ModelMain {
		return nil
	}
	m := cfg.GetModelByID(role.Model)
	if m == nil {
		return fmt.Errorf("%s.model: model %q not found in models list", rp, role.Model)
	}
	if role.Provider != "" && m.ProviderID != "" && role.Provider != m.ProviderID {
		return fmt.Errorf("%s.provider: provider %q does not match model %q provider %q", rp, role.Provider, role.Model, m.ProviderID)
	}
	return nil
}

// orchestrateConfigDigest returns the deterministic SHA-256 hex digest of the
// canonical JSON execution configuration (catalog and default omitted).
func orchestrateConfigDigest(oCfg config.OrchestratorConfig) string {
	return orchestrator.CanonicalConfigDigest(oCfg)
}

// --- completion ---------------------------------------------------------------

// orchestrateTemplateCompletions returns clean `template:<id>` entries (or
// `new:template:<id>` when scope == "new:") for existing template IDs only.
// Never emits bare `template:` / `:template:` placeholder rows or leading-colon
// `:template:<id>` values (which used to produce `/orchestrate::template:...`).
func orchestrateTemplateCompletions(ids []string, scope string) []core.ArgCompletion {
	out := make([]core.ArgCompletion, 0, len(ids))
	for _, id := range ids {
		out = append(out, core.ArgCompletion{
			Value:       scope + "template:" + id,
			Description: "run with orchestration template " + id,
		})
	}
	return out
}

// filterCleanArgCompletions filters relative completion values by prefix
// (case-insensitive), deduplicates by Value, and sorts deterministically.
func filterCleanArgCompletions(comps []core.ArgCompletion, lowPrefix string) []core.ArgCompletion {
	out := make([]core.ArgCompletion, 0, len(comps))
	seen := make(map[string]bool, len(comps))
	for _, c := range comps {
		if c.Value == "" || strings.Contains(c.Value, "::") || strings.HasPrefix(c.Value, ":") {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(c.Value), lowPrefix) || seen[c.Value] {
			continue
		}
		seen[c.Value] = true
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	return out
}

// orchestrateArgCompletions returns clean relative argument completions:
// under template / template: only existing `template:<id>` values; under new:
// `new:template:<id>` values; otherwise matching subcommands plus `template:<id>`
// for direct `/orchestrate:template:<id>` completion. Leading colons in the typed
// prefix are normalized so legacy `/orchestrate::template:` also completes cleanly.
// The parser still accepts legacy `:template:<id>` and `template:<id>` forms.
func orchestrateArgCompletions(ctx core.Context, prefix string) []core.ArgCompletion {
	var oCfg config.OrchestratorConfig
	if ctx.Config != nil {
		oCfg = ctx.Config.Orchestrator
	}
	ids := sortedOrchestratorTemplateIDs(config.EffectiveOrchestratorTemplates(oCfg))
	clean := strings.TrimLeft(strings.TrimSpace(prefix), ":")
	low := strings.ToLower(clean)

	switch {
	case strings.HasPrefix(low, "new:"):
		return orchestrateNewScopeCompletions(ids, low)
	case low == "template" || strings.HasPrefix(low, "template:"):
		return filterCleanArgCompletions(orchestrateTemplateCompletions(ids, ""), low)
	default:
		return orchestrateRootCompletions(ids, low)
	}
}

func orchestrateNewScopeCompletions(ids []string, low string) []core.ArgCompletion {
	// Only propose new:template:<id> entries; never bare `template:` markers.
	return filterCleanArgCompletions(orchestrateTemplateCompletions(ids, "new:"), low)
}

func orchestrateRootCompletions(ids []string, low string) []core.ArgCompletion {
	var cands []core.ArgCompletion
	for _, sc := range orchestrateSubcommands {
		cands = append(cands, core.ArgCompletion{Value: sc.value, Description: sc.desc})
	}
	cands = append(cands, orchestrateTemplateCompletions(ids, "")...)
	if low == "new" {
		cands = append(cands, orchestrateTemplateCompletions(ids, "new:")...)
	}
	return filterCleanArgCompletions(cands, low)
}
