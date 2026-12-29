// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import "testing"

func TestTranscriptEntryCapacityHintBounds(t *testing.T) {
	if got := transcriptEntryCapacityHint(0); got != 0 {
		t.Fatalf("hint(0) = %d, want 0", got)
	}
	if got := transcriptEntryCapacityHint(100); got != 50 {
		t.Fatalf("hint(100) = %d, want 50", got)
	}
	if got := transcriptEntryCapacityHint(1_000_000); got > 65536 {
		t.Fatalf("hint(1M) = %d, want bounded <= 65536", got)
	}
}
