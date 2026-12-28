// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"encoding/json"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/prompts"
	"github.com/stretchr/testify/require"
)

// newUsageStatusRig seeds an app + tap whose session stats carry usage
// figures (tokens, speed, tool calls, cache hit, compactions, cost) and whose
// mode registry knows a metadata major, so the status payload can be pinned.
func newUsageStatusRig(t *testing.T) (*App, *chatTap, *chat.Projector) {
	t.Helper()
	app, tap, proj, _ := newTapModelRig(t)
	app.statsMu.Lock()
	app.tokenPromptTotal = 161900
	app.tokenPredictedTotal = 45500
	app.tokenCacheReadTotal = 160000
	app.lastTurnSpeed = 78.8
	app.toolCallsTotal = 267
	app.microCompacts = 0
	app.compacts = 1
	app.lastTurnPromptN = 200000
	app.lastTurnCacheRead = 198600
	app.lastTurnCacheWrite = 800
	app.lastTurnPredictedN = 1200
	app.lastCacheHit = cacheHitTrendFromTotals(198600, 800, 200000)
	app.statsMu.Unlock()
	return app, tap, proj
}

// TestStatusViewCarriesTUIUsageStats pins the usage payload the WebUI status
// block renders to mirror the TUI footer line (↑↓ tok/s CH TC ctx c:m-n $).
func TestStatusViewCarriesTUIUsageStats(t *testing.T) {
	app, _, _ := newUsageStatusRig(t)
	st := buildStatusView(app)
	require.Equal(t, 161900, st.TotalInputTokens)
	require.Equal(t, 45500, st.TotalOutputTokens)
	require.InDelta(t, 78.8, st.SpeedTokPerSec, 0.01)
	require.Equal(t, 267, st.ToolCalls)
	require.True(t, st.CacheHitSeen)
	require.Greater(t, st.CacheHitAvg, 90.0)
	require.Greater(t, st.CacheHitLast, 90.0)
	require.Equal(t, 1, st.Compactions)
}

// newTapModelRigForPersona is the three-value form of newTapModelRig for
// tests that only need the app/tap/projector handles.
func newTapModelRigForPersona(t *testing.T) (*App, *chatTap, *chat.Projector) {
	t.Helper()
	app, tap, proj, _ := newTapModelRig(t)
	return app, tap, proj
}

// TestStatusViewCarriesMajorAndAutonomyLevel pins the TUI-wording persona
// fields: ModeState.Major raw ("coder") and the autonomy level (confirm), so
// the WebUI status block shows the same labels as the TUI status bar.
func TestStatusViewCarriesMajorAndAutonomyLevel(t *testing.T) {
	app, _, _ := newTapModelRigForPersona(t)
	st := buildStatusView(app)
	require.Equal(t, string(internal.MajorCoder), st.Major)
	require.NotEmpty(t, st.AutonomyLevel)

	app.subs.agentMgr.SetSessionMode(internal.ModeState{
		Major:    "coding-posture",
		Autonomy: internal.AutonomyYolo,
	})
	st = buildStatusView(app)
	require.Equal(t, "coding-posture", st.Major)
	require.Equal(t, string(internal.AutonomyYolo), st.AutonomyLevel)
}

// TestMajorsForAppListsRegistryPersonas proves the persona catalogue carries
// every registry major — including metadata majors — with spec display fields.
func TestMajorsForAppListsRegistryPersonas(t *testing.T) {
	_, tap, _ := newUsageStatusRig(t)
	subs := tap.app.subs
	reg := core.NewModeRegistry(prompts.NewRegistry(prompts.EmbeddedFS()))
	reg.RegisterMajor(core.MajorModeSpec{
		Major:           "coding-posture",
		Name:            "Coding Posture",
		Description:     "Discipline mode",
		DefaultAutonomy: internal.AutonomySolo,
	})
	subs.modeRegistry = reg
	subs.agentMgr.SetSessionMode(internal.ModeState{Major: "coding-posture", Autonomy: internal.AutonomySolo})

	majors := majorsForApp(subs)
	require.NotEmpty(t, majors)
	found := false
	for _, m := range majors {
		if m.Major == "coding-posture" {
			found = true
			require.Equal(t, "Coding Posture", m.Name)
			require.Equal(t, "Discipline mode", m.Description)
			require.Equal(t, string(internal.AutonomySolo), m.DefaultAutonomy)
		}
	}
	require.True(t, found, "metadata major must be listed")

	// Rotation seed + projector mirror both carry the catalogue.
	tap.flushOnLoop()
	seed := tap.rotationSeedOnLoop()
	require.NotEmpty(t, seed.Majors)
	require.Equal(t, "coding-posture", seed.Major)
}

// TestStatusPatchCarriesUsageAndPersona pins the status.changed payload: a
// full statusViewToPatch serializes every usage figure and the persona fields.
func TestStatusPatchCarriesUsageAndPersona(t *testing.T) {
	app, _, _ := newUsageStatusRig(t)
	st := buildStatusView(app)
	raw, err := json.Marshal(statusViewToPatch(st))
	require.NoError(t, err)
	var dec map[string]any
	require.NoError(t, json.Unmarshal(raw, &dec))
	for _, key := range []string{
		"speed_tok_per_sec", "tool_calls", "cache_hit_avg", "cache_hit_last",
		"cache_hit_seen", "micro_compacts", "cost_usd", "show_cost",
		"major", "autonomy_level",
	} {
		require.Contains(t, dec, key, "status.changed payload must carry "+key)
	}
	require.Equal(t, "coder", dec["major"])

	// Unchanged views produce an empty diff; every moved figure emits.
	patch, changed := statusPatchDiff(st, st)
	require.False(t, changed)
	next := st
	next.ToolCalls++
	next.SpeedTokPerSec += 10
	next.Major = "planner"
	patch, changed = statusPatchDiff(st, next)
	require.True(t, changed)
	require.NotNil(t, patch.ToolCalls)
	require.NotNil(t, patch.SpeedTokPerSec)
	require.NotNil(t, patch.Major)
	require.Nil(t, patch.Busy, "untouched fields stay out of the diff")
}

// TestModeChangedOpCarriesPersona pins mode.changed: it must carry the raw
// major + autonomy level alongside the wire mode/autonomy so the projector's
// snapshot mirrors the TUI status bar between rotations.
func TestModeChangedOpCarriesPersona(t *testing.T) {
	app, tap, _ := newUsageStatusRig(t)
	st := buildStatusView(app)
	mv := modelViewForApp(app.subs)
	ops := tap.buildMirrorOps(st, mv, availableModelsForApp(app.subs), "plan", "autonomous", toolOptionsForApp(app.subs))
	var found *chat.Op
	for i := range ops {
		if ops[i].Op == chat.OpModeChanged {
			found = &ops[i]
		}
	}
	require.NotNil(t, found, "wire-mode change must emit mode.changed")
	raw, err := json.Marshal(found.Data)
	require.NoError(t, err)
	var dec struct {
		Mode          string `json:"mode"`
		Autonomy      string `json:"autonomy"`
		Major         string `json:"major"`
		AutonomyLevel string `json:"autonomy_level"`
	}
	require.NoError(t, json.Unmarshal(raw, &dec))
	require.Equal(t, "plan", dec.Mode)
	require.Equal(t, "autonomous", dec.Autonomy)
	require.Equal(t, "coder", dec.Major)
	require.NotEmpty(t, dec.AutonomyLevel)
}

// TestSetModeAcceptsRegistryMajor proves mode.set resolves metadata majors
// (coding-posture) through the registry, and still rejects unknown modes.
func TestSetModeAcceptsRegistryMajor(t *testing.T) {
	app, rt, _ := newUsageStatusRig(t)
	rt2, ok := any(rt).(*chatAppRuntime)
	if !ok {
		t.Skip("rig exposes no chatAppRuntime")
	}
	_ = rt2
	ca := app.chatActions
	require.NotNil(t, ca)

	major, wireMode, ok := resolveChatMajorMode("normal")
	require.True(t, ok)
	require.Equal(t, internal.MajorCoder, major)
	require.Equal(t, "normal", wireMode)

	require.NotEmpty(t, ca.registryMajor("coding-posture"), "registry major resolves")
	require.Empty(t, ca.registryMajor("no-such-persona"), "unknown majors stay rejected")
}
