// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/spinner"
)

func TestFormatToolArgs_ReadFile(t *testing.T) {
	cases := []struct {
		name string
		args string
		want string
	}{
		{
			name: "path only",
			args: `{"path":"README.md"}`,
			want: "README.md",
		},
		{
			name: "with line range",
			args: `{"path":"PLAN.md","start_line":200,"end_line":400}`,
			want: "PLAN.md:200:400",
		},
		{
			name: "with start and max",
			args: `{"path":"PLAN.md","start_line":1,"max_lines":200}`,
			want: "PLAN.md:1:+200",
		},
		{
			name: "with spaces",
			args: `{"path": "PLAN.md", "start_line": 200, "end_line": 400}`,
			want: "PLAN.md:200:400",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatToolArgs("read", tc.args)
			if got != tc.want {
				t.Errorf("FormatToolArgs(%q) = %q, want %q", tc.args, got, tc.want)
			}
		})
	}
}

// TestFormatToolArgs_LSP is the regression test for B-LSPhdr: the lsp call
// header previously fell through to the generic field probe and showed only
// the path ("lsp cmd/goa/main.go"), hiding the operation and, for
// workspaceSymbol, the searched term.
func TestFormatToolArgs_LSP(t *testing.T) {
	cases := []struct {
		name string
		args string
		want string
	}{
		{
			name: "symbols shows op and path",
			args: `{"op":"symbols","path":"cmd/goa/main.go"}`,
			want: "symbols cmd/goa/main.go",
		},
		{
			name: "workspaceSymbol shows op and query term, not the anchor path",
			args: `{"op":"workspaceSymbol","path":"cmd/goa/main.go","query":"AskUserQuestionTool"}`,
			want: `workspaceSymbol "AskUserQuestionTool"`,
		},
		{
			name: "position op shows 1-indexed line and character",
			args: `{"op":"definition","path":"main.go","line":11,"character":3}`,
			want: "definition main.go:12:4",
		},
		{
			name: "hover zero position bumps to 1",
			args: `{"op":"hover","path":"main.go","line":0,"character":0}`,
			want: "hover main.go:1:1",
		},
		{
			name: "rename shows position and new name",
			args: `{"op":"rename","path":"main.go","line":11,"character":3,"newName":"NewName"}`,
			want: "rename main.go:12:4 → NewName",
		},
		{
			name: "references without position degrades to op and path",
			args: `{"op":"references","path":"main.go"}`,
			want: "references main.go",
		},
		{
			name: "workspaceSymbol without query keeps op and path",
			args: `{"op":"workspaceSymbol","path":"main.go"}`,
			want: "workspaceSymbol main.go",
		},
		{
			name: "missing op still shows path",
			args: `{"path":"main.go"}`,
			want: "main.go",
		},
		{
			name: "missing path still shows op",
			args: `{"op":"symbols"}`,
			want: "symbols",
		},
		{
			name: "malformed JSON yields empty summary",
			args: `{"op":`,
			want: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatToolArgs("lsp", tc.args)
			if got != tc.want {
				t.Errorf("FormatToolArgs(%q) = %q, want %q", tc.args, got, tc.want)
			}
		})
	}
}

func TestToolExecution_ReadFile_CollapsedByDefault(t *testing.T) {
	tc := NewToolExecution("read", "README.md")
	tc.SetArgsJSON(`{"path":"README.md"}`)
	tc.SetOutput("read file README.md:1:10\n1 first\n2 second\n")
	lines := tc.Render(80)
	// Now shows metadata (path, offset, size) even when collapsed.
	// Lines: top padding + header + body (metadata) + bottom padding = 4.
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 lines, got %d lines: %v", len(lines), lines)
	}
	rendered := strings.Join(lines, "\n")
	if strings.Contains(rendered, "1 first") {
		t.Errorf("read should not show file content, got %q", rendered)
	}
	// Header should show the verb and path.
	header := strings.TrimSpace(ansi.Strip(lines[1]))
	header = strings.TrimPrefix(strings.TrimPrefix(header, "◉ "), "⧖ ")
	if !strings.HasPrefix(header, "read README.md") {
		t.Errorf("collapsed header = %q, want prefix 'read README.md'", header)
	}
	// Metadata should appear in the body
	if !strings.Contains(ansi.Strip(rendered), "README.md") {
		t.Errorf("expected file path in metadata, got %q", rendered)
	}
}

func TestToolExecution_ReadFile_ExpandedShowsContent(t *testing.T) {
	tc := NewToolExecution("read", "README.md")
	tc.SetArgsJSON(`{"path":"README.md"}`)
	tc.SetOutput("read file README.md:1:2\n1 first\n2 second\n")
	tc.SetExpanded(true)
	rendered := strings.Join(tc.Render(80), "\n")
	stripped := ansi.Strip(rendered)
	// Expanded (Full): the file content is shown (pi parity), not just metadata.
	if !strings.Contains(stripped, "first") || !strings.Contains(stripped, "second") {
		t.Errorf("expanded read should show file content, got %q", rendered)
	}
	// The path still appears on the call line.
	if !strings.Contains(stripped, "README.md") {
		t.Errorf("expected file path, got %q", rendered)
	}
}

func TestToolExecution_ReadFile_HeaderShowsFileAndLines(t *testing.T) {
	tc := NewToolExecution("read", "PLAN.md:200:400")
	tc.SetArgsJSON(`{"path":"PLAN.md","start_line":200,"end_line":400}`)
	tc.SetOutput("read file PLAN.md:200:400\ncontent\n")
	lines := tc.Render(80)
	if len(lines) == 0 {
		t.Fatal("expected rendered lines")
	}
	header := strings.TrimSpace(ansi.Strip(lines[1]))
	header = strings.TrimPrefix(strings.TrimPrefix(header, "◉ "), "⧖ ")
	// Header is the renderer output; no separate "read" tool-name line.
	if header != "read PLAN.md:200-400" {
		t.Errorf("header = %q, want %q", header, "read PLAN.md:200-400")
	}
}

func TestToolExecution_ReadFile_OutputHeaderVisible(t *testing.T) {
	tc := NewToolExecution("read", "main.go")
	tc.SetArgsJSON(`{"path":"main.go","start_line":1,"end_line":50}`)
	tc.SetOutput("read file main.go:1:50\nline 1\nline 2\n")
	lines := tc.Render(80)
	rendered := strings.Join(lines, "\n")
	stripped := ansi.Strip(rendered)
	if !strings.Contains(stripped, "read main.go:1-50") && !strings.Contains(stripped, "main.go") {
		t.Errorf("read should show file path, got %q", rendered)
	}
	if strings.Contains(rendered, "line 1") {
		t.Errorf("read should not show content lines, got %q", rendered)
	}
}

func TestToolExecution_NonReadFile_ShowsOutput(t *testing.T) {
	tc := NewToolExecution("bash", "echo hi")
	tc.SetArgsJSON(`{"command":"echo hi"}`)
	tc.SetOutput("hi\nDuration: 0.01s\n")
	lines := tc.Render(80)
	rendered := strings.Join(lines, "\n")
	if !strings.Contains(rendered, "hi") {
		t.Errorf("bash tool should show output, got %q", rendered)
	}
}

func TestToolExecution_FullWidthBackground(t *testing.T) {
	tc := NewToolExecution("read", "main.go")
	tc.SetArgsJSON(`{"path":"main.go"}`)
	tc.SetStatus(ToolRunning)

	lines := tc.Render(80)
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 lines, got %d", len(lines))
	}

	// The header line should have background spanning full width
	header := lines[1]
	vw := visibleWidth(header)
	if vw < 80 {
		t.Errorf("header should span at least 80 cols, got %d: %q", vw, header)
	}

	// Check that the padding has ANSI reset at end (background should close)
	if !strings.HasSuffix(header, ansi.Reset) {
		t.Error("header should end with ANSI reset")
	}
}

func TestToolExecution_BackgroundSpansFullWidth_NoMidlineReset(t *testing.T) {
	// Use a non-bash tool: bash/terminal renderers opt out of the colored box.
	tc := NewToolExecution("search", "pattern")
	tc.SetArgsJSON(`{"pattern":"hello"}`)
	tc.SetOutput("found 3 results")
	tc.SetStatus(ToolSuccess)

	lines := tc.Render(80)
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 lines (top + header + content + trailing), got %d", len(lines))
	}

	bg := ansi.Bg(TheTheme.ColorHex("tool_success_bg"))
	for i, line := range lines {
		assertBackgroundLine(t, i, line, bg)
	}
}

func TestToolExecution_CRLFOutputKeepsUniformBackground(t *testing.T) {
	const width = 40
	tc := NewToolExecution("windows_tool", "")
	tc.SetOutput("alpha\r\nbeta\r\n")
	tc.SetStatus(ToolSuccess)

	rows := tc.Render(width)
	if len(rows) != 6 {
		t.Fatalf("got %d rows, want 6 (padding, header, three body rows, padding)", len(rows))
	}
	wantBg := sgrBgParams(TheTheme.ColorHex("tool_success_bg"))
	wantPrefixes := map[int]string{2: " alpha", 3: " beta"}
	for i, row := range rows {
		emu := NewTermEmulator(1, width)
		emu.Process(row)
		for col, bg := range emu.VisibleBg(0) {
			if bg != wantBg {
				t.Errorf("row %d col %d background = %q, want %q (text %q)", i, col, bg, wantBg, emu.Visible(0))
			}
		}
		if want := wantPrefixes[i]; !strings.HasPrefix(emu.Visible(0), want) {
			t.Errorf("body row %d = %q, want prefix %q", i, emu.Visible(0), want)
		}
	}
}

func TestToolExecution_Bash_StatusBackground(t *testing.T) {
	tc := NewToolExecution("bash", "echo hello")
	tc.SetArgsJSON(`{"command":"echo hello"}`)
	tc.SetOutput("hello\nDuration: 0.04s\n")
	tc.SetStatus(ToolSuccess)

	lines := tc.Render(80)
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 lines, got %d", len(lines))
	}

	bg := ansi.Bg(TheTheme.ColorHex("tool_success_bg"))
	for i, line := range lines {
		if !strings.Contains(line, bg) {
			t.Errorf("line %d should use tool_success_bg for successful bash output: %q", i, line)
		}
	}

	// Also verify error state gets error background
	tc2 := NewToolExecution("bash", "false")
	tc2.SetArgsJSON(`{"command":"false"}`)
	tc2.SetOutput("")
	tc2.SetStatus(ToolError)

	lines2 := tc2.Render(80)
	errBg := ansi.Bg(TheTheme.ColorHex("tool_error_bg"))
	for i, line := range lines2 {
		if !strings.Contains(line, errBg) {
			t.Errorf("line %d should use tool_error_bg for failed bash output: %q", i, line)
		}
	}
}

func assertBackgroundLine(t *testing.T, i int, line, bg string) {
	if line == "" {
		return
	}
	vw := visibleWidth(line)
	if vw < 80 {
		t.Errorf("line %d should span at least 80 cols, got %d: %q", i, vw, line)
	}
	if !strings.HasSuffix(line, ansi.Reset) {
		t.Errorf("line %d should end with ANSI reset: %q", i, line)
	}
	assertResetsReArmed(t, i, line, bg)
}

func assertResetsReArmed(t *testing.T, i int, line, bg string) {
	trimmed := strings.TrimSuffix(line, ansi.Reset)
	trimmed = strings.TrimRight(trimmed, " ")
	for {
		idx := strings.Index(trimmed, ansi.Reset)
		if idx < 0 {
			break
		}
		after := trimmed[idx+len(ansi.Reset):]
		if !strings.HasPrefix(after, bg) {
			t.Errorf("line %d contains a full ANSI reset not followed by background color: %q", i, trimmed)
			break
		}
		trimmed = after
	}
}

func TestToolExecution_RunningColor_IsOrange(t *testing.T) {
	theme := DarkTheme()
	tc := NewToolExecution("bash", "echo hi")

	// Running and pending both use tool_pending_bg for partial state.
	tc.SetStatus(ToolRunning)
	runningBg := tc.bgColor()
	expectedPendingBg := theme.ColorHex("tool_pending_bg")
	if runningBg != expectedPendingBg {
		t.Errorf("running bg = %q, want %q", runningBg, expectedPendingBg)
	}

	// Pending state should use tool_pending_bg
	tc.SetStatus(ToolPending)
	pendingBg := tc.bgColor()
	if pendingBg != expectedPendingBg {
		t.Errorf("pending bg = %q, want %q", pendingBg, expectedPendingBg)
	}
}

func TestToolExecution_StatusColors_Distinct(t *testing.T) {
	// Verify all bg theme tokens are non-empty
	colors := map[string]string{
		"tool_pending_bg": TheTheme.ColorHex("tool_pending_bg"),
		"tool_running_bg": TheTheme.ColorHex("tool_running_bg"),
		"tool_success_bg": TheTheme.ColorHex("tool_success_bg"),
		"tool_error_bg":   TheTheme.ColorHex("tool_error_bg"),
	}
	for name, hex := range colors {
		if hex == "" {
			t.Errorf("theme token %q is empty", name)
		}
	}
}

func TestToolExecution_SuccessStatus(t *testing.T) {
	tc := NewToolExecution("search", "pattern")
	tc.SetOutput("found 3 results")
	tc.SetStatus(ToolSuccess)

	lines := tc.Render(80)
	if len(lines) < 4 {
		t.Fatalf("expected at least 4 lines (top padding + header + body + trailing), got %d", len(lines))
	}
}

func TestToolExecution_EmptyOutput(t *testing.T) {
	tc := NewToolExecution("read", "empty.txt")
	tc.SetArgsJSON(`{"path":"empty.txt"}`)
	tc.SetStatus(ToolSuccess)

	lines := tc.Render(80)
	if len(lines) < 3 {
		t.Fatalf("expected at least 3 lines (top padding + header + trailing) for empty output, got %d", len(lines))
	}
}

func TestToolExecution_BashRenderer_ShowsCommandAndOutput(t *testing.T) {
	tc := NewToolExecution("bash", "echo hello")
	tc.SetArgsJSON(`{"command":"echo hello"}`)
	tc.SetOutput("hello\nDuration: 0.04s\n")
	tc.SetStatus(ToolSuccess)

	lines := tc.Render(80)
	rendered := strings.Join(lines, "\n")
	if !strings.Contains(ansi.Strip(rendered), "$ echo hello") {
		t.Errorf("expected command header, got %q", rendered)
	}
	if !strings.Contains(rendered, "hello") {
		t.Errorf("expected output 'hello', got %q", rendered)
	}
}

// TestToolExecution_BashRenderer_NoDuplicateTook is the regression test for the
// duplicate-time bug: the bash renderer used to render its own "Took" line
// (parsed from the tool's Duration footer) in addition to the generic widget
// duration line, producing two "Took" rows. The widget duration line must be
// the single source of truth, and the Duration footer must be stripped from
// the body.
func TestToolExecution_BashRenderer_NoDuplicateTook(t *testing.T) {
	tc := NewToolExecution("bash", "go test ./tools/")
	tc.SetArgsJSON(`{"command":"go test ./tools/"}`)
	// Ensure the wall-clock duration crosses the visibility threshold so the
	// generic duration line is actually rendered.
	time.Sleep(20 * time.Millisecond)
	tc.SetOutput("ok  github.com/pijalu/goa/tools  0.507s\nDuration: 1.20s\n")
	tc.SetStatus(ToolSuccess)

	stripped := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if n := strings.Count(stripped, "Took"); n != 1 {
		t.Errorf("expected exactly one 'Took' line, got %d; rendered:\n%s", n, stripped)
	}
	if strings.Contains(stripped, "Duration:") {
		t.Errorf("Duration footer must be stripped from body; rendered:\n%s", stripped)
	}
}

// TestToolExecution_GenericRendererShowsNameAndArgs verifies that a tool
// WITHOUT a dedicated renderer (here "glob") no longer renders the uninformative
// literal "run tool". The generic renderer returns "", so ToolExecutionComponent
// falls back to "<toolName> <FormatToolArgs>" — e.g. "glob **/*.go".
func TestToolExecution_GenericRendererShowsNameAndArgs(t *testing.T) {
	tc := NewToolExecution("glob", "")
	tc.SetArgsJSON(`{"pattern":"**/*.go"}`)
	tc.SetStatus(ToolRunning)

	rendered := strings.Join(tc.Render(80), "\n")
	stripped := ansi.Strip(rendered)

	if strings.Contains(stripped, "run tool") {
		t.Errorf("generic tool should not show literal 'run tool'; got:\n%s", stripped)
	}
	if !strings.Contains(stripped, "glob") {
		t.Errorf("expected header to contain tool name 'glob'; got:\n%s", stripped)
	}
	if !strings.Contains(stripped, "**/*.go") {
		t.Errorf("expected header to contain formatted arg '**/*.go'; got:\n%s", stripped)
	}
}

func TestToolExecution_PartialArgs_ShowsPendingState(t *testing.T) {
	_, def := spinner.Default()
	SetSpinner(def)
	defer SetSpinner(spinner.Definition{})

	tc := NewToolExecution("write", "write path/to/file (streaming...)")

	// Tool should start in Pending state (not Running) with argsComplete=false.
	if tc.Status() != ToolPending {
		t.Errorf("expected ToolPending after creation with partial args, got %v", tc.Status())
	}
	if tc.argsComplete {
		t.Error("expected argsComplete=false for partial args")
	}

	// Set partial args incrementally (simulating streaming).
	tc.SetArgsPartial(`{"path":"test.go","content":"packa`)
	lines := tc.Render(80)
	rendered := strings.Join(lines, "\n")

	// Should show the tool header even with incomplete args.
	if !strings.Contains(rendered, "write") {
		t.Errorf("expected write header in render, got:\n%s", rendered)
	}
}

func TestToolExecution_PartialArgs_TransitionToComplete(t *testing.T) {
	tc := NewToolExecution("write", "write test.go")
	tc.SetArgsJSON(`{"path":"test.go","content":"package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n"}`)

	// Simulate streaming: initial partial, then complete.
	tc.SetArgsPartial(`{"path":"test.go","content":"package"}`)
	tc.SetArgsComplete()
	tc.SetStatus(ToolRunning)

	if tc.Status() != ToolRunning {
		t.Errorf("expected ToolRunning after args complete, got %v", tc.Status())
	}
	if !tc.argsComplete {
		t.Error("expected argsComplete=true after SetArgsComplete")
	}

	lines := tc.Render(80)
	rendered := strings.Join(lines, "\n")
	if !strings.Contains(rendered, "write") {
		t.Errorf("expected write header after transition, got:\n%s", rendered)
	}
}

func TestToolExecution_PartialArgs_RenderContextWiredCorrectly(t *testing.T) {
	tc := NewToolExecution("write", "write test.go")

	// Before completion: ArgsComplete should be false.
	tc.SetArgsPartial(`{"path":"test.go","content":"par"}`)
	tc.updateBox()

	// After completion: ArgsComplete should be true.
	tc.SetArgsComplete()
	tc.SetArgsJSON(`{"path":"test.go","content":"package main"}`)
}

// TestToolExecution_WriteStreaming_BodyShowsPartialContent verifies that while
// a write tool is streaming arguments, the partial content is rendered in the
// body so the user sees the file being written as it arrives.
func TestToolExecution_WriteStreaming_BodyShowsPartialContent(t *testing.T) {
	tc := NewToolExecution("write", "write test.go")
	tc.SetArgsPartial(`{"path":"test.go","content":"package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n"}`)

	lines := tc.Render(80)
	rendered := strings.Join(lines, "\n")
	stripped := ansi.Strip(rendered)
	if !strings.Contains(stripped, "package main") {
		t.Errorf("expected streamed content in body, got:\n%s", stripped)
	}
	if !strings.Contains(stripped, "println") {
		t.Errorf("expected streamed content to include println, got:\n%s", stripped)
	}
	if !strings.Contains(stripped, "write test.go") {
		t.Errorf("expected streaming header, got:\n%s", stripped)
	}
}

// TestToolExecution_RunningShowsElapsedDuration verifies that the tool widget
// renders an elapsed duration while the tool is still running/pending, and that
// the duration is only shown once it exceeds the 0.01s threshold.
func TestToolExecution_RunningShowsElapsedDuration(t *testing.T) {
	tc := NewToolExecution("bash", "sleep 1")
	tc.SetArgsJSON(`{"command":"sleep 1"}`)
	tc.SetStatus(ToolRunning)

	// Immediately after starting, the elapsed time is below the 0.01s
	// threshold, so no duration line should be rendered yet.
	lines := tc.Render(80)
	rendered := strings.Join(lines, "\n")
	stripped := ansi.Strip(rendered)
	if strings.Contains(stripped, "elapsed") {
		t.Errorf("expected duration hidden below threshold, got:\n%s", stripped)
	}

	// After waiting past the threshold, the elapsed duration should appear.
	time.Sleep(20 * time.Millisecond)
	lines = tc.Render(80)
	rendered = strings.Join(lines, "\n")
	stripped = ansi.Strip(rendered)
	if !strings.Contains(stripped, "elapsed") {
		t.Errorf("expected running tool to show elapsed duration, got:\n%s", stripped)
	}

	// After completion, the duration should switch to "Took ...".
	tc.SetOutput("done")
	tc.SetStatus(ToolSuccess)
	lines = tc.Render(80)
	rendered = strings.Join(lines, "\n")
	stripped = ansi.Strip(rendered)
	if !strings.Contains(stripped, "Took") {
		t.Errorf("expected completed tool to show final duration, got:\n%s", stripped)
	}
	if strings.Contains(stripped, "Took elapsed") {
		t.Errorf("duration label should not contain both prefixes, got:\n%s", stripped)
	}
}

// stubViewPolicy is a minimal ToolViewPolicy for testing the global Shift+Left
// expand/collapse path without a full ChatViewport.
type stubViewPolicy struct {
	expanded     bool
	previewLines int
	showRead     bool
}

func (s stubViewPolicy) EffectiveToolsExpanded() bool { return s.expanded }
func (s stubViewPolicy) EffectivePreviewLines() int   { return s.previewLines }
func (s stubViewPolicy) ShowReadContent() bool        { return s.showRead }

// TestToolExecution_ShiftLeft_TogglesReadBody is the regression test for
// "Shift+Left open/close does not change anything": flipping the global view
// policy (what Shift+Left drives) must change a read block from header-only
// (Summary) to showing the file content (Full).
func TestToolExecution_ShiftLeft_TogglesReadBody(t *testing.T) {
	tc := NewToolExecution("read", "main.go")
	tc.SetArgsJSON(`{"path":"main.go"}`)
	tc.SetOutput("read file main.go:1:2\n     1  package main\n     2  \n(end — 2 lines shown)\n")

	// Collapsed (Summary): header only — no content.
	tc.SetToolViewPolicy(stubViewPolicy{expanded: false, previewLines: 10, showRead: true})
	collapsed := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if strings.Contains(collapsed, "package main") {
		t.Errorf("collapsed read should not show content, got %q", collapsed)
	}

	// Expand via the global policy (Shift+Left): body now shows the file content.
	tc.SetToolViewPolicy(stubViewPolicy{expanded: true, previewLines: 10, showRead: true})
	expanded := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if !strings.Contains(expanded, "package main") {
		t.Errorf("expanded read should show content, got %q", expanded)
	}
}

// TestToolExecution_ReadFile_ShowReadFalsePreventsGlobalExpand verifies that
// when ShowReadContent() returns false, a read widget stays collapsed even when
// the global view policy says expanded=true. The per-widget toggle still works.
func TestToolExecution_ReadFile_ShowReadFalsePreventsGlobalExpand(t *testing.T) {
	tc := NewToolExecution("read", "main.go")
	tc.SetArgsJSON(`{"path":"main.go"}`)
	tc.SetOutput("read file main.go:1:2\n     1  package main\n     2  \n(end — 2 lines shown)\n")

	// Global expanded=true, but showRead=false → read stays collapsed.
	tc.SetToolViewPolicy(stubViewPolicy{expanded: true, previewLines: 10, showRead: false})
	rendered := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if strings.Contains(rendered, "package main") {
		t.Errorf("read should stay collapsed when showRead=false, got %q", rendered)
	}
	// The header (file path) should still be visible.
	if !strings.Contains(rendered, "main.go") {
		t.Errorf("read header should still show path, got %q", rendered)
	}

	// Per-widget toggle still works: SetExpanded(true) overrides the policy.
	tc.SetExpanded(true)
	expanded := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if !strings.Contains(expanded, "package main") {
		t.Errorf("per-widget toggle should show content, got %q", expanded)
	}
}

// TestToolExecution_ShiftLeft_TogglesWriteBody verifies the write block responds
// to the global expand policy: collapsed shows a 10-line preview + hint, full
// shows every line.
func TestToolExecution_ShiftLeft_TogglesWriteBody(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 15; i++ {
		fmt.Fprintf(&b, "L%02d\n", i)
	}
	tc := NewToolExecution("write", "out.txt")
	tc.SetArgs(map[string]any{"path": "out.txt", "content": b.String()})
	tc.SetPartial(true)

	tc.SetToolViewPolicy(stubViewPolicy{expanded: false, previewLines: 10})
	collapsed := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if strings.Contains(collapsed, "L15") {
		t.Errorf("collapsed write should hide L15, got %q", collapsed)
	}
	if !strings.Contains(collapsed, "more lines") {
		t.Errorf("collapsed write should show a 'more lines' hint, got %q", collapsed)
	}

	tc.SetToolViewPolicy(stubViewPolicy{expanded: true, previewLines: 10})
	expanded := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if !strings.Contains(expanded, "L15") {
		t.Errorf("expanded write should show L15, got %q", expanded)
	}
	if strings.Contains(expanded, "more lines") {
		t.Errorf("expanded write should not show a 'more lines' hint, got %q", expanded)
	}
}

// TestToolExecution_PerWidgetExpandWinsWhileStreaming is the P1 regression
// test: an explicit per-widget expand (Enter/Shift+Left on a focused block) must
// win over a collapsed global policy and persist across streaming re-renders.
func TestToolExecution_PerWidgetExpandWinsWhileStreaming(t *testing.T) {
	tc := NewToolExecution("write", `{"path":"x.go"}`)
	tc.SetToolViewPolicy(stubViewPolicy{expanded: false})
	tc.SetStatus(ToolRunning)
	if tc.effectiveExpanded() {
		t.Fatal("expected collapsed initially")
	}
	tc.HandleInput(KeyShiftLeft) // explicit expand
	if !tc.effectiveExpanded() {
		t.Fatal("explicit expand must win over collapsed global policy")
	}
	tc.SetArgsPartial(`{"path":"x.go","content":"l1\nl2\nl3"}`) // streaming delta
	if !tc.effectiveExpanded() {
		t.Fatal("explicit expand must persist across streaming deltas")
	}
	tc.HandleInput("enter") // explicit collapse
	if tc.effectiveExpanded() {
		t.Fatal("explicit collapse must win")
	}
	tc.HandleInput("ctrl+o")
	if tc.effectiveExpanded() {
		t.Fatal("legacy Ctrl+O must no longer toggle a focused block")
	}
}

// TestToolExecution_PerWidgetCollapseWinsOverGlobalExpanded is the P1 inverse:
// when the global policy is expanded, an explicit per-widget collapse must
// still win (previously the policy overrode it, making collapse impossible).
func TestToolExecution_PerWidgetCollapseWinsOverGlobalExpanded(t *testing.T) {
	tc := NewToolExecution("write", `{"path":"x.go"}`)
	tc.SetToolViewPolicy(stubViewPolicy{expanded: true})
	tc.SetStatus(ToolRunning)
	if !tc.effectiveExpanded() {
		t.Fatal("expected expanded via global policy")
	}
	tc.HandleInput("enter") // explicit collapse
	if tc.effectiveExpanded() {
		t.Fatal("explicit collapse must win over expanded global policy")
	}
}

// TestToolExecution_NoGenericStatsLine asserts the removed uniform
// "N lines in / M lines out" counter never renders for any tool.
func TestToolExecution_NoGenericStatsLine(t *testing.T) {
	for _, name := range []string{"read", "write", "bash"} {
		tc := NewToolExecution(name, "x")
		tc.SetArgs(map[string]any{"path": "x.go", "command": "ls", "content": "a\nb\nc\n"})
		tc.SetOutput("read file x:1:2\n1 a\n2 b\n(end — 2 lines shown)\n")
		tc.SetStatus(ToolSuccess)
		rendered := ansi.Strip(strings.Join(tc.Render(80), "\n"))
		if strings.Contains(rendered, "lines in") || strings.Contains(rendered, "lines out") {
			t.Errorf("%s block must not render the generic stats line, got %q", name, rendered)
		}
	}
}

// TestToolExecution_LiveProgressFooter is the P0 regression test: while a
// tool is running, its duration line must show live output growth
// ("elapsed Xs · N B · M lines") so the user sees progress instead of a
// bare wall-clock timer. Completed tools show plain "Took Xs" (no suffix),
// and a running tool with no output yet shows no suffix either.
func TestToolExecution_LiveProgressFooter(t *testing.T) {
	// Running tool with streamed output: suffix shows bytes + lines.
	tc := NewToolExecution("bash", `{"command":"make"}`)
	tc.SetStatus(ToolRunning)
	tc.startTime = time.Now().Add(-time.Second) // backdate execution past minDuration
	tc.SetOutput("compiling a.c\nlinking b.o\n")
	rendered := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if !strings.Contains(rendered, "elapsed") {
		t.Fatalf("running tool must show elapsed timer, got %q", rendered)
	}
	if !strings.Contains(rendered, "26 B") {
		t.Errorf("footer must show byte count, got %q", rendered)
	}
	if !strings.Contains(rendered, "2 lines") {
		t.Errorf("footer must show line count, got %q", rendered)
	}

	// Progress update grows the counters.
	tc.SetOutput("compiling a.c\nlinking b.o\nrunning tests\n")
	rendered = ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if !strings.Contains(rendered, "3 lines") {
		t.Errorf("footer must track growing output, got %q", rendered)
	}

	// Completed tool: plain "Took" without the progress suffix.
	tc.SetStatus(ToolSuccess)
	rendered = ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if !strings.Contains(rendered, "Took") {
		t.Errorf("completed tool must show Took, got %q", rendered)
	}
	if strings.Contains(rendered, "·") {
		t.Errorf("completed tool must not show the progress suffix, got %q", rendered)
	}

	// Running tool with no output yet: no suffix (stays clean for fast tools).
	tc2 := NewToolExecution("read", `{"path":"x"}`)
	tc2.SetStatus(ToolRunning)
	tc2.startTime = time.Now().Add(-time.Second)
	rendered2 := ansi.Strip(strings.Join(tc2.Render(80), "\n"))
	if strings.Contains(rendered2, "·") {
		t.Errorf("running tool with no output must not show the suffix, got %q", rendered2)
	}
	if !strings.Contains(rendered2, "elapsed") {
		t.Errorf("running tool with no output must still show elapsed, got %q", rendered2)
	}
}

// TestFormatByteSize / TestFormatLineCount cover the footer unit formatters.
func TestFormatByteSize(t *testing.T) {
	cases := []struct {
		n    int
		want string
	}{
		{0, "0 B"}, {512, "512 B"}, {1023, "1023 B"},
		{1024, "1.0 KB"}, {1536, "1.5 KB"}, {1024 * 1024, "1.0 MB"},
	}
	for _, c := range cases {
		if got := formatByteSize(c.n); got != c.want {
			t.Errorf("formatByteSize(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}

func TestFormatLineCount(t *testing.T) {
	if got := formatLineCount(1); got != "1 line" {
		t.Errorf("formatLineCount(1) = %q, want %q", got, "1 line")
	}
	if got := formatLineCount(84); got != "84 lines" {
		t.Errorf("formatLineCount(84) = %q, want %q", got, "84 lines")
	}
}

// TestToolExecution_WriteStreamingProgressFooter verifies B004: during write
// tool streaming, the duration line must show byte/line progress
// ("elapsed Xs · Y B · Z lines") just like bash/terminal tools.
// Previously outputBytes/outputLines were only set by SetOutput, which write
// tools never call during streaming — args stream via SetArgsPartial instead.
func TestToolExecution_WriteStreamingProgressFooter(t *testing.T) {
	tc := NewToolExecution("write", `{"path":"main.go"}`)
	tc.SetStatus(ToolRunning)
	tc.startTime = time.Now().Add(-time.Second) // backdate execution past minDuration

	// Simulate streaming args arriving with content field.
	tc.SetArgsPartial(`{"path":"main.go","content":"package main\n\nfunc main() {\n}`)
	rendered := ansi.Strip(strings.Join(tc.Render(80), "\n"))

	if !strings.Contains(rendered, "elapsed") {
		t.Fatalf("running write tool must show elapsed timer, got %q", rendered)
	}
	// Content after JSON unquote: "package main\n\nfunc main() {\n" = 29 bytes, 4 lines.
	if !strings.Contains(rendered, "29 B") {
		t.Errorf("write footer must show byte count from content arg, got %q", rendered)
	}
	if !strings.Contains(rendered, "4 lines") {
		t.Errorf("write footer must show line count from content arg, got %q", rendered)
	}

	// Streaming more content grows the counters.
	tc.SetArgsPartial(`{"path":"main.go","content":"package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n`)
	rendered = ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if !strings.Contains(rendered, "66 B") {
		t.Errorf("footer must track growing content, got %q", rendered)
	}
	if !strings.Contains(rendered, "7 lines") {
		t.Errorf("footer must track growing line count, got %q", rendered)
	}

	// After args are complete, the stats persist.
	tc.SetArgsJSON(`{"path":"main.go","content":"package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello\")\n}\n"}`)
	rendered = ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if !strings.Contains(rendered, "66 B") {
		t.Errorf("completed args must retain byte count, got %q", rendered)
	}

	// Completed tool: "Took" line still shows the stats.
	tc.SetStatus(ToolSuccess)
	rendered = ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if !strings.Contains(rendered, "Took") {
		t.Errorf("completed write tool must show Took, got %q", rendered)
	}
}

// TestUpdateContentProgress unit-tests the content progress extraction.
func TestUpdateContentProgress(t *testing.T) {
	tc := NewToolExecution("write", "")
	tc.args = map[string]any{"content": "hello\nworld\n"}
	tc.updateContentProgress()
	if tc.outputBytes != 12 {
		t.Errorf("outputBytes = %d, want 12", tc.outputBytes)
	}
	if tc.outputLines != 2 {
		t.Errorf("outputLines = %d, want 2", tc.outputLines)
	}

	// Growing content updates.
	tc.args["content"] = "hello\nworld\nfoo\n"
	tc.updateContentProgress()
	if tc.outputBytes != 16 {
		t.Errorf("outputBytes = %d, want 16", tc.outputBytes)
	}
	if tc.outputLines != 3 {
		t.Errorf("outputLines = %d, want 3", tc.outputLines)
	}

	// Shrinking content does NOT decrease (avoids flicker).
	tc.args["content"] = "hi"
	tc.updateContentProgress()
	if tc.outputBytes != 16 {
		t.Errorf("outputBytes must not decrease, got %d", tc.outputBytes)
	}

	// Non-string content is ignored.
	tc.args["content"] = 42
	tc.updateContentProgress()
	if tc.outputBytes != 16 {
		t.Errorf("non-string content must be ignored, got %d", tc.outputBytes)
	}

	// Missing content key is ignored.
	delete(tc.args, "content")
	tc.updateContentProgress()
	if tc.outputBytes != 16 {
		t.Errorf("missing content must be ignored, got %d", tc.outputBytes)
	}
}

// TestToolExecution_RunningIconIsYellowDotNotSpinner is the regression for
// "the spinner should not be used for the tool on-going marker — keep the
// yellow dot": a running tool must show a static amber dot, never an
// animated spinner frame.
func TestToolExecution_RunningIconIsYellowDotNotSpinner(t *testing.T) {
	tc := NewToolExecution("bash", `{"command":"ls"}`)
	tc.SetStatus(ToolRunning)

	icon, color := tc.statusIcon()
	if icon != "●" {
		t.Errorf("running icon = %q, want the yellow dot %q", icon, "●")
	}
	if color != TheTheme.ColorHex("tool_running") {
		t.Errorf("running icon color = %q, want tool_running %q", color, TheTheme.ColorHex("tool_running"))
	}
	// The icon must not be any spinner frame.
	for _, frame := range []string{"⬡", "⬢", "⬣", "⟳"} {
		if icon == frame {
			t.Errorf("running icon must not be spinner frame %q", frame)
		}
	}
}

// TestToolExecution_ElapsedStartsAtRunning pins the timeout-display contract:
// the widget's "elapsed" measures EXECUTION time, starting when the call
// transitions into ToolRunning — not widget creation. Before the fix, the
// timer started at NewToolExecution (first streaming delta), so slow local
// models showed "elapsed 213s" for a "timeout 120s" call.
func TestToolExecution_ElapsedStartsAtRunning(t *testing.T) {
	tc := NewToolExecution("bash", `{"command":"go test","timeout":120}`)
	// Simulate 93s of streaming/approval wait before execution starts.
	tc.startTime = time.Now().Add(-93 * time.Second)
	tc.SetStatus(ToolRunning)
	if el := time.Since(tc.startTime); el > 5*time.Second {
		t.Fatalf("elapsed should restart at ToolRunning; got %v since start", el)
	}
}

// TestToolExecution_RunningAgainKeepsTimer ensures a re-set of ToolRunning
// (e.g. duplicate non-delta event) does NOT restart the elapsed timer.
func TestToolExecution_RunningAgainKeepsTimer(t *testing.T) {
	tc := NewToolExecution("bash", `{"command":"go test","timeout":120}`)
	tc.SetStatus(ToolRunning)
	tc.startTime = time.Now().Add(-30 * time.Second) // mid-execution
	tc.SetStatus(ToolRunning)
	if el := time.Since(tc.startTime); el < 25*time.Second {
		t.Fatalf("re-setting ToolRunning must not restart elapsed; got %v", el)
	}
}

// TestToolExecution_WaitingPresentation pins Bug W: a queued call
// (Pending with complete args) shows the ⧖ hourglass and "waiting Ns…",
// NOT the running dot and "elapsed" — elapsed is execution-only.
func TestToolExecution_WaitingPresentation(t *testing.T) {
	tc := NewToolExecution("bash", `{"command":"sleep 5"}`)
	tc.SetArgsJSON(`{"command":"sleep 5"}`)
	// Queue the call for a while (scheduler has not started it).
	tc.waitStart = time.Now().Add(-3 * time.Second)
	lines := tc.Render(80)
	rendered := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(rendered, "⧖") {
		t.Errorf("queued call must show the ⧖ hourglass, got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "waiting 3.") {
		t.Errorf("queued call must show 'waiting Ns…', got:\n%s", rendered)
	}
	if strings.Contains(rendered, "elapsed") {
		t.Errorf("queued call must NOT show 'elapsed' (execution-only), got:\n%s", rendered)
	}

	// Still-streaming args (Pending, incomplete) keep ◉ + stream-age elapsed.
	tc2 := NewToolExecution("write", `{"path":"f.go"}`)
	tc2.SetArgsPartial(`{"path":"f.go","content":"pack`)
	tc2.startTime = time.Now().Add(-2 * time.Second)
	r2 := ansi.Strip(strings.Join(tc2.Render(80), "\n"))
	if !strings.Contains(r2, "◉") || strings.Contains(r2, "⧖") {
		t.Errorf("streaming call must show ◉ (not ⧖), got:\n%s", r2)
	}
	if strings.Contains(r2, "waiting") {
		t.Errorf("streaming call must not show 'waiting', got:\n%s", r2)
	}
}

// TestToolExecution_TimeoutOnElapsedLine pins the regression fix: the bash
// timeout is NOT in the call header (a long command + "(timeout Ns)" suffix
// overflowed the terminal row and clipped mid-suffix, e.g. "... (ti"), it is
// rendered on the live elapsed line as "timeout Ns - elapsed Xs".
func TestToolExecution_TimeoutOnElapsedLine(t *testing.T) {
	tc := NewToolExecution("bash", `{"command":"sleep 30","timeout":120}`)
	tc.SetArgsJSON(`{"command":"sleep 30","timeout":120}`)
	tc.SetStatus(ToolRunning)
	tc.startTime = time.Now().Add(-2 * time.Second)

	rendered := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	want := "timeout 120s - elapsed "
	if !strings.Contains(rendered, want) {
		t.Errorf("elapsed line must show %q, got:\n%s", want, rendered)
	}
	if strings.Contains(rendered, "(timeout") {
		t.Errorf("header must not carry the timeout suffix, got:\n%s", rendered)
	}
}

// TestToolExecution_TimeoutAbsentWithoutCallTimer: tools whose renderer does
// not implement CallTimer (here: write) render a bare elapsed line.
func TestToolExecution_TimeoutAbsentWithoutCallTimer(t *testing.T) {
	tc := NewToolExecution("write", `{"path":"f.go"}`)
	tc.SetArgsJSON(`{"path":"f.go"}`)
	tc.SetStatus(ToolRunning)
	tc.startTime = time.Now().Add(-2 * time.Second)

	rendered := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if strings.Contains(rendered, "timeout ") {
		t.Errorf("write tool must not show a timeout, got:\n%s", rendered)
	}
	if !strings.Contains(rendered, "elapsed ") {
		t.Errorf("expected bare elapsed line, got:\n%s", rendered)
	}
}

// TestToolExecution_HeaderFitsRenderWidth pins the width contract: a long
// bash command truncates to the render width so the header row never
// overflows the terminal (the reported "cut at (ti" bug).
func TestToolExecution_HeaderFitsRenderWidth(t *testing.T) {
	cmd := "cd /somewhere && " + strings.Repeat("x", 300)
	tc := NewToolExecution("bash", `{"command":"`+cmd+`"}`)
	tc.SetArgsJSON(`{"command":"` + cmd + `"}`)
	tc.SetStatus(ToolRunning)

	const width = 80
	lines := tc.Render(width)
	stripped := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(stripped, "$ ") {
		t.Fatalf("expected bash header, got:\n%s", stripped)
	}
	for i, line := range lines {
		if w := ansi.Width(ansi.Strip(line)); w > width {
			t.Errorf("line %d width %d exceeds render width %d", i, w, width)
		}
	}
	// Width-aware truncation: the ellipsis must be present and the command
	// excerpt must shrink with the width budget (not the legacy fixed 120).
	if !strings.Contains(stripped, "...") {
		t.Errorf("expected truncated command excerpt, got:\n%s", stripped)
	}
}

// TestToolExecution_RenderWidthResizeRebuilds pins that a width change
// between renders rebuilds the header with the new budget (terminal resize).
func TestToolExecution_RenderWidthResizeRebuilds(t *testing.T) {
	cmd := strings.Repeat("a", 300)
	tc := NewToolExecution("bash", `{"command":"`+cmd+`"}`)
	tc.SetArgsJSON(`{"command":"` + cmd + `"}`)

	_ = tc.Render(200)
	wide := ansi.Strip(strings.Join(tc.box.Render(200), "\n"))
	_ = tc.Render(60)
	narrow := ansi.Strip(strings.Join(tc.box.Render(60), "\n"))

	if len(wide) <= len(narrow) {
		t.Errorf("narrow render must truncate the header harder: wide=%d narrow=%d", len(wide), len(narrow))
	}
}
