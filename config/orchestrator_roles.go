// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"sort"
	"strings"
)

// CanonicalOrchestratorRoleName returns the canonical internal identifier for
// an orchestrator role. User configs and templates frequently spell roles as
// "Orchestrator" or "Executor"; the runtime, topology checks, and reserved-role
// handling all key on lowercase canonical names.
func CanonicalOrchestratorRoleName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// NormalizeOrchestratorRoles returns a new role map keyed by canonical
// (lowercased, trimmed) role names. The input map is never mutated; when both a
// canonical and a non-canonical spelling of the same name are present, the
// canonical spelling wins, otherwise keys merge in sorted order. AllowedTools
// slices are shallow-copied so callers cannot alias the input's backing array.
func NormalizeOrchestratorRoles(roles map[string]OrchestratorRole) map[string]OrchestratorRole {
	if roles == nil {
		return nil
	}
	keys := make([]string, 0, len(roles))
	for k := range roles {
		keys = append(keys, k)
	}
	// Put exact canonical keys first so they win over mixed-case aliases.
	sort.Slice(keys, func(i, j int) bool {
		ci := CanonicalOrchestratorRoleName(keys[i]) == keys[i]
		cj := CanonicalOrchestratorRoleName(keys[j]) == keys[j]
		if ci != cj {
			return ci
		}
		return keys[i] < keys[j]
	})
	out := make(map[string]OrchestratorRole, len(roles))
	for _, k := range keys {
		ck := CanonicalOrchestratorRoleName(k)
		if _, exists := out[ck]; exists {
			continue
		}
		r := roles[k]
		if r.AllowedTools != nil {
			r.AllowedTools = append([]string(nil), r.AllowedTools...)
		}
		out[ck] = r
	}
	return out
}

// DuplicateOrchestratorRoleName reports a canonical role name that appears more
// than once under different original map keys (e.g. "Orchestrator" alongside
// "orchestrator"), so ambiguous configs can be rejected instead of silently
// dropping a role binding.
func DuplicateOrchestratorRoleName(roles map[string]OrchestratorRole) (string, bool) {
	seen := make(map[string]bool, len(roles))
	keys := make([]string, 0, len(roles))
	for k := range roles {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var dups []string
	for _, k := range keys {
		ck := CanonicalOrchestratorRoleName(k)
		if seen[ck] {
			dups = append(dups, ck)
		}
		seen[ck] = true
	}
	if len(dups) == 0 {
		return "", false
	}
	sort.Strings(dups)
	return dups[0], true
}
