// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import (
	"testing"
)

func BenchmarkWidth_NonASCIIRows(b *testing.B) {
	rows := []string{
		"\x1b[38;2;160;160;160m• The user is asking about profiling performance — we should measure first and then decide on next steps.\x1b[0m",
		"\x1b[3mThinking: let's check ansi.Width — it handles “quotes”, arrows →, box ▏ and π Greek letters.\x1b[0m",
		"\x1b[38;5;245m- Checking tool output for errors and warnings before proposing the next patch to the parser\x1b[0m",
	}
	for i, row := range rows {
		b.Run(string(rune('a'+i)), func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(row)))
			for n := 0; n < b.N; n++ {
				Width(row)
			}
		})
	}
}
