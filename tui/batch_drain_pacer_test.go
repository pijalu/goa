// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"testing"
	"time"
)

func TestBatchDrainPaceSleepDurationScale(t *testing.T) {
	cases := []struct {
		name      string
		allowance float64
		want      time.Duration
	}{
		{"positive allowance pauses briefly", 10_000, batchDrainPause},
		{"zero allowance pauses briefly", 0, batchDrainPause},
		{"five millisecond deficit sleeps five milliseconds", -batchDrainByteRate * 0.005, 5 * time.Millisecond},
		{"twenty millisecond deficit sleeps twenty milliseconds", -batchDrainByteRate * 0.020, 20 * time.Millisecond},
		{"huge deficit capped at max pace sleep", -batchDrainByteRate * 100, batchDrainMaxPaceSleep},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := batchDrainPaceSleep(tc.allowance)
			// Allow sub-nanosecond rounding on exact ratio cases.
			diff := got - tc.want
			if diff < 0 {
				diff = -diff
			}
			if diff > 2*time.Microsecond {
				t.Fatalf("batchDrainPaceSleep(%.0f) = %v, want %v", tc.allowance, got, tc.want)
			}
		})
	}
}

func TestBatchDrainPacerBoundsNegativeDebt(t *testing.T) {
	done := make(chan struct{})
	timer := time.NewTimer(time.Millisecond)
	defer timer.Stop()

	p := batchDrainPacer{allowance: batchDrainBurstBytes, last: time.Now()}
	if !p.pace(done, timer, 8*1024*1024) {
		t.Fatal("pace returned false with open done channel")
	}
	maxDebt := -batchDrainByteRate * float64(batchDrainMaxPaceSleep) / float64(time.Second)
	if p.allowance < maxDebt-float64(batchDrainMaxBytes) {
		t.Fatalf("allowance spiraled to %.0f bytes (below bounded debt floor %.0f)", p.allowance, maxDebt)
	}
}
