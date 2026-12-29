// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"testing"

	"github.com/pijalu/goa/tui"
)

type toggleSink struct {
	cells  bool
	blocks bool
}

func (s *toggleSink) Publish(plane Plane, f *Frame) {}
func (s *toggleSink) HasClientsFor(p Plane) bool {
	if p == PlaneCells {
		return s.cells
	}
	return s.blocks
}

func TestVirtualTerminalConsumesScrollback(t *testing.T) {
	cases := []struct {
		name  string
		plane Plane
		sink  FrameSink
		want  bool
	}{
		{"cells plane always consumes scrollback", PlaneCells, &toggleSink{}, true},
		{"blocks plane with nil sink has no consumer", PlaneBlocks, nil, false},
		{"blocks plane with only blocks client skips scrollback", PlaneBlocks, &toggleSink{blocks: true}, false},
		{"blocks plane with attached cells client consumes scrollback", PlaneBlocks, &toggleSink{blocks: true, cells: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vt := NewVirtualTerminal(40, 10)
			vt.SetPlane(tc.plane)
			vt.SetSink(tc.sink)
			if got := vt.ConsumesScrollback(); got != tc.want {
				t.Fatalf("ConsumesScrollback() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestVirtualTerminalPreviewBlocksDeferral(t *testing.T) {
	vt := NewVirtualTerminal(80, 24)
	vt.SetPlane(PlaneBlocks)
	sink := &toggleSink{blocks: true}
	vt.SetSink(sink)

	vt.ObserveScene(&tui.Scene{
		Blocks:       []tui.SceneBlock{{ID: 1, Text: "BEFORE"}},
		ChromeHeight: 3,
		BlockWidth:   80,
	})
	if !vt.DeferPreviewBlocks() {
		t.Fatal("blocks-only terminal must defer preview blocks")
	}

	vt.ObservePreviewScene(&tui.Scene{
		Blocks:       []tui.SceneBlock{{ID: 2, Text: "DURING"}},
		ChromeHeight: 5,
		BlockWidth:   100,
		TerminalW:    100,
		TerminalH:    30,
	})
	if len(vt.observed.Blocks) != 1 || vt.observed.Blocks[0].ID != 1 || vt.observed.Blocks[0].Text != "BEFORE" {
		t.Fatalf("ObservePreviewScene overwrote published blocks: %+v", vt.observed.Blocks)
	}
	if vt.observed.Chrome != 5 || vt.observed.Width != 100 {
		t.Fatalf("ObservePreviewScene did not refresh geometry: chrome=%d width=%d", vt.observed.Chrome, vt.observed.Width)
	}

	// Nil scenes are ignored without clobbering state.
	vt.ObservePreviewScene(nil)
	if vt.observed.Chrome != 5 || len(vt.observed.Blocks) != 1 {
		t.Fatalf("nil preview scene mutated observed view: %+v", vt.observed)
	}

	sink.cells = true
	if vt.DeferPreviewBlocks() {
		t.Fatal("terminal with attached cells client must not defer preview blocks")
	}
}
