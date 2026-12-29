// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import (
	"strings"
	"testing"
)

func TestSplitBodyTrailingNoAllocAndExact(t *testing.T) {
	cases := []string{
		"",
		"   ",
		"hello",
		"hello   ",
		"hello world \t ",
		"日本語  ",
		"\x1b[31mred\x1b[0m  ",
	}
	for _, s := range cases {
		allocs := testing.AllocsPerRun(100, func() {
			_, _ = splitBodyTrailing(s)
		})
		if allocs != 0 {
			t.Fatalf("splitBodyTrailing(%q) allocated %.1f times, want 0", s, allocs)
		}
		b, tr := splitBodyTrailing(s)
		if b+tr != s {
			t.Fatalf("splitBodyTrailing(%q) concatenation = %q", s, b+tr)
		}
		if strings.TrimLeft(tr, " ") != "" || strings.HasSuffix(b, " ") {
			t.Fatalf("splitBodyTrailing(%q) split wrong: body=%q trailing=%q", s, b, tr)
		}
	}
}
