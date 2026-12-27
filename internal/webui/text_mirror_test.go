// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pijalu/goa/tui"
)

func newBlocksMirrorServer(t *testing.T, cols, rows int, defaultPlane Plane) (*Server, *VirtualTerminal) {
	t.Helper()
	vt := NewVirtualTerminal(cols, rows)
	vt.Start(func(string) {}, func() {})
	srv := NewServer(vt, cols, rows, ServerOptions{
		SessionID:  func() string { return "sess-1" },
		Plane:      defaultPlane,
		DefaultUI:  defaultPlane.String(),
		Logger:     discardLogger(),
		ChatHub:    NewHub(8),
	})
	t.Cleanup(func() { _ = srv.Close() })
	return srv, vt
}

func paintBandOnlyGrid(vt *VirtualTerminal, band []string) {
	_, rows := vt.Size()
	// Simulate renderBlocksBandWindow: blank filler above the band, band rows
	// pinned to the bottom rows of the screen.
	lines := make([]string, rows)
	start := max(0, rows-len(band))
	for i, ln := range band {
		lines[start+i] = ln
	}
	for r, ln := range lines {
		if ln != "" {
			_, _ = fmt.Fprintf(vt, "\x1b[%d;1H\x1b[K%s", r+1, ln)
		}
	}
}

func TestTextMirrorBlocksPlaneServesHeaderTranscriptAndBand(t *testing.T) {
	srv, vt := newBlocksMirrorServer(t, 80, 24, PlaneBlocks)

	// Header art + transcript blocks observed from the scene, exactly as
	// renderBandSceneFrame publishes them via ObserveScene while only the
	// band window reaches CellGrid.
	vt.ObserveScene(&tui.Scene{
		TerminalW:    80,
		TerminalH:    24,
		ChromeHeight: 3,
		BlockWidth:   80,
		Blocks: []tui.SceneBlock{
			{ID: tui.HeaderBlockID, Kind: tui.BlockHeader, Lines: []string{"\x1b[38;2;10;200;100m▄▄▄▄▄▄ goa logo\x1b[0m", "  coding-posture · high"}},
			{ID: 11, Kind: tui.BlockUser, Text: "hello from blocks user"},
			{ID: 12, Kind: tui.BlockAssistant, Text: "assistant blocks answer"},
		},
	})
	paintBandOnlyGrid(vt, []string{
		"composer draft visible in band",
		"────────────────────────────────────────",
		"status footer line",
	})

	req := httptest.NewRequest(http.MethodGet, "/s/sess-1/text", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/text status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "\x1b[") {
		t.Errorf("/text leaked ANSI escape bytes: %q", body[:min(160, len(body))])
	}
	for _, want := range []string{"▄▄▄▄▄▄ goa logo", "hello from blocks user", "assistant blocks answer", "composer draft visible in band", "status footer line"} {
		if !strings.Contains(body, want) {
			t.Errorf("/text missing %q in blocks-plane mirror:\n%s", want, body)
		}
	}
	if strings.Index(body, "assistant blocks answer") > strings.Index(body, "composer draft visible in band") {
		t.Errorf("/text transcript not ordered above band window:\n%s", body)
	}
}

func TestTextMirrorFallsBackToGridWhenCellsModeOrNoBlocks(t *testing.T) {
	// Cells plane: grid holds the full screen, blocks must not be duplicated.
	srvCells, vtCells := newBlocksMirrorServer(t, 60, 10, PlaneCells)
	vtCells.ObserveScene(&tui.Scene{
		ChromeHeight: 2,
		Blocks:       []tui.SceneBlock{{ID: 1, Kind: tui.BlockHeader, Lines: []string{"SHOULD_NOT_DUPLICATE_BLOCK"}}},
	})
	vtCells.WriteString("\x1b[1;1Hfull cells screen row")

	body := getMirrorText(t, srvCells)
	if !strings.HasPrefix(body, "full cells screen row") || strings.Contains(body, "SHOULD_NOT_DUPLICATE_BLOCK") {
		t.Errorf("cells-plane /text should return grid unchanged, got:\n%s", body)
	}

	// Blocks plane before any Scene observation (only raw ANSI painted): grid wins.
	srvRaw, vtRaw := newBlocksMirrorServer(t, 60, 10, PlaneBlocks)
	vtRaw.WriteString("\x1b[1;1Hraw ansi grid content")
	body = getMirrorText(t, srvRaw)
	if !strings.Contains(body, "raw ansi grid content") {
		t.Errorf("unobserved blocks /text should return grid content, got:\n%s", body)
	}
}

func getMirrorText(t *testing.T, srv *Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/s/sess-1/text", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/text status = %d, want 200", rec.Code)
	}
	return rec.Body.String()
}
