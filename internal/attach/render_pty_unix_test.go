//go:build darwin || linux

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"io"
	"testing"

	"github.com/creack/pty"
	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/tui"
)

// TestScreenFullWidthRowOnPTY checks attach's actual VT bytes through a real
// pseudo-terminal, then compares the terminal emulator's cells with the
// server grid. This reproduces the pending-wrap failure mode on a PTY rather
// than only inspecting renderer output in a string builder.
func TestScreenFullWidthRowOnPTY(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Fatalf("open PTY: %v", err)
	}
	t.Cleanup(func() { _ = master.Close() })
	t.Cleanup(func() { _ = slave.Close() })

	const cols, rows = 10, 2
	grid := webui.NewCellGrid(cols, rows)
	grid.Process("\x1b[1;1H──────────")
	frame := webui.NewFrame(1, grid, grid.FullPatches(), grid.Title(), true)
	writer := &ptyStringWriter{Writer: slave}
	screen := NewScreen(writer, cols, rows)
	screen.Attach(frame, nil)
	if writer.err != nil {
		t.Fatalf("write PTY output: %v", writer.err)
	}
	if writer.written == 0 {
		t.Fatalf("renderer wrote no PTY bytes; patches=%+v", frame.Patches)
	}
	bytes := make([]byte, writer.written)
	if _, err := io.ReadFull(master, bytes); err != nil {
		t.Fatalf("read PTY output: %v", err)
	}
	if err := slave.Close(); err != nil {
		t.Fatalf("close PTY slave: %v", err)
	}
	emu := tui.NewTermEmulator(rows, cols)
	emu.Process(string(bytes))
	want := grid.Cells(0)
	got := normalizeCellsForTest(emu.Cells(0))
	if len(got) != len(want) {
		t.Fatalf("PTY terminal row width = %d, server row width = %d", len(got), len(want))
	}
	for col := range want {
		if got[col] != want[col] {
			t.Fatalf("PTY terminal cell %d = %+v, server cell = %+v; bytes=%q", col, got[col], want[col], bytes)
		}
	}
}

type ptyStringWriter struct {
	io.Writer
	err     error
	written int
}

func (w *ptyStringWriter) WriteString(s string) {
	var n int
	n, w.err = io.WriteString(w.Writer, s)
	w.written += n
}
