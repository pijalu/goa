// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFormatToolArgsSingleParseSemantics(t *testing.T) {
	longCmd := strings.Repeat("a", 70)
	cases := []struct {
		name string
		args string
		want string
	}{
		{"read", `{"path":"a.go"}`, "a.go"},
		{"read", `{"path":"a.go","start_line":5}`, "a.go:5"},
		{"read", `{"path":"a.go","end_line":9}`, "a.go:1:9"},
		{"read", `{"path":"a.go","max_lines":20}`, "a.go:1:+20"},
		{"read", `{"path":"a.go","start_line":3,"end_line":9,"max_lines":20}`, "a.go:3:9"},
		{"read", `{"path":"a.go","start_line":3,"max_lines":20}`, "a.go:3:+20"},
		{"read", `{"path":"a.go","start_line":2.5,"end_line":"7"}`, "a.go:2.5:7"},
		{"read", `{"path":"a.go","start_line":true}`, "a.go"},
		{"write", `{"path":"b.go","content":"hi"}`, "b.go"},
		{"edit", `{"path":"b.go","operation":"replace"}`, "b.go (replace)"},
		{"edit", `{"path":"b.go"}`, "b.go"},
		{"search", `{"pattern":"foo","path":"src"}`, "foo in src"},
		{"search", `{"pattern":"foo"}`, "foo"},
		{"search", `{"path":"src"}`, " in src"},
		{"bash", `{"command":"ls -la"}`, "ls -la"},
		{"bash", `{"command":"` + longCmd + `"}`, longCmd[:57] + "..."},
		{"lsp", `{"op":"workspaceSymbol","query":"Foo","path":"m.go"}`, `workspaceSymbol "Foo"`},
		{"lsp", `{"op":"definition","path":"m.go","line":0,"character":4}`, "definition m.go:1:5"},
		{"lsp", `{"op":"rename","path":"m.go","line":"9","character":"2","newName":"Bar"}`, "rename m.go:10:3 → Bar"},
		{"lsp", `{"op":"symbols","path":"m.go"}`, "symbols m.go"},
		{"goal", `{"action":"get"}`, ""},
		{"goal", `{"name":"build","pattern":"x"}`, "build"},
		{"goal", `{"pattern":"x","id":"z"}`, "x"},
		{"goal", `{"id":"z"}`, "z"},
		{"goal", `{"path":"p","command":"c"}`, "p"},
		{"read", `null`, ""},
		{"bash", `null`, ""},
		{"lsp", `null`, ""},
	}
	for _, tc := range cases {
		if got := FormatToolArgs(tc.name, tc.args); got != tc.want {
			t.Errorf("FormatToolArgs(%q, %s) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}

	invalid := []string{`{"path":"x"`, `[1,2]`, `"str"`, `123`, `true`, ``}
	names := []string{"read", "write", "edit", "search", "bash", "lsp", "goal"}
	for _, raw := range invalid {
		for _, name := range names {
			if got := FormatToolArgs(name, raw); got != "" {
				t.Errorf("FormatToolArgs(%q, %q) on invalid/non-object = %q, want empty", name, raw, got)
			}
		}
	}
}

func TestFormatToolArgsSingleJSONParseAllocations(t *testing.T) {
	raw := `{"op":"definition","path":"internal/app/replay_transcript.go","line":12,"character":4,"extra":"pad"}`
	var m map[string]any
	refAllocs := testing.AllocsPerRun(50, func() {
		m = nil
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
	})

	got := FormatToolArgs("lsp", raw)
	if got != "definition internal/app/replay_transcript.go:13:5" {
		t.Fatalf("unexpected lsp format %q", got)
	}
	gotAllocs := testing.AllocsPerRun(50, func() {
		_ = FormatToolArgs("lsp", raw)
	})
	if gotAllocs > refAllocs+10 {
		t.Fatalf("FormatToolArgs allocs = %.1f, single json.Unmarshal ref = %.1f (want <= ref+10: only one parse)", gotAllocs, refAllocs)
	}
}

func TestFormatToolArgsLSPIndexForms(t *testing.T) {
	cases := []struct {
		name string
		args string
		want string
	}{
		{"integral floats", `{"op":"definition","path":"m.go","line":12.0,"character":4.0}`, "definition m.go:13:5"},
		{"zero indices", `{"op":"definition","path":"m.go","line":0,"character":0}`, "definition m.go:1:1"},
		{"negative index", `{"op":"definition","path":"m.go","line":-1,"character":0}`, "definition m.go:0:1"},
		{"string numeric indices", `{"op":"definition","path":"m.go","line":"9","character":"2"}`, "definition m.go:10:3"},
		{"fractional float line", `{"op":"definition","path":"m.go","line":2.5,"character":4}`, "definition m.go:2.5:5"},
		{"non-numeric string line", `{"op":"definition","path":"m.go","line":"abc","character":"4"}`, "definition m.go:abc:5"},
		{"boolean line ignored", `{"op":"definition","path":"m.go","line":true,"character":4}`, "definition m.go"},
		{"empty string line ignored", `{"op":"definition","path":"m.go","line":"","character":"4"}`, "definition m.go"},
		{"missing character falls back to path", `{"op":"definition","path":"m.go","line":12}`, "definition m.go"},
		{"missing position rename still appends target", `{"op":"rename","path":"m.go","newName":"Bar"}`, "rename m.go → Bar"},
		{"string indices rename", `{"op":"rename","path":"m.go","line":"9","character":"2","newName":"Bar"}`, "rename m.go:10:3 → Bar"},
		{"workspace symbol query quoting", `{"op":"workspaceSymbol","query":"Foo","path":"m.go"}`, `workspaceSymbol "Foo"`},
	}
	for _, tc := range cases {
		if got := FormatToolArgs("lsp", tc.args); got != tc.want {
			t.Errorf("%s: FormatToolArgs(lsp, %s) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}

func TestAddToolExecutionAndSetArgsJSONParseOnceAndDedup(t *testing.T) {
	raw := `{"path":"main.go","start_line":1,"end_line":50}`

	cv := NewChatViewport()
	cv.ReserveEntries(200)
	// Warm component theme/renderer paths outside the measured window.
	warm := cv.AddToolExecution("read", raw)
	warm.SetArgsJSON(raw)

	addAllocs := testing.AllocsPerRun(100, func() {
		_ = cv.AddToolExecution("read", raw)
	})
	var m map[string]any
	refAllocs := testing.AllocsPerRun(50, func() {
		m = nil
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
	})
	// One map decode plus fixed widget allocation (Component, box, children
	// slice, one joined header string) stays near a single decode's cost; the
	// previous 5-decode AddToolExecution allocated ~5x this bound.
	if addAllocs > refAllocs+12 {
		t.Fatalf("AddToolExecution allocs = %.1f, one json.Unmarshal = %.1f (want <= ref+12: only one parse)", addAllocs, refAllocs)
	}

	tc := NewToolExecution("read", "")
	tc.SetArgsJSON(raw)
	if !tc.ArgsComplete() {
		t.Fatal("SetArgsJSON did not mark args complete")
	}
	if tc.toolArgs != "main.go:1:50" {
		t.Fatalf("toolArgs = %q, want main.go:1:50", tc.toolArgs)
	}
	repeatAllocs := testing.AllocsPerRun(100, func() {
		tc.SetArgsJSON(raw)
	})
	if repeatAllocs != 0 {
		t.Fatalf("repeated identical SetArgsJSON allocs = %.1f, want 0 (no-op)", repeatAllocs)
	}

	// Partial streaming in between must invalidate dedup so re-applying raw works.
	tc.SetArgsPartial(`{"path":"other"`)
	if tc.toolArgs != `{"path":"other"` {
		t.Fatalf("SetArgsPartial toolArgs = %q", tc.toolArgs)
	}
	tc.SetArgsJSON(raw)
	if tc.toolArgs != "main.go:1:50" {
		t.Fatalf("SetArgsJSON after SetArgsPartial did not re-apply: toolArgs = %q", tc.toolArgs)
	}

	// Invalid JSON on an already-complete widget updates toolArgs to "" and
	// must not poison subsequent valid SetArgsJSON calls.
	tc.SetArgsJSON(`{"path":"broken`)
	if tc.toolArgs != "" {
		t.Fatalf("SetArgsJSON invalid JSON toolArgs = %q, want empty", tc.toolArgs)
	}
	tc.SetArgsJSON(raw)
	if tc.toolArgs != "main.go:1:50" || !tc.ArgsComplete() {
		t.Fatalf("SetArgsJSON recovery failed: toolArgs=%q complete=%v", tc.toolArgs, tc.ArgsComplete())
	}
}
