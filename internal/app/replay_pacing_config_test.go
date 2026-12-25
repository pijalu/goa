// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"
	"time"
)

func assertRangeCheck(t *testing.T, name string, ok bool, detail string) {
	t.Helper()
	if !ok {
		t.Fatalf("%s out of budget: %s", name, detail)
	}
}

func TestReplayEventSliceConfigBounds(t *testing.T) {
	assertRangeCheck(t, "batchReplayEventChunk",
		batchReplayEventChunk > 0 && batchReplayEventChunk <= 1000,
		"want (0, 1000] so commandLoop yields input between small slices")
	assertRangeCheck(t, "batchWarmSliceBudget",
		batchWarmSliceBudget > 0 && batchWarmSliceBudget <= 8*time.Millisecond,
		"want (0, 8ms] so warm slices never monopolize commandLoop")
	assertRangeCheck(t, "batchReplayEventDutyCycle",
		batchReplayEventDutyCycle > 0 && batchReplayEventDutyCycle <= 0.05,
		"want (0, 0.05] to keep background replay CPU well below budget")
	assertRangeCheck(t, "batchWarmDutyCycle",
		batchWarmDutyCycle > batchReplayEventDutyCycle && batchWarmDutyCycle <= 0.5,
		"want > event duty and <= 0.5 so deferred warm finishes inside settle window")
}

func TestBatchWarmAndReplayPacersRespectMaxSleep(t *testing.T) {
	if got := defaultBatchReplayPacer().duty; got != batchReplayEventDutyCycle {
		t.Fatalf("defaultBatchReplayPacer duty = %v, want %v", got, batchReplayEventDutyCycle)
	}
	warmPacer := defaultBatchWarmPacer()
	if warmPacer.duty != batchWarmDutyCycle {
		t.Fatalf("defaultBatchWarmPacer duty = %v, want %v", warmPacer.duty, batchWarmDutyCycle)
	}
	if warmPacer.maxSleep != batchReplayMaxPaceSleep {
		t.Fatalf("defaultBatchWarmPacer maxSleep = %v, want %v", warmPacer.maxSleep, batchReplayMaxPaceSleep)
	}

	for _, p := range []batchReplayPacer{defaultBatchReplayPacer(), warmPacer} {
		if d := batchPaceDuration(50*time.Millisecond, p.duty, p.maxSleep); d > batchReplayMaxPaceSleep {
			t.Fatalf("paced pause %v exceeds maxSleep %v", d, batchReplayMaxPaceSleep)
		}
	}
}
