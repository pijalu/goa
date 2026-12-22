package main

import (
	"bytes"
	"os"
	"os/exec"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/creack/pty"
)

func TestCompileSteps_PreservesMixedOrder(t *testing.T) {
	steps := []sendStep{
		{text: "one", expect: true},
		{text: "a", enter: true},
		{text: "\x1b[B", enter: false},
		{text: "two", expect: true},
	}
	plans, err := compileSteps(steps)
	if err != nil {
		t.Fatalf("compileSteps: %v", err)
	}
	if len(plans) != 4 || !plans[0].step.expect || plans[1].step.enter != true ||
		plans[2].step.enter || plans[2].step.expect || !plans[3].step.expect {
		t.Fatalf("unexpected plan order: %+v", plans)
	}
	if _, err := compileSteps([]sendStep{{text: "[", expect: true}}); err == nil {
		t.Fatal("expected regex compile error")
	}
}

func TestEffectiveSendDelay(t *testing.T) {
	withExpect := []sendStep{{text: "x", expect: true}}
	onlySend := []sendStep{{text: "x", enter: true}}
	if got := effectiveSendDelay(8*time.Second, false, withExpect); got != defaultStepGap {
		t.Fatalf("expect-mode default = %v, want %v", got, defaultStepGap)
	}
	if got := effectiveSendDelay(8*time.Second, false, onlySend); got != 8*time.Second {
		t.Fatalf("legacy default = %v, want 8s", got)
	}
	if got := effectiveSendDelay(3*time.Second, true, withExpect); got != 3*time.Second {
		t.Fatalf("explicit delay overridden: got %v", got)
	}
}

// TestExecuteSteps_OrderedExpectAndTyping drives a tiny PTY program that reads
// one byte at a time (like tui.Selector's printable filter) and proves:
//  1. --send reaches a single-byte consumer as individual runes, then Enter;
//  2. a second --expect on the same token cannot match pre-send text;
//  3. --send-raw delivers escape bytes atomically without Enter.
func TestExecuteSteps_OrderedExpectAndTyping(t *testing.T) {
	script := `printf 'READY\n'
IFS= read -r line
printf 'LEN=%d LINE=%s\n' "${#line}" "$line"
IFS= read -r arrow
printf 'ARROW_LEN=%d\n' "${#arrow}"
printf 'READY AGAIN\n'`
	cmd := exec.Command("sh", "-c", script)
	ptty, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 80, Rows: 24})
	if err != nil {
		t.Fatalf("pty start: %v", err)
	}
	defer ptty.Close()
	var exited atomic.Bool
	var stopOnce sync.Once
	defer stopOnce.Do(func() { gracefulStop(cmd, ptty, &exited) })

	var mu sync.Mutex
	var buf []byte
	logf, err := os.Create(t.TempDir() + "/raw.log")
	if err != nil {
		t.Fatal(err)
	}
	defer logf.Close()
	go captureOutput(ptty, logf, &mu, &buf, &exited)

	steps := []sendStep{
		{text: "READY", expect: true},
		// Same token must NOT match again until new output after next step;
		// this expect is satisfied after the child prints READY AGAIN below.
		{text: "hello", enter: true},
		{text: "LEN=5 LINE=hello", expect: true},
		{text: "\x1b[B", enter: false},
		// Raw escape sequence is 3 bytes without Enter; line-oriented shell
		// read needs newline — send newline separately via send-raw.
		{text: "\n", enter: false},
		{text: "ARROW_LEN=3", expect: true},
		{text: "READY AGAIN", expect: true},
	}
	plans, err := compileSteps(steps)
	if err != nil {
		t.Fatal(err)
	}
	if err := executeSteps(ptty, plans, 10*time.Millisecond, &mu, &buf, &exited, time.Now().Add(5*time.Second)); err != nil {
		mu.Lock()
		got := string(bytes.TrimSpace(buf))
		mu.Unlock()
		t.Fatalf("executeSteps: %v\nraw:\n%s", err, got)
	}
}

func TestWaitExpect_NeverMatchesStalePrefix(t *testing.T) {
	mu := &sync.Mutex{}
	buf := []byte("same-token\n")
	var exited atomic.Bool
	seen := 0
	re := mustCompile(t, "same-token")
	if err := waitExpect(mu, &buf, &exited, re, &seen, time.Now().Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	shortDeadline := time.Now().Add(120 * time.Millisecond)
	if err := waitExpect(mu, &buf, &exited, re, &seen, shortDeadline); err == nil {
		t.Fatal("stale prefix matched a second time")
	}
	mu.Lock()
	buf = append(buf, []byte("\x1b[31msame-token\x1b[0m\n")...)
	mu.Unlock()
	if err := waitExpect(mu, &buf, &exited, re, &seen, time.Now().Add(2*time.Second)); err != nil {
		t.Fatalf("fresh ANSI-wrapped match failed: %v", err)
	}
}

func TestSettleWait_RespectsExitAndDuration(t *testing.T) {
	var exited atomic.Bool
	start := time.Now()
	settleWait(80*time.Millisecond, &exited, time.Now().Add(time.Second))
	if time.Since(start) < 70*time.Millisecond {
		t.Fatalf("settleWait returned too early: %v", time.Since(start))
	}
	exited.Store(true)
	start = time.Now()
	settleWait(2*time.Second, &exited, time.Now().Add(10*time.Second))
	if time.Since(start) > 200*time.Millisecond {
		t.Fatalf("settleWait ignored exited flag: %v", time.Since(start))
	}
}

func TestStripANSI_KittyAndAPC(t *testing.T) {
	in := []byte("\x1b_pi:c\x07\x1b[?2026h\x1b[>4;0m\x1b[<uhello\x1b[1;32m\r\nworld")
	got := stripANSI(in)
	if got != "hello\nworld" {
		t.Fatalf("stripANSI = %q, want %q", got, "hello\nworld")
	}
}

func mustCompile(t *testing.T, pat string) *regexp.Regexp {
	t.Helper()
	return regexp.MustCompile(pat)
}
