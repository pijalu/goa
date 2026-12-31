// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
)

// TestRenderInlineEscapes_KeepsWindowsPathBackslashes pins CommonMark escaping:
// a backslash only escapes ASCII punctuation, so Windows path separators inside
// a letter run stay literal (export goa-export-20261231-174109 rendered
// C:\Users\asicalug\goa\tui\keys.go as C:Usersasicaluggoatuikeys.go).
func TestRenderInlineEscapes_KeepsWindowsPathBackslashes(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"windows path", `C:\Users\asicalug\goa\tui\keys.go`, `C:\Users\asicalug\goa\tui\keys.go`},
		{"windows path in prose", `see C:\Program Files\goa\config.yaml now`, `see C:\Program Files\goa\config.yaml now`},
		{"escaped punctuation still unescapes", `\*not italic\* and \_x\_`, `*not italic* and _x_`},
		{"escaped bracket", `\[label\]`, `[label]`},
		{"escaped backslash", `C:\\server`, `C:\server`},
		{"trailing backslash", `path\`, `path\`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := renderInlineEscapes(tt.in); got != tt.want {
				t.Errorf("renderInlineEscapes(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestRenderInline_KeepsWindowsPathBackslashes is the same contract through the
// public inline renderer, so the escape pass cannot be bypassed by a future
// reordering of renderInline's pipeline.
func TestRenderInline_KeepsWindowsPathBackslashes(t *testing.T) {
	out := renderInline(`open C:\Users\me\proj\main.go please`, TheTheme)
	plain := stripANSI(out)
	if !strings.Contains(plain, `C:\Users\me\proj\main.go`) {
		t.Errorf("Windows path lost its backslashes: %q", plain)
	}
}
