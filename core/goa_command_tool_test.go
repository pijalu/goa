// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/tui"
)

func TestGoaCommandTool_Schema(t *testing.T) {
	router := NewCommandRouter(GlobalRegistry(), nil)
	tool := NewGoaCommandTool(router, Context{})
	schema := tool.Schema()
	if schema.Name != "goa" {
		t.Errorf("name = %q, want goa", schema.Name)
	}
}

type testHelloCommand struct{}

func (c *testHelloCommand) Name() string      { return "hello" }
func (c *testHelloCommand) Aliases() []string { return nil }
func (c *testHelloCommand) ShortHelp() string { return "say hello" }
func (c *testHelloCommand) LongHelp() string  { return "usage: /hello" }
func (c *testHelloCommand) Run(ctx Context, args []string) error {
	ctx.Writef("Hello from goa tool")
	return nil
}

func TestGoaCommandTool_ExecuteCommand(t *testing.T) {
	reg := NewCommandRegistry()
	_ = reg.Register(&testHelloCommand{})
	cmdRouter := NewCommandRouter(reg, nil)
	tool := NewGoaCommandTool(cmdRouter, Context{})

	out, err := tool.Execute(`{"command_string":"/hello"}`)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if !strings.Contains(out, "Hello from goa tool") {
		t.Errorf("expected hello output, got %q", out)
	}
}

func TestGoaCommandTool_ExecuteUnknown(t *testing.T) {
	reg := NewCommandRegistry()
	_ = reg.Register(&testHelloCommand{})
	cmdRouter := NewCommandRouter(reg, nil)
	tool := NewGoaCommandTool(cmdRouter, Context{})

	out, err := tool.Execute(`{"command_string":"/notacommand"}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(out, "Unknown command") {
		t.Errorf("expected unknown command message, got %q", out)
	}
}

func TestGoaCommandTool_AddsLeadingSlash(t *testing.T) {
	reg := NewCommandRegistry()
	_ = reg.Register(&testHelloCommand{})
	cmdRouter := NewCommandRouter(reg, nil)
	tool := NewGoaCommandTool(cmdRouter, Context{})

	out, err := tool.Execute(`{"command_string":"hello"}`)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if !strings.Contains(out, "Hello from goa tool") {
		t.Errorf("expected hello output, got %q", out)
	}
}

type goaToolFakeCommand struct {
	name    string
	aliases []string
	runFn   func(ctx Context, args []string) error
}

func (c *goaToolFakeCommand) Name() string      { return c.name }
func (c *goaToolFakeCommand) Aliases() []string { return c.aliases }
func (c *goaToolFakeCommand) ShortHelp() string { return "fake " + c.name }
func (c *goaToolFakeCommand) LongHelp() string  { return "usage: /" + c.name }
func (c *goaToolFakeCommand) Run(ctx Context, args []string) error {
	if c.runFn == nil {
		return nil
	}
	return c.runFn(ctx, args)
}

func newGoaFakeRouter(t *testing.T, cmds ...*goaToolFakeCommand) *CommandRouter {
	t.Helper()
	reg := NewCommandRegistry()
	for _, c := range cmds {
		if err := reg.Register(c); err != nil {
			t.Fatalf("register %s: %v", c.name, err)
		}
	}
	return NewCommandRouter(reg, nil)
}

func runGoaToolJSON(commandString string) string {
	b, _ := json.Marshal(map[string]string{"command_string": commandString})
	return string(b)
}

type goaInteractiveProbe struct {
	name string
	run  func(ctx Context, comp, fetch *atomic.Int32)
}

func goaInteractiveProbes() []goaInteractiveProbe {
	return []goaInteractiveProbe{
		{"select_option", func(ctx Context, comp, _ *atomic.Int32) {
			ctx.SelectOption("t", nil, "", func(string, bool) { comp.Add(1) })
		}},
		{"select_option_keyed", func(ctx Context, comp, _ *atomic.Int32) {
			ctx.SelectOptionKeyed("t", nil, "", tui.SelectorKeymap{}, func(string, bool) { comp.Add(1) })
		}},
		{"select_option_async", func(ctx Context, comp, fetch *atomic.Int32) {
			ctx.SelectOptionAsync("t", func() []tui.SelectorItem { fetch.Add(1); return nil }, func(string, bool) { comp.Add(1) })
		}},
		{"select_option_sticky", func(ctx Context, comp, _ *atomic.Int32) {
			ctx.SelectOptionSticky("t", nil, "", func(string, bool) { comp.Add(1) })
		}},
		{"confirm_multi", func(ctx Context, comp, _ *atomic.Int32) {
			ctx.ConfirmMulti("t", "b", nil, "", true, func(tui.MultiConfirmResult) { comp.Add(1) })
		}},
		{"show_input", func(ctx Context, comp, _ *atomic.Int32) {
			ctx.ShowInput("p", "", func(string, bool) { comp.Add(1) })
		}},
		{"clarify", func(ctx Context, _, _ *atomic.Int32) {
			_, _ = ctx.Clarify(&tui.ClarifyCard{})
		}},
		{"request_main_input", func(ctx Context, comp, _ *atomic.Int32) {
			if ctx.RequestMainInput == nil {
				ctx.Writef("RequestMainInput callback was nil")
				return
			}
			ctx.RequestMainInput("p", func(string) { comp.Add(1) })
		}},
		{"update_selector_items", func(ctx Context, _, _ *atomic.Int32) {
			ctx.UpdateSelectorItems(nil)
		}},
	}
}

func goaBaseInteractiveSpyCtx(spy *atomic.Int32) Context {
	return Context{
		SelectOptionFunc:        func(string, []tui.SelectorItem, string, func(string, bool)) { spy.Add(1) },
		SelectOptionKeyedFunc:   func(string, []tui.SelectorItem, string, tui.SelectorKeymap, func(string, bool)) { spy.Add(1) },
		SelectOptionAsyncFunc:   func(string, func() []tui.SelectorItem, func(string, bool)) { spy.Add(1) },
		SelectOptionStickyFunc:  func(string, []tui.SelectorItem, string, func(string, bool)) { spy.Add(1) },
		ConfirmMultiFunc:        func(string, string, []tui.ConfirmOption, string, bool, func(tui.MultiConfirmResult)) { spy.Add(1) },
		UpdateSelectorItemsFunc: func([]tui.SelectorItem) { spy.Add(1) },
		ShowInputFunc:           func(string, string, func(string, bool)) { spy.Add(1) },
		ClarifyFunc:             func(*tui.ClarifyCard) (string, bool) { spy.Add(1); return "spy", true },
		RequestMainInput:        func(string, func(string)) { spy.Add(1) },
	}
}

func assertGoaInteractiveRefused(t *testing.T, p goaInteractiveProbe, cmdName string, withBase bool) {
	t.Helper()
	var comp, fetch, baseSpy atomic.Int32
	probeCmd := &goaToolFakeCommand{name: cmdName, runFn: func(ctx Context, _ []string) error {
		p.run(ctx, &comp, &fetch)
		ctx.Writef("should not be returned")
		return nil
	}}
	base := Context{}
	if withBase {
		base = goaBaseInteractiveSpyCtx(&baseSpy)
	}
	router := newGoaFakeRouter(t, probeCmd)
	tool := NewGoaCommandTool(router, base)

	out, err := tool.Execute("/" + cmdName)
	if err == nil {
		t.Fatalf("expected non-nil error for interactive %s (base=%v), got out=%q", p.name, withBase, out)
	}
	if !strings.Contains(strings.ToLower(err.Error()), "interactive") {
		t.Errorf("error %q should mention interactive requirement", err)
	}
	if out != "" || strings.Contains(out, "completed successfully") {
		t.Errorf("interactive refusal must not return fake/partial success output, got %q", out)
	}
	if comp.Load() != 0 {
		t.Errorf("completion callback invoked %d times; must never be invoked", comp.Load())
	}
	if fetch.Load() != 0 {
		t.Errorf("async fetch invoked %d times; must not be invoked", fetch.Load())
	}
	if baseSpy.Load() != 0 {
		t.Errorf("original base-context UI callback invoked %d times", baseSpy.Load())
	}
}

func TestGoaToolRefusesInteractiveCommandsWithErrorNotFakeSuccess(t *testing.T) {
	for _, withBase := range []bool{true, false} {
		for _, p := range goaInteractiveProbes() {
			name := fmt.Sprintf("%s/base_callbacks=%v", p.name, withBase)
			t.Run(name, func(t *testing.T) {
				assertGoaInteractiveRefused(t, p, "uiprobe", withBase)
			})
		}
	}
	t.Run("allowlisted mode that opens selector still refused by guard", func(t *testing.T) {
		p := goaInteractiveProbes()[0]
		assertGoaInteractiveRefused(t, p, "mode", false)
	})
}

func testGoaDenyOneName(t *testing.T, name string) {
	var ran atomic.Int32
	cmd := &goaToolFakeCommand{name: name, runFn: func(Context, []string) error {
		ran.Add(1)
		return nil
	}}
	router := newGoaFakeRouter(t, cmd)
	tool := NewGoaCommandTool(router, Context{})
	wantErr := fmt.Sprintf("command /%s is not allowed from the goa tool (session lifecycle)", name)
	inputs := []string{"/" + name, name, "/" + strings.ToUpper(name), "/" + name + ":now"}
	for _, in := range inputs {
		out, err := tool.Execute(runGoaToolJSON(in))
		if err == nil || err.Error() != wantErr {
			t.Errorf("input %q: err = %v, want %q", in, err, wantErr)
		}
		if out != "" {
			t.Errorf("input %q: expected empty out on denial, got %q", in, out)
		}
	}
	if ran.Load() != 0 {
		t.Errorf("destructive Run executed %d times", ran.Load())
	}
}

func testGoaDenyAlias(t *testing.T) {
	var ran atomic.Int32
	cmd := &goaToolFakeCommand{name: "quit", aliases: []string{"q"}, runFn: func(Context, []string) error {
		ran.Add(1)
		return nil
	}}
	tool := NewGoaCommandTool(newGoaFakeRouter(t, cmd), Context{})
	_, err := tool.Execute("/q")
	if err == nil || !strings.Contains(err.Error(), "is not allowed from the goa tool (session lifecycle)") {
		t.Fatalf("alias /q to quit should be refused, got err=%v", err)
	}
	if ran.Load() != 0 {
		t.Fatalf("aliased quit Run executed %d times", ran.Load())
	}
}

func TestGoaToolRefusesDestructiveSessionCommands(t *testing.T) {
	names := []string{"quit", "exit", "new", "clear", "restart", "kill", "shutdown"}
	for _, name := range names {
		t.Run(name, func(t *testing.T) { testGoaDenyOneName(t, name) })
	}
	t.Run("alias resolving to denylisted canonical name refused", testGoaDenyAlias)
}

func testGoaConfigSetForms(t *testing.T) {
	cases := []struct {
		in      string
		wantKey string
		wantVal string
	}{
		{"/config:set tools.agent.model gpt-5", "tools.agent.model", "gpt-5"},
		{"config:set tools.agent.model gpt-5", "tools.agent.model", "gpt-5"},
		{"/config:set:tools.agent.model:gpt-5", "tools.agent.model", "gpt-5"},
		{"/config:set:tools.agent.model gpt-5", "tools.agent.model", "gpt-5"},
		{"/config:set prompt  keep inner  spaces", "prompt", " keep inner  spaces"},
		{"/config:set a.b {\"url\":\"http://x:1\",\"t\": \"a b\"}", "a.b", "{\"url\":\"http://x:1\",\"t\": \"a b\"}"},
		{"/config:set:a.b:{\"k\":\"v:c\"}", "a.b", "{\"k\":\"v:c\"}"},
		{"/config:SET tools.agent.model UPPER-sub", "tools.agent.model", "UPPER-sub"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			var gotKey, gotVal string
			ctx := Context{
				SetConfigKeyFunc: func(k, v string) error {
					gotKey, gotVal = k, v
					return nil
				},
				GetConfigKeyFunc: func(k string) (string, error) {
					return "effective:" + gotVal, nil
				},
			}
			cfgCmd := &goaToolFakeCommand{name: "config", runFn: func(Context, []string) error {
				return errors.New("ConfigCommand.Run must not be called for direct config set")
			}}
			tool := NewGoaCommandTool(newGoaFakeRouter(t, cfgCmd), ctx)
			out, err := tool.Execute(runGoaToolJSON(tc.in))
			if err != nil {
				t.Fatalf("Execute(%q) error: %v", tc.in, err)
			}
			if gotKey != tc.wantKey || gotVal != tc.wantVal {
				t.Errorf("callback got (%q, %q), want (%q, %q)", gotKey, gotVal, tc.wantKey, tc.wantVal)
			}
			wantConfirm := fmt.Sprintf("set %s = %s", tc.wantKey, "effective:"+tc.wantVal)
			if out != wantConfirm {
				t.Errorf("out = %q, want read-back confirmation %q", out, wantConfirm)
			}
		})
	}
}

func testGoaConfigSetErrors(t *testing.T) {
	boom := errors.New("disk write exploded")
	t.Run("callback error propagated verbatim", func(t *testing.T) {
		ctx := Context{SetConfigKeyFunc: func(string, string) error { return boom }}
		tool := NewGoaCommandTool(newGoaFakeRouter(t), ctx)
		out, err := tool.Execute("/config:set a.b 1")
		if !errors.Is(err, boom) {
			t.Fatalf("err = %v, want errors.Is boom", err)
		}
		if out != "" {
			t.Errorf("failed set must return empty output, got %q", out)
		}
	})
	t.Run("nil SetConfigKeyFunc exact error", func(t *testing.T) {
		tool := NewGoaCommandTool(newGoaFakeRouter(t), Context{})
		_, err := tool.Execute("/config:set a.b 1")
		if err == nil || err.Error() != "config set is not supported in this context" {
			t.Fatalf("err = %v, want config set is not supported in this context", err)
		}
	})
	t.Run("missing key refused with usage", func(t *testing.T) {
		called := false
		ctx := Context{SetConfigKeyFunc: func(string, string) error { called = true; return nil }}
		tool := NewGoaCommandTool(newGoaFakeRouter(t), ctx)
		for _, in := range []string{"/config:set", "/config:set:"} {
			if _, err := tool.Execute(in); err == nil {
				t.Errorf("%q should fail without key", in)
			}
		}
		if called {
			t.Error("SetConfigKeyFunc called with missing key")
		}
	})
}

func testGoaConfigGetForms(t *testing.T) {
	var gotKey string
	ctx := Context{GetConfigKeyFunc: func(k string) (string, error) { gotKey = k; return "42", nil }}
	tool := NewGoaCommandTool(newGoaFakeRouter(t), ctx)
	for _, in := range []string{"/config:get active_model", "/config:get:active_model"} {
		out, err := tool.Execute(in)
		if err != nil || out != "42" || gotKey != "active_model" {
			t.Errorf("%q: out=%q err=%v key=%q, want out=42 key=active_model", in, out, err, gotKey)
		}
	}
}

func testGoaConfigGetErrors(t *testing.T) {
	boom := errors.New("unknown key")
	tool := NewGoaCommandTool(newGoaFakeRouter(t), Context{GetConfigKeyFunc: func(string) (string, error) { return "", boom }})
	out, err := tool.Execute("/config:get bad.key")
	if !errors.Is(err, boom) || out != "" {
		t.Fatalf("get error: out=%q err=%v, want empty out and boom", out, err)
	}
	_, err = NewGoaCommandTool(newGoaFakeRouter(t), Context{}).Execute("/config:get a.b")
	if err == nil || err.Error() != "config get is not supported in this context" {
		t.Fatalf("nil GetConfigKeyFunc err = %v", err)
	}
}

func testGoaConfigBareGet(t *testing.T) {
	ctx := Context{
		GetConfigKeyFunc:   func(string) (string, error) { return "", errors.New("must not query empty key") },
		ListConfigKeysFunc: func() string { return "active_model: string\ntools.agent.model: string\n" },
	}
	tool := NewGoaCommandTool(newGoaFakeRouter(t), ctx)
	out, err := tool.Execute("/config:get")
	if err != nil || !strings.Contains(out, "/config:get") || !strings.Contains(out, "tools.agent.model") {
		t.Fatalf("bare get: out=%q err=%v, want usage + key list and nil err", out, err)
	}
}

func testGoaConfigSchemaCb(t *testing.T) {
	ctx := Context{ListConfigKeysFunc: func() string { return "ALL KEYS LIST" }}
	out, err := NewGoaCommandTool(newGoaFakeRouter(t), ctx).Execute("/config:schema")
	if err != nil || out != "ALL KEYS LIST" {
		t.Fatalf("schema: out=%q err=%v", out, err)
	}
	_, err = NewGoaCommandTool(newGoaFakeRouter(t), Context{}).Execute("/config:schema")
	if err == nil || err.Error() != "config schema is not supported in this context" {
		t.Fatalf("nil ListConfigKeysFunc err = %v", err)
	}
}

func testGoaConfigGetAndSchema(t *testing.T) {
	t.Run("get key space and colon forms", testGoaConfigGetForms)
	t.Run("get error and nil callback propagated", testGoaConfigGetErrors)
	t.Run("bare get returns non-error usage plus schema list", testGoaConfigBareGet)
	t.Run("schema uses ListConfigKeysFunc", testGoaConfigSchemaCb)
}

func testGoaConfigReloadCb(t *testing.T) {
	boom := errors.New("reload fallback to defaults")
	out, err := NewGoaCommandTool(newGoaFakeRouter(t), Context{ReloadConfigFunc: func() error { return boom }}).Execute("/config:reload")
	if !errors.Is(err, boom) || out != "" {
		t.Fatalf("reload error: out=%q err=%v", out, err)
	}
	out, err = NewGoaCommandTool(newGoaFakeRouter(t), Context{ReloadConfigFunc: func() error { return nil }}).Execute("/config:reload")
	if err != nil || !strings.Contains(strings.ToLower(out), "reload") {
		t.Fatalf("reload success: out=%q err=%v", out, err)
	}
	_, err = NewGoaCommandTool(newGoaFakeRouter(t), Context{}).Execute("/config:reload")
	if err == nil || err.Error() != "config reload is not supported in this context" {
		t.Fatalf("nil ReloadConfigFunc err = %v", err)
	}
}

func testGoaConfigBareRefused(t *testing.T) {
	var ran atomic.Int32
	cfgCmd := &goaToolFakeCommand{name: "config", runFn: func(Context, []string) error { ran.Add(1); return nil }}
	tool := NewGoaCommandTool(newGoaFakeRouter(t, cfgCmd), Context{})
	want := "bare /config opens an interactive menu; use /config:get <key>, /config:set <key> <value>, or /config:schema"
	for _, in := range []string{"/config", "/config:", "config"} {
		out, err := tool.Execute(in)
		if err == nil || err.Error() != want || out != "" {
			t.Errorf("%q: out=%q err=%v, want %q", in, out, err, want)
		}
	}
	if ran.Load() != 0 {
		t.Errorf("bare /config invoked Run %d times", ran.Load())
	}
}

func testGoaEmptyInputErrors(t *testing.T) {
	tool := NewGoaCommandTool(newGoaFakeRouter(t), Context{})
	for _, in := range []string{"", "   ", `{"command_string":""}`, `{}`} {
		_, err := tool.Execute(in)
		if err == nil || !strings.Contains(err.Error(), "/config:get") || !strings.Contains(err.Error(), "/config:set") {
			t.Errorf("input %q err=%v, want error with /config:get and /config:set examples", in, err)
		}
	}
}

func testGoaConfigReloadAndBare(t *testing.T) {
	t.Run("reload error propagated and success confirmed", testGoaConfigReloadCb)
	t.Run("bare config refused without invoking Run", testGoaConfigBareRefused)
	t.Run("empty input errors with examples", testGoaEmptyInputErrors)
}

func TestGoaToolConfigSetPropagatesErrorAndSuccess(t *testing.T) {
	t.Run("forms", testGoaConfigSetForms)
	t.Run("set errors", testGoaConfigSetErrors)
	t.Run("get and schema", testGoaConfigGetAndSchema)
	t.Run("reload and bare", testGoaConfigReloadAndBare)
}

func TestGoaToolSchemaDescriptionMatchesNonInteractiveContract(t *testing.T) {
	tool := NewGoaCommandTool(NewCommandRouter(NewCommandRegistry(), nil), Context{})
	s := tool.Schema()
	if s.Name != "goa" {
		t.Fatalf("schema name = %q, want goa", s.Name)
	}
	if len(s.Description) == 0 || len(s.Description) > 500 {
		t.Errorf("Description length = %d, want 1..500: %q", len(s.Description), s.Description)
	}
	lower := strings.ToLower(s.Description)
	if !strings.Contains(lower, "non-interactive") {
		t.Errorf("Description should say non-interactive: %q", s.Description)
	}
	if !strings.Contains(lower, "refuses") {
		t.Errorf("Description should state refusals: %q", s.Description)
	}
	if !strings.Contains(s.Description, "/config:get") || !strings.Contains(s.Description, "/config:set") {
		t.Errorf("Description should show /config:get and /config:set examples: %q", s.Description)
	}
	assertGoaToolCommandStringParam(t, s.Schema)
}

func assertGoaToolCommandStringParam(t *testing.T, schema map[string]any) {
	t.Helper()
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatalf("properties type %T", schema["properties"])
	}
	cs, ok := props["command_string"].(map[string]any)
	if !ok {
		t.Fatalf("command_string schema missing: %v", props)
	}
	csDesc, _ := cs["description"].(string)
	if !strings.Contains(csDesc, "/config:") {
		t.Errorf("command_string description should give non-interactive examples, got %q", csDesc)
	}
	b, err := json.Marshal(schema)
	if err != nil || len(b) > 2500 {
		t.Errorf("schema JSON len=%d err=%v, want <=2500", len(b), err)
	}
}

func testGoaAllowlistRefusals(t *testing.T) {
	cases := []struct {
		in    string
		match string
	}{
		{"/mode", "/mode"},
		{"/mode:", "/mode"},
		{"/model", "/model"},
		{"/team", "/team"},
		{"/team run qa-pair", "/team"},
		{"/team:run:qa-pair", "/team"},
		{"/team:activate", "/team"},
		{"/team:add", "/team"},
		{"/quit", "/quit"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			var runs atomic.Int32
			fn := func(Context, []string) error { runs.Add(1); return nil }
			router := newGoaFakeRouter(t,
				&goaToolFakeCommand{name: "mode", runFn: fn},
				&goaToolFakeCommand{name: "model", runFn: fn},
				&goaToolFakeCommand{name: "team", runFn: fn},
				&goaToolFakeCommand{name: "quit", runFn: fn},
			)
			out, err := NewGoaCommandTool(router, Context{}).Execute(tc.in)
			if err == nil {
				t.Fatalf("%q should be refused, got out=%q", tc.in, out)
			}
			if runs.Load() != 0 {
				t.Errorf("refused %q still called Run %d times", tc.in, runs.Load())
			}
			if !strings.Contains(err.Error(), tc.match) {
				t.Errorf("error %q should mention %q (with non-interactive syntax hint)", err, tc.match)
			}
		})
	}
}

func testGoaAllowlistAllowedForms(t *testing.T) {
	cases := []struct {
		in      string
		wantCmd string
		wantArg string
	}{
		{"/mode coder", "mode", "coder"},
		{"/mode:coder", "mode", "coder"},
		{"/model m-x", "model", "m-x"},
		{"/model:m-x", "model", "m-x"},
		{"/thinking", "thinking", ""},
		{"/thinking high", "thinking", "high"},
		{"/team:status", "team", "status"},
		{"/team status", "team", "status"},
		{"/team:off", "team", "off"},
		{"/team:deactivate", "team", "deactivate"},
		{"/team:activate qa-pair", "team", "qa-pair"},
		{"/help", "help", ""},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			var gotArgs []string
			fn := func(ctx Context, args []string) error {
				gotArgs = args
				ctx.Writef("%s", "ran "+tc.wantCmd)
				return nil
			}
			router := newGoaFakeRouter(t,
				&goaToolFakeCommand{name: "mode", runFn: fn},
				&goaToolFakeCommand{name: "model", runFn: fn},
				&goaToolFakeCommand{name: "thinking", runFn: fn},
				&goaToolFakeCommand{name: "team", runFn: fn},
				&goaToolFakeCommand{name: "help", runFn: fn},
			)
			out, err := NewGoaCommandTool(router, Context{}).Execute(tc.in)
			if err != nil || !strings.Contains(out, "ran "+tc.wantCmd) {
				t.Fatalf("%q failed: out=%q err=%v", tc.in, out, err)
			}
			if tc.wantArg == "" {
				return
			}
			if !strings.Contains(strings.Join(gotArgs, " "), tc.wantArg) {
				t.Errorf("%q: args=%v missing %q", tc.in, gotArgs, tc.wantArg)
			}
		})
	}
}

func TestGoaToolAllowlistAndArgFormRefusals(t *testing.T) {
	t.Run("refusals", func(t *testing.T) { testGoaAllowlistRefusals(t) })
	t.Run("allowed forms", func(t *testing.T) { testGoaAllowlistAllowedForms(t) })
	t.Run("SetContextFn invoked per Execute", func(t *testing.T) {
		var calls int
		tool := NewGoaCommandTool(NewCommandRouter(NewCommandRegistry(), nil), Context{})
		tool.SetContextFn(func() Context {
			calls++
			id := calls
			return Context{GetConfigKeyFunc: func(string) (string, error) { return fmt.Sprintf("snap-%d", id), nil }}
		})
		out1, err1 := tool.Execute("/config:get a.b")
		out2, err2 := tool.Execute("/config:get a.b")
		if err1 != nil || err2 != nil || out1 != "snap-1" || out2 != "snap-2" || calls != 2 {
			t.Fatalf("fresh context per Execute failed: out1=%q(%v) out2=%q(%v) calls=%d", out1, err1, out2, err2, calls)
		}
	})
}

type goaConcurrentResult struct {
	idx int
	out string
	err error
}

func checkGoaConcurrentResult(t *testing.T, r goaConcurrentResult, workers int) {
	t.Helper()
	if r.err != nil {
		t.Errorf("worker %d error: %v", r.idx, r.err)
		return
	}
	if r.idx >= workers {
		ownTag := fmt.Sprintf("help-output-tag%02d", r.idx-workers)
		if !strings.Contains(r.out, ownTag) || strings.Contains(r.out, "set ") {
			t.Errorf("router worker %d cross-talk in out %q (want %q)", r.idx, r.out, ownTag)
		}
		return
	}
	ownVal := fmt.Sprintf("value-%02d", r.idx)
	if !strings.Contains(r.out, ownVal) {
		t.Errorf("worker %d out %q missing own value %s", r.idx, r.out, ownVal)
	}
	for j := 0; j < workers; j++ {
		other := fmt.Sprintf("value-%02d", j)
		if j != r.idx && strings.Contains(r.out, other) {
			t.Errorf("worker %d out %q contains other value %s", r.idx, r.out, other)
		}
	}
}

func TestGoaToolConcurrentExecuteIsRaceFree(t *testing.T) {
	const workers = 16
	var mu sync.Mutex
	vals := make(map[string]string)
	ctx := Context{
		SetConfigKeyFunc: func(k, v string) error {
			mu.Lock()
			vals[k] = v
			mu.Unlock()
			return nil
		},
		GetConfigKeyFunc: func(k string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			return vals[k], nil
		},
	}
	helpFn := func(c Context, args []string) error {
		c.Writef("%s", "help-output-"+strings.Join(args, "_"))
		return nil
	}
	router := newGoaFakeRouter(t, &goaToolFakeCommand{name: "help", runFn: helpFn})
	tool := NewGoaCommandToolWithContextFn(router, func() Context { return ctx })

	stopSetter := make(chan struct{})
	var setterWG sync.WaitGroup
	setterWG.Add(1)
	go func() {
		defer setterWG.Done()
		for {
			select {
			case <-stopSetter:
				return
			default:
				tool.SetContextFn(func() Context { return ctx })
			}
		}
	}()
	defer func() {
		close(stopSetter)
		setterWG.Wait()
	}()

	results := make(chan goaConcurrentResult, workers*2)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			key := fmt.Sprintf("k%d", i)
			val := fmt.Sprintf("value-%02d", i)
			out, err := tool.Execute("/config:set " + key + " " + val)
			results <- goaConcurrentResult{idx: i, out: out, err: err}
		}(i)
		go func(i int) {
			defer wg.Done()
			arg := fmt.Sprintf("tag%02d", i)
			out, err := tool.Execute("/help:" + arg)
			results <- goaConcurrentResult{idx: workers + i, out: out, err: err}
		}(i)
	}
	wg.Wait()
	close(results)

	seen := 0
	for r := range results {
		seen++
		checkGoaConcurrentResult(t, r, workers)
	}
	if seen != workers*2 {
		t.Fatalf("got %d results, want %d", seen, workers*2)
	}
}

func TestGoaToolRunsRouterCommandsOnCommandLoopAndPropagatesErrors(t *testing.T) {
	type loopJob struct {
		fn  func()
		did chan struct{}
	}
	jobs := make(chan loopJob)
	workerDone := make(chan struct{})
	var loopFlag bool // read and written only on loop worker goroutine
	onLoopSeen := &atomic.Bool{}
	go func() {
		defer close(workerDone)
		for j := range jobs {
			loopFlag = true
			j.fn()
			loopFlag = false
			close(j.did)
		}
	}()
	defer func() { close(jobs); <-workerDone }()

	runOnLoop := func(fn func() error) error {
		var err error
		did := make(chan struct{})
		jobs <- loopJob{fn: func() { err = fn() }, did: did}
		select {
		case <-did:
			return err
		case <-time.After(2 * time.Second):
			return errors.New("loop runner timed out")
		}
	}

	sentinel := errors.New("mode switch refused")
	helpCmd := &goaToolFakeCommand{name: "help", runFn: func(ctx Context, _ []string) error {
		if loopFlag {
			onLoopSeen.Store(true)
		}
		ctx.Writef("help body")
		return nil
	}}
	modeCmd := &goaToolFakeCommand{name: "mode", runFn: func(ctx Context, _ []string) error {
		ctx.Writef("partial before error")
		return sentinel
	}}
	router := newGoaFakeRouter(t, helpCmd, modeCmd)
	tool := NewGoaCommandTool(router, Context{RunOnCommandLoopFunc: runOnLoop})

	out, err := tool.Execute("/help")
	if err != nil || !strings.Contains(out, "help body") || !onLoopSeen.Load() {
		t.Fatalf("/help should run on command loop: out=%q err=%v onLoop=%v", out, err, onLoopSeen.Load())
	}

	out, err = tool.Execute("/mode:confirm")
	if !errors.Is(err, sentinel) {
		t.Fatalf("Run sentinel error must propagate via errors.Is, got %v (out=%q)", err, out)
	}
	if out != "" || strings.Contains(out, "✓") || strings.Contains(out, "completed successfully") {
		t.Fatalf("error path must not return misleading output, got %q", out)
	}
}
