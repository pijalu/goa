// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"testing"
)

func TestPlaneChatConstantsAndString(t *testing.T) {
	if PlaneCells != 0 || PlaneBlocks != 1 || PlaneChat != 2 {
		t.Fatalf("plane values = %d/%d/%d, want 0/1/2", PlaneCells, PlaneBlocks, PlaneChat)
	}
	for p, want := range map[Plane]string{
		PlaneCells:  "cells",
		PlaneBlocks: "blocks",
		PlaneChat:   "chat",
		Plane(99):   "cells", // unknown stays on safe zero-value string
	} {
		if got := p.String(); got != want {
			t.Errorf("Plane(%d).String() = %q, want %q", p, got, want)
		}
	}
}

func TestParsePlaneAcceptsChat(t *testing.T) {
	cases := []struct {
		name string
		def  Plane
		want Plane
	}{
		{"chat", PlaneBlocks, PlaneChat},
		{"CHAT", PlaneCells, PlaneChat},
		{" chat ", PlaneBlocks, PlaneChat},
		{"blocks", PlaneChat, PlaneBlocks},
		{"cells", PlaneChat, PlaneCells},
		{"", PlaneChat, PlaneChat},
		{"bogus", PlaneChat, PlaneChat},
	}
	for _, tc := range cases {
		if got := ParsePlane(tc.name, tc.def); got != tc.want {
			t.Errorf("ParsePlane(%q, %v) = %v, want %v", tc.name, tc.def, got, tc.want)
		}
	}
}

func TestParseUI(t *testing.T) {
	for _, in := range []string{"blocks", " chat ", "CELLS"} {
		got, ok := ParseUI(in)
		if !ok {
			t.Errorf("ParseUI(%q) ok = false, want true", in)
		}
		want := map[string]string{"blocks": "blocks", " chat ": "chat", "CELLS": "cells"}[in]
		if got != want {
			t.Errorf("ParseUI(%q) = %q, want %q", in, got, want)
		}
	}
	for _, in := range []string{"", "plain", "console", "fancy"} {
		if got, ok := ParseUI(in); ok || got != "" {
			t.Errorf("ParseUI(%q) = (%q, %v), want (\"\", false)", in, got, ok)
		}
	}
}

// TestResolveUI pins the start-time surface selector: the configured UI wins,
// anything unparsable falls back to the server plane, and no request query is
// consulted (the surface cannot be switched while serving).
func TestResolveUI(t *testing.T) {
	cases := []struct {
		name     string
		defUI    string
		defPlane Plane
		want     string
	}{
		{"default blocks", "blocks", PlaneBlocks, "blocks"},
		{"default chat", "chat", PlaneBlocks, "chat"},
		{"default cells", "cells", PlaneCells, "cells"},
		{"case-insensitive", "CHAT", PlaneBlocks, "chat"},
		{"whitespace tolerated", "  blocks ", PlaneBlocks, "blocks"},
		{"plain is not a surface", "plain", PlaneBlocks, "blocks"},
		{"unknown falls back to plane", "bogus", PlaneChat, "chat"},
		{"empty defaultUI falls back to defPlane blocks", "", PlaneBlocks, "blocks"},
		{"empty defaultUI falls back to defPlane cells", "", PlaneCells, "cells"},
		{"empty defaultUI falls back to defPlane chat", "", PlaneChat, "chat"},
	}
	for _, tc := range cases {
		if got := ResolveUI(tc.defUI, tc.defPlane); got != tc.want {
			t.Errorf("%s: ResolveUI(%q, %v) = %q, want %q", tc.name, tc.defUI, tc.defPlane, got, tc.want)
		}
	}
}
