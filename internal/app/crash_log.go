// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/tui"
)

// crashLogFile is the destination for crash/panic diagnostics. It is set by
// setupCrashLog and is used directly by handleShutdown so a panic is persisted
// even if the stderr-tee path has not flushed yet.
var crashLogFile *os.File

// crashTeeCleanup is the stderr tee's teardown (restore fd 2, drain the pipe
// into the crash log and the terminal) captured by setupCrashLog. It doubles
// as the SYNCHRONOUS FLUSH primitive: running it guarantees that every byte
// already written to stderr has reached both the crash file and the real
// terminal before it returns.
var crashTeeCleanup func()

// crashTeeOnce makes the flush idempotent: the fatal paths may flush while
// Main's deferred cleanup later runs again (the cleanup is documented safe to
// call more than once, but the flush itself must drain exactly once).
var crashTeeOnce sync.Once

// defaultCrashLogMaxBytes bounds crash.log growth across repeated crashes.
// An oversized log is rotated once to crash.log.1 before reopening.
const defaultCrashLogMaxBytes int64 = 16 << 20 // 16 MiB

// openCrashLog opens path for append (O_APPEND — never truncating an earlier
// crash stack when a second goa starts in the same project or after a restart).
// When maxBytes > 0 and the existing file's size strictly exceeds maxBytes, it
// is renamed to path+".1" (replacing any previous rotation) first.
func openCrashLog(path string, maxBytes int64) (*os.File, error) {
	if dir := filepath.Dir(path); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	rotateCrashLogIfNeeded(path, maxBytes)
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
}

func rotateCrashLogIfNeeded(path string, maxBytes int64) {
	if maxBytes <= 0 {
		return
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() <= maxBytes {
		return
	}
	_ = os.Remove(path + ".1")
	_ = os.Rename(path, path+".1")
}

// setupCrashLog opens the crash log destination and redirects process stderr
// into a tee so both runtime fatal errors (e.g. "concurrent map writes") and
// ordinary log messages are written to disk. The returned cleanup function
// restores the original stderr and log writer; it is safe to call more than
// once.
func setupCrashLog(projectDir string) func() {
	path := crashLogPath(projectDir)
	origLog := log.Writer()
	f, err := openCrashLog(path, defaultCrashLogMaxBytes)
	if err != nil {
		log.SetOutput(origLog)
		return func() {}
	}
	crashLogFile = f
	log.SetOutput(f)
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)
	log.Printf("goa crash log started: %s", path)

	// While the full-screen TUI owns the terminal, captured stderr stays
	// off the screen (tui.OwnsScreen) — it would corrupt the frame.
	cleanup := teeStderr(f, tui.OwnsScreen)
	crashTeeCleanup = cleanup
	return func() {
		log.SetOutput(origLog)
		cleanup()
		crashLogFile = nil
	}
}

// flushStderrTee synchronously drains the stderr tee: every byte already
// written to os.Stderr reaches the crash log AND the real terminal before it
// returns. The tee forwards through a pipe + drain goroutine, so a fatal path
// that prints and immediately os.Exit(1)s would otherwise race the goroutine
// and the message would never appear anywhere the user looks (observed as a
// totally silent startup death on config load errors).
func flushStderrTee() {
	if crashTeeCleanup == nil {
		return
	}
	crashTeeOnce.Do(crashTeeCleanup)
}

// fatalExitf reports a fatal startup error and exits: the message goes to
// stderr, flushStderrTee guarantees it actually reaches the terminal and the
// crash log despite the tee's asynchronous drain, then the process exits with
// status 1. Every stderr-print + os.Exit(1) startup path must go through this
// helper — a bare os.Exit right after Fprintf(os.Stderr, ...) is exactly the
// race that silently swallowed the config error.
func fatalExitf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format, args...)
	exitAfterFlush(1)
}

// exitAfterFlush exits with code after guaranteeing that everything already
// written to stderr has reached the terminal and the crash log.
//
// The tee installed by setupCrashLog forwards through a pipe drained by a
// goroutine, so ANY print-then-exit path races that goroutine. The flag
// package's built-in help is the worst case: it writes its usage to stderr and
// calls os.Exit(0) itself, so `goa --help` printed a non-deterministic prefix
// of its own help — 6 of 63 options in one run, all of it in another, nothing
// at all on a slow terminal. Every print-then-exit path goes through this
// helper instead of calling os.Exit directly.
//
// stdout needs no flush: os.Stdout writes are synchronous syscalls.
func exitAfterFlush(code int) {
	flushStderrTee()
	os.Exit(code)
}

// writeCrashLog writes panic details directly to the crash log file. It is
// called from handleShutdown in addition to the stderr tee so the record is
// flushed even when the process is about to exit.
func writeCrashLog(r any, stack []byte) {
	if crashLogFile == nil {
		return
	}
	fmt.Fprintf(crashLogFile, "\n--- crash at %s ---\nPanic: %v\n\n%s\n",
		time.Now().Format(time.RFC3339Nano), r, stack)
}

// crashLogPath returns the crash log path. It prefers GOA_CRASH_LOG, then a
// project-local .goa/crash.log, then ~/.goa/crash.log as a fallback.
func crashLogPath(projectDir string) string {
	if env := os.Getenv("GOA_CRASH_LOG"); env != "" {
		return env
	}
	if projectDir != "" {
		return filepath.Join(projectDir, ".goa", "crash.log")
	}
	home, ok := internal.GoaHome()
	if !ok {
		return filepath.Join(".", ".goa", "crash.log")
	}
	return filepath.Join(home, ".goa", "crash.log")
}

// noOpCloser returns a cleanup that only closes the log file. Used on
// platforms where the stderr tee is not implemented.
func noOpCloser(f *os.File) func() {
	return func() { _ = f.Close() }
}

// discardWriter is a log sink that captures nothing. It is used as the
// fallback when crash log setup cannot open its file, preserving the prior
// behavior of not spamming the terminal with log output.
type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }

var _ io.Writer = discardWriter{}
