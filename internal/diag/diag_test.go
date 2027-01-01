// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package diag

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

// TestSetOutput_RoutesDiagnosticsToSink pins the sink contract: once the app
// installs a writer, no diagnostic reaches stderr.
func TestSetOutput_RoutesDiagnosticsToSink(t *testing.T) {
	prev := Writer()
	t.Cleanup(func() { SetOutput(prev) })

	var buf bytes.Buffer
	SetOutput(&buf)
	Logf("goa/protocol: max_tokens=%d", 4096)

	if got := buf.String(); got != "goa/protocol: max_tokens=4096\n" {
		t.Errorf("sink got %q, want the formatted line", got)
	}
}

func TestSetOutput_NilWriterDiscards(t *testing.T) {
	prev := Writer()
	t.Cleanup(func() { SetOutput(prev) })

	var buf bytes.Buffer
	SetOutput(&buf)
	SetOutput(nil)
	Logf("discarded %s", "message")

	if buf.Len() != 0 {
		t.Errorf("nil sink still wrote %q", buf.String())
	}
	if w := Writer(); w != io.Discard {
		t.Errorf("Writer() = %v, want io.Discard after a nil SetOutput", w)
	}
}

func TestLogf_TerminatesLine(t *testing.T) {
	prev := Writer()
	t.Cleanup(func() { SetOutput(prev) })

	var buf bytes.Buffer
	SetOutput(&buf)
	Logf("a")
	Logf("b")

	if lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n"); len(lines) != 2 {
		t.Errorf("two Logf calls produced %q, want two lines", buf.String())
	}
}
