// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import (
	"strings"
	"testing"

	"github.com/rivo/uniseg"
)

// refWrap and its ref* helpers are a verbatim copy of the pre-optimization Wrap
// pipeline so Wrap output can be pinned byte-for-byte across optimizations.
func refWrap(text string, width int) []string {
	if width <= 0 {
		return []string{text}
	}
	if !strings.ContainsRune(text, '\n') && Width(text) <= width {
		return []string{text}
	}
	body := strings.TrimRight(text, " ")
	trailing := text[len(body):]
	if body == "" {
		if trailing == "" {
			return []string{""}
		}
		return refWrapSpaces(trailing, width)
	}
	words := refSplitWords(body)
	if len(words) == 0 {
		return []string{body}
	}
	w := &refLineWrapper{width: width, state: &AnsiState{}}
	for i, word := range words {
		w.addWord(word, i == 0)
	}
	lines := w.result()
	if trailing != "" {
		lines = refAppendTrailingSpaces(lines, trailing, width, w.state)
	}
	return lines
}

type refLineWrapper struct {
	width     int
	lines     []string
	line      strings.Builder
	lineWidth int
	state     *AnsiState
}

func (w *refLineWrapper) addWord(word string, isFirst bool) {
	preState := w.state.GetActiveCodes()
	refUpdateStateFromSGR(w.state, word)
	ww := Width(word)
	if ww > w.width {
		w.addWideWord(word, preState)
		return
	}
	w.addFittingWord(word, ww, isFirst, preState)
}

func (w *refLineWrapper) addWideWord(word, preState string) {
	if w.lineWidth > 0 {
		w.flushLine()
	}
	broken := refBreakLongWord(word, w.width)
	chunkState := &AnsiState{}
	refUpdateStateFromSGR(chunkState, preState)
	for j, bw := range broken {
		activeBefore := chunkState.GetActiveCodes()
		refUpdateStateFromSGR(chunkState, bw)
		if j < len(broken)-1 {
			w.lines = append(w.lines, activeBefore+bw+Reset+chunkState.GetLineEndReset())
			continue
		}
		w.line.WriteString(activeBefore + bw)
		w.lineWidth = Width(bw)
	}
}

func (w *refLineWrapper) addFittingWord(word string, ww int, isFirst bool, preState string) {
	space := 0
	if !isFirst {
		space = 1
	}
	if w.lineWidth+space+ww > w.width && w.lineWidth > 0 {
		w.line.WriteString(w.state.GetLineEndReset())
		w.lines = append(w.lines, w.line.String())
		w.line.Reset()
		w.line.WriteString(preState)
		w.lineWidth = 0
		space = 0
	}
	if space > 0 {
		w.line.WriteString(" ")
		w.lineWidth++
	}
	w.line.WriteString(word)
	w.lineWidth += ww
}

func (w *refLineWrapper) flushLine() {
	if w.lineWidth > 0 {
		w.lines = append(w.lines, w.line.String())
		w.line.Reset()
		w.lineWidth = 0
	}
}

func (w *refLineWrapper) result() []string {
	if w.line.Len() > 0 {
		w.lines = append(w.lines, w.line.String())
	}
	return w.lines
}

func refWrapSpaces(text string, width int) []string {
	var lines []string
	var line strings.Builder
	lineWidth := 0
	for _, ch := range text {
		if ch != ' ' {
			continue
		}
		if lineWidth+1 > width {
			if line.Len() > 0 {
				lines = append(lines, line.String())
			}
			line.Reset()
			lineWidth = 0
		}
		line.WriteRune(ch)
		lineWidth++
	}
	if line.Len() > 0 {
		lines = append(lines, line.String())
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

func refAppendTrailingSpaces(lines []string, trailing string, width int, state *AnsiState) []string {
	if len(lines) == 0 {
		lines = append(lines, "")
	}
	lastIdx := len(lines) - 1
	var cur strings.Builder
	cur.WriteString(lines[lastIdx])
	curWidth := Width(lines[lastIdx])
	preState := state.GetActiveCodes()
	for _, ch := range trailing {
		if ch != ' ' {
			continue
		}
		if curWidth+1 > width {
			cur.WriteString(state.GetLineEndReset())
			lines[lastIdx] = cur.String()
			cur.Reset()
			cur.WriteString(preState)
			curWidth = 0
			lines = append(lines, "")
			lastIdx = len(lines) - 1
		}
		cur.WriteRune(ch)
		curWidth++
	}
	if cur.Len() > 0 {
		lines[lastIdx] = cur.String()
	}
	return lines
}

func refSplitWords(text string) []string {
	var words []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	for _, seg := range splitAnsiSegments(text) {
		if seg.esc {
			cur.WriteString(seg.text)
			continue
		}
		for _, ch := range seg.text {
			if ch == ' ' {
				flush()
				continue
			}
			cur.WriteRune(ch)
		}
	}
	flush()
	return words
}

func refBreakLongWord(word string, width int) []string {
	var chunks []string
	var chunk strings.Builder
	cw := 0
	for _, seg := range splitAnsiSegments(word) {
		if seg.esc {
			chunk.WriteString(seg.text)
			continue
		}
		gr := uniseg.NewGraphemes(seg.text)
		for gr.Next() {
			cluster := gr.Str()
			clusterWidth := clusterBaseWidth(cluster)
			if cw > 0 && cw+clusterWidth > width {
				chunks = append(chunks, chunk.String())
				chunk.Reset()
				cw = 0
			}
			chunk.WriteString(cluster)
			cw += clusterWidth
		}
	}
	if chunk.Len() > 0 {
		chunks = append(chunks, chunk.String())
	}
	return chunks
}

func refEscapeLen(s string, i int) int {
	if i+1 >= len(s) {
		return 0
	}
	var end int
	switch s[i+1] {
	case '[':
		end = scanCSI(s, i+2)
	case ']':
		end = scanOSC(s, i+2)
	default:
		return 0
	}
	if end > 0 {
		return end - i
	}
	return 0
}

func refUpdateStateFromSGR(state *AnsiState, s string) {
	for i := 0; i < len(s); {
		if s[i] != '\x1b' {
			i++
			continue
		}
		consumed := refEscapeLen(s, i)
		if consumed > 0 {
			state.Process(s[i : i+consumed])
			i += consumed
		} else {
			i++
		}
	}
}

var wrapCorpusFragments = []string{
	"a", "word", "longwordthatwrapsacrossseveralphysicalrows", " ", "  ", "   ",
	"\t", "\n", "\r", "é", "—", "日本語", "👨\u200d👩\u200d👧", "e\u0301", "\u0600",
	Bold, Fg("#ff0000"), Reset, "\x1b[4m", "\x1b[24m", "\x1b[38;5;196m", "\x1b]8;;https://ex.test/a b\x07", "\x1b]8;;\x07",
	"\x1b[ 1m", "\x1b[", "\x1b", "\x1b]0;title\x07", "\xff", "…", "•",
}

func TestWrapMatchesReferenceOnEdgeCorpus(t *testing.T) {
	widths := []int{0, 1, 2, 3, 5, 8, 13, 20, 40, 80}
	baseCases := []string{
		"", "   ", "     ", "hello world", "  leading and trailing  ",
		"a  b   c    d", "word   ", Bold + "hello world foo bar" + Reset + " baz",
		"supercalifragilistic", "\x1b]8;;https://ex.test/a b\x1b\\link text here more words\x1b]8;;\x1b\\",
	}
	for _, s := range baseCases {
		for _, w := range widths {
			assertWrapMatchesRef(t, s, w)
		}
	}
	seed := uint32(123456789)
	next := func(n int) int {
		seed ^= seed << 13
		seed ^= seed >> 17
		seed ^= seed << 5
		return int(seed % uint32(n))
	}
	for i := 0; i < 6000; i++ {
		var sb strings.Builder
		for n := next(18); n > 0; n-- {
			sb.WriteString(wrapCorpusFragments[next(len(wrapCorpusFragments))])
		}
		in := sb.String()
		w := 1 + next(60)
		if i%3 == 0 {
			w = widths[next(len(widths))]
		}
		assertWrapMatchesRef(t, in, w)
	}
}

func assertWrapMatchesRef(t *testing.T, in string, w int) {
	t.Helper()
	got := Wrap(in, w)
	want := refWrap(in, w)
	if len(got) != len(want) {
		t.Fatalf("Wrap(%q, %d) len = %d (%q), want %d (%q)", in, w, len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Wrap(%q, %d) line %d = %q, want %q (full got %q)", in, w, i, got[i], want[i], got)
		}
	}
}

func TestWrapPlainAndStyledAllocationBudget(t *testing.T) {
	plain := "The profiling run shows that replay spends most of its CPU time rebuilding markdown paragraphs and measuring unicode widths repeatedly."
	styled := Fg("#d0d0d0") + "The profiling run shows that replay spends most of its CPU time rebuilding markdown paragraphs and measuring widths." + Reset

	// Plain wrapping prose must not allocate per-word builders or segment slices.
	plainAllocs := testing.AllocsPerRun(200, func() { Wrap(plain, 80) })
	if plainAllocs > 12 {
		t.Errorf("Wrap(plain wrapping prose) allocs = %.1f, want <= 12", plainAllocs)
	}
	styledAllocs := testing.AllocsPerRun(200, func() { Wrap(styled, 80) })
	if styledAllocs > 22 {
		t.Errorf("Wrap(styled wrapping prose) allocs = %.1f, want <= 22", styledAllocs)
	}
}

func BenchmarkWrap_Paragraphs(b *testing.B) {
	plain := "The profiling run shows that replay spends most of its CPU time rebuilding markdown paragraphs and measuring unicode widths repeatedly."
	styled := Fg("#d0d0d0") + "The profiling run shows that replay spends most of its CPU time rebuilding markdown paragraphs and measuring widths." + Reset
	short := Fg("#d0d0d0") + "short bullet line" + Reset
	b.Run("plain_wrap", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			Wrap(plain, 80)
		}
	})
	b.Run("styled_wrap", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			Wrap(styled, 80)
		}
	})
	b.Run("short_no_wrap", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			Wrap(short, 80)
		}
	})
}
