// SPDX-License-Identifier: GPL-3.0-or-later

package team

import (
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
)

func TestEffectiveDelegationStateTracksActivationOverlayRestoreAndDeactivate(t *testing.T) {
	mk := func(deleg string) config.TeamDefinition {
		return config.TeamDefinition{
			Members:    map[string]config.TeamMember{"lead": {Model: "m-main", Role: config.TeamRoleMain}},
			Review:     config.TeamReviewOff,
			Delegation: deleg,
		}
	}
	cfg := &config.Config{
		ActiveProvider: "p1", ActiveModel: "m-main",
		Teams: config.TeamsConfig{
			Definitions: map[string]config.TeamDefinition{
				"s-off": mk(config.TeamDelegationOff),
				"s-on":  mk(config.TeamDelegationAgent),
				"o-on":  mk(config.TeamDelegationAgent),
				"o-off": mk(config.TeamDelegationOff),
			},
		},
	}
	sess := &fakeSession{
		mode: internal.ModeState{Major: internal.MajorCoder},
	}
	m := NewManager(cfg, sess, nil, nil, nil, nil)

	assertState := func(wantTeam string, wantOff bool, label string) {
		t.Helper()
		gotTeam, gotOff := m.EffectiveDelegationState()
		if gotTeam != wantTeam || gotOff != wantOff {
			t.Fatalf("%s: EffectiveDelegationState = (%q, %v), want (%q, %v)", label, gotTeam, gotOff, wantTeam, wantOff)
		}
	}

	assertState("", false, "initial")
	if err := m.Activate("s-off"); err != nil {
		t.Fatalf("Activate s-off: %v", err)
	}
	assertState("s-off", true, "s-off active")

	if err := m.ApplyOverlay("o-on"); err != nil {
		t.Fatalf("ApplyOverlay o-on: %v", err)
	}
	assertState("o-on", false, "o-on overlay active")

	if err := m.RemoveOverlay(); err != nil {
		t.Fatalf("RemoveOverlay: %v", err)
	}
	assertState("s-off", true, "after RemoveOverlay restores s-off")

	if err := m.ApplyOverlay("o-off"); err != nil {
		t.Fatalf("ApplyOverlay o-off: %v", err)
	}
	assertState("o-off", true, "o-off overlay active")
	if err := m.RemoveOverlay(); err != nil {
		t.Fatalf("RemoveOverlay 2: %v", err)
	}
	assertState("s-off", true, "after RemoveOverlay 2")

	if err := m.Deactivate(); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	assertState("", false, "after Deactivate")

	if err := m.Activate("s-on"); err != nil {
		t.Fatalf("Activate s-on: %v", err)
	}
	assertState("s-on", false, "s-on active")
}

func TestEffectiveDelegationStateConcurrentReadersDoNotRaceOrDeadlock(t *testing.T) {
	cfg := &config.Config{
		ActiveProvider: "p1", ActiveModel: "m-main",
		Teams: config.TeamsConfig{
			Definitions: map[string]config.TeamDefinition{
				"off-team": {
					Members:    map[string]config.TeamMember{"lead": {Model: "m-main", Role: config.TeamRoleMain}},
					Delegation: config.TeamDelegationOff,
				},
				"on-team": {
					Members:    map[string]config.TeamMember{"lead": {Model: "m-main", Role: config.TeamRoleMain}},
					Delegation: config.TeamDelegationAgent,
				},
			},
		},
	}
	sess := &fakeSession{mode: internal.ModeState{Major: internal.MajorCoder}}
	m := NewManager(cfg, sess, nil, nil, nil, nil)
	if err := m.Activate("off-team"); err != nil {
		t.Fatalf("Activate: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			if err := m.Activate("on-team"); err != nil {
				t.Errorf("Activate on-team: %v", err)
				return
			}
			if err := m.Activate("off-team"); err != nil {
				t.Errorf("Activate off-team: %v", err)
				return
			}
		}
	}()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				_, _ = m.EffectiveDelegationState()
			}
		}()
	}
	wg.Wait()
	<-done
}
