// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"sort"
	"strconv"
	"sync"
	"testing"
)

func TestFindBlockedCommands(t *testing.T) {
	cases := []struct {
		cmd  string
		want []string
	}{
		{"rm -rf /", []string{"rm"}},
		{"echo curl", nil},
		{"bash -c 'sudo id'", []string{"sudo"}},
		{"xargs rm", []string{"rm"}},
		{"find . -exec rm {} ;", []string{"rm"}},
		{"echo done; rm -rf x", []string{"rm"}},
		{"grep -r rm .", nil},
	}
	for _, tc := range cases {
		got := findBlockedCommands(tc.cmd, nil)
		sort.Strings(got)
		if !sliceEqual(got, tc.want) {
			t.Errorf("findBlockedCommands(%q) = %v, want %v", tc.cmd, got, tc.want)
		}
	}
}

func TestFindBlockedCommandsExtra(t *testing.T) {
	got := findBlockedCommands("custom-tool", []string{"custom-tool"})
	if len(got) != 1 || got[0] != "custom-tool" {
		t.Fatalf("expected custom-tool blocked, got %v", got)
	}
}

func sliceEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestFindBlockedCommandsExtraDoesNotMutateSharedBlocklist pins the read path's
// purity: config-supplied extras must be merged into a copy. Merging in place
// wrote to the package-level blocklist on POSIX, so two concurrent tool calls
// raced on a shared map and one call's extras leaked into every later check.
func TestFindBlockedCommandsExtraDoesNotMutateSharedBlocklist(t *testing.T) {
	before := len(blockedCommandsCommon)
	findBlockedCommands("custom-tool", []string{"custom-tool", "another-tool"})
	if after := len(blockedCommandsCommon); after != before {
		t.Fatalf("shared blocklist grew from %d to %d entries", before, after)
	}
	if _, leaked := blockedCommandsCommon["custom-tool"]; leaked {
		t.Fatal("caller-supplied extra leaked into the package-level blocklist")
	}
	// And the extra must not leak between calls either.
	findBlockedCommands("custom-tool", nil)
	if _, leaked := blockedCommandsCommon["another-tool"]; leaked {
		t.Fatal("caller-supplied extra leaked into the package-level blocklist")
	}
}

// TestFindBlockedCommandsExtraConcurrent exercises the same path from several
// goroutines: run with -race, this is the shape that used to trip the detector.
func TestFindBlockedCommandsExtraConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := "extra-" + strconv.Itoa(i)
			if got := findBlockedCommands(name, []string{name}); len(got) != 1 || got[0] != name {
				t.Errorf("goroutine %d: got %v, want [%s]", i, got, name)
			}
		}(i)
	}
	wg.Wait()
}
