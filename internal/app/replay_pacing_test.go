// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"
	"time"

	"github.com/pijalu/goa/tui"
)

func TestBatchPaceDurationBoundsAndFormula(t *testing.T) {
	cases := []struct {
		name  string
		work  time.Duration
		duty  float64
		maxSl time.Duration
		want  time.Duration
	}{
		{"zero_work", 0, 0.1, 200 * time.Millisecond, 0},
		{"negative_work", -time.Millisecond, 0.1, 200 * time.Millisecond, 0},
		{"zero_duty", 10 * time.Millisecond, 0, 200 * time.Millisecond, 0},
		{"negative_duty", 10 * time.Millisecond, -0.5, 200 * time.Millisecond, 0},
		{"unit_duty_no_sleep", 10 * time.Millisecond, 1.0, 200 * time.Millisecond, 0},
		{"over_unit_duty_no_sleep", 10 * time.Millisecond, 1.5, 200 * time.Millisecond, 0},
		{"no_max_sleep_cap", 10 * time.Millisecond, 0.1, 0, 0},
		{"negative_max_sleep_cap", 10 * time.Millisecond, 0.1, -time.Millisecond, 0},
		{"mid_ratio", 10 * time.Millisecond, 0.25, time.Second, 30 * time.Millisecond},
		{"tenth_ratio", 15 * time.Millisecond, 0.10, time.Second, 135 * time.Millisecond},
		{"clamped_to_max_sleep", 50 * time.Millisecond, 0.05, 100 * time.Millisecond, 100 * time.Millisecond},
	}
	for _, c := range cases {
		if got := batchPaceDuration(c.work, c.duty, c.maxSl); got != c.want {
			t.Errorf("%s: batchPaceDuration(%v, %v, %v) = %v, want %v", c.name, c.work, c.duty, c.maxSl, got, c.want)
		}
	}
}

func TestBatchReplayPacerWaitsAndAbortsOnEngineStop(t *testing.T) {
	term := &batchTestTerm{w: 80, h: 24}
	eng := tui.NewTUI(term)
	if err := eng.Start(); err != nil {
		t.Fatalf("engine Start: %v", err)
	}
	eng.RunLoops()
	defer eng.Stop()

	pacer := batchReplayPacer{duty: 0.1, maxSleep: 30 * time.Millisecond}
	start := time.Now()
	pacer.wait(eng, 5*time.Millisecond)
	if elapsed := time.Since(start); elapsed < 20*time.Millisecond {
		t.Fatalf("paced wait returned too early: %v, want >= 20ms", elapsed)
	}

	// Large pause: engine Stop closes Stopped() and must abort wait promptly.
	stoppedPacer := batchReplayPacer{duty: 0.01, maxSleep: 30 * time.Second}
	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		stoppedPacer.wait(eng, 50*time.Millisecond)
	}()
	time.Sleep(20 * time.Millisecond)
	eng.Stop()
	select {
	case <-waitDone:
	case <-time.After(1 * time.Second):
		t.Fatal("pacer wait did not abort promptly after engine Stop")
	}
}
