// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// refStateProcess is the original strings.Split-based Process implementation,
// pinned independently of the byte-scanning implementation.
func refStateProcess(a *AnsiState, seq string) {
	if !strings.HasPrefix(seq, "\x1b[") || !strings.HasSuffix(seq, "m") {
		if strings.HasPrefix(seq, "\x1b]8;") {
			a.processHyperlink(seq)
		}
		return
	}
	params := seq[2 : len(seq)-1]
	if params == "" {
		a.reset()
		return
	}
	parts := strings.Split(params, ";")
	for i := 0; i < len(parts); i++ {
		refHandleSGRPart(a, parts, &i)
	}
}

func refHandleSGRPart(a *AnsiState, parts []string, i *int) {
	if fn, ok := sgrHandlers[parts[*i]]; ok {
		fn(a)
		return
	}
	switch parts[*i] {
	case "38":
		a.fgColor = refConsumeColorPart(parts, i)
	case "48":
		a.bgColor = refConsumeColorPart(parts, i)
	case "58":
		a.ulColor = refConsumeColorPart(parts, i)
	}
}

func refConsumeColorPart(parts []string, idx *int) string {
	if *idx+1 >= len(parts) {
		return ""
	}
	sub := parts[*idx+1]
	switch sub {
	case "5":
		if *idx+2 < len(parts) {
			result := parts[*idx] + ";5;" + parts[*idx+2]
			*idx += 2
			return result
		}
	case "2":
		if *idx+4 < len(parts) {
			result := parts[*idx] + ";2;" + parts[*idx+2] + ";" + parts[*idx+3] + ";" + parts[*idx+4]
			*idx += 4
			return result
		}
	}
	return ""
}

func refActiveCodes(a *AnsiState) string {
	var parts []string
	for _, f := range []struct {
		on   bool
		code string
	}{{a.bold, "1"}, {a.dim, "2"}, {a.italic, "3"}, {a.underline, "4"},
		{a.blink, "5"}, {a.inverse, "7"}, {a.hidden, "8"}, {a.strikethrough, "9"}} {
		if f.on {
			parts = append(parts, f.code)
		}
	}
	if a.fgColor != "" {
		parts = append(parts, a.fgColor)
	}
	if a.bgColor != "" {
		parts = append(parts, a.bgColor)
	}
	if a.ulColor != "" {
		parts = append(parts, a.ulColor)
	}
	var sgr string
	if len(parts) > 0 {
		sgr = "\x1b[" + strings.Join(parts, ";") + "m"
	}
	if a.hyperlinkURL == "" {
		return sgr
	}
	return fmt.Sprintf("\x1b]8;;%s\x07", a.hyperlinkURL) + sgr
}

func refLineEndReset(a *AnsiState) string {
	var resets []string
	if a.underline {
		resets = append(resets, "\x1b[24m")
	}
	if a.hyperlinkURL != "" {
		resets = append(resets, "\x1b]8;;\x07")
	}
	return strings.Join(resets, "")
}

func TestAnsiStateProcessMatchesSplitReferenceOnEdgeCases(t *testing.T) {
	seqs := []string{
		"", "\x1b[m", "\x1b[0m", "\x1b[;m", "\x1b[;;m", "\x1b[1;;4m", "\x1b[1;m",
		"\x1b[38m", "\x1b[38;m", "\x1b[38;5m", "\x1b[38;5;m", "\x1b[38;5;123m",
		"\x1b[38;2m", "\x1b[38;2;1m", "\x1b[38;2;1;2m", "\x1b[38;2;1;2;3m",
		"\x1b[38;2;1;2;3;4;48;2;9;8;7m", "\x1b[38;3;5;1m", "\x1b[48;4;5;200m",
		"\x1b[58;5;99m", "\x1b[58;2;1;2;3m", "\x1b[38;5;200;48;2;10;20;30;58;5;7m",
		"\x1b[38;5;5;5m", "\x1b[38;2;2;2;2;2m", "\x1b[0;38;5;12;38;2;255;0;128;22;39m",
		"\x1b[2K", "\x1b[1;2H", "\x1b]8;;https://example.com\x07", "\x1b]8;;https://x\x1b\\",
		"\x1b]8;;\x07", "\x1b]8;id=1;https://u?a=1;b=2\x07", "\x1b]8nosemi\x07",
		"\x1b[" + strings.Repeat("1;", 80) + "38;5;77m",
	}
	toks := []string{"", "0", "1", "4", "5", "22", "39", "49", "59", "38", "48", "58", "2", "255", "0", "12", "999", "abc", ";"}
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < 12000; i++ {
		n := rng.Intn(12)
		parts := make([]string, n)
		for j := range parts {
			parts[j] = toks[rng.Intn(len(toks))]
		}
		seqs = append(seqs, "\x1b["+strings.Join(parts, ";")+"m")
	}
	for idx, seq := range seqs {
		var got, want AnsiState
		// Pre-seed state so resets/merges are also compared from non-default.
		seed := "\x1b[1;4;38;5;12;48;2;1;2;3;58;5;9m\x1b]8;;http://seed\x07"
		got.Process(seed)
		want.Process(seed)
		refStateProcess(&want, seq)
		got.Process(seq)
		if got != want {
			t.Fatalf("seq %d %q state mismatch:\n got %+v\nwant %+v", idx, seq, got, want)
		}
		if g, w := got.GetActiveCodes(), refActiveCodes(&want); g != w {
			t.Fatalf("seq %d %q GetActiveCodes = %q, want %q", idx, seq, g, w)
		}
		if g, w := got.GetLineEndReset(), refLineEndReset(&want); g != w {
			t.Fatalf("seq %d %q GetLineEndReset = %q, want %q", idx, seq, g, w)
		}
	}
}

func TestAnsiStateHotMethodsAllocationBudget(t *testing.T) {
	seqs := []string{"\x1b[38;5;123m", "\x1b[1;4;48;2;10;20;30m", "\x1b[0m", "\x1b[22;39m"}
	for _, s := range seqs {
		st := &AnsiState{}
		allocs := testing.AllocsPerRun(500, func() {
			st.Process(s)
		})
		if allocs != 0 {
			t.Errorf("Process(%q) allocs = %.2f, want 0", s, allocs)
		}
	}

	var def AnsiState
	if got := testing.AllocsPerRun(500, func() { _ = def.GetActiveCodes() }); got != 0 {
		t.Errorf("default GetActiveCodes allocs = %.2f, want 0", got)
	}
	if got := testing.AllocsPerRun(500, func() { _ = def.GetLineEndReset() }); got != 0 {
		t.Errorf("default GetLineEndReset allocs = %.2f, want 0", got)
	}

	styled := &AnsiState{}
	styled.Process("\x1b[1;4;38;5;123;48;2;10;20;30m")
	if got := testing.AllocsPerRun(500, func() { _ = styled.GetActiveCodes() }); got > 1 {
		t.Errorf("styled GetActiveCodes allocs = %.2f, want <= 1", got)
	}
	if got := testing.AllocsPerRun(500, func() { _ = styled.GetLineEndReset() }); got != 0 {
		t.Errorf("underline-only GetLineEndReset allocs = %.2f, want 0", got)
	}

	withLink := styled
	withLink.Process("\x1b]8;;https://example.com/some/longer/path\x07")
	if got := testing.AllocsPerRun(500, func() { _ = withLink.GetLineEndReset() }); got != 0 {
		t.Errorf("hyperlink GetLineEndReset allocs = %.2f, want 0", got)
	}
}
