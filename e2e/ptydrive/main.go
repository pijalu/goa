// ptydrive runs a binary (goa TUI) inside a PTY, sends keystrokes, and waits
// for conditions.
//
// Usage:
//
//	ptydrive --bin <path> --dir <workdir> --log <rawlog> \
//	  [--expect <regex>] [--send "text"]... [--send-raw "bytes"]... \
//	  [--send-delay 8s] [--wait-file <glob> --wait-pattern <regex> | --wait-output <regex>] \
//	  [--timeout 15m]
//
// Exit code 0 when all steps and the optional final condition succeed, 1 on
// timeout/error, 2 on invalid flags. Raw PTY output is always written to
// --log for post-hoc inspection.
//
// --send types text rune-by-rune (so single-key consumers like Selector
// filters see one byte per input event) followed by Enter as a separate write.
// --send-raw writes the bytes as-is in one write (no trailing Enter), so escape
// sequences such as '\x1b[B' (Down) and '\x1b' (Escape) stay atomic.
// --expect waits until the given regex matches ANSI-stripped PTY output after
// the end of the previous expect match (or after the previous send started),
// so stale screen text from earlier frames never satisfies a later step.
// All three flags append to ONE ordered step list: they execute in exact
// command-line order. When only --expect/--send/--send-raw steps are given
// (no --wait-file/--wait-output), the PTY child is stopped once all steps pass.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/creack/pty"
)

const (
	runeTypeDelay  = 8 * time.Millisecond
	enterGapDelay  = 50 * time.Millisecond
	expectPoll     = 50 * time.Millisecond
	defaultStepGap = 200 * time.Millisecond
)

// sendStep is one scripted action: expect=true waits for text (a regex);
// expect=false writes text (enter appends a carriage return).
type sendStep struct {
	text   string
	enter  bool
	raw    bool
	expect bool
}

// compiledStep pairs a step with its precompiled regex (expect steps only).
type compiledStep struct {
	step sendStep
	re   *regexp.Regexp
}

// sendList collects --send / --send-raw flags into one ordered step list. The
// flag package calls Set in command-line order, so interleaved --send,
// --send-raw, and --expect flags keep their relative order.
type sendList struct {
	steps *[]sendStep
	enter bool
	raw   bool
}

func (s sendList) String() string { return fmt.Sprintf("%d steps", len(*s.steps)) }

func (s sendList) Set(v string) error {
	*s.steps = append(*s.steps, sendStep{text: v, enter: s.enter, raw: s.raw})
	return nil
}

type expectList struct {
	steps *[]sendStep
}

func (e expectList) String() string { return fmt.Sprintf("%d steps", len(*e.steps)) }

func (e expectList) Set(v string) error {
	*e.steps = append(*e.steps, sendStep{text: v, expect: true})
	return nil
}

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;?<>=!]*[a-zA-Z]|\x1b\\][^\x07]*\x07|\x1b_[^\x07]*\x07|\x1b[()][0-9A-Z]|\r")

func stripANSI(b []byte) string { return ansiRe.ReplaceAllString(string(b), "") }

func main() {
	var steps []sendStep
	bin := flag.String("bin", "", "binary to run (required)")
	dir := flag.String("dir", ".", "working directory")
	logPath := flag.String("log", "", "raw output log path (required)")
	flag.Var(sendList{&steps, true, false}, "send", "text to type (rune by rune) followed by Enter (ordered with --expect)")
	flag.Var(sendList{&steps, false, true}, "send-raw", "bytes to type as-is in one write, no Enter (ordered with --expect)")
	flag.Var(sendList{&steps, false, false}, "type", "type text rune by rune WITHOUT Enter (for selector search filters)")
	flag.Var(expectList{&steps}, "expect", "regex to wait for in new ANSI-stripped PTY output (ordered with --send)")
	sendDelay := flag.Duration("send-delay", 8*time.Second, "delay before each send (default 8s, or 200ms when --expect is used; explicit flag always wins)")
	waitFile := flag.String("wait-file", "", "glob of file(s) to poll")
	waitPattern := flag.String("wait-pattern", "", "regex to match in the polled file content")
	waitOutput := flag.String("wait-output", "", "regex to match in the TUI output (ANSI-stripped)")
	timeout := flag.Duration("timeout", 15*time.Minute, "overall timeout")
	settle := flag.Duration("settle", 0, "extra time to keep capturing PTY output after conditions complete, before graceful stop")
	flag.Parse()

	delayExplicit := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "send-delay" {
			delayExplicit = true
		}
	})

	plans, err := compileSteps(steps)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ptydrive: bad --expect:", err)
		os.Exit(2)
	}
	fileCond := *waitFile != "" && *waitPattern != ""
	if *bin == "" || *logPath == "" || (!fileCond && *waitOutput == "" && len(steps) == 0) {
		fmt.Fprintln(os.Stderr, "required: --bin --log, plus at least one of --expect/--send steps, --wait-file+--wait-pattern, or --wait-output")
		os.Exit(2)
	}
	if *waitFile != "" && *waitPattern == "" {
		fmt.Fprintln(os.Stderr, "ptydrive: --wait-file requires --wait-pattern")
		os.Exit(2)
	}

	effDelay := effectiveSendDelay(*sendDelay, delayExplicit, steps)
	if err := run(*bin, *dir, *logPath, plans, effDelay, *waitFile, *waitPattern, *waitOutput, *timeout, *settle); err != nil {
		fmt.Fprintln(os.Stderr, "ptydrive:", err)
		os.Exit(1)
	}
}

func compileSteps(steps []sendStep) ([]compiledStep, error) {
	out := make([]compiledStep, 0, len(steps))
	for _, s := range steps {
		cs := compiledStep{step: s}
		if s.expect {
			re, err := regexp.Compile(s.text)
			if err != nil {
				return nil, fmt.Errorf("%q: %w", s.text, err)
			}
			cs.re = re
		}
		out = append(out, cs)
	}
	return out, nil
}

func hasExpectSteps(steps []sendStep) bool {
	for _, s := range steps {
		if s.expect {
			return true
		}
	}
	return false
}

func effectiveSendDelay(flagDelay time.Duration, explicit bool, steps []sendStep) time.Duration {
	if explicit {
		return flagDelay
	}
	if hasExpectSteps(steps) {
		return defaultStepGap
	}
	return flagDelay
}

func run(bin, dir, logPath string, plans []compiledStep, sendDelay time.Duration, waitFile, waitPattern, waitOutput string, timeout time.Duration, settle time.Duration) error {
	absBin, err := filepath.Abs(bin)
	if err != nil {
		return err
	}
	logf, err := os.Create(logPath)
	if err != nil {
		return err
	}
	defer logf.Close()

	cmd := exec.Command(absBin)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	ptty, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 200, Rows: 50})
	if err != nil {
		return fmt.Errorf("pty start: %w", err)
	}
	defer ptty.Close()

	var stopOnce sync.Once
	var exited atomic.Bool
	stopChild := func() {
		stopOnce.Do(func() { gracefulStop(cmd, ptty, &exited) })
	}
	defer stopChild()

	var mu sync.Mutex
	var buf []byte
	go captureOutput(ptty, logf, &mu, &buf, &exited)

	re, err := compileOptional(waitPattern)
	if err != nil {
		return fmt.Errorf("bad --wait-pattern: %w", err)
	}
	outRe, err := compileOptional(waitOutput)
	if err != nil {
		return fmt.Errorf("bad --wait-output: %w", err)
	}

	deadline := time.Now().Add(timeout)
	if err := executeSteps(ptty, plans, sendDelay, &mu, &buf, &exited, deadline); err != nil {
		return withTail(&mu, &buf, err)
	}

	if waitFile == "" && outRe == nil {
		settleWait(settle, &exited, deadline)
		fmt.Println("ptydrive: all steps completed")
		return nil
	}
	if err := waitForCondition(&mu, &buf, &exited, waitFile, re, outRe, deadline); err != nil {
		return withTail(&mu, &buf, err)
	}
	settleWait(settle, &exited, deadline)
	fmt.Println("ptydrive: condition met")
	return nil
}

// settleWait keeps capturing output for settle after conditions are met so
// final differential TUI frames flush before Ctrl+C stops the child.
func settleWait(settle time.Duration, exited *atomic.Bool, deadline time.Time) {
	if settle <= 0 {
		return
	}
	end := time.Now().Add(settle)
	if end.After(deadline) {
		end = deadline
	}
	for time.Now().Before(end) {
		if exited.Load() {
			return
		}
		remaining := time.Until(end)
		step := 50 * time.Millisecond
		if remaining < step {
			step = remaining
		}
		time.Sleep(step)
	}
}

// executeSteps runs ordered expect and send steps. seen is the stripped-output
// offset beyond which the next expect matches; each send advances seen to the
// output boundary at send time so the next expect cannot match pre-send text.
func executeSteps(ptty *os.File, plans []compiledStep, sendDelay time.Duration, mu *sync.Mutex, buf *[]byte, exited *atomic.Bool, deadline time.Time) error {
	seen := 0
	for _, cs := range plans {
		if cs.step.expect {
			if err := waitExpect(mu, buf, exited, cs.re, &seen, deadline); err != nil {
				return err
			}
			continue
		}
		if err := executeSendStep(ptty, cs.step, sendDelay, mu, buf, &seen, exited, deadline); err != nil {
			return err
		}
	}
	return nil
}

func executeSendStep(ptty *os.File, s sendStep, sendDelay time.Duration, mu *sync.Mutex, buf *[]byte, seen *int, exited *atomic.Bool, deadline time.Time) error {
	if !waitOrDeadline(sendDelay, exited, deadline) {
		return errors.New("deadline or process exit before send complete")
	}
	mu.Lock()
	strippedLen := len(stripANSI(*buf))
	mu.Unlock()
	*seen = strippedLen

	if s.raw {
		if _, err := ptty.Write([]byte(s.text)); err != nil {
			return fmt.Errorf("send-raw: %w", err)
		}
		return nil
	}
	for _, r := range s.text {
		if exited.Load() || time.Now().After(deadline) {
			return errors.New("deadline or process exit while typing")
		}
		if _, err := ptty.Write([]byte(string(r))); err != nil {
			return fmt.Errorf("send: %w", err)
		}
		time.Sleep(runeTypeDelay)
	}
	if s.enter {
		time.Sleep(enterGapDelay)
		if _, err := ptty.Write([]byte("\r")); err != nil {
			return fmt.Errorf("send enter: %w", err)
		}
	}
	return nil
}

func waitExpect(mu *sync.Mutex, buf *[]byte, exited *atomic.Bool, re *regexp.Regexp, seen *int, deadline time.Time) error {
	for {
		mu.Lock()
		stripped := stripANSI(*buf)
		mu.Unlock()
		if *seen > len(stripped) {
			*seen = len(stripped)
		}
		if loc := re.FindStringIndex(stripped[*seen:]); loc != nil {
			*seen += loc[1]
			return nil
		}
		if exited.Load() {
			return fmt.Errorf("process exited while waiting for expect /%s/", re.String())
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout waiting for expect /%s/", re.String())
		}
		time.Sleep(expectPoll)
	}
}

func compileOptional(pattern string) (*regexp.Regexp, error) {
	if pattern == "" {
		return nil, nil
	}
	return regexp.Compile(pattern)
}

// captureOutput streams PTY output into the raw log and the shared buffer.
// Sets exited when the PTY reaches EOF (child terminated and master closed).
func captureOutput(ptty *os.File, logf *os.File, mu *sync.Mutex, buf *[]byte, exited *atomic.Bool) {
	chunk := make([]byte, 65536)
	for {
		n, err := ptty.Read(chunk)
		if n > 0 {
			mu.Lock()
			*buf = append(*buf, chunk[:n]...)
			mu.Unlock()
			_, _ = logf.Write(chunk[:n])
		}
		if err != nil {
			exited.Store(true)
			return
		}
	}
}

// waitForCondition polls the wait-file glob and the PTY output until either
// condition matches, the process exits, or the deadline passes.
func waitForCondition(mu *sync.Mutex, buf *[]byte, exited *atomic.Bool, waitFile string, re, outRe *regexp.Regexp, deadline time.Time) error {
	for time.Now().Before(deadline) {
		if fileConditionMet(waitFile, re) {
			return nil
		}
		if outRe != nil && outputMatches(mu, buf, outRe) {
			return nil
		}
		if exited.Load() {
			return fmt.Errorf("process exited before condition met")
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for condition")
}

func fileConditionMet(waitFile string, re *regexp.Regexp) bool {
	if waitFile == "" || re == nil {
		return false
	}
	matches, err := globAnyContains(waitFile, re)
	return err == nil && matches
}

func outputMatches(mu *sync.Mutex, buf *[]byte, re *regexp.Regexp) bool {
	mu.Lock()
	defer mu.Unlock()
	return re.MatchString(stripANSI(*buf))
}

func globAnyContains(glob string, re *regexp.Regexp) (bool, error) {
	files, err := filepath.Glob(glob)
	if err != nil || len(files) == 0 {
		return false, err
	}
	for _, f := range files {
		content, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if re.Match(content) {
			return true, nil
		}
	}
	return false, nil
}

func sleepOrDeadline(d time.Duration, deadline time.Time) bool {
	return waitOrDeadline(d, nil, deadline)
}

func waitOrDeadline(d time.Duration, exited *atomic.Bool, deadline time.Time) bool {
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if time.Now().After(deadline) {
			return false
		}
		if exited != nil && exited.Load() {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return !(exited != nil && exited.Load())
}

func gracefulStop(cmd *exec.Cmd, ptty *os.File, exited *atomic.Bool) {
	_, _ = ptty.Write([]byte{3}) // ctrl+c
	if waitProcessExit(exited, 1500*time.Millisecond) {
		_ = cmd.Wait()
		return
	}
	_, _ = ptty.Write([]byte{3})
	if waitProcessExit(exited, 1*time.Second) {
		_ = cmd.Wait()
		return
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}

func waitProcessExit(exited *atomic.Bool, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if exited.Load() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return exited.Load()
}

func withTail(mu *sync.Mutex, buf *[]byte, err error) error {
	mu.Lock()
	tail := stripANSI(*buf)
	mu.Unlock()
	if len(tail) > 3000 {
		tail = tail[len(tail)-3000:]
	}
	return fmt.Errorf("%w\n--- output tail ---\n%s", err, tail)
}
