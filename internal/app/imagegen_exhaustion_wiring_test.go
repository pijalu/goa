// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"reflect"
	"testing"

	"github.com/pijalu/goa/tools/imagegen"
)

// TestImageGenEnvironmentSharesSessionExhaustionTracker pins that every
// generate_image Tool built for one subsystems instance (boot refresh, runtime
// factory makeImageGenTool — both call imageGenEnvironment) shares one
// session-exhaustion tracker, while distinct subsystems instances do not.
func TestImageGenEnvironmentSharesSessionExhaustionTracker(t *testing.T) {
	field, ok := reflect.TypeOf(imagegen.Environment{}).FieldByName("Exhaustion")
	if !ok || field.Type.Kind() != reflect.Pointer {
		t.Fatal("imagegen.Environment is missing shared Exhaustion tracker pointer field")
	}

	s1 := &subsystems{}
	s2 := &subsystems{}
	env1 := s1.imageGenEnvironment()
	env2 := s1.imageGenEnvironment()
	envOther := s2.imageGenEnvironment()

	p1 := reflect.ValueOf(env1).FieldByName("Exhaustion")
	p2 := reflect.ValueOf(env2).FieldByName("Exhaustion")
	pOther := reflect.ValueOf(envOther).FieldByName("Exhaustion")
	if p1.IsNil() || p2.IsNil() {
		t.Fatal("imageGenEnvironment() returned nil Exhaustion tracker, want non-nil shared tracker")
	}
	if p1.Pointer() != p2.Pointer() {
		t.Fatalf("two imageGenEnvironment() calls on one subsystems gave different trackers (%x vs %x)",
			p1.Pointer(), p2.Pointer())
	}
	if p1.Pointer() == pOther.Pointer() {
		t.Fatal("two distinct subsystems instances shared one Exhaustion tracker")
	}
}
