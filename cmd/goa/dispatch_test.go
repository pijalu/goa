// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertDispatchCond(t *testing.T, cond bool, format string, args ...any) {
	t.Helper()
	if !cond {
		t.Errorf(format, args...)
	}
}

func TestDispatchEarlyCLIRoutesConfigAndPassesThroughOthers(t *testing.T) {
	testDispatchEarlyCLIPassThroughAndHelp(t)
	testDispatchEarlyCLIExplicitConfigFlag(t)
}

func testDispatchEarlyCLIPassThroughAndHelp(t *testing.T) {
	for _, args := range [][]string{nil, {"--help"}, {"server"}, {"--prompt", "config"}, {"mcp", "list"}} {
		var out, errBuf bytes.Buffer
		handled, code := dispatchEarlyCLI(args, &out, &errBuf)
		assertDispatchCond(t, !handled && code == 0, "dispatchEarlyCLI(%v) = (%v, %d), want (false, 0)", args, handled, code)
	}

	var helpOut, helpErr bytes.Buffer
	handled, code := dispatchEarlyCLI([]string{"config", "--help"}, &helpOut, &helpErr)
	assertDispatchCond(t, handled && code == 0 && strings.Contains(helpOut.String(), "goa config set"),
		"config --help = (%v, %d, %q), want handled exit 0 usage", handled, code, helpOut.String())

	for _, args := range [][]string{{"config"}, {"config", "bogus"}} {
		var out, errBuf bytes.Buffer
		h, c := dispatchEarlyCLI(args, &out, &errBuf)
		assertDispatchCond(t, h && c == 1 && errBuf.String() != "",
			"dispatchEarlyCLI(%v) = (%v, %d, stderr=%q), want (true, 1, non-empty stderr)", args, h, c, errBuf.String())
	}
}

func testDispatchEarlyCLIExplicitConfigFlag(t *testing.T) {
	exp := filepath.Join(t.TempDir(), "explicit.yaml")
	var setOut, setErr bytes.Buffer
	handled, code := dispatchEarlyCLI([]string{"--config", exp, "config", "set", "execution.auto_heal_tool_calls", "true"}, &setOut, &setErr)
	assertDispatchCond(t, handled && code == 0 && setErr.String() == "",
		"dispatchEarlyCLI --config before config set = (%v, %d, stderr=%q)", handled, code, setErr.String())
	b, err := os.ReadFile(exp)
	assertDispatchCond(t, err == nil && strings.Contains(string(b), "auto_heal_tool_calls: true"),
		"explicit config file content = %q err=%v, want auto_heal_tool_calls: true", string(b), err)

	var getOut, getErr bytes.Buffer
	handled, code = dispatchEarlyCLI([]string{"config", "get", "execution.auto_heal_tool_calls", "--config", exp}, &getOut, &getErr)
	assertDispatchCond(t, handled && code == 0 && getOut.String() == "true\n" && getErr.String() == "",
		"config get with --config after = (%v, %d, out=%q, err=%q)", handled, code, getOut.String(), getErr.String())
}
