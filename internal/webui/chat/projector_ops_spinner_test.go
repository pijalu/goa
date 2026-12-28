// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package chat

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestProjectorSpinnerChangedOp(t *testing.T) {
	p := NewProjector(newFakeClock())

	// The op carries the server spinner verbatim (frames from
	// internal/spinner) and mirrors into the snapshot.
	p.Emit([]Op{opPayload(t, OpSpinnerChanged, map[string]any{
		"active": true, "interval": 80,
		"frames": []string{"◜", "◠", "◝"},
	})})
	sp := p.Snapshot().Spinner
	if sp == nil || !sp.Active || sp.Interval != 80 {
		t.Fatalf("spinner snapshot = %+v, want active/80", sp)
	}
	if len(sp.Frames) != 3 || sp.Frames[0] != "◜" || sp.Frames[2] != "◝" {
		t.Fatalf("spinner frames = %v", sp.Frames)
	}

	// Inactive op stops the client: frames dropped, interval zeroed.
	p.Emit([]Op{opPayload(t, OpSpinnerChanged, map[string]any{
		"active": false, "interval": 80, "frames": []string{"◜"},
	})})
	sp = p.Snapshot().Spinner
	if sp == nil || sp.Active || sp.Interval != 0 || len(sp.Frames) != 0 {
		t.Fatalf("inactive spinner = %+v, want active=false, no frames", sp)
	}

	// Degenerate payloads are bounded, not trusted: interval clamped into
	// 16..1000, frame count capped at 64, frame width at 48.
	longFrame := make([]byte, 200)
	for i := range longFrame {
		longFrame[i] = 'x'
	}
	frames := make([]any, 100)
	for i := range frames {
		frames[i] = string(longFrame)
	}
	p.Emit([]Op{opPayload(t, OpSpinnerChanged, map[string]any{
		"active": true, "interval": 1, "frames": frames,
	})})
	sp = p.Snapshot().Spinner
	if sp.Interval != 16 {
		t.Fatalf("interval = %d, want clamped to 16", sp.Interval)
	}
	if len(sp.Frames) != 64 {
		t.Fatalf("frames = %d, want capped at 64", len(sp.Frames))
	}
	if len(sp.Frames[0]) != 48 {
		t.Fatalf("frame width = %d, want capped at 48", len(sp.Frames[0]))
	}

	// Malformed JSON leaves the previous mirror untouched.
	before := p.Snapshot().Spinner
	p.Emit([]Op{{Op: OpSpinnerChanged, Data: json.RawMessage(`{bad`)}})
	after := p.Snapshot().Spinner
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("malformed spinner op clobbered the mirror: %+v -> %+v", before, after)
	}
}

func TestSpinnerViewNormalize(t *testing.T) {
	t.Run("nil-safe", func(t *testing.T) {
		var v *SpinnerView
		if got := v.Normalize(); got != nil {
			t.Fatalf("nil Normalize = %+v", got)
		}
	})
	t.Run("inactive-drops-frames", func(t *testing.T) {
		got := (&SpinnerView{Active: false, Interval: 80, Frames: []string{"◜"}}).Normalize()
		if got.Active || got.Interval != 0 || got.Frames != nil {
			t.Fatalf("inactive normalize = %+v", got)
		}
	})
	t.Run("active-without-frames-drops-frames", func(t *testing.T) {
		got := (&SpinnerView{Active: true, Interval: 80}).Normalize()
		if got.Frames != nil {
			t.Fatalf("frameless active normalize = %+v", got)
		}
	})
}

func TestSnapshotSpinnerDeepCopy(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{opPayload(t, OpSpinnerChanged, map[string]any{
		"active": true, "interval": 80, "frames": []string{"◜", "◠"},
	})})
	cp := p.Snapshot().DeepCopy()
	if cp.Spinner == nil || cp.Spinner == p.Snapshot().Spinner {
		t.Fatal("DeepCopy must clone the spinner view")
	}
	cp.Spinner.Frames[0] = "mutated"
	if p.Snapshot().Spinner.Frames[0] == "mutated" {
		t.Fatal("spinner frames must be deep-copied")
	}
}
