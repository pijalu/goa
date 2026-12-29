// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
)

func slashPopupBandCompleter() *CommandCompleter {
	cmds := []string{"/session", "/help", "/config", "/model", "/quota", "/theme"}
	descs := map[string]string{
		"/session": "POPUP_DESC_SESSION_MGMT",
		"/help":    "POPUP_DESC_HELP_TOPICS",
		"/config":  "POPUP_DESC_CONFIG_EDIT",
		"/model":   "POPUP_DESC_MODEL_PICK",
		"/quota":   "POPUP_DESC_QUOTA_VIEW",
		"/theme":   "POPUP_DESC_THEME_SET",
	}
	cc := NewCommandCompleter(cmds, descs)
	cc.SetMinThreshold(0)
	return cc
}

func newSlashPopupBandEngine(t *testing.T, w, h int) (*TUI, *bandOnlyNormalTerm, *Editor) {
	t.Helper()
	term := &bandOnlyNormalTerm{fakeTerminal: &fakeTerminal{w: w, h: h}}
	engine := NewTUI(term)
	cv := NewChatViewport()
	status := NewStatusMsg()
	ed := NewEditor()
	footer := NewFooter()
	status.SetTUI(engine)
	ed.SetTUI(engine)
	ed.SetCompleter(slashPopupBandCompleter())
	ed.SetFocused(true)
	engine.AddChild(cv)
	engine.AddChild(status)
	engine.AddChild(ed)
	engine.AddChild(footer)
	engine.SetFocus(ed)
	if err := engine.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	engine.RunLoops()
	t.Cleanup(engine.Stop)

	engine.ApplySync(func() {
		cv.AddUserMessage("SLASH_BAND_TRANSCRIPT_UNIQUE_MARKER")
	})
	engine.renderOneFrame()
	return engine, term, ed
}

func emuFindEditorLine(emu *TermEmulator, h int, want string) int {
	for r := 0; r < h; r++ {
		if strings.TrimSpace(emu.Visible(r)) == want {
			return r
		}
	}
	return -1
}

func emuHasAbove(emu *TermEmulator, topExclusive int, needle string) bool {
	for r := 0; r < topExclusive; r++ {
		if strings.Contains(emu.Visible(r), needle) {
			return true
		}
	}
	return false
}

func TestSlashPopupBandPaintsCompletionItemsAboveEditor(t *testing.T) {
	for _, mode := range []struct {
		name  string
		batch bool
	}{
		{"normal", false},
		{"batch_preview", true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			checkSlashPopupBandPaintAndFilter(t, mode.batch)
		})
	}
}

func checkSlashPopupBandPaintAndFilter(t *testing.T, batch bool) {
	t.Helper()
	const w, h = 100, 30
	engine, term, ed := newSlashPopupBandEngine(t, w, h)
	engine.ApplySync(func() { engine.SetBatchPreviewMode(batch) })

	engine.renderOneFrame()
	baseEmu := emulatorFromWrites(term.Writes(), h, w)
	if strings.Contains(bottomRowsText(baseEmu, h, 16), "POPUP_DESC_") {
		t.Fatal("baseline band unexpectedly contains popup text before typing /")
	}

	engine.ApplySync(func() { ed.HandleInput("/") })
	engine.renderOneFrame()
	assertSlashPopupDescsAboveEditor(t, emulatorFromWrites(term.Writes(), h, w), "/")

	engine.ApplySync(func() {
		ed.HandleInput("s")
		ed.HandleInput("e")
	})
	engine.renderOneFrame()
	assertSlashPopupFilteredDescs(t, emulatorFromWrites(term.Writes(), h, w))
}

func assertSlashPopupDescsAboveEditor(t *testing.T, emu *TermEmulator, editorLine string) {
	t.Helper()
	const h = 30
	edRow := emuFindEditorLine(emu, h, editorLine)
	if edRow < 0 {
		t.Fatalf("editor %q line not found in rendered cells; bottom rows:\n%s", editorLine, bottomRowsText(emu, h, 16))
	}
	for _, desc := range []string{"POPUP_DESC_SESSION_MGMT", "POPUP_DESC_HELP_TOPICS", "POPUP_DESC_CONFIG_EDIT"} {
		if !emuHasAbove(emu, edRow, desc) {
			t.Errorf("popup description %q not painted above editor row %d in blocks band cells\nbottom rows:\n%s",
				desc, edRow, bottomRowsText(emu, h, 16))
		}
	}
	if emuContains(emu, "SLASH_BAND_TRANSCRIPT_UNIQUE_MARKER") {
		t.Error("band popup paint leaked transcript marker into cell grid")
	}
}

func assertSlashPopupFilteredDescs(t *testing.T, emu *TermEmulator) {
	t.Helper()
	const h = 30
	edRow := emuFindEditorLine(emu, h, "/se")
	if edRow < 0 {
		t.Fatalf("editor /se line not found after filtering:\n%s", bottomRowsText(emu, h, 16))
	}
	if !emuHasAbove(emu, edRow, "POPUP_DESC_SESSION_MGMT") {
		t.Errorf("/se filter did not paint /session item above editor:\n%s", bottomRowsText(emu, h, 16))
	}
	if emuHasAbove(emu, edRow, "POPUP_DESC_CONFIG_EDIT") {
		t.Errorf("/se filter left non-matching /config item painted above editor:\n%s", bottomRowsText(emu, h, 16))
	}
}

func TestSlashPopupBandCloseErasesPopupRowsFromScreen(t *testing.T) {
	const w, h = 100, 30
	engine, term, ed := newSlashPopupBandEngine(t, w, h)

	engine.ApplySync(func() { ed.HandleInput("/") })
	engine.renderOneFrame()
	emu := emulatorFromWrites(term.Writes(), h, w)
	if !emuContains(emu, "POPUP_DESC_SESSION_MGMT") {
		t.Fatalf("setup: popup not painted before close:\n%s", bottomRowsText(emu, h, 16))
	}

	engine.ApplySync(func() { ed.HandleInput(KeyEscape) })
	engine.renderOneFrame()
	emu = emulatorFromWrites(term.Writes(), h, w)
	if emuContains(emu, "POPUP_DESC_SESSION_MGMT") || emuContains(emu, "POPUP_DESC_HELP_TOPICS") {
		t.Errorf("closing popup left stale popup lines painted on cell screen:\n%s", bottomRowsText(emu, h, 18))
	}
	if emuFindEditorLine(emu, h, "/") < 0 {
		t.Errorf("editor / line missing after closing popup:\n%s", bottomRowsText(emu, h, 10))
	}
}

func emuRowContaining(emu *TermEmulator, h int, needle string) int {
	for r := 0; r < h; r++ {
		if strings.Contains(emu.Visible(r), needle) {
			return r
		}
	}
	return -1
}

func TestSlashPopupBandArrowDownMovesSelectionWithoutChangingEditor(t *testing.T) {
	const w, h = 100, 30
	engine, term, ed := newSlashPopupBandEngine(t, w, h)

	engine.ApplySync(func() { ed.HandleInput("/") })
	engine.renderOneFrame()
	emu := emulatorFromWrites(term.Writes(), h, w)
	edRow := emuFindEditorLine(emu, h, "/")
	if edRow < 0 {
		t.Fatalf("baseline editor / line missing:\n%s", bottomRowsText(emu, h, 16))
	}
	selBefore := emuRowContaining(emu, edRow, "› ")
	if selBefore < 0 {
		t.Fatalf("no selected › marker above editor before ArrowDown:\n%s", bottomRowsText(emu, h, 16))
	}

	engine.ApplySync(func() { ed.HandleInput(KeyDown) })
	engine.renderOneFrame()
	emu = emulatorFromWrites(term.Writes(), h, w)
	edRowAfter := emuFindEditorLine(emu, h, "/")
	if edRowAfter < 0 {
		t.Fatalf("ArrowDown changed editor / text or lost editor line:\n%s", bottomRowsText(emu, h, 16))
	}
	selAfter := emuRowContaining(emu, edRowAfter, "› ")
	if selAfter < 0 || selAfter == selBefore {
		t.Errorf("ArrowDown did not move › selection row in painted band (before=%d after=%d edRow=%d):\n%s",
			selBefore, selAfter, edRowAfter, bottomRowsText(emu, h, 16))
	}
}

func bottomRowsText(emu *TermEmulator, h, n int) string {
	var b strings.Builder
	for r := max(0, h-n); r < h; r++ {
		b.WriteString(strings.TrimRight(emu.Visible(r), " "))
		b.WriteByte('\n')
	}
	return b.String()
}
