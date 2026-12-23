// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/pijalu/goa/internal"
)

// ValidateOrchestratorTemplateID checks a template map key against the
// orchestrator template ID grammar (1-64 ASCII alphanumerics plus '.', '_', '-').
// Leading/trailing whitespace, '.', '..', ':', '/', and '\\' all fail.
func ValidateOrchestratorTemplateID(id string) error {
	if !orchestratorTemplateIDPattern.MatchString(id) {
		return fmt.Errorf("template ID must match %s (got %q)", orchestratorTemplateIDPattern.String(), id)
	}
	return nil
}

// ValidateOrchestratorRoleName checks a template role map key. Role names must
// be non-empty, trimmed, and free of whitespace, control characters, and path
// or selector delimiters.
func ValidateOrchestratorRoleName(name string) error {
	if name == "" {
		return fmt.Errorf("role name must not be empty")
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("role name %q must not have leading or trailing whitespace", name)
	}
	for _, r := range name {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("role name %q must not contain whitespace or control characters", name)
		}
	}
	if strings.ContainsAny(name, ":/\\") {
		return fmt.Errorf("role name %q must not contain ':', '/', or '\\'", name)
	}
	return nil
}

// ValidateOrchestratorTemplate validates a complete template before save or
// execution. Unlike legacy role loading, template bindings cannot fall back to
// the active session model.
func (c *Config) ValidateOrchestratorTemplate(name string, tmpl OrchestratorTemplate) error {
	var ve internal.ValidationError
	prefix := "orchestrator.templates." + name
	if !orchestratorTemplateIDPattern.MatchString(name) {
		ve.Add(fmt.Sprintf("%s: template ID must match %s", prefix, orchestratorTemplateIDPattern.String()))
	}
	known := modelIDs(c.Models)
	validateOrchestratorTemplate(&ve, prefix, tmpl, known, len(known) == 0)
	if tmpl.Topology == OrchestratorTopologyFanout || tmpl.Topology == OrchestratorTopologyPipeline {
		if !hasManagedOrchestratorRole(tmpl.Roles) {
			ve.Add(fmt.Sprintf("%s.roles: at least one managed role (other than orchestrator) is required", prefix))
		}
	}

	names := make([]string, 0, len(tmpl.Roles))
	for roleName := range tmpl.Roles {
		names = append(names, roleName)
	}
	sort.Strings(names)
	for _, roleName := range names {
		c.validateOrchestratorTemplateRoleProvider(&ve, prefix+".roles."+roleName, roleName, tmpl.Roles[roleName])
	}
	if ve.HasErrors() {
		return &ve
	}
	return nil
}

func (c *Config) validateOrchestratorTemplateRoleProvider(ve *internal.ValidationError, rolePath, roleName string, role OrchestratorRole) {
	if err := ValidateOrchestratorRoleName(roleName); err != nil {
		ve.Add(fmt.Sprintf("%s: %v", rolePath, err))
	}
	if role.Model == ModelMain {
		if role.Provider != "" && c.GetProviderByID(role.Provider) == nil {
			ve.Add(fmt.Sprintf("%s.provider: provider %q not found", rolePath, role.Provider))
		}
		return
	}
	if role.Provider == "" {
		ve.Add(fmt.Sprintf("%s.provider: must be set", rolePath))
	} else if c.GetProviderByID(role.Provider) == nil {
		ve.Add(fmt.Sprintf("%s.provider: provider %q not found", rolePath, role.Provider))
	}
	model := c.GetModelByID(role.Model)
	if model != nil && model.ProviderID != "" && role.Provider != model.ProviderID {
		ve.Add(fmt.Sprintf("%s.provider: provider %q does not match model %q provider %q", rolePath, role.Provider, role.Model, model.ProviderID))
	}
}

// ValidateOrchestratorTemplatesForUse validates a complete candidate catalog
// atomically. CRUD callers should call this before writing any candidate.
func (c *Config) ValidateOrchestratorTemplatesForUse() error {
	if err := c.Validate(); err != nil {
		return err
	}
	ids := make([]string, 0, len(c.Orchestrator.Templates))
	for id := range c.Orchestrator.Templates {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := c.ValidateOrchestratorTemplate(id, c.Orchestrator.Templates[id]); err != nil {
			return err
		}
	}
	return nil
}

func hasManagedOrchestratorRole(roles map[string]OrchestratorRole) bool {
	for name := range roles {
		if CanonicalOrchestratorRoleName(name) != "orchestrator" {
			return true
		}
	}
	return false
}
