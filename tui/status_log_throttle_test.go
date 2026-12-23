// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"log"
	"strings"
	"sync"
	"testing"
	"time"
)

// statusLogBuffer is a concurrency-safe log.Writer for counting StatusMsg log lines.
type statusLogBuffer struct {
	mu    sync.Mutex
	lines []string
}

func (b *statusLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, string(p))
	return len(p), nil
}

func (b *statusLogBuffer) countContaining(substr string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, line := range b.lines {
		if strings.Contains(line, substr) {
			n++
		}
	}
	return n
}

func captureStatusLogs(t *testing.T) (*statusLogBuffer, func()) {
	t.Helper()
	buf := &statusLogBuffer{}
	prev := log.Writer()
	log.SetOutput(buf)
	restore := func() { log.SetOutput(prev) }
	t.Cleanup(restore)
	return buf, restore
}

func TestStatusMsg_LogRateLimitAndEquality(t *testing.T) {
	t.Run("same_text_no_frame_change_or_log", testStatusShowSameTextIdempotent)
	t.Run("alternating_labels_rate_limited_log", testStatusAlternatingLabelsRateLimited)
	t.Run("session_ended_ignored_logs_bounded", testStatusSessionEndedIgnoredBounded)
}

func TestStatusMsg_LogRateLimitFakeClock(t *testing.T) {
	base := time.Unix(30_000, 0)
	now := base
	logs := 0
	sm := NewStatusMsg()
	sm.now = func() time.Time { return now }
	sm.logf = func(_ string, _ ...any) { logs++ }

	for i := 0; i < 200; i++ {
		if i%2 == 0 {
			sm.Show("label-a")
		} else {
			sm.Show("label-b")
		}
	}
	if logs != 1 {
		t.Errorf("logs at fixed fake time after 400 alternating Show calls = %d, want 1", logs)
	}

	now = base.Add(999 * time.Millisecond)
	sm.Show("label-c")
	if logs != 1 {
		t.Errorf("logs before 1s window elapsed = %d, want 1", logs)
	}
	now = base.Add(1001 * time.Millisecond)
	sm.Show("label-d")
	if logs != 2 {
		t.Errorf("logs after 1s window elapsed = %d, want 2", logs)
	}

	now = base.Add(10 * time.Second)
	sm.Show("label-d")
	sm.Show("label-d")
	if logs != 2 {
		t.Errorf("logs for identical text after window elapsed = %d, want still 2 (equality guard)", logs)
	}
}

func testStatusShowSameTextIdempotent(t *testing.T) {
	buf, restore := captureStatusLogs(t)
	sm := NewStatusMsg()
	frames := 0
	sm.SetOnFrameChange(func() { frames++ })

	sm.Show("coder thinking...")
	sm.Show("coder thinking...")
	sm.Show("coder thinking...")
	restore()

	if frames != 1 {
		t.Errorf("onFrameChange calls for identical text = %d, want 1 (equality guard)", frames)
	}
	if got := buf.countContaining("[StatusMsg] Show"); got > 1 {
		t.Errorf("Show log lines for identical text = %d, want <= 1", got)
	}
	if sm.Text() != "coder thinking..." || !sm.IsVisible() {
		t.Errorf("status text/visibility = %q/%v, want coder thinking.../true", sm.Text(), sm.IsVisible())
	}
}

func testStatusAlternatingLabelsRateLimited(t *testing.T) {
	buf, restore := captureStatusLogs(t)
	sm := NewStatusMsg()

	for i := 0; i < 200; i++ {
		if i%2 == 0 {
			sm.Show("agentA thinking...")
		} else {
			sm.Show("agentB thinking...")
		}
	}
	restore()

	if got := buf.countContaining("[StatusMsg] Show"); got > 2 {
		t.Errorf("StatusMsg Show log lines for 200 alternating chunks = %d, want <= 2 (rate-limited <=1/sec)", got)
	}
	if sm.Text() != "agentB thinking..." {
		t.Errorf("final status text = %q, want %q", sm.Text(), "agentB thinking...")
	}
	if !sm.IsVisible() {
		t.Error("status not visible after Show alternations")
	}
}

func testStatusSessionEndedIgnoredBounded(t *testing.T) {
	buf, restore := captureStatusLogs(t)
	sm := NewStatusMsg()
	sm.SessionEnd()

	for i := 0; i < 50; i++ {
		sm.Show("late chunk")
	}
	restore()

	if got := buf.countContaining("ignored: sessionEnded=true"); got > 1 {
		t.Errorf("sessionEnded Show log lines for 50 late calls = %d, want <= 1 (rate-limited)", got)
	}
	if sm.IsVisible() || sm.Text() != "" {
		t.Errorf("status resurrected after SessionEnd: text=%q visible=%v", sm.Text(), sm.IsVisible())
	}
}
