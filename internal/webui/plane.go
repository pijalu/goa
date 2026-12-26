// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"net/url"
	"strings"
)

// Plane selects what the server ships to browsers (specs/webui.md §22,
// specs/webui-openwebui-ui.md §5).
//
//	PlaneCells  the v1 pipeline: the whole screen as cell rows (the browser
//	            is the terminal). The zero value, so every existing test,
//	            the no-JS page and `?mode=cells` keep their exact behaviour.
//	PlaneBlocks semantic conversation blocks plus the bottom chrome band as
//	            cells: the page renders HTML flow content, resize is browser
//	            reflow, and the transcript cells/scrollback are never shipped.
//	PlaneChat   native chat surface: structured conversation events rendered
//	            by chat.html / chat.js. It never consumes cell grids.
type Plane int

const (
	PlaneCells  Plane = iota // 0 — unchanged
	PlaneBlocks              // 1 — unchanged
	PlaneChat                // 2 — native chat surface
)

// String names the plane (logs, tests, body data-plane attribute).
func (p Plane) String() string {
	switch p {
	case PlaneBlocks:
		return "blocks"
	case PlaneChat:
		return "chat"
	default:
		return "cells"
	}
}

// ParsePlane resolves a client's requested `plane=` query parameter (on /ws
// and /events) against a default. The empty name or an unknown name yields
// def rather than being refused: the plane is a rendering hint, and a native
// client naming no plane shares one session with a browser.
func ParsePlane(name string, def Plane) Plane {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "cells":
		return PlaneCells
	case "blocks":
		return PlaneBlocks
	case "chat":
		return PlaneChat
	default:
		return def
	}
}

// ParseUI canonicalizes a UI surface name ("blocks", "chat", or "cells") for
// CLI flags, YAML, env, and the `ui=` page query parameter. Case and
// surrounding whitespace are ignored; unknown names return ("", false).
func ParseUI(v string) (string, bool) {
	switch s := strings.ToLower(strings.TrimSpace(v)); s {
	case "blocks", "chat", "cells":
		return s, true
	default:
		return "", false
	}
}

// ResolveUI resolves the page-level UI surface from `?ui=` falling back to
// defaultUI and then defPlane.String(). It never returns "plain":
// `?mode=plain`, `/page`, and `/text` are handled before ResolveUI in
// handleSession. Unknown `ui` values fall back to defaultUI.
func ResolveUI(query url.Values, defaultUI string, defPlane Plane) string {
	if query != nil {
		if raw := query.Get("ui"); raw != "" {
			if ui, ok := ParseUI(raw); ok {
				return ui
			}
		}
	}
	if ui, ok := ParseUI(defaultUI); ok {
		return ui
	}
	return defPlane.String()
}
