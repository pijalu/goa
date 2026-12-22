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
	if explicitID != "" {
		if _, ok := oCfg.Templates[explicitID]; !ok {
			return orchestrateTemplateSelection{}, unknownOrchestrateTemplateError(explicitID, oCfg.Templates)
		}
		return orchestrateTemplateSelection{templateID: explicitID, useTemplate: true}, nil
	}
	if oCfg.DefaultTemplate != "" {
		if _, ok := oCfg.Templates[oCfg.DefaultTemplate]; !ok {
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
	tmpl, ok := cfg.Orchestrator.Templates[templateID]
	if !ok {
		return ResolvedOrchestrateConfig{}, unknownOrchestrateTemplateError(templateID, cfg.Orchestrator.Templates)
	}
	tmpl = tmpl.Clone()
	topology, err := resolveTemplateTopology(topologyOverride, tmpl.Topology, cfg.Orchestrator.Defaults.Topology)
	if err != nil {
		return ResolvedOrchestrateConfig{}, err
	}
	if err := validateOrchestrateTemplateForRun(cfg, templateID, tmpl, topology); err != nil {
		return ResolvedOrchestrateConfig{}, err
	}

	oCfg := cfg.Orchestrator.Clone()
	oCfg.Templates = nil
	oCfg.DefaultTemplate = ""
	oCfg.Roles = config.NormalizeOrchestratorRoles(tmpl.Roles) // canonical lowercase role keys
	oCfg.Defaults.Topology = topology

	res := ResolvedOrchestrateConfig{
		Config:        oCfg,
		Source:        OrchestrateSourceTemplate,
		Template:      templateID,
		SchemaVersion: OrchestrateSnapshotSchemaVersion,
	}
	res.Digest = orchestrateConfigDigest(oCfg)
	return res, nil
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
	if len(cfg.Models) == 0 {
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

func orchestrateTemplateCompletions(templates map[string]config.OrchestratorTemplate, formPrefix string, ids []string) []core.ArgCompletion {
	out := []core.ArgCompletion{{Value: formPrefix, Description: "select an orchestration template"}}
	for _, id := range ids {
		out = append(out, core.ArgCompletion{
			Value:       formPrefix + id,
			Description: "run with orchestration template " + id,
		})
	}
	return out
}

func filterCompletionsByPrefix(comps []core.ArgCompletion, prefix string, scope string) []core.ArgCompletion {
	var out []core.ArgCompletion
	for _, c := range comps {
		if strings.HasPrefix(c.Value, prefix) {
			c.Value = scope + c.Value
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	return out
}

// orchestrateArgCompletions returns deterministic completions offering the
// literal :template: form, template: for new runs, sorted template IDs, and the
// existing subcommands.
func orchestrateArgCompletions(ctx core.Context, prefix string) []core.ArgCompletion {
	var templates map[string]config.OrchestratorTemplate
	if ctx.Config != nil {
		templates = ctx.Config.Orchestrator.Templates
	}
	ids := sortedOrchestratorTemplateIDs(templates)
	trimmed := strings.TrimSpace(prefix)
	low := strings.ToLower(trimmed)

	if comps, ok := orchestrateScopedTemplateCompletions(templates, ids, trimmed, low); ok {
		return comps
	}
	return orchestrateRootCompletions(templates, ids, low)
}

func orchestrateScopedTemplateCompletions(templates map[string]config.OrchestratorTemplate, ids []string, trimmed, low string) ([]core.ArgCompletion, bool) {
	if strings.HasPrefix(low, "new:") || strings.HasPrefix(low, "new ") {
		scope, rest := trimmed[:4], trimmed[4:]
		cands := orchestrateTemplateCompletions(templates, "template:", ids)
		if rest == "" || strings.HasPrefix(rest, ":") {
			cands = append(cands, orchestrateTemplateCompletions(templates, ":template:", ids)...)
		}
		return filterCompletionsByPrefix(cands, rest, scope), true
	}
	if strings.HasPrefix(trimmed, ":") {
		return filterCompletionsByPrefix(orchestrateTemplateCompletions(templates, ":template:", ids), trimmed, ""), true
	}
	if strings.HasPrefix(low, "template") {
		return filterCompletionsByPrefix(orchestrateTemplateCompletions(templates, "template:", ids), trimmed, ""), true
	}
	return nil, false
}

func orchestrateRootCompletions(templates map[string]config.OrchestratorTemplate, ids []string, low string) []core.ArgCompletion {
	if low == "new" {
		cands := orchestrateTemplateCompletions(templates, "template:", ids)
		cands = append(cands, orchestrateTemplateCompletions(templates, ":template:", ids)...)
		out := filterCompletionsByPrefix(cands, "", "new:")
		return append([]core.ArgCompletion{{Value: "new", Description: orchestrateSubcommands[0].desc}}, out...)
	}
	var out []core.ArgCompletion
	for _, sc := range orchestrateSubcommands {
		if low == "" || strings.HasPrefix(sc.value, low) {
			out = append(out, core.ArgCompletion{Value: sc.value, Description: sc.desc})
		}
	}
	if low == "" {
		out = append(out, orchestrateTemplateCompletions(templates, ":template:", ids)...)
		out = append(out, core.ArgCompletion{Value: "template:", Description: "select a template for new runs (template:<id>)"})
		sort.Slice(out, func(i, j int) bool { return out[i].Value < out[j].Value })
	}
	return out
}
