// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"encoding/json"
	"testing"

	"github.com/pijalu/goa/internal/spinner"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
	"github.com/stretchr/testify/require"
)

// TestSpinnerViewForAppMirrorsTUI pins the issue-12 server contract: the
// frames/interval come from the configured spinner definition (tui.SetSpinner)
// and Active tracks the TUI status message visibility — never invented
// client-side frames.
func TestSpinnerViewForAppMirrorsTUI(t *testing.T) {
	t.Setenv("GOA_HOME", t.TempDir())
	origFrames, origInterval := tui.CurrentSpinnerDefinition()
	defer func() {
		tui.SetSpinner(spinner.Definition{Frames: origFrames, Interval: origInterval})
	}()

	subs := testSubsystems()
	subs.statusMsg = tui.NewStatusMsg()
	app := &App{subs: subs}

	// Disabled spinner ("none"): inactive, no frames.
	tui.SetSpinner(spinner.Definition{})
	require.Equal(t, &chat.SpinnerView{Active: false}, spinnerViewForApp(app))

	// Active definition but idle status line: inactive ships bare (Normalize
	// drops frames/interval — the activation op carries them when the TUI
	// starts animating).
	tui.SetSpinner(spinner.Definition{Interval: 90, Frames: []string{"◜", "◠", "◝"}})
	require.Equal(t, &chat.SpinnerView{Active: false}, spinnerViewForApp(app))

	// Visible status line: the TUI is animating → Active true, frames intact.
	subs.statusMsg.Show("tool calling: bash")
	require.True(t, subs.statusMsg.IsVisible())
	got := spinnerViewForApp(app)
	require.True(t, got.Active)
	require.Equal(t, 90, got.Interval)
	require.Equal(t, []string{"◜", "◠", "◝"}, got.Frames)
}

// TestSpinnerOpDataShape pins the spinner.changed wire payload.
func TestSpinnerOpDataShape(t *testing.T) {
	raw, err := json.Marshal(spinnerOpData(&chat.SpinnerView{Active: true, Interval: 80, Frames: []string{"◜"}}))
	require.NoError(t, err)
	var dec struct {
		Active   bool     `json:"active"`
		Interval int      `json:"interval"`
		Frames   []string `json:"frames"`
	}
	require.NoError(t, json.Unmarshal(raw, &dec))
	require.True(t, dec.Active)
	require.Equal(t, 80, dec.Interval)
	require.Equal(t, []string{"◜"}, dec.Frames)
}

// TestChatTapEmitsSpinnerChangedOnSpinFlip drives the tap the way the 40ms
// ticker does: flipping the TUI spinner state must emit a spinner.changed op
// (active true on Show, active false on Clear) and settle after a no-op flush.
func TestChatTapEmitsSpinnerChangedOnSpinFlip(t *testing.T) {
	t.Setenv("GOA_HOME", t.TempDir())
	origFrames, origInterval := tui.CurrentSpinnerDefinition()
	defer func() {
		tui.SetSpinner(spinner.Definition{Frames: origFrames, Interval: origInterval})
	}()
	tui.SetSpinner(spinner.Definition{Interval: 80, Frames: []string{"◜", "◠"}})

	app, tap, proj, _ := newTapModelRig(t)
	subs := app.subs
	subs.statusMsg = tui.NewStatusMsg()

	tap.flushOnLoop()
	require.NotNil(t, proj.Snapshot().Spinner, "seed flush must ship the spinner mirror")
	require.False(t, proj.Snapshot().Spinner.Active)

	// Show: the next flush carries active=true with the configured frames.
	subs.statusMsg.Show("working")
	tap.flushOnLoop()
	sp := proj.Snapshot().Spinner
	require.NotNil(t, sp)
	require.True(t, sp.Active)
	require.Equal(t, []string{"◜", "◠"}, sp.Frames)

	// Clear: active=false, frames dropped.
	subs.statusMsg.Clear()
	tap.flushOnLoop()
	sp = proj.Snapshot().Spinner
	require.NotNil(t, sp)
	require.False(t, sp.Active)
	require.Empty(t, sp.Frames)
}

// TestSpinnerChangedSince pins the diff used by buildMirrorOps/isDirtyForTick.
func TestSpinnerChangedSince(t *testing.T) {
	require.False(t, spinnerChangedSince(nil, nil))
	require.True(t, spinnerChangedSince(nil, &chat.SpinnerView{Active: false}))
	require.True(t, spinnerChangedSince(&chat.SpinnerView{Active: false}, nil))
	a := &chat.SpinnerView{Active: true, Interval: 80, Frames: []string{"◜", "◠"}}
	require.False(t, spinnerChangedSince(a, &chat.SpinnerView{Active: true, Interval: 80, Frames: []string{"◜", "◠"}}))
	require.True(t, spinnerChangedSince(a, &chat.SpinnerView{Active: false, Interval: 80, Frames: []string{"◜", "◠"}}))
	require.True(t, spinnerChangedSince(a, &chat.SpinnerView{Active: true, Interval: 90, Frames: []string{"◜", "◠"}}))
	require.True(t, spinnerChangedSince(a, &chat.SpinnerView{Active: true, Interval: 80, Frames: []string{"◜"}}))
}
