// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"fmt"
	"strings"
	"text/template"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/prompts"
	"github.com/pijalu/goa/tui"
)

// orchestrator_role_presets.go — prepopulated role prompt presets
// (orchestration / reviewer / executor). Preset bodies live in embedded
// Markdown (prompts/orchestrate/preset_*.md) and reuse elements of current
// prompts: built-in default role prompts, coding-posture mode body (executor),
// reviewer mode checklist (reviewer). Every preset is rendered with the
// ACTUAL role name being created/edited ({{.Role}}).

const (
	rolePresetOrchestrator = "orchestrator"
	rolePresetReviewer     = "reviewer"
	rolePresetExecutor     = "executor"

	rolePromptValueCurrent = ":current"
	rolePromptValueCustom  = ":custom"
	rolePromptValueNone    = ":none"
)

// rolePresetOrder controls display order: orchestration / reviewer / executor.
var rolePresetOrder = []string{rolePresetOrchestrator, rolePresetReviewer, rolePresetExecutor}

var rolePresetLabels = map[string]string{
	rolePresetOrchestrator: "orchestration",
	rolePresetReviewer:     "reviewer",
	rolePresetExecutor:     "executor",
}

var rolePresetSummaries = map[string]string{
	rolePresetOrchestrator: "Coordinator — intake/plan ownership, delegate implementation, route review, bounded rework (reuses default coordinator prompt)",
	rolePresetReviewer:     "Read-only review — severity/file-line checklist + verdict mapping (reuses default reviewer prompt and reviewer mode)",
	rolePresetExecutor:     "Implementation — scoped coding, verification, adapted coding posture (reuses default executor prompt and coding-posture mode)",
}

func promptDirForConfig(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	return cfg.Prompts.Dir
}

// defaultPresetKeyForRole maps a role name (and common aliases) to the preset
// that targets it; "" when no built-in preset matches.
func defaultPresetKeyForRole(roleName string) string {
	switch config.CanonicalOrchestratorRoleName(roleName) {
	case "orchestrator", "coordinator", "lead":
		return rolePresetOrchestrator
	case "reviewer", "review":
		return rolePresetReviewer
	case "executor", "coder", "developer":
		return rolePresetExecutor
	default:
		return ""
	}
}

func baseRolePromptForPreset(key string) string {
	tmpl := config.BuiltinOrchestratorTemplate()
	r, ok := tmpl.Roles[key]
	if !ok {
		return ""
	}
	return r.Prompt
}

// sectionFromMarker returns body starting at marker (or whole trimmed body when
// marker is absent, e.g. a customized mode file).
func sectionFromMarker(body, marker string) string {
	if idx := strings.Index(body, marker); idx >= 0 {
		return strings.TrimSpace(body[idx:])
	}
	return strings.TrimSpace(body)
}

// RenderRolePromptPreset renders preset key for roleName using embedded preset
// Markdown (or promptDir override) and reused mode/built-in prompt sections.
func RenderRolePromptPreset(promptDir, key, roleName string) (string, error) {
	if _, ok := rolePresetLabels[key]; !ok {
		return "", fmt.Errorf("unknown role prompt preset %q", key)
	}
	roleName = strings.TrimSpace(roleName)
	if roleName == "" {
		roleName = key
	}
	tplText, err := prompts.LoadOrchestratePrompt("preset_"+key, promptDir)
	if err != nil {
		return "", err
	}
	data := map[string]string{
		"Role":            roleName,
		"BasePrompt":      baseRolePromptForPreset(key),
		"CodingPosture":   "",
		"ReviewChecklist": "",
	}
	if key == rolePresetExecutor {
		body, berr := prompts.LoadModeBody("coding-posture")
		if berr != nil {
			return "", berr
		}
		data["CodingPosture"] = sectionFromMarker(body, "Priority:")
	}
	if key == rolePresetReviewer {
		body, berr := prompts.LoadModeBody("reviewer")
		if berr != nil {
			return "", berr
		}
		data["ReviewChecklist"] = sectionFromMarker(body, "When reviewing:")
	}
	t, err := template.New("preset_" + key).Parse(tplText)
	if err != nil {
		return "", err
	}
	var buf strings.Builder
	if err := t.Execute(&buf, data); err != nil {
		return "", err
	}
	return strings.TrimSpace(buf.String()), nil
}

// renderPresetOrFallback never returns an empty preset for the 3 known keys.
func renderPresetOrFallback(promptDir, key, roleName string) string {
	if p, err := RenderRolePromptPreset(promptDir, key, roleName); err == nil && p != "" {
		return p
	}
	return baseRolePromptForPreset(key)
}

// rolePresetSuggestedTools returns recommended allowed_tools for a preset on
// newly created roles (read-only set for reviewer, nil = pool defaults otherwise).
func rolePresetSuggestedTools(key string) []string {
	if key != rolePresetReviewer {
		return nil
	}
	tools := config.BuiltinOrchestratorTemplate().Roles[rolePresetReviewer].AllowedTools
	return append([]string(nil), tools...)
}

func rolePromptPresetItems(promptDir, roleName, current string) ([]tui.SelectorItem, string) {
	items := make([]tui.SelectorItem, 0, len(rolePresetOrder)+4)
	for _, key := range rolePresetOrder {
		rendered := renderPresetOrFallback(promptDir, key, roleName)
		items = append(items, tui.SelectorItem{
			Value: key, Label: rolePresetLabels[key], Description: rolePresetSummaries[key],
			SearchLabel:   rolePresetLabels[key] + " " + key + " " + rolePresetSummaries[key] + " " + rendered,
			PreserveOrder: true, NonDeletable: true,
		})
	}
	if strings.TrimSpace(current) != "" {
		items = append(items, tui.SelectorItem{
			Value: rolePromptValueCurrent, Label: "Keep current prompt",
			Description: promptSummary(current), PreserveOrder: true, NonDeletable: true,
		})
	}
	items = append(items,
		tui.SelectorItem{Value: rolePromptValueCustom, Label: "Custom prompt…", Description: "edit prompt text directly (starts from current or preset draft)", PreserveOrder: true, NonDeletable: true},
		tui.SelectorItem{Value: rolePromptValueNone, Label: "(no extra prompt)", Description: "clear inline prompt; use built-in role focus and workflow prompt", PreserveOrder: true, NonDeletable: true},
	)
	return items, currentPresetSelection(promptDir, roleName, current)
}

func currentPresetSelection(promptDir, roleName, current string) string {
	if strings.TrimSpace(current) != "" {
		for _, key := range rolePresetOrder {
			if current == renderPresetOrFallback(promptDir, key, roleName) {
				return key
			}
		}
		return rolePromptValueCurrent
	}
	if k := defaultPresetKeyForRole(roleName); k != "" {
		return k
	}
	return rolePromptValueCustom
}

func customRolePromptInitial(promptDir, roleName, current string) string {
	if strings.TrimSpace(current) != "" {
		return current
	}
	if k := defaultPresetKeyForRole(roleName); k != "" {
		return renderPresetOrFallback(promptDir, k, roleName)
	}
	return renderPresetOrFallback(promptDir, rolePresetExecutor, roleName)
}

// pickRolePromptPreset opens the prepopulated role prompt preset list and calls
// onDone(presetKey, prompt, true) on choice (presetKey non-empty only when a
// preset was picked), or ("", "", false) on cancel. Custom prompt input is only
// opened after the preset selector has closed (no stacked overlays).
func pickRolePromptPreset(ctx core.Context, promptDir, roleName, current string, onDone func(presetKey, prompt string, ok bool)) {
	items, cur := rolePromptPresetItems(promptDir, roleName, current)
	ctx.SelectOption("Role prompt ("+roleName+"):", items, cur, func(v string, ok bool) {
		if !ok || v == "" {
			onDone("", "", false)
			return
		}
		switch v {
		case rolePromptValueCurrent:
			onDone("", current, true)
		case rolePromptValueNone:
			onDone("", "", true)
		case rolePromptValueCustom:
			initial := customRolePromptInitial(promptDir, roleName, current)
			ctx.ShowInput("Custom role prompt ("+roleName+"):", initial, func(value string, okIn bool) {
				if !okIn {
					onDone("", "", false)
					return
				}
				onDone("", strings.TrimSpace(value), true)
			})
		default:
			if _, isPreset := rolePresetLabels[v]; !isPreset {
				onDone("", "", false)
				return
			}
			onDone(v, renderPresetOrFallback(promptDir, v, roleName), true)
		}
	})
}
