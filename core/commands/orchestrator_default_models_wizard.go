// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"fmt"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/tui"
)

// orchestrator_default_models_wizard.go — Default template → customized model
// wizard. Edits a draft copy of the effective current default template (or
// built-in default when unset/missing) with per-role atomic model+provider and
// thinking pickers, a same-as-default bulk reset, and a review page with three
// single-write save targets. Active session model/provider is never touched.

const (
	dmValueAllMain        = ":all_main"
	dmValueReview         = ":review"
	dmValueCancel         = ":cancel"
	dmValueSaveBase       = ":save_base"
	dmValueSaveNewDefault = ":save_new_default"
	dmValueSaveNewOnly    = ":save_new_only"
	dmValueBack           = ":back"
)

type defaultModelsWizard struct {
	m      *configMenu
	draft  *templateDraft
	baseID string
	focus  string
}

func (m *configMenu) openDefaultModelsWizard() {
	if m.ctx.Config == nil {
		m.flash("Configuration is not available.")
		m.openOrchestratorDefaultTemplate()
		return
	}
	oCfg := m.ctx.Config.Orchestrator
	effective := config.EffectiveOrchestratorTemplates(oCfg)
	baseID := oCfg.DefaultTemplate
	baseTmpl, ok := effective[baseID]
	if !ok || baseID == "" {
		baseID = config.BuiltinDefaultTemplateID
		baseTmpl = effective[baseID]
	}
	w := &defaultModelsWizard{
		m:      m,
		draft:  templateDraftFromExisting(baseID, baseTmpl),
		baseID: baseID,
	}
	w.showBindings()
}

// --- page 1: per-role bindings hub --------------------------------------------

func (w *defaultModelsWizard) showBindings() {
	w.m.current = w.showBindings
	items := w.bindingRoleItems()
	items = append(items,
		tui.SelectorItem{Value: dmValueAllMain, Label: "same as default for all roles", Description: "set every role model to main (active session model) in draft", PreserveOrder: true, NonDeletable: true},
		tui.SelectorItem{Value: dmValueReview, Label: "Review & save…", Description: "review per-role bindings and choose how to save", PreserveOrder: true, NonDeletable: true},
		tui.SelectorItem{Value: dmValueCancel, Label: "Cancel", Description: "discard binding changes and return to Default template picker", PreserveOrder: true, NonDeletable: true},
	)
	w.m.ctx.SelectOption("Customize models ("+w.baseID+"):", items, w.focus, w.onBindingsSelected)
}

func (w *defaultModelsWizard) bindingRoleItems() []tui.SelectorItem {
	names := sortedTemplateRoleNames(w.draft.Roles)
	items := make([]tui.SelectorItem, 0, len(names)+3)
	for _, name := range names {
		desc := roleModelThinkingSummary(w.draft.Roles[name])
		items = append(items, tui.SelectorItem{
			Value:         "role:" + name,
			Label:         name,
			Description:   desc,
			SearchLabel:   name + " " + desc,
			PreserveOrder: true,
			NonDeletable:  true,
		})
	}
	return items
}

func roleModelThinkingSummary(role config.OrchestratorRole) string {
	think := role.ThinkingLevel
	if think == "" {
		think = "default"
	}
	return formatBindingLabel(role) + " · " + think
}

func (w *defaultModelsWizard) onBindingsSelected(v string, ok bool) {
	if !ok || v == "" {
		w.cancelToDefaultPicker()
		return
	}
	switch v {
	case dmValueAllMain:
		w.setAllRolesMain()
		w.showBindings()
	case dmValueReview:
		w.showReview()
	case dmValueCancel:
		w.cancelToDefaultPicker()
	default:
		w.openRoleFromBindings(v)
	}
}

func (w *defaultModelsWizard) openRoleFromBindings(v string) {
	name, isRole := strings.CutPrefix(v, "role:")
	role, exists := w.draft.Roles[name]
	if !isRole || !exists {
		w.showBindings()
		return
	}
	w.pickRoleModel(name, role)
}

func (w *defaultModelsWizard) setAllRolesMain() {
	for name, role := range w.draft.Roles {
		role.Model = config.ModelMain
		role.Provider = ""
		w.draft.Roles[name] = role
	}
}

func (w *defaultModelsWizard) cancelToDefaultPicker() {
	// Stay on m.history unchanged so Esc on Default template: backs out to its
	// original caller, and no extra history entries accumulate per wizard visit.
	w.m.openOrchestratorDefaultTemplate()
}

// --- role sub-flow: atomic model+provider then thinking -----------------------

func (w *defaultModelsWizard) pickRoleModel(name string, role config.OrchestratorRole) {
	w.m.current = w.showBindings
	w.m.pickRoleModelCallback("Role model ("+name+"):", role.Model, func(modelID, providerID string, ok bool) {
		w.onRoleModelPicked(name, role, modelID, providerID, ok)
	})
}

func (w *defaultModelsWizard) onRoleModelPicked(name string, orig config.OrchestratorRole, modelID, providerID string, ok bool) {
	if !ok || modelID == "" {
		w.showBindings()
		return
	}
	binding, resolved := w.m.resolveCatalogRoleModel(modelID, providerID)
	if !resolved {
		w.showBindings()
		return
	}
	w.pickRoleThinking(name, orig, binding)
}

func (w *defaultModelsWizard) pickRoleThinking(name string, orig, modelBinding config.OrchestratorRole) {
	w.m.current = w.showBindings
	items, _ := templateThinkingItems()
	w.m.ctx.SelectOption("Role thinking level ("+name+"):", items, thinkingPickerCurrent(orig.ThinkingLevel), func(v string, ok bool) {
		w.onRoleThinkingPicked(name, modelBinding, v, ok)
	})
}

func (w *defaultModelsWizard) onRoleThinkingPicked(name string, modelBinding config.OrchestratorRole, v string, ok bool) {
	if !ok || (v != inheritClearValue && !internal.IsValidThinkingLevel(v)) {
		w.showBindings()
		return
	}
	// Commit model, provider, and thinking together only after both steps succeed.
	next := w.draft.Roles[name]
	next.Model = modelBinding.Model
	next.Provider = modelBinding.Provider
	next.ThinkingLevel = normalizeThinkingSelection(v)
	w.draft.Roles[name] = next
	w.focus = "role:" + name
	w.showBindings()
}

// --- page 3: review & save ----------------------------------------------------

func (w *defaultModelsWizard) showReview() {
	w.m.current = w.showReview
	w.m.ctx.SelectOption(w.reviewTitle(), w.reviewItems(), dmValueSaveBase, w.onReviewSelected)
}

func (w *defaultModelsWizard) reviewTitle() string {
	var b strings.Builder
	b.WriteString("Review & save models (")
	b.WriteString(w.baseID)
	b.WriteString("):")
	for _, name := range sortedTemplateRoleNames(w.draft.Roles) {
		b.WriteString("\n  ")
		b.WriteString(name)
		b.WriteString(": ")
		b.WriteString(roleModelThinkingSummary(w.draft.Roles[name]))
	}
	return b.String()
}

func (w *defaultModelsWizard) reviewItems() []tui.SelectorItem {
	return []tui.SelectorItem{
		{Value: dmValueSaveBase, Label: "Save as " + w.baseID + " user override & set default", Description: "write orchestrator.templates[\"" + w.baseID + "\"] and set default_template", PreserveOrder: true, NonDeletable: true},
		{Value: dmValueSaveNewDefault, Label: "Save as new template & set default", Description: "save under a new template ID and set default_template", PreserveOrder: true, NonDeletable: true},
		{Value: dmValueSaveNewOnly, Label: "Save as new template only", Description: "save under a new template ID, keep current default_template", PreserveOrder: true, NonDeletable: true},
		{Value: dmValueBack, Label: "Back to bindings", Description: "return to Customize models without saving", PreserveOrder: true, NonDeletable: true},
		{Value: dmValueCancel, Label: "Cancel", Description: "exit customized wizard without saving", PreserveOrder: true, NonDeletable: true},
	}
}

func (w *defaultModelsWizard) onReviewSelected(v string, ok bool) {
	if !ok || v == "" {
		w.cancelToDefaultPicker()
		return
	}
	switch v {
	case dmValueSaveBase:
		w.saveBaseOverride()
	case dmValueSaveNewDefault:
		w.promptNewSaveID(true)
	case dmValueSaveNewOnly:
		w.promptNewSaveID(false)
	case dmValueBack:
		w.showBindings()
	case dmValueCancel:
		w.cancelToDefaultPicker()
	default:
		w.showReview()
	}
}

func (w *defaultModelsWizard) saveBaseOverride() {
	d := *w.draft
	d.ID = w.baseID
	d.DefaultMode = templateDefaultSet
	w.persistDraft(&d, true)
}

func (w *defaultModelsWizard) promptNewSaveID(setDefault bool) {
	w.showNewSaveIDInput("", setDefault)
}

func (w *defaultModelsWizard) showNewSaveIDInput(current string, setDefault bool) {
	w.m.ctx.ShowInput("Template ID:", current, func(value string, ok bool) {
		w.onNewSaveIDSubmitted(value, ok, setDefault)
	})
}

func (w *defaultModelsWizard) onNewSaveIDSubmitted(value string, ok bool, setDefault bool) {
	if !ok {
		w.showReview()
		return
	}
	id := strings.TrimSpace(value)
	if err := w.validateNewSaveID(id); err != nil {
		w.m.flash("Invalid template ID: " + err.Error())
		w.showNewSaveIDInput(value, setDefault)
		return
	}
	d := *w.draft
	d.ID = id
	d.OriginalID = id
	d.IsNew = true
	d.DefaultMode = templateDefaultKeep
	if setDefault {
		d.DefaultMode = templateDefaultSet
	}
	w.persistDraft(&d, setDefault)
}

func (w *defaultModelsWizard) validateNewSaveID(id string) error {
	if err := config.ValidateOrchestratorTemplateID(id); err != nil {
		return err
	}
	if _, exists := config.EffectiveOrchestratorTemplates(w.m.ctx.Config.Orchestrator)[id]; exists {
		return fmt.Errorf("template %q already exists", id)
	}
	return nil
}

// persistDraft saves one validated candidate orchestrator write and reports
// outcome honestly. On save failure it stays on Review so the user can retry.
func (w *defaultModelsWizard) persistDraft(d *templateDraft, setDefault bool) {
	overridden, err := saveOrchestratorTemplateDraft(w.m.ctx, d)
	if err != nil {
		w.m.flash("Cannot save template: " + err.Error())
		w.showReview()
		return
	}
	if overridden {
		w.m.flash(fmt.Sprintf("Template %q written to home config, but a higher-precedence project/local layer overrides it.", d.ID))
		w.m.openOrchestratorDefaultTemplate()
		return
	}
	if setDefault {
		w.m.flash(fmt.Sprintf("Template %q saved and set as default template.", d.ID))
	} else {
		w.m.flash(fmt.Sprintf("Template %q saved.", d.ID))
	}
	w.finishAfterSave()
}

func (w *defaultModelsWizard) finishAfterSave() {
	if len(w.m.history) > 0 {
		w.m.back()
		return
	}
	w.m.openOrchestratorDefaultTemplate()
}
