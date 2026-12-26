// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"net/url"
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

func TestResolveUI(t *testing.T) {
	cases := []struct {
		name     string
		rawQuery string
		defUI    string
		defPlane Plane
		want     string
	}{
		{"default blocks", "", "blocks", PlaneBlocks, "blocks"},
		{"default chat", "", "chat", PlaneBlocks, "chat"},
		{"default cells", "", "cells", PlaneCells, "cells"},
		{"query chat overrides blocks default", "ui=chat", "blocks", PlaneBlocks, "chat"},
		{"query blocks overrides chat default", "ui=blocks", "chat", PlaneBlocks, "blocks"},
		{"query cells overrides chat default", "ui=cells", "chat", PlaneBlocks, "cells"},
		{"query case-insensitive", "ui=CHAT", "blocks", PlaneBlocks, "chat"},
		{"unknown query falls back to defaultUI", "ui=bogus", "chat", PlaneBlocks, "chat"},
		{"mode=plain query without ui falls back to default", "mode=plain", "chat", PlaneBlocks, "chat"},
		{"ui plain is not returned", "ui=plain", "blocks", PlaneBlocks, "blocks"},
		{"empty defaultUI falls back to defPlane blocks", "", "", PlaneBlocks, "blocks"},
		{"empty defaultUI falls back to defPlane cells", "", "", PlaneCells, "cells"},
		{"chat defPlane fallback", "", "invalid", PlaneChat, "chat"},
	}
	for _, tc := range cases {
		q, err := url.ParseQuery(tc.rawQuery)
		if err != nil {
			t.Fatalf("ParseQuery(%q): %v", tc.rawQuery, err)
		}
		if got := ResolveUI(q, tc.defUI, tc.defPlane); got != tc.want {
			t.Errorf("%s: ResolveUI(%q, %q, %v) = %q, want %q", tc.name, tc.rawQuery, tc.defUI, tc.defPlane, got, tc.want)
		}
	}
	// nil query is safe.
	if got := ResolveUI(nil, "chat", PlaneBlocks); got != "chat" {
		t.Errorf("ResolveUI(nil, chat, PlaneBlocks) = %q, want chat", got)
	}
}
