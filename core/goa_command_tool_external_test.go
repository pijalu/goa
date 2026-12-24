// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core_test

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/tui"
)

func newBuiltinGoaTool(t *testing.T, base core.Context) *core.GoaCommandTool {
	t.Helper()
	reg := core.NewCommandRegistry()
	if err := commands.RegisterAll(reg); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	return core.NewGoaCommandTool(core.NewCommandRouter(reg, nil), base)
}

func TestGoaToolExternalBuiltinsNotAllowlistedRefused(t *testing.T) {
	for _, name := range []string{"skill", "fork"} {
		t.Run(name, func(t *testing.T) {
			tool := newBuiltinGoaTool(t, core.Context{})
			out, err := tool.Execute("/" + name)
			if err == nil {
				t.Fatalf("/%s should be refused by built-in allowlist, got %q", name, out)
			}
			wantPrefix := "command /" + name + " is not supported by the goa tool"
			if !strings.Contains(err.Error(), wantPrefix) {
				t.Errorf("err = %q, want substring %q", err, wantPrefix)
			}
			if !strings.Contains(err.Error(), "/config:get") {
				t.Errorf("error should list allowed commands from shared allowlist: %q", err)
			}
		})
	}
}

func testGoaExtHelp(t *testing.T) {
	out, err := newBuiltinGoaTool(t, core.Context{}).Execute("/help")
	if err != nil || !strings.Contains(out, "Commands:") {
		t.Fatalf("/help: out=%q err=%v", out, err)
	}
}

func testGoaExtConfigDocSuffix(t *testing.T) {
	var uiCalls atomic.Int32
	tool := newBuiltinGoaTool(t, core.Context{})
	tool.SetContextFn(func() core.Context {
		return core.Context{SelectOptionFunc: func(string, []tui.SelectorItem, string, func(string, bool)) { uiCalls.Add(1) }}
	})
	out, err := tool.Execute("/config?")
	if err != nil || strings.TrimSpace(out) == "" || strings.Contains(out, "Unknown command") || uiCalls.Load() != 0 {
		t.Fatalf("/config? should return help text without running menu: out=%q err=%v ui=%d", out, err, uiCalls.Load())
	}
}

func testGoaExtBareMode(t *testing.T) {
	var uiCalls atomic.Int32
	tool := newBuiltinGoaTool(t, core.Context{})
	tool.SetContextFn(func() core.Context {
		return core.Context{SelectOptionFunc: func(string, []tui.SelectorItem, string, func(string, bool)) { uiCalls.Add(1) }}
	})
	out, err := tool.Execute("/mode")
	if err == nil || !strings.Contains(err.Error(), "/mode") || uiCalls.Load() != 0 {
		t.Fatalf("bare /mode: out=%q err=%v ui=%d", out, err, uiCalls.Load())
	}
}

func testGoaExtTeamRun(t *testing.T) {
	var inputCalls atomic.Int32
	tool := newBuiltinGoaTool(t, core.Context{})
	tool.SetContextFn(func() core.Context {
		return core.Context{ShowInputFunc: func(string, string, func(string, bool)) { inputCalls.Add(1) }}
	})
	out, err := tool.Execute("/team run qa-pair")
	if err == nil || inputCalls.Load() != 0 || strings.Contains(out, "completed successfully") {
		t.Fatalf("/team run qa-pair must be refused before ShowInput: out=%q err=%v showInput=%d", out, err, inputCalls.Load())
	}
}

func testGoaExtThinking(t *testing.T) {
	out, err := newBuiltinGoaTool(t, core.Context{}).Execute("/thinking")
	if err != nil || !strings.Contains(out, "Thinking level:") {
		t.Fatalf("/thinking: out=%q err=%v", out, err)
	}
}

func TestGoaToolExternalAllowlistedBuiltinsNonInteractive(t *testing.T) {
	t.Run("help returns text", testGoaExtHelp)
	t.Run("config doc suffix returns help without opening menu", testGoaExtConfigDocSuffix)
	t.Run("bare mode refused without selector", testGoaExtBareMode)
	t.Run("team run refused before ShowInput", testGoaExtTeamRun)
	t.Run("thinking without session returns text", testGoaExtThinking)
}
