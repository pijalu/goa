// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

// showOrchestratorBrowserOverlay opens the two-pane orchestrator run browser as
// a centered, input-capturing overlay. Centering keeps the self-contained box
// away from the bottom chrome stack; every rendered row spans the full terminal
// width so the underlying chat/editor rows it covers are fully replaced.
func showOrchestratorBrowserOverlay(engine *tui.TUI, rootDir string) *orchpanel.Browser {
	b := orchpanel.NewBrowser(rootDir, nil)
	handle := engine.ShowOverlay(b, tui.OverlayOptions{CaptureInput: true, Center: true})
	b.SetCloseFunc(func() { handle.Hide() })
	return b
}
