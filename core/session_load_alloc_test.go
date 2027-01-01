// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic"
)

func writeLoadAllocFixture(t testing.TB, dir, name string, n int) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sessions", name+".jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	filler := strings.Repeat("x", 180)
	for i := 0; i < n; i++ {
		// Mix short and moderately long JSON lines plus occasional blank/invalid lines.
		if i%50 == 25 {
			if _, err := f.WriteString("\n"); err != nil {
				t.Fatal(err)
			}
		}
		line := fmt.Sprintf(`  {"type":"content","role":"assistant","text":"%s-%d","metadata":{"k":"v"}}  `+"\n", filler, i)
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestLoadSessionAvoidsPerLineCopyOverhead(t *testing.T) {
	dir := t.TempDir()
	const nLines = 3000
	writeLoadAllocFixture(t, dir, "alloc_sess", nLines)
	ss := NewSessionStore(dir)

	events, err := ss.LoadSession("alloc_sess")
	if err != nil {
		t.Fatalf("LoadSession: %v", err)
	}
	if len(events) != nLines {
		t.Fatalf("loaded %d events, want %d", len(events), nLines)
	}
	wantText := strings.Repeat("x", 180) + "-1234"
	if events[1234].Text != wantText {
		t.Fatalf("event 1234 text mismatch: got len %d want len %d", len(events[1234].Text), len(wantText))
	}

	allocs := testing.AllocsPerRun(5, func() {
		evs, err := ss.LoadSession("alloc_sess")
		if err != nil || len(evs) != nLines {
			t.Fatalf("LoadSession failed: %v len=%d", err, len(evs))
		}
	})
	perLine := allocs / nLines
	t.Logf("LoadSession allocs=%.2f per line=%.2f arena=%v", allocs, perLine, sessionDecodeUsesArena)
	// Decoding from scanner.Bytes() measures 6.01 allocs/line (8.02 under -race),
	// vs 8.01 (10.02 under -race) when copying via scanner.Text() + []byte(line).
	maxPerLine := 9.0
	if !sessionDecodeUsesArena {
		// stdlib fallback path decodes 12.004 allocs/line (identical under
		// -race); the scanner.Text()+[]byte(line) copy regression adds
		// +2 per line (~14), so 13.0 keeps a pass margin while still
		// failing the copy mistake.
		maxPerLine = 13.0
	}
	if perLine > maxPerLine {
		t.Fatalf("LoadSession allocated %.2f times per line, want <= %.1f", perLine, maxPerLine)
	}
}

func TestLoadSessionMatchesStreamingScanOnEdgeCases(t *testing.T) {
	dir := t.TempDir()
	ss := NewSessionStore(dir)
	sessDir := filepath.Join(dir, "sessions")
	if err := os.MkdirAll(sessDir, 0755); err != nil {
		t.Fatal(err)
	}
	longText := strings.Repeat("é日本\n", 70000) // > 280KB line exceeds old 64KB buffer
	longJSON := fmt.Sprintf(`{"type":"content","text":%q}`, longText)
	cases := map[string]string{
		"empty":        "",
		"only_blank":   "\n   \r\n\t\n",
		"mixed_lines":  "\n  \r\nnot json\n  {\"type\":\"content\",\"text\":\"a\"}  \r\n{bad\n{\"type\":\"user\",\"text\":\"b\"}",
		"crlf_no_tail": "{\"type\":\"content\",\"text\":\"one\"}\r\n{\"type\":\"content\",\"text\":\"two\"}",
		"long_line":    longJSON + "\n{\"type\":\"content\",\"text\":\"after\"}\n",
	}
	for name, content := range cases {
		assertLoadSessionMatchesScan(t, ss, sessDir, name, content)
	}
	if _, err := ss.LoadSession("does_not_exist"); err == nil {
		t.Fatal("LoadSession missing file must return error")
	}
	if _, err := ss.LoadSession("../escape"); err == nil {
		t.Fatal("LoadSession traversal name must return error")
	}
}

func assertLoadSessionMatchesScan(t *testing.T, ss *SessionStore, sessDir, name, content string) {
	t.Helper()
	p := filepath.Join(sessDir, name+".jsonl")
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	var scanned []agentic.OutputEvent
	_, err := ss.ScanSessionEvents(name, func(_ int, ev agentic.OutputEvent) bool {
		scanned = append(scanned, ev)
		return true
	})
	if err != nil {
		t.Fatalf("ScanSessionEvents(%s): %v", name, err)
	}
	got, err := ss.LoadSession(name)
	if err != nil {
		t.Fatalf("LoadSession(%s): %v", name, err)
	}
	if len(got) != len(scanned) {
		t.Fatalf("%s: LoadSession len %d != ScanSessionEvents len %d", name, len(got), len(scanned))
	}
	for i := range got {
		if got[i].Type != scanned[i].Type || got[i].Text != scanned[i].Text {
			t.Fatalf("%s event %d mismatch: %+v vs %+v", name, i, got[i], scanned[i])
		}
	}
}

func BenchmarkLoadSessionWholeFile(b *testing.B) {
	dir := b.TempDir()
	writeLoadAllocFixture(b, dir, "bench_sess", 8000)
	ss := NewSessionStore(dir)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		evs, err := ss.LoadSession("bench_sess")
		if err != nil || len(evs) == 0 {
			b.Fatalf("LoadSession: %v", err)
		}
	}
}
