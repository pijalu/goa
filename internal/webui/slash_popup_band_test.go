// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/tui"
)

type slashSubmitRecorder struct {
	mu     sync.Mutex
	values []string
}

func (r *slashSubmitRecorder) add(s string) {
	r.mu.Lock()
	r.values = append(r.values, s)
	r.mu.Unlock()
}

func (r *slashSubmitRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.values...)
}

func newSlashCompletionBlocksEngine(t *testing.T, cols, rows int) (*tui.TUI, *VirtualTerminal, *overlayBlocksSink, *tui.Editor, *slashSubmitRecorder) {
	t.Helper()
	vt := NewVirtualTerminal(cols, rows)
	vt.SetPlane(PlaneBlocks)
	sink := &overlayBlocksSink{}
	vt.SetSink(sink)

	engine := tui.NewTUI(vt)
	cv := tui.NewChatViewport()
	status := tui.NewStatusMsg()
	ed := tui.NewEditor()
	footer := tui.NewFooter()
	status.SetTUI(engine)
	ed.SetTUI(engine)

	cmds := []string{"/session", "/help", "/config", "/model", "/quota", "/theme"}
	descs := map[string]string{
		"/session": "POPUP_DESC_SESSION_MGMT",
		"/help":    "POPUP_DESC_HELP_TOPICS",
		"/config":  "POPUP_DESC_CONFIG_EDIT",
		"/model":   "POPUP_DESC_MODEL_PICK",
		"/quota":   "POPUP_DESC_QUOTA_VIEW",
		"/theme":   "POPUP_DESC_THEME_SET",
	}
	cc := tui.NewCommandCompleter(cmds, descs)
	cc.SetMinThreshold(0)
	ed.SetCompleter(cc)

	rec := &slashSubmitRecorder{}
	ed.SetOnSubmit(rec.add)

	engine.AddChild(cv)
	engine.AddChild(status)
	engine.AddChild(ed)
	engine.AddChild(footer)
	engine.SetFocus(ed)
	if err := engine.Start(); err != nil {
		t.Fatalf("engine start: %v", err)
	}
	engine.RunLoops()
	t.Cleanup(func() {
		engine.Stop()
		vt.Stop()
	})

	engine.ApplySync(func() {
		cv.AddUserMessage("SLASH_BAND_TRANSCRIPT_UNIQUE_MARKER")
	})
	return engine, vt, sink, ed, rec
}

func visibleBandWindow(rows []string, chrome int) []string {
	if chrome <= 0 {
		return nil
	}
	start := len(rows) - chrome
	if start < 0 {
		start = 0
	}
	return rows[start:]
}

func bandWindowText(rows []string, chrome int) string {
	return strings.Join(visibleBandWindow(rows, chrome), "\n")
}

func bandHasTextAboveEditor(rows []string, chrome int, editorText, desc string) bool {
	win := visibleBandWindow(rows, chrome)
	edIdx, descIdx := -1, -1
	for i, ln := range win {
		if strings.TrimSpace(ln) == editorText && edIdx < 0 {
			edIdx = i
		}
		if strings.Contains(ln, desc) {
			descIdx = i
		}
	}
	return edIdx >= 0 && descIdx >= 0 && descIdx < edIdx
}

func containsEditorLine(rows []string, chrome int, want string) bool {
	for _, ln := range visibleBandWindow(rows, chrome) {
		if strings.TrimSpace(ln) == want {
			return true
		}
	}
	return false
}

func typeIntoVirtualTerminal(vt *VirtualTerminal, text string) {
	for _, r := range text {
		vt.Input(string(r))
	}
}

func baselineChromeOfPopupBand(t *testing.T, sink *overlayBlocksSink) int {
	t.Helper()
	_, ovl, chrome := pollOverlayBrowserState(sink, 2*time.Second, func(rows []string, ovl bool, chrome int) bool {
		return !ovl && chrome > 0 && !strings.Contains(bandWindowText(rows, chrome), "POPUP_DESC_")
	})
	if ovl || chrome <= 0 {
		t.Fatalf("no baseline chrome band published: ovl=%v chrome=%d", ovl, chrome)
	}
	return chrome
}

func TestBlocksSlashPopupRendersItemsInVisibleBandWindow(t *testing.T) {
	for _, mode := range []struct {
		name  string
		batch bool
	}{
		{"normal", false},
		{"batch_preview", true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			engine, vt, sink, _, _ := newSlashCompletionBlocksEngine(t, 100, 30)
			if mode.batch {
				engine.ApplySync(func() { engine.SetBatchPreviewMode(true) })
			}
			baseChrome := baselineChromeOfPopupBand(t, sink)

			typeIntoVirtualTerminal(vt, "/")
			rows, ovl, chrome := pollOverlayBrowserState(sink, 3*time.Second, func(rows []string, ovl bool, chrome int) bool {
				return !ovl && chrome > baseChrome &&
					bandHasTextAboveEditor(rows, chrome, "/", "POPUP_DESC_SESSION_MGMT") &&
					bandHasTextAboveEditor(rows, chrome, "/", "POPUP_DESC_HELP_TOPICS")
			})
			if ovl || !bandHasTextAboveEditor(rows, chrome, "/", "POPUP_DESC_SESSION_MGMT") ||
				!bandHasTextAboveEditor(rows, chrome, "/", "POPUP_DESC_HELP_TOPICS") {
				t.Fatalf("slash popup items not visible above editor in rendered bottom band window (chrome=%d baseChrome=%d ovl=%v)\nvisible window:\n%s",
					chrome, baseChrome, ovl, bandWindowText(rows, chrome))
			}

			typeIntoVirtualTerminal(vt, "se")
			rows, _, chrome = pollOverlayBrowserState(sink, 3*time.Second, func(rows []string, ovl bool, chrome int) bool {
				return bandHasTextAboveEditor(rows, chrome, "/se", "POPUP_DESC_SESSION_MGMT") &&
					!strings.Contains(bandWindowText(rows, chrome), "POPUP_DESC_CONFIG_EDIT")
			})
			if !bandHasTextAboveEditor(rows, chrome, "/se", "POPUP_DESC_SESSION_MGMT") ||
				strings.Contains(bandWindowText(rows, chrome), "POPUP_DESC_CONFIG_EDIT") {
				t.Fatalf("/se filter not reflected in visible band window (chrome=%d):\n%s",
					chrome, bandWindowText(rows, chrome))
			}
		})
	}
}

func TestBlocksSlashPopupTabAndEnterCompleteCommand(t *testing.T) {
	engine, vt, sink, ed, rec := newSlashCompletionBlocksEngine(t, 100, 30)
	_ = baselineChromeOfPopupBand(t, sink)

	typeIntoVirtualTerminal(vt, "/sess")
	_, _, _ = pollOverlayBrowserState(sink, 2*time.Second, func(rows []string, ovl bool, chrome int) bool {
		return bandHasTextAboveEditor(rows, chrome, "/sess", "POPUP_DESC_SESSION_MGMT")
	})
	vt.Input("\t")
	rows, _, chrome := pollOverlayBrowserState(sink, 3*time.Second, func(rows []string, ovl bool, chrome int) bool {
		return !strings.Contains(bandWindowText(rows, chrome), "POPUP_DESC_SESSION_MGMT") &&
			containsEditorLine(rows, chrome, "/session")
	})
	if !containsEditorLine(rows, chrome, "/session") {
		t.Fatalf("Tab did not complete /sess into /session in band window:\n%s", bandWindowText(rows, chrome))
	}

	for range 10 {
		vt.Input("\x7f")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var txt string
		engine.ApplySync(func() { txt = ed.Text() })
		if txt == "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	typeIntoVirtualTerminal(vt, "/sess")
	_, _, _ = pollOverlayBrowserState(sink, 2*time.Second, func(rows []string, ovl bool, chrome int) bool {
		return bandHasTextAboveEditor(rows, chrome, "/sess", "POPUP_DESC_SESSION_MGMT")
	})
	vt.Input("\r")
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		vals := rec.snapshot()
		if len(vals) > 0 && vals[len(vals)-1] == "/session" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	vals := rec.snapshot()
	if len(vals) == 0 || vals[len(vals)-1] != "/session" {
		t.Fatalf("Enter on /sess did not submit completed /session; submitted = %v", vals)
	}
}

func bandSelectedLineIdx(rows []string, chrome int) int {
	win := visibleBandWindow(rows, chrome)
	for i, ln := range win {
		if strings.HasPrefix(strings.TrimSpace(ln), "›") {
			return i
		}
	}
	return -1
}

func bandEditorRowIdx(rows []string, chrome int, editorText string) int {
	win := visibleBandWindow(rows, chrome)
	for i, ln := range win {
		if strings.TrimSpace(ln) == editorText {
			return i
		}
	}
	return -1
}

func bandSelectionAboveEditor(rows []string, ovl bool, chrome, notIdx int) bool {
	if ovl {
		return false
	}
	sel := bandSelectedLineIdx(rows, chrome)
	edRow := bandEditorRowIdx(rows, chrome, "/")
	return sel >= 0 && sel != notIdx && edRow >= 0 && sel < edRow
}

func TestBlocksSlashPopupArrowDownMovesHighlightWithoutChangingEditor(t *testing.T) {
	engine, vt, sink, ed, _ := newSlashCompletionBlocksEngine(t, 100, 30)
	_ = baselineChromeOfPopupBand(t, sink)

	typeIntoVirtualTerminal(vt, "/")
	rows, _, chrome := pollOverlayBrowserState(sink, 3*time.Second, func(rows []string, ovl bool, chrome int) bool {
		sel := bandSelectedLineIdx(rows, chrome)
		edRow := bandEditorRowIdx(rows, chrome, "/")
		return !ovl && sel >= 0 && edRow >= 0 && sel < edRow
	})
	selBefore := bandSelectedLineIdx(rows, chrome)
	if selBefore < 0 {
		t.Fatalf("setup: selected › line missing in band window:\n%s", bandWindowText(rows, chrome))
	}

	vt.Input("\x1b[B") // ArrowDown
	rows, _, chrome = pollOverlayBrowserState(sink, 3*time.Second, func(rows []string, ovl bool, chrome int) bool {
		return bandSelectionAboveEditor(rows, ovl, chrome, selBefore)
	})
	selAfter := bandSelectedLineIdx(rows, chrome)
	if selAfter < 0 || selAfter == selBefore || bandEditorRowIdx(rows, chrome, "/") < 0 {
		t.Fatalf("ArrowDown did not move highlight in visible band while keeping / editor (selBefore=%d selAfter=%d chrome=%d):\n%s",
			selBefore, selAfter, chrome, bandWindowText(rows, chrome))
	}
	var txt string
	engine.ApplySync(func() { txt = ed.Text() })
	if txt != "/" {
		t.Fatalf("ArrowDown changed editor text to %q, want %q", txt, "/")
	}
}

func TestBlocksSlashPopupEscapeRestoresChromeOnlyBand(t *testing.T) {
	_, vt, sink, _, _ := newSlashCompletionBlocksEngine(t, 100, 30)
	baseChrome := baselineChromeOfPopupBand(t, sink)

	typeIntoVirtualTerminal(vt, "/")
	_, _, popupChrome := pollOverlayBrowserState(sink, 3*time.Second, func(rows []string, ovl bool, chrome int) bool {
		return !ovl && bandHasTextAboveEditor(rows, chrome, "/", "POPUP_DESC_SESSION_MGMT")
	})
	if popupChrome <= baseChrome {
		t.Fatalf("expected band to extend above base chrome %d while popup open, got chrome=%d", baseChrome, popupChrome)
	}

	vt.Input("\x1b")
	rows, ovl, chrome := pollOverlayBrowserState(sink, 3*time.Second, func(rows []string, ovl bool, chrome int) bool {
		return !ovl && chrome == baseChrome && containsEditorLine(rows, chrome, "/") &&
			!strings.Contains(bandWindowText(rows, chrome), "POPUP_DESC_")
	})
	if ovl || chrome != baseChrome || strings.Contains(bandWindowText(rows, chrome), "POPUP_DESC_") {
		t.Fatalf("Escape did not restore clean chrome-only band (chrome=%d base=%d ovl=%v):\n%s",
			chrome, baseChrome, ovl, bandWindowText(rows, chrome))
	}
}
