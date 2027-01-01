// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
)

func numberedLines(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if i > 1 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "L%02d", i)
	}
	return b.String()
}

func summarizePlainLines(rows []string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = ansi.Strip(r)
	}
	return out
}

func joinPlain(rows []string) string {
	return strings.Join(summarizePlainLines(rows), "\n")
}

func summarizeVisualColOf(row, sub string) int {
	idx := strings.Index(row, sub)
	if idx < 0 {
		return -1
	}
	return ansi.Width(row[:idx])
}

func assertRowsExactWidth(t *testing.T, rows []string, width int) {
	t.Helper()
	for i, row := range rows {
		if got := ansi.Width(row); got != width {
			t.Errorf("row %d visible width = %d, want %d (row=%q)", i, got, width, row)
		}
		if strings.ContainsRune(row, '\r') || strings.ContainsRune(row, '\n') {
			t.Errorf("row %d contains CR/LF: %q", i, row)
		}
	}
}

// bodyRows extracts the body cell rows (excludes top border, bottom border,
// junction, and stats row) by walking rows strictly between top and junction/bottom.
func bodyRows(rows []string, hasStats bool) []string {
	if len(rows) < 2 {
		return nil
	}
	end := len(rows) - 1
	if hasStats {
		end -= 2 // junction + stats rows precede bottom border
	}
	if end < 1 {
		return nil
	}
	return rows[1:end]
}

func TestSummarizeStreamPanel_IdleRendersZeroRows(t *testing.T) {
	var c Component = NewSummarizeStreamPanel()
	p, ok := c.(*SummarizeStreamPanel)
	if !ok {
		t.Fatalf("NewSummarizeStreamPanel did not return *SummarizeStreamPanel")
	}
	if p.IsActive() {
		t.Fatal("new panel should be inactive")
	}
	for _, w := range []int{0, 10, 40, 80} {
		if got := p.Render(w); len(got) != 0 {
			t.Errorf("idle Render(%d) = %d rows, want 0", w, len(got))
		}
	}

	// Configuring stats or viewport height alone must not activate the panel.
	p.SetShowStatsLine(true)
	p.SetStatsLine("Summarizing context… ~3 tokens")
	p.SetViewportHeight(30)
	p.HandleInput("x")
	p.Invalidate()
	if p.IsActive() || len(p.Render(40)) != 0 {
		t.Fatal("stats/viewport config alone must not activate panel")
	}
}

func assertRoundedCorners(t *testing.T, top, bottom string) {
	t.Helper()
	if !strings.Contains(top, "╭") || !strings.Contains(top, "╮") {
		t.Errorf("top border missing rounded corners: %q", top)
	}
	if !strings.Contains(bottom, "╰") || !strings.Contains(bottom, "╯") {
		t.Errorf("bottom border missing rounded corners: %q", bottom)
	}
}

func TestSummarizeStreamPanel_PlaceholderBeforeFirstToken(t *testing.T) {
	p := NewSummarizeStreamPanel()
	p.SetText("")
	if !p.IsActive() {
		t.Fatal("SetText(\"\") must activate panel (stream started)")
	}
	const width = 50
	rows := p.Render(width)
	if len(rows) != 3 {
		t.Fatalf("placeholder rows = %d, want 3 (top, placeholder, bottom): %q", len(rows), summarizePlainLines(rows))
	}
	assertRowsExactWidth(t, rows, width)

	plain := summarizePlainLines(rows)
	assertRoundedCorners(t, plain[0], plain[2])
	assertPlaceholderRow(t, rows, plain)

	// First real token replaces placeholder; snapshot semantics (replace, not append).
	p.SetText("first token")
	rows = p.Render(width)
	assertRowsExactWidth(t, rows, width)
	assertTokenReplacesPlaceholder(t, rows, plain[1])
}

func assertPlaceholderRow(t *testing.T, rows, plain []string) {
	t.Helper()
	if !strings.Contains(plain[0], "Summary stream") {
		t.Errorf("title missing on top border: %q", plain[0])
	}
	if strings.Contains(joinPlain(rows), "earlier lines") {
		t.Errorf("placeholder must not report earlier lines: %q", plain[0])
	}
	if !strings.Contains(rows[1], ansi.Faint) {
		t.Errorf("placeholder row should be dim (Faint): %q", rows[1])
	}
	if strings.TrimSpace(strings.Trim(plain[1], "│ ")) == "" {
		t.Errorf("placeholder row has no text: %q", plain[1])
	}
}

func assertTokenReplacesPlaceholder(t *testing.T, rows []string, placeholderPlain string) {
	t.Helper()
	joined := joinPlain(rows)
	if !strings.Contains(joined, "first token") {
		t.Errorf("expected streamed token in body, got:\n%s", joined)
	}
	if strings.Contains(joined, strings.TrimSpace(placeholderPlain)) {
		t.Errorf("placeholder text should disappear once text arrives:\n%s", joined)
	}
}

type tailWindowCase struct {
	name     string
	text     string
	wantBody int
	wantFrom string
	wantHide string
	wantK    string
}

func TestSummarizeStreamPanel_StreamingTailWindowing(t *testing.T) {
	const width = 60
	cases := []tailWindowCase{
		{
			name:     "fits without window",
			text:     numberedLines(3),
			wantBody: 3, wantFrom: "L01", wantHide: "", wantK: "",
		},
		{
			name:     "exactly max 8",
			text:     numberedLines(8),
			wantBody: 8, wantFrom: "L01", wantHide: "", wantK: "",
		},
		{
			name:     "tail window of 8 with earlier count",
			text:     numberedLines(12),
			wantBody: 8, wantFrom: "L05", wantHide: "L04", wantK: "(+4 earlier lines)",
		},
		{
			name:     "long stream tail",
			text:     numberedLines(40),
			wantBody: 8, wantFrom: "L33", wantHide: "L32", wantK: "(+32 earlier lines)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertTailWindowCase(t, width, tc) })
	}
	t.Run("SetText updates full snapshot rather than appending", assertSnapshotReplace)
	t.Run("wraps long paragraphs before taking tail", assertWrappedTailWindow)
}

func assertTailWindowCase(t *testing.T, width int, tc tailWindowCase) {
	t.Helper()
	p := NewSummarizeStreamPanel()
	p.SetText(tc.text)
	rows := p.Render(width)
	assertRowsExactWidth(t, rows, width)
	if len(rows) != tc.wantBody+2 {
		t.Fatalf("rows = %d, want %d", len(rows), tc.wantBody+2)
	}
	assertTailWindowBody(t, rows, tc)
	assertTailWindowTitle(t, rows[0], tc.wantK, true)
}

func assertTailWindowBody(t *testing.T, rows []string, tc tailWindowCase) {
	t.Helper()
	body := summarizePlainLines(bodyRows(rows, false))
	joined := strings.Join(body, "\n")
	if !strings.Contains(joined, tc.wantFrom) {
		t.Errorf("tail missing %q:\n%s", tc.wantFrom, joined)
	}
	if tc.wantHide != "" && strings.Contains(joined, tc.wantHide) {
		t.Errorf("earlier line %q should be windowed out:\n%s", tc.wantHide, joined)
	}
}

func assertTailWindowTitle(t *testing.T, topRow, wantK string, wantBase bool) {
	t.Helper()
	title := ansi.Strip(topRow)
	if wantK != "" {
		if !strings.Contains(title, wantK) || strings.Contains(title, "(+0 earlier lines)") {
			t.Errorf("windowed title = %q, want suffix containing %q", title, wantK)
		}
		if wantBase && !strings.Contains(title, "Summary stream") {
			t.Errorf("windowed title = %q, missing base label Summary stream", title)
		}
		return
	}
	if strings.Contains(title, "earlier lines") {
		t.Errorf("unwindowed title must not show earlier lines: %q", title)
	}
}

func assertSnapshotReplace(t *testing.T) {
	t.Helper()
	p := NewSummarizeStreamPanel()
	p.SetText(numberedLines(20))
	p.SetText("alpha\nbeta")
	joined := joinPlain(p.Render(60))
	for _, want := range []string{"alpha", "beta"} {
		if !strings.Contains(joined, want) {
			t.Errorf("snapshot missing %q:\n%s", want, joined)
		}
	}
	for _, absent := range []string{"L01", "earlier lines"} {
		if strings.Contains(joined, absent) {
			t.Errorf("snapshot unexpectedly contains %q:\n%s", absent, joined)
		}
	}
}

func assertWrappedTailWindow(t *testing.T) {
	t.Helper()
	p := NewSummarizeStreamPanel()
	words := make([]string, 80)
	for i := range words {
		words[i] = fmt.Sprintf("w%d", i)
	}
	p.SetText(strings.Join(words, " ") + " finaltoken")
	const narrow = 28
	rows := p.Render(narrow)
	assertRowsExactWidth(t, rows, narrow)
	body := summarizePlainLines(bodyRows(rows, false))
	if len(body) != 8 {
		t.Fatalf("wrapped body lines = %d, want 8", len(body))
	}
	assertTailWindowTitle(t, rows[0], "earlier lines)", false)
	if !strings.Contains(strings.Join(body, " "), "finaltoken") {
		t.Errorf("tail of wrapped text missing last token: %q", body)
	}

	pWide := NewSummarizeStreamPanel()
	pWide.SetText(numberedLines(20))
	wideTitle := summarizePlainLines(pWide.Render(60)[:1])[0]
	if !strings.Contains(wideTitle, "Summary stream (+12 earlier lines)") {
		t.Errorf("wide title should contain full label and suffix: %q", wideTitle)
	}
}

func TestSummarizeStreamPanel_ViewportHeightClamping(t *testing.T) {
	const width = 60
	p := NewSummarizeStreamPanel()
	p.SetText(numberedLines(30))

	cases := []struct {
		vh       int
		wantBody int
	}{
		{0, 8},
		{120, 8},
		{30, 8},
		{24, 8},
		{21, 7},
		{15, 5},
		{9, 3},
		{6, 2},
		{3, 1},
		{2, 1},
	}
	for _, tc := range cases {
		p.SetViewportHeight(tc.vh)
		rows := p.Render(width)
		assertRowsExactWidth(t, rows, width)
		if len(rows) != tc.wantBody+2 {
			t.Errorf("SetViewportHeight(%d): rows = %d, want body %d + 2 borders = %d",
				tc.vh, len(rows), tc.wantBody, tc.wantBody+2)
		}
		if tc.vh >= 4 && len(rows) >= tc.vh {
			t.Errorf("SetViewportHeight(%d): panel rows %d >= viewport, chat squeezed to 0", tc.vh, len(rows))
		}
		body := strings.Join(summarizePlainLines(bodyRows(rows, false)), "\n")
		if !strings.Contains(body, "L30") {
			t.Errorf("SetViewportHeight(%d): tail must end at L30, got %q", tc.vh, body)
		}
		wantK := fmt.Sprintf("(+%d earlier lines)", 30-tc.wantBody)
		if tc.wantBody < 30 && !strings.Contains(summarizePlainLines(rows[:1])[0], wantK) {
			t.Errorf("SetViewportHeight(%d): title %q missing %q", tc.vh, summarizePlainLines(rows[:1])[0], wantK)
		}
	}

	// With stats visible on a short viewport, total chrome still stays bounded.
	p.SetShowStatsLine(true)
	p.SetStatsLine("Summarizing context… ~10 tokens")
	p.SetViewportHeight(12)
	rows := p.Render(width)
	assertRowsExactWidth(t, rows, width)
	if len(bodyRows(rows, true)) != 4 { // min(8, 12/3) = 4 body lines
		t.Errorf("short viewport with stats: body rows = %d, want 4 (total rows %d)", len(bodyRows(rows, true)), len(rows))
	}
	if len(rows) >= 12 {
		t.Errorf("panel height %d must stay below viewport height 12", len(rows))
	}
}

func assertSubstringsAbsent(t *testing.T, haystack string, needles []string) {
	t.Helper()
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			t.Errorf("forbidden %q found in:\n%s", needle, haystack)
		}
	}
}

func TestSummarizeStreamPanel_SanitizesANSICRControlsTabs(t *testing.T) {
	prevStrip := ansi.StripANSIEnabled()
	prevTheme := TheTheme
	t.Cleanup(func() {
		ansi.SetStripANSI(prevStrip)
		TheTheme = prevTheme
	})

	// Empty theme removes panel styling escapes so ANY escape byte in output
	// would have to come from unsanitized model text.
	TheTheme = &Theme{Name: "plain-test", Colors: map[string]ColorToken{}}
	ansi.SetStripANSI(true)

	p := NewSummarizeStreamPanel()
	payload := "\x1b[2J\x1b[H\x1b[31mRED\x1b[0m normal\rCR-tail\tTAB " +
		"\x07BEL\x00NUL\x08BS \x1b]0;evil-title\x07OSCend \x1b]52;c;cGF5bG9hZA==\x07CLIPend\nsecond line"
	p.SetText(payload)
	p.SetShowStatsLine(true)
	p.SetStatsLine("\x1b[32mstats\x1b[0m\r\nnext\tcol\x07")

	const width = 64
	rows := p.Render(width)
	assertRowsExactWidth(t, rows, width)
	assertSanitizedRowsClean(t, rows, width)

	// Even when StripANSI is disabled, Clean must not allow raw escapes through.
	ansi.SetStripANSI(false)
	p2 := NewSummarizeStreamPanel()
	p2.SetText("\x1b[31minjected\x1b[0m")
	raw2 := strings.Join(p2.Render(width), "\n")
	if strings.ContainsRune(raw2, 0x1b) || !strings.Contains(raw2, "injected") {
		t.Errorf("StripANSI=false must still prevent escape injection: %q", raw2)
	}
}

func assertSanitizedRowsClean(t *testing.T, rows []string, width int) {
	t.Helper()
	raw := strings.Join(rows, "\n")
	if strings.ContainsRune(raw, 0x1b) {
		t.Fatalf("model escape byte leaked into rendered rows: %q", raw)
	}
	forbidden := []string{"[2J", "[31m", "]0;", "evil-title", "52;c", "cGF5bG9hZA", "\x07", "\x00", "\x08", "\r", "\t"}
	assertSubstringsAbsent(t, raw, forbidden)
	assertSanitizedBodyContent(t, rows)
	assertSanitizedStatsSection(t, rows, width)
}

func assertSanitizedBodyContent(t *testing.T, rows []string) {
	t.Helper()
	plain := joinPlain(rows)
	if !strings.Contains(plain, "RED normalCR-tail") {
		t.Errorf("CR not stripped cleanly (expected normalCR-tail):\n%s", plain)
	}
	body := bodyRows(rows, true)
	if len(body) != 2 {
		t.Fatalf("expected 2 body rows, got %d: %q", len(body), summarizePlainLines(body))
	}
	bodyPlain := summarizePlainLines(body)
	// Exact layout on first body row: "│ " (2) + "RED normalCR-tail" (17) + 7 tab spaces → TAB at col 26.
	if got := summarizeVisualColOf(bodyPlain[0], "TAB"); got != 26 {
		t.Errorf("tab-expanded TAB visual column = %d, want 26 (row %q)", got, bodyPlain[0])
	}
	if !strings.Contains(bodyPlain[0], "TAB ?BEL?NUL?BS OSCend CLIPend") {
		t.Errorf("sanitized body row content mismatch: %q", bodyPlain[0])
	}
	if !strings.Contains(bodyPlain[1], "second line") {
		t.Errorf("second line missing: %q", bodyPlain[1])
	}
}

func assertSanitizedStatsSection(t *testing.T, rows []string, width int) {
	t.Helper()
	// Stats section is still exactly 3 rows (junction, single stats row, bottom)
	// even with CR/LF in stats input: LF collapses onto the one stats row.
	statsSection := summarizePlainLines(rows[len(rows)-3:])
	wantJunction := "├" + strings.Repeat("─", width-2) + "┤"
	wantBottom := "╰" + strings.Repeat("─", width-2) + "╯"
	if statsSection[0] != wantJunction || statsSection[2] != wantBottom {
		t.Errorf("stats section borders = %q, want junction/bottom", statsSection)
	}
	if !strings.Contains(statsSection[1], "stats next") {
		t.Errorf("stats row must be single sanitized line containing stats and next: %q", statsSection[1])
	}
}

func TestSummarizeStreamPanel_TabExpansionAlignment(t *testing.T) {
	p := NewSummarizeStreamPanel()
	p.SetText("a\tb\nab\tc")
	rows := p.Render(40)
	assertRowsExactWidth(t, rows, 40)
	body := summarizePlainLines(bodyRows(rows, false))
	if len(body) != 2 {
		t.Fatalf("expected 2 body rows, got %q", body)
	}
	// Row prefix "│ " = 2 visual columns, then inner 'a' at col 0, tab to col 8 → 'b' at row col 10.
	wantCol := 2 + ansi.TabWidth
	if got := summarizeVisualColOf(body[0], "b"); got != wantCol {
		t.Errorf("first tab stop visual col = %d, want %d (row %q)", got, wantCol, body[0])
	}
	// "ab" = 2 inner cols, tab expands to inner col 8 → 'c' at row col 10 on its own line.
	if got := summarizeVisualColOf(body[1], "c"); got != wantCol {
		t.Errorf("second line tab stop visual col = %d, want %d (row %q)", got, wantCol, body[1])
	}
}

func TestSummarizeStreamPanel_StatsLineVisibility(t *testing.T) {
	const width = 50
	const stats = "Summarizing context… ~42 tokens · 25.0 tok/s · 1.6s"
	wantBottom := "╰" + strings.Repeat("─", width-2) + "╯"
	wantJunction := "├" + strings.Repeat("─", width-2) + "┤"

	p := NewSummarizeStreamPanel()
	p.SetText("body text")
	p.SetShowStatsLine(true)
	p.SetStatsLine(stats)
	assertStatsSectionShown(t, p.Render(width), width, stats, wantJunction, wantBottom)

	p.SetShowStatsLine(false)
	assertStatsSectionHidden(t, p.Render(width), stats, wantBottom)

	p.SetShowStatsLine(true)
	p.SetStatsLine("")
	assertStatsSectionHidden(t, p.Render(width), stats, wantBottom)

	// SetStatsLine alone does not activate an idle panel.
	p.Clear()
	p.SetStatsLine("idle stats")
	if p.IsActive() || len(p.Render(width)) != 0 {
		t.Error("SetStatsLine must not activate an inactive panel")
	}
}

func assertStatsSectionShown(t *testing.T, rows []string, width int, stats, wantJunction, wantBottom string) {
	t.Helper()
	assertRowsExactWidth(t, rows, width)
	if len(rows) != 5 { // top + 1 body + junction + stats + bottom
		t.Fatalf("stats mode rows = %d, want 5: %q", len(rows), summarizePlainLines(rows))
	}
	tail := summarizePlainLines(rows[len(rows)-3:])
	if tail[0] != wantJunction {
		t.Errorf("junction row = %q, want %q", tail[0], wantJunction)
	}
	if !strings.Contains(tail[1], "Summarizing context… ~42 tokens") || !strings.HasPrefix(tail[1], "│") || !strings.HasSuffix(tail[1], "│") {
		t.Errorf("stats row = %q", tail[1])
	}
	if tail[2] != wantBottom {
		t.Errorf("bottom row = %q, want %q", tail[2], wantBottom)
	}
}

func assertStatsSectionHidden(t *testing.T, rows []string, stats, wantBottom string) {
	t.Helper()
	assertRowsExactWidth(t, rows, ansi.Width(rows[0]))
	if len(rows) != 3 {
		t.Fatalf("stats hidden rows = %d, want 3: %q", len(rows), summarizePlainLines(rows))
	}
	plain := summarizePlainLines(rows)
	if strings.Contains(joinPlain(rows), "├") {
		t.Errorf("unexpected junction when stats hidden:\n%s", strings.Join(plain, "\n"))
	}
	if strings.Contains(strings.Join(plain, "\n"), stats) {
		t.Errorf("stats text visible while stats section should be hidden")
	}
	if plain[2] != wantBottom {
		t.Errorf("bottom border when stats hidden = %q", plain[2])
	}
}

func TestSummarizeStreamPanel_SetStateConvenience(t *testing.T) {
	const width = 50
	p := NewSummarizeStreamPanel()
	p.SetShowStatsLine(false)
	p.SetState("state body", "state stats")
	if !p.IsActive() {
		t.Fatal("SetState should activate panel")
	}
	joined := joinPlain(p.Render(width))
	if !strings.Contains(joined, "state body") || strings.Contains(joined, "state stats") {
		t.Errorf("SetState with showStatsLine=false: %q", joined)
	}
	p.SetShowStatsLine(true)
	joined = joinPlain(p.Render(width))
	if !strings.Contains(joined, "state body") || !strings.Contains(joined, "state stats") {
		t.Errorf("SetState with showStatsLine=true: %q", joined)
	}
}

func TestSummarizeStreamPanel_ClearLifecycle(t *testing.T) {
	const width = 50
	p := NewSummarizeStreamPanel()
	p.SetShowStatsLine(true)
	p.SetViewportHeight(24)
	p.SetText(numberedLines(15))
	p.SetStatsLine("live stats")
	if len(p.Render(width)) == 0 {
		t.Fatal("panel should render rows before Clear")
	}

	p.Clear()
	if p.IsActive() {
		t.Error("IsActive() true after Clear")
	}
	if got := p.Render(width); len(got) != 0 {
		t.Errorf("Render after Clear = %d rows, want 0", len(got))
	}

	// Clear resets text and stats, keeps configured showStatsLine preference.
	p.SetText("fresh text")
	rows := p.Render(width)
	if len(rows) != 3 { // statsLine was reset to "" → no stats section
		t.Errorf("after Clear+SetText rows = %d, want 3 (stats reset): %q", len(rows), summarizePlainLines(rows))
	}
	joined := joinPlain(rows)
	if strings.Contains(joined, "L15") || strings.Contains(joined, "live stats") || !strings.Contains(joined, "fresh text") {
		t.Errorf("Clear did not reset content: %q", joined)
	}
	p.SetStatsLine("next stats")
	if !strings.Contains(joinPlain(p.Render(width)), "next stats") {
		t.Errorf("showStatsLine preference should survive Clear (next stats missing)")
	}

	p.Clear()
	p.Clear() // idempotent
	if p.IsActive() || len(p.Render(width)) != 0 {
		t.Error("repeated Clear must keep panel hidden")
	}
}

func TestSummarizeStreamPanel_BorderThemeFallback(t *testing.T) {
	prevTheme := TheTheme
	t.Cleanup(func() { TheTheme = prevTheme })

	p := NewSummarizeStreamPanel()
	p.SetText("hello border")

	TheTheme = &Theme{Name: "t1", Colors: map[string]ColorToken{
		"goa_panel_border": {Hex: "#112233"},
		"border_default":   {Hex: "#445566"},
	}}
	rows := p.Render(40)
	if !strings.Contains(rows[0], ansi.Fg("#112233")) {
		t.Errorf("expected goa_panel_border color in top row: %q", rows[0])
	}

	TheTheme = &Theme{Name: "t2", Colors: map[string]ColorToken{
		"border_default": {Hex: "#445566"},
	}}
	rows = p.Render(40)
	if !strings.Contains(rows[0], ansi.Fg("#445566")) {
		t.Errorf("expected border_default fallback in top row: %q", rows[0])
	}
	assertRowsExactWidth(t, rows, 40)

	TheTheme = &Theme{Name: "t3", Colors: map[string]ColorToken{}}
	rows = p.Render(40)
	if strings.Contains(strings.Join(rows, ""), "\x1b[38;2;0;0;0m") {
		t.Errorf("empty hex must not be passed to ansi.Fg: %q", rows[0])
	}
	assertRowsExactWidth(t, rows, 40)
}

func TestSummarizeStreamPanel_ExactWidthEveryRowAcrossWidths(t *testing.T) {
	scenarios := []struct {
		name     string
		text     string
		stats    string
		showStat bool
		vh       int
	}{
		{name: "placeholder", text: "", stats: "", showStat: false, vh: 0},
		{name: "placeholder with stats", text: "", stats: "stats", showStat: true, vh: 0},
		{
			name:     "wide runes and unbroken tokens with windowing and stats",
			text:     "你好世界🙂🙂🙂 café résumé\n" + strings.Repeat("x", 200) + "\n" + numberedLines(15),
			stats:    "Summarizing context… ~12345 tokens · 999.9 tok/s · 123.4s — very long stats footer",
			showStat: true, vh: 0,
		},
		{
			name: "short viewport clamped", text: numberedLines(30),
			stats: "s", showStat: true, vh: 9,
		},
		{
			name: "stats hidden", text: "short line",
			stats: "hidden stats", showStat: false, vh: 40,
		},
	}
	widths := []int{1, 2, 3, 4, 5, 8, 11, 12, 17, 24, 40, 80, 133}
	for _, sc := range scenarios {
		for _, w := range widths {
			p := NewSummarizeStreamPanel()
			p.SetShowStatsLine(sc.showStat)
			p.SetViewportHeight(sc.vh)
			p.SetText(sc.text)
			p.SetStatsLine(sc.stats)
			rows := p.Render(w)
			assertRowsExactWidth(t, rows, w)
		}
	}
}

func TestSummarizeStreamPanel_ConcurrentAccessRaceFree(t *testing.T) {
	p := NewSummarizeStreamPanel()
	p.SetShowStatsLine(true)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				switch id {
				case 0:
					p.SetText(fmt.Sprintf("chunk %d line1\nline2", i))
				case 1:
					p.SetStatsLine(fmt.Sprintf("stats %d", i))
					p.SetShowStatsLine(i%2 == 0)
				case 2:
					p.SetViewportHeight(10 + i%30)
					_ = p.Render(50)
				case 3:
					if i%10 == 0 {
						p.Clear()
					}
					_ = p.IsActive()
					p.Invalidate()
				}
			}
		}(g)
	}
	wg.Wait()
	_ = p.Render(40)
}
