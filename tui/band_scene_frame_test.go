// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"sync"
	"testing"
)

type bandOnlyNormalTerm struct {
	*fakeTerminal
	mu            sync.Mutex
	observed      int
	publishedBand int
	lastBlocks    int
}

func (t *bandOnlyNormalTerm) ConsumesScrollback() bool { return false }
func (t *bandOnlyNormalTerm) DeferPreviewBlocks() bool { return true }

func (t *bandOnlyNormalTerm) ObserveScene(s *Scene) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.observed++
	t.lastBlocks = len(s.Blocks)
}

func (t *bandOnlyNormalTerm) ObservePreviewScene(*Scene) {}

func (t *bandOnlyNormalTerm) PublishBandScene() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.publishedBand++
}

func (t *bandOnlyNormalTerm) counts() (observed, publishedBand, lastBlocks int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.observed, t.publishedBand, t.lastBlocks
}

func emulatorFromWrites(writes []string, h, w int) *TermEmulator {
	emu := NewTermEmulator(h, w)
	for _, s := range writes {
		emu.Process(s)
	}
	return emu
}

func emuContains(emu *TermEmulator, needle string) bool {
	// TermEmulator.Visible bounds-checks rows outside its screen height.
	for r := 0; r < 100; r++ {
		if strings.Contains(emu.Visible(r), needle) {
			return true
		}
	}
	return false
}

func TestBlocksOnlyNormalFramePaintsOnlyBandAndPublishesBlocks(t *testing.T) {
	term := &bandOnlyNormalTerm{fakeTerminal: &fakeTerminal{w: 100, h: 30}}
	engine := NewTUI(term)
	cv := NewChatViewport()
	status := NewStatusMsg()
	ed := NewEditor()
	footer := NewFooter()
	status.SetTUI(engine)
	ed.SetTUI(engine)
	engine.AddChild(cv)
	engine.AddChild(status)
	engine.AddChild(ed)
	engine.AddChild(footer)
	engine.SetFocus(ed)
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	engine.RunLoops()
	defer engine.Stop()

	engine.ApplySync(func() {
		cv.AddUserMessage("TRANSCRIPT_SECRET_MARKER_42")
		ed.SetText("BAND_ECHO_INPUT")
		engine.SetBatchPreviewMode(false)
	})
	_, pubBefore, _ := term.counts()
	engine.renderOneFrame()
	_, pubAfter, lastBlocks := term.counts()
	if pubAfter <= pubBefore {
		t.Fatalf("band-only normal frame called PublishBandScene %d times, want >= 1", pubAfter-pubBefore)
	}
	if lastBlocks == 0 {
		t.Fatal("band-only normal frame exported 0 blocks via ObserveScene, want conversation blocks")
	}
	emu := emulatorFromWrites(term.Writes(), 30, 100)
	if !emuContains(emu, "BAND_ECHO_INPUT") {
		t.Fatal("chrome band input text did not reach terminal grid in band-only normal frame")
	}
	if emuContains(emu, "TRANSCRIPT_SECRET_MARKER_42") {
		t.Fatal("band-only normal frame painted transcript rows nobody reads into cell grid")
	}
}
