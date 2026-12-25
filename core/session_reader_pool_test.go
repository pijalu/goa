// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestScanSessionJSONLLinesReusesPooledReader(t *testing.T) {
	payload := []byte(strings.Repeat(`{"type":"content","text":"hello world"}`, 200) + "\n")
	src := &bytes.Reader{}
	yield := func(int, []byte) bool { return true }

	// Warm any pools before measuring steady-state per-scan allocations.
	if _, err := scanSessionJSONLLines(bytes.NewReader(payload), yield); err != nil {
		t.Fatal(err)
	}
	allocs := testing.AllocsPerRun(50, func() {
		src.Reset(payload)
		if _, err := scanSessionJSONLLines(src, yield); err != nil {
			t.Error(err)
			return
		}
	})
	if allocs > 0.5 {
		t.Fatalf("scanSessionJSONLLines allocs per scan = %.2f, want < 0.5 (pooled reader buffer, no per-scan 4MB allocation)", allocs)
	}
}

func TestScanSessionJSONLLinesPoolResetAfterEarlyExit(t *testing.T) {
	longLine := strings.Repeat("x", 8192)
	firstInput := strings.NewReader(longLine + "\n" + longLine + "\nleftover-that-must-not-leak\n")

	// First scan aborts after line 1, leaving unread bytes inside the buffered
	// reader that must never leak into a later scan.
	n, err := scanSessionJSONLLines(firstInput, func(seq int, line []byte) bool {
		return seq < 1
	})
	if err != nil || n != 1 {
		t.Fatalf("early-exit scan n=%d err=%v, want n=1 err=nil", n, err)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for iter := 0; iter < 20; iter++ {
				// Alternate early-exit scans on big inputs with full scans on
				// short distinct inputs to catch cross-scan buffer leakage.
				_, _ = scanSessionJSONLLines(strings.NewReader(longLine+"\n"+longLine+"\n"), func(int, []byte) bool {
					return false
				})
				wantLines := []string{fmt.Sprintf("g%d-it%d-a", g, iter), fmt.Sprintf("g%d-it%d-b", g, iter)}
				var got []string
				seqs := 0
				gotN, scanErr := scanSessionJSONLLines(strings.NewReader(strings.Join(wantLines, "\n")+"\n"), func(seq int, line []byte) bool {
					seqs++
					got = append(got, string(line))
					return true
				})
				if scanErr != nil || gotN != 2 || seqs != 2 || len(got) != 2 || got[0] != wantLines[0] || got[1] != wantLines[1] {
					t.Errorf("scan %d mismatch: got=%q n=%d seqs=%d err=%v", g, got, gotN, seqs, scanErr)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
