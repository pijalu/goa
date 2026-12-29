// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tui"
)

// GoaCommandTool exposes a tightly scoped set of non-interactive Goa commands
// to the LLM as a single tool named "goa".
//
// Interactive UI callbacks are replaced with non-blocking recording guards on
// a per-Execute context copy; commands that touch UI prompts/selectors fail
// closed with an error rather than returning misleading success text.
type GoaCommandTool struct {
	router *CommandRouter
	ctxMu  sync.RWMutex
	ctxFn  func() Context
	ctx    Context
}

// NewGoaCommandTool creates a new GoaCommandTool with a fixed context.
func NewGoaCommandTool(router *CommandRouter, ctx Context) *GoaCommandTool {
	return &GoaCommandTool{router: router, ctx: ctx}
}

// NewGoaCommandToolWithContextFn creates a GoaCommandTool that resolves the
// execution context lazily on every Execute call.
func NewGoaCommandToolWithContextFn(router *CommandRouter, ctxFn func() Context) *GoaCommandTool {
	return &GoaCommandTool{router: router, ctxFn: ctxFn}
}

// SetContextFn updates the lazy context provider. Safe to call concurrently
// with Execute.
func (g *GoaCommandTool) SetContextFn(ctxFn func() Context) {
	g.ctxMu.Lock()
	defer g.ctxMu.Unlock()
	g.ctxFn = ctxFn
}

// Schema returns the tool schema for the goa tool.
func (g *GoaCommandTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name: "goa",
		Description: "Run non-interactive Goa commands only. Refuses interactive menus/prompts and session lifecycle commands (/quit, /new, /clear). " +
			"Use /config:get <key>, /config:set <key> <value>, /config:schema, /config:reload, /help, /docs, /mode <mode>, /model <id>, /thinking [level], /team:status.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command_string": map[string]any{
					"type":        "string",
					"description": "Non-interactive command string, e.g. '/config:get active_model', '/config:set tools.agent.model gpt-5', '/config:schema', '/mode confirm'",
				},
			},
			"required": []string{"command_string"},
		},
	}
}

// goaCommandParams holds the parsed input for GoaCommandTool.
type goaCommandParams struct {
	CommandString string `json:"command_string"`
}

type goaAllowedSpec struct {
	name    string
	example string
}

// goaAllowedSpecs is the single source of truth for allowlisted command names
// and the examples rendered into refusal hints.
var goaAllowedSpecs = []goaAllowedSpec{
	{"config", "/config:get"},
	{"config", "/config:set"},
	{"config", "/config:schema"},
	{"config", "/config:reload"},
	{"help", "/help"},
	{"docs", "/docs"},
	{"mode", "/mode <mode>"},
	{"model", "/model <model-id>"},
	{"thinking", "/thinking [level]"},
	{"team", "/team:status"},
}

var goaDeniedNames = map[string]bool{
	"quit": true, "exit": true, "new": true, "clear": true,
	"restart": true, "kill": true, "shutdown": true,
}

const (
	goaBuiltinCommandPkg = "github.com/pijalu/goa/core/commands"
	goaBareConfigMessage = "bare /config opens an interactive menu; use /config:get <key>, /config:set <key> <value>, or /config:schema"
	goaTeamHint          = "use /team:status, /team:activate <name>, or /team:off (or /team:deactivate)"
	goaExamplesHint      = "/config:get <key>, /config:set <key> <value>, /config:schema"
)

var goaAllowlistHintText = buildGoaAllowlistHint()

func buildGoaAllowlistHint() string {
	examples := make([]string, 0, len(goaAllowedSpecs))
	for _, spec := range goaAllowedSpecs {
		examples = append(examples, spec.example)
	}
	return "allowed non-interactive commands include " + strings.Join(examples, ", ")
}

func isGoaAllowlistedName(name string) bool {
	for _, spec := range goaAllowedSpecs {
		if spec.name == name {
			return true
		}
	}
	return false
}

func isGoaDenylisted(name string) bool {
	return goaDeniedNames[strings.ToLower(name)]
}

func goaDenyError(name string) error {
	return fmt.Errorf("command /%s is not allowed from the goa tool (session lifecycle)", name)
}

func goaEmptyCommandError() error {
	return fmt.Errorf("no command provided; non-interactive examples: %s", goaExamplesHint)
}

func goaInteractiveRefusalError(name string) error {
	return fmt.Errorf("command /%s requires interactive selection/input and cannot be run by the goa tool; use non-interactive syntax such as /config:get <key> or /config:set <key> <value>", name)
}

func isBuiltinGoaCommand(cmd Command) bool {
	if cmd == nil {
		return false
	}
	t := reflect.TypeOf(cmd)
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	pkg := t.PkgPath()
	return pkg == goaBuiltinCommandPkg || strings.HasPrefix(pkg, goaBuiltinCommandPkg+"/")
}

// Execute runs a non-interactive Goa command. Config get/set/schema/reload go
// through strict host callbacks (which own command-loop marshaling and atomic
// persistence/rollback); other admitted commands run via the router inside the
// command-loop barrier with interactive guards and per-call output capture.
func (g *GoaCommandTool) Execute(input string) (string, error) {
	cmdStr := goaCommandInput(input)
	word, rawTail, docLevel := splitGoaCommandHead(cmdStr)
	if word == "" {
		return "", goaEmptyCommandError()
	}
	if isGoaDenylisted(word) {
		return "", goaDenyError(word)
	}

	runCtx, flag := g.guardedRunContext()
	if word == "config" && docLevel == DocSuffixNone {
		out, handled, err := handleGoaConfigCommand(runCtx, rawTail)
		if flag.Load() {
			return "", goaInteractiveRefusalError(word)
		}
		if handled {
			return out, err
		}
	}
	return g.executeRouterCommand(runCtx, word, rawTail, docLevel, flag)
}

// IsRetryable returns false — command execution errors are deterministic.
func (g *GoaCommandTool) IsRetryable(err error) bool {
	return false
}

func (g *GoaCommandTool) baseContext() Context {
	g.ctxMu.RLock()
	ctxFn, base := g.ctxFn, g.ctx
	g.ctxMu.RUnlock()
	if ctxFn != nil {
		return ctxFn()
	}
	return base
}

func (g *GoaCommandTool) guardedRunContext() (Context, *atomic.Bool) {
	runCtx := g.baseContext()
	runCtx.NonInteractive = true
	var sb strings.Builder
	runCtx.OutputBuffer = &sb
	flag := &atomic.Bool{}
	guardInteractiveContext(&runCtx, flag)
	return runCtx, flag
}

func (g *GoaCommandTool) executeRouterCommand(runCtx Context, word, rawTail string, docLevel DocSuffix, flag *atomic.Bool) (string, error) {
	if g.router == nil {
		return "", fmt.Errorf("goa command router not configured")
	}
	parseInput := goaCanonicalRouterInput(word, rawTail)
	result := g.router.Parse(parseInput)
	if result != nil {
		result.DocLevel = docLevel
		result.IsHelp = docLevel != DocSuffixNone
	}
	if err := checkGoaCommandAdmission(word, rawTail, docLevel, result); err != nil {
		return "", err
	}
	if result == nil {
		return "", fmt.Errorf("not a command: %s", parseInput)
	}
	return g.runRouterGuarded(runCtx, result, word, flag)
}

func (g *GoaCommandTool) runRouterGuarded(runCtx Context, result *RouteResult, word string, flag *atomic.Bool) (string, error) {
	// Never let allowlisted commands mutate a published immutable snapshot.
	if runCtx.Config != nil && runCtx.PublishLiveConfigFunc != nil {
		runCtx.Config = runCtx.Config.DeepCopy()
	}
	var out string
	err := runCtx.RunOnCommandLoop(func() error {
		var e error
		out, e = g.router.Execute(runCtx, result)
		return e
	})
	if flag.Load() {
		return "", goaInteractiveRefusalError(word)
	}
	if err != nil {
		return "", err
	}
	return out, nil
}

// guardInteractiveContext replaces every interactive callback with a non-nil
// guard so Context method fallbacks (which otherwise invoke completion
// callbacks on nil) can never run and host UI callbacks are never touched.
func guardInteractiveContext(ctx *Context, flag *atomic.Bool) {
	ctx.SelectOptionFunc = func(string, []tui.SelectorItem, string, func(string, bool)) { flag.Store(true) }
	ctx.SelectOptionKeyedFunc = func(string, []tui.SelectorItem, string, tui.SelectorKeymap, func(string, bool)) {
		flag.Store(true)
	}
	ctx.SelectOptionAsyncFunc = func(string, func() []tui.SelectorItem, func(string, bool)) { flag.Store(true) }
	ctx.SelectOptionStickyFunc = func(string, []tui.SelectorItem, string, func(string, bool)) { flag.Store(true) }
	ctx.ConfirmMultiFunc = func(string, string, []tui.ConfirmOption, string, bool, func(tui.MultiConfirmResult)) {
		flag.Store(true)
	}
	ctx.UpdateSelectorItemsFunc = func([]tui.SelectorItem) { flag.Store(true) }
	ctx.ShowInputFunc = func(string, string, func(string, bool)) { flag.Store(true) }
	ctx.ClarifyFunc = func(*tui.ClarifyCard) (string, bool) { flag.Store(true); return "", false }
	ctx.RequestMainInput = func(string, func(string)) { flag.Store(true) }
}

func goaCommandInput(input string) string {
	trimmed := strings.TrimSpace(input)
	cmdStr := input
	if strings.HasPrefix(trimmed, "{") {
		var p goaCommandParams
		if err := json.Unmarshal([]byte(trimmed), &p); err == nil {
			cmdStr = p.CommandString
		}
	}
	return strings.TrimSpace(cmdStr)
}

func splitGoaCommandHead(cmdStr string) (word, rawTail string, docLevel DocSuffix) {
	s := strings.TrimSpace(cmdStr)
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	body, docLevel := splitDocSuffix(s[1:])
	body = strings.TrimLeft(body, " \t")
	idx := strings.IndexAny(body, ": \t\n")
	if idx < 0 {
		return strings.ToLower(body), "", docLevel
	}
	return strings.ToLower(body[:idx]), body[idx:], docLevel
}

func goaCanonicalRouterInput(word, rawTail string) string {
	tail := strings.TrimLeft(rawTail, ": \t")
	if tail == "" {
		return "/" + word
	}
	return "/" + word + ":" + tail
}

func checkGoaCommandAdmission(word, rawTail string, docLevel DocSuffix, result *RouteResult) error {
	if result != nil && result.Command != nil {
		cname := strings.ToLower(result.Command.Name())
		if isGoaDenylisted(cname) {
			return goaDenyError(cname)
		}
	}
	policyWord := canonicalGoaPolicyWord(word, result)
	if isGoaAllowlistedName(policyWord) {
		return checkGoaBuiltinPolicy(policyWord, rawTail, docLevel)
	}
	if result == nil || result.Command == nil {
		return nil
	}
	if isBuiltinGoaCommand(result.Command) {
		return fmt.Errorf("command /%s is not supported by the goa tool; %s", result.Command.Name(), goaAllowlistHintText)
	}
	return nil
}

func canonicalGoaPolicyWord(word string, result *RouteResult) string {
	if result == nil || result.Command == nil || isGoaAllowlistedName(word) {
		return word
	}
	cname := strings.ToLower(result.Command.Name())
	if isGoaAllowlistedName(cname) {
		return cname
	}
	return word
}

func checkGoaBuiltinPolicy(word, rawTail string, docLevel DocSuffix) error {
	if docLevel != DocSuffixNone || !isGoaAllowlistedName(word) {
		return nil
	}
	switch word {
	case "mode":
		return requireGoaTail(rawTail, "bare /mode opens a selector and is not supported by the goa tool; use /mode <mode> (non-interactive), e.g. /mode confirm")
	case "model":
		return requireGoaTail(rawTail, "bare /model opens a selector and is not supported by the goa tool; use /model <model-id> (non-interactive)")
	case "team":
		return checkGoaTeamTail(rawTail)
	default:
		return nil
	}
}

func requireGoaTail(rawTail, hint string) error {
	if strings.TrimLeft(rawTail, ": \t") == "" {
		return errors.New(hint)
	}
	return nil
}

func checkGoaTeamTail(rawTail string) error {
	sub, rest := splitGoaTeamArg(rawTail)
	switch sub {
	case "status", "off", "deactivate":
		return nil
	case "activate":
		if rest == "" {
			return errors.New("bare /team:activate needs a team name and is not supported by the goa tool; " + goaTeamHint)
		}
		return nil
	case "":
		return errors.New("bare /team opens a selector and is not supported by the goa tool; " + goaTeamHint)
	default:
		return fmt.Errorf("team subcommand /team:%s is not supported by the goa tool; %s", sub, goaTeamHint)
	}
}

func splitGoaTeamArg(rawTail string) (sub, rest string) {
	s := strings.TrimLeft(rawTail, ": \t")
	idx := strings.IndexAny(s, ": \t")
	if idx < 0 {
		return strings.ToLower(s), ""
	}
	sub = strings.ToLower(s[:idx])
	rest = strings.TrimSpace(strings.TrimLeft(s[idx:], ": \t"))
	return sub, rest
}

// parseConfigCommandString parses the tail after "/config" (with or without a
// leading colon, e.g. "set key value" or ":set:key:value"). Value parsing for
// "set" mirrors core/commands parseConfigKeyValueTail: exactly one separator
// after the key is consumed and the rest of the value stays verbatim.
func parseConfigCommandString(s string) (sub, key, value string, err error) {
	s = strings.TrimLeft(s, " \t")
	s = strings.TrimPrefix(s, ":")
	s = strings.TrimLeft(s, " \t")
	sub, tail := splitGoaSubHead(s)
	sub = strings.ToLower(sub)
	switch sub {
	case "set":
		key, value, err = parseGoaConfigSetTail(tail)
		return sub, key, value, err
	case "get", "schema":
		return sub, goaFirstConfigToken(tail), "", nil
	default:
		return sub, "", "", nil
	}
}

func splitGoaSubHead(s string) (sub, tail string) {
	idx := strings.IndexAny(s, ": \t")
	if idx < 0 {
		return s, ""
	}
	return s[:idx], s[idx:]
}

func parseGoaConfigSetTail(tail string) (key, value string, err error) {
	t := strings.TrimPrefix(tail, ":")
	t = strings.TrimLeft(t, " \t")
	if t == "" {
		return "", "", fmt.Errorf("usage: /config:set <key> <value>")
	}
	idx := strings.IndexAny(t, " \t:")
	if idx < 0 {
		return t, "", nil
	}
	return t[:idx], strings.TrimRight(t[idx+1:], "\r\n"), nil
}

func goaFirstConfigToken(tail string) string {
	t := strings.TrimLeft(strings.TrimPrefix(tail, ":"), " \t")
	if idx := strings.IndexAny(t, " \t:"); idx >= 0 {
		return t[:idx]
	}
	return t
}

func handleGoaConfigCommand(ctx Context, rawTail string) (out string, handled bool, err error) {
	sub, key, value, perr := parseConfigCommandString(rawTail)
	if perr != nil {
		return "", true, perr
	}
	switch sub {
	case "":
		return "", true, errors.New(goaBareConfigMessage)
	case "set":
		res, e := setViaGoaCallback(ctx, key, value)
		return res, true, e
	case "get":
		if key == "schema" {
			res, e := schemaViaGoaCallback(ctx)
			return res, true, e
		}
		if key == "" {
			return goaBareConfigGetSummary(ctx), true, nil
		}
		res, e := getViaGoaCallback(ctx, key)
		return res, true, e
	case "schema":
		res, e := schemaViaGoaCallback(ctx)
		return res, true, e
	case "reload":
		res, e := reloadViaGoaCallback(ctx)
		return res, true, e
	default:
		// add/remove/temp or unknown subs route through guarded router.
		return "", false, nil
	}
}

func setViaGoaCallback(ctx Context, key, value string) (string, error) {
	if ctx.SetConfigKeyFunc == nil {
		return "", errors.New("config set is not supported in this context")
	}
	if err := ctx.SetConfigKeyFunc(key, value); err != nil {
		return "", err
	}
	shown := value
	if ctx.GetConfigKeyFunc != nil {
		if got, err := ctx.GetConfigKeyFunc(key); err == nil {
			shown = got
		}
	}
	return fmt.Sprintf("set %s = %s", key, shown), nil
}

func getViaGoaCallback(ctx Context, key string) (string, error) {
	if ctx.GetConfigKeyFunc == nil {
		return "", errors.New("config get is not supported in this context")
	}
	return ctx.GetConfigKeyFunc(key)
}

func goaBareConfigGetSummary(ctx Context) string {
	const usage = "usage: /config:get <key> (or /config:schema for all keys)\n"
	if ctx.ListConfigKeysFunc == nil {
		return usage
	}
	return usage + ctx.ListConfigKeysFunc()
}

func schemaViaGoaCallback(ctx Context) (string, error) {
	if ctx.ListConfigKeysFunc == nil {
		return "", errors.New("config schema is not supported in this context")
	}
	return ctx.ListConfigKeysFunc(), nil
}

func reloadViaGoaCallback(ctx Context) (string, error) {
	if ctx.ReloadConfigFunc == nil {
		return "", errors.New("config reload is not supported in this context")
	}
	if err := ctx.ReloadConfigFunc(); err != nil {
		return "", err
	}
	return "config reloaded successfully", nil
}
