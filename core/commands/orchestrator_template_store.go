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
)

// templateDefaultMode controls how saving a draft updates default_template.
type templateDefaultMode int

const (
	templateDefaultKeep templateDefaultMode = iota
	templateDefaultSet
	templateDefaultClear
)

// templateDraft is the in-memory editing draft shared by /config CRUD and
// /orchestrate's "+ New template" action. Field edits mutate only the draft;
// nothing touches ctx.Config or disk until explicit Save.
type templateDraft struct {
	OriginalID  string
	ID          string
	IsNew       bool
	Topology    string
	EntryRole   string
	Roles       map[string]config.OrchestratorRole
	DefaultMode templateDefaultMode
}

func defaultNewTemplateTopology(oCfg config.OrchestratorConfig) string {
	switch oCfg.Defaults.Topology {
	case config.OrchestratorTopologyHub, config.OrchestratorTopologyFanout, config.OrchestratorTopologyPipeline:
		return oCfg.Defaults.Topology
	default:
		return config.OrchestratorTopologyHub
	}
}

func newTemplateDraft(oCfg config.OrchestratorConfig) *templateDraft {
	return &templateDraft{
		IsNew:       true,
		Topology:    defaultNewTemplateTopology(oCfg),
		Roles:       make(map[string]config.OrchestratorRole),
		DefaultMode: templateDefaultKeep,
	}
}

func templateDraftFromExisting(id string, tmpl config.OrchestratorTemplate) *templateDraft {
	cloned := tmpl.Clone()
	if cloned.Roles == nil {
		cloned.Roles = make(map[string]config.OrchestratorRole)
	}
	if cloned.Topology == "" {
		cloned.Topology = config.OrchestratorTopologyHub
	}
	return &templateDraft{
		OriginalID:  id,
		ID:          id,
		IsNew:       false,
		Topology:    cloned.Topology,
		EntryRole:   cloned.EntryRole,
		Roles:       cloned.Roles,
		DefaultMode: templateDefaultKeep,
	}
}

// toTemplate returns a deep copy of the draft's template value.
func (d *templateDraft) toTemplate() config.OrchestratorTemplate {
	return config.OrchestratorTemplate{Topology: d.Topology, Roles: d.Roles, EntryRole: d.EntryRole}.Clone()
}

func sortedTemplateRoleNames(roles map[string]config.OrchestratorRole) []string {
	names := make([]string, 0, len(roles))
	for name := range roles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// applyDraftToOrchestrator mutates only the passed orchestrator copy.
func applyDraftToOrchestrator(o *config.OrchestratorConfig, d *templateDraft) {
	if o.Templates == nil {
		o.Templates = make(map[string]config.OrchestratorTemplate)
	}
	o.Templates[d.ID] = d.toTemplate()
	switch d.DefaultMode {
	case templateDefaultSet:
		o.DefaultTemplate = d.ID
	case templateDefaultClear:
		o.DefaultTemplate = ""
	}
}

// buildTemplateDraftCandidate deep-copies the full config, applies the draft to
// the copy only, and validates the complete candidate before any write.
func buildTemplateDraftCandidate(base *config.Config, d *templateDraft) (*config.Config, error) {
	if base == nil {
		return nil, fmt.Errorf("configuration is not available")
	}
	if err := config.ValidateOrchestratorTemplateID(d.ID); err != nil {
		return nil, fmt.Errorf("orchestrator.templates: %w", err)
	}
	cand := base.DeepCopy()
	applyDraftToOrchestrator(&cand.Orchestrator, d)
	if err := validateCandidateOrchestrator(cand, d.ID); err != nil {
		return nil, err
	}
	return cand, nil
}

// validateCandidateOrchestrator validates the complete candidate catalog and
// checks that the edited template's roles bind known models without fallback.
func validateCandidateOrchestrator(cand *config.Config, focusID string) error {
	if err := cand.ValidateOrchestratorTemplatesForUse(); err != nil {
		return err
	}
	if tmpl, ok := cand.Orchestrator.Templates[focusID]; ok {
		for _, name := range sortedTemplateRoleNames(tmpl.Roles) {
			role := tmpl.Roles[name]
			rp := fmt.Sprintf("orchestrator.templates.%s.roles.%s", focusID, name)
			if err := config.ValidateOrchestratorRoleName(name); err != nil {
				return fmt.Errorf("%s: %v", rp, err)
			}
			if role.Model != config.ModelMain && cand.GetModelByID(role.Model) == nil {
				return fmt.Errorf("%s.model: model %q not found in models list", rp, role.Model)
			}
		}
	}
	return nil
}

// saveOrchestratorTemplateDraft persists a validated draft once. Live
// ctx.Config.Orchestrator is replaced only after the writer succeeds.
func saveOrchestratorTemplateDraft(ctx core.Context, d *templateDraft) (overridden bool, err error) {
	if ctx.Config == nil {
		return false, fmt.Errorf("configuration is not available")
	}
	cand, err := buildTemplateDraftCandidate(ctx.Config, d)
	if err != nil {
		return false, err
	}
	wantTmpl := d.toTemplate()
	wantDefault := candidateDefaultAfterDraft(ctx.Config.Orchestrator.DefaultTemplate, d)
	return writeCandidateOrchestrator(ctx, cand.Orchestrator, func(eff config.OrchestratorConfig) bool {
		got, ok := eff.Templates[d.ID]
		return ok && orchestratorTemplateContentEqual(got, wantTmpl) && eff.DefaultTemplate == wantDefault
	})
}

func candidateDefaultAfterDraft(current string, d *templateDraft) string {
	switch d.DefaultMode {
	case templateDefaultSet:
		return d.ID
	case templateDefaultClear:
		return ""
	default:
		return current
	}
}

// deleteOrchestratorTemplateByID removes id from a candidate copy, clears
// default_template atomically when it referenced id, validates, and saves once.
func deleteOrchestratorTemplateByID(ctx core.Context, id string) (overridden bool, err error) {
	if ctx.Config == nil {
		return false, fmt.Errorf("configuration is not available")
	}
	cand := ctx.Config.DeepCopy()
	if _, ok := cand.Orchestrator.Templates[id]; !ok {
		return false, fmt.Errorf("template %q not found", id)
	}
	delete(cand.Orchestrator.Templates, id)
	if cand.Orchestrator.DefaultTemplate == id {
		cand.Orchestrator.DefaultTemplate = ""
	}
	if err := cand.ValidateOrchestratorTemplatesForUse(); err != nil {
		return false, fmt.Errorf("invalid candidate orchestrator config: %w", err)
	}
	return writeCandidateOrchestrator(ctx, cand.Orchestrator, func(eff config.OrchestratorConfig) bool {
		_, stillThere := eff.Templates[id]
		return !stillThere && eff.DefaultTemplate != id
	})
}

// setDefaultOrchestratorTemplateByID sets (or clears when id == "") the default
// template in one validated candidate write.
func setDefaultOrchestratorTemplateByID(ctx core.Context, id string) (overridden bool, err error) {
	if ctx.Config == nil {
		return false, fmt.Errorf("configuration is not available")
	}
	cand := ctx.Config.DeepCopy()
	if id != "" {
		if _, ok := config.EffectiveOrchestratorTemplates(cand.Orchestrator)[id]; !ok {
			return false, fmt.Errorf("template %q not found", id)
		}
	}
	cand.Orchestrator.DefaultTemplate = id
	if err := cand.ValidateOrchestratorTemplatesForUse(); err != nil {
		return false, fmt.Errorf("invalid candidate orchestrator config: %w", err)
	}
	return writeCandidateOrchestrator(ctx, cand.Orchestrator, func(eff config.OrchestratorConfig) bool {
		return eff.DefaultTemplate == id
	})
}

// writeCandidateOrchestrator saves one candidate orchestrator section through
// the existing home-section writer. Visible state (ctx.Config.Orchestrator) is
// updated only after persistence succeeds. If a real cascade loader reloads and
// a higher-precedence project/local layer still overrides the operation,
// in-memory state is restored to the effective cascade and overridden=true.
func writeCandidateOrchestrator(ctx core.Context, candidate config.OrchestratorConfig, wantEffective func(config.OrchestratorConfig) bool) (bool, error) {
	if ctx.ConfigSaver == nil {
		return false, fmt.Errorf("config saver not available; template change was not saved")
	}
	if err := ctx.ConfigSaver.SaveHomeFieldValue([]string{"orchestrator"}, candidate); err != nil {
		return false, fmt.Errorf("save orchestrator section: %w", err)
	}
	ctx.Config.Orchestrator = candidate.Clone()
	if loader, ok := ctx.ConfigSaver.(*config.CascadeLoader); ok && wantEffective != nil {
		reloaded, rep, rerr := loader.LoadWithReport()
		if rerr == nil && reloaded != nil && (rep == nil || !rep.UsedDefaults) && !wantEffective(reloaded.Orchestrator) {
			o := &ctx.Config.Orchestrator
			o.Templates = reloaded.Orchestrator.Clone().Templates
			o.DefaultTemplate = reloaded.Orchestrator.DefaultTemplate
			return true, nil
		}
	}
	return false, nil
}

func orchestratorTemplateContentEqual(a, b config.OrchestratorTemplate) bool {
	if a.Topology != b.Topology || a.EntryRole != b.EntryRole || len(a.Roles) != len(b.Roles) {
		return false
	}
	for name, ra := range a.Roles {
		rb, ok := b.Roles[name]
		if !ok || !orchestratorRoleContentEqual(ra, rb) {
			return false
		}
	}
	return true
}

func orchestratorRoleContentEqual(a, b config.OrchestratorRole) bool {
	if a.Model != b.Model || a.Provider != b.Provider || a.ThinkingLevel != b.ThinkingLevel ||
		a.Prompt != b.Prompt || a.ContextWindow != b.ContextWindow || a.MaxTokens != b.MaxTokens {
		return false
	}
	if len(a.AllowedTools) != len(b.AllowedTools) {
		return false
	}
	for i := range a.AllowedTools {
		if a.AllowedTools[i] != b.AllowedTools[i] {
			return false
		}
	}
	return true
}

func formatBindingLabel(role config.OrchestratorRole) string {
	binding := role.Model
	if binding == "" {
		binding = "(model required)"
	}
	if role.Provider != "" {
		binding = role.Provider + "/" + binding
	}
	return binding
}

func formatRoleSummary(role config.OrchestratorRole) string {
	think := role.ThinkingLevel
	if think == "" {
		think = "default"
	}
	return strings.TrimSpace(fmt.Sprintf("%s · %s · %d tools", formatBindingLabel(role), think, len(role.AllowedTools)))
}
