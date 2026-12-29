// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"strings"
	"testing"
)

// TestSchemaWordingMirrorsTheGate pins the per-parameter affordances the model
// reads on every call. They must mirror what the runtime actually enforces:
// a failing gate is the model's to fix, while removing the gate itself is a
// user-authorized mutation (see confirm.go). A schema that advertises
// `verifyCommand: ""` as a plain way to disable the check, or `cancel` as an
// ordinary action, invites exactly the suppression this boundary forbids.
func TestSchemaWordingMirrorsTheGate(t *testing.T) {
	props := (&GoalTool{}).Schema().Schema["properties"].(map[string]any)

	for param, want := range map[string]string{
		// Disabling the machine check must read as user-authorized, never as a
		// normal edit: it removes the proof of work.
		"verifyCommand": "needs user approval",
		// Replacing a goal discards it, so it is likewise user-authorized.
		"replace": "needs user approval",
		// Cancelling deletes goals; the model must see it is not its own call.
		"goalId": "user-only",
		// Oversized handovers are offloaded to files, never silently dropped.
		"handover": "saved to a file",
	} {
		spec, ok := props[param].(map[string]any)
		if !ok {
			t.Fatalf("schema lost parameter %q", param)
		}
		desc, _ := spec["description"].(string)
		if !strings.Contains(desc, want) {
			t.Errorf("%s description = %q, want it to mention %q", param, desc, want)
		}
	}
}
