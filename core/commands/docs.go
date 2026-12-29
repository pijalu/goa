// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands/help"
	"github.com/pijalu/goa/docs"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tui"
)

// DocsCommand provides access to embedded documentation.
type DocsCommand struct{}

func (c *DocsCommand) Name() string      { return "docs" }
func (c *DocsCommand) Aliases() []string { return []string{} }
func (c *DocsCommand) ShortHelp() string { return "View embedded documentation about Goa" }
func (c *DocsCommand) LongHelp() string {
	return help.LongHelp(c.Name())
}

func (c *DocsCommand) CompleteArgs(ctx core.Context, prefix string) []core.ArgCompletion {
	var comps []core.ArgCompletion
	if ctx.DocsProvider != nil {
		list, err := ctx.DocsProvider.List()
		if err == nil {
			for _, d := range list {
				if prefix == "" || strings.HasPrefix(strings.ToLower(d.Name), strings.ToLower(prefix)) {
					comps = append(comps, core.ArgCompletion{Value: d.Name, Description: d.Description})
				}
			}
		}
	}
	return comps
}

func (c *DocsCommand) Run(ctx core.Context, args []string) error {
	return runDocsCommand(ctx, ctx.DocsProvider, args)
}

func runDocsCommand(out core.OutputWriter, dp core.DocsProvider, args []string) error {
	if dp == nil {
		if len(args) == 0 {
			return listBuiltinDocs(out)
		}
		return showBuiltinDoc(out, args[0])
	}

	if len(args) == 0 {
		return listDocs(out, dp)
	}
	return showDoc(out, dp, args[0])
}

// /tools — lists available tools and toggles optional ones
type ToolsDocCommand struct{}

func (c *ToolsDocCommand) Name() string      { return "tools" }
func (c *ToolsDocCommand) Aliases() []string { return []string{} }
func (c *ToolsDocCommand) ShortHelp() string {
	return "List, inspect, run, or toggle available tools"
}
func (c *ToolsDocCommand) LongHelp() string {
	return help.LongHelp(c.Name())
}

func (c *ToolsDocCommand) CompleteArgs(ctx core.Context, prefix string) []core.ArgCompletion {
	if idx := strings.LastIndex(prefix, ":"); idx >= 0 {
		return completeToolToggleSuffix(ctx, prefix[:idx], prefix[idx+1:])
	}
	return completeToolNames(ctx, prefix)
}

func completeToolToggleSuffix(ctx core.Context, name, suffix string) []core.ArgCompletion {
	if !isConfigurableTool(name) {
		return nil
	}
	if ctx.Config == nil {
		return nil
	}
	enabled := getToolEnabled(ctx.Config, name)
	nextValue := "off"
	desc := "disable " + name
	if !enabled {
		nextValue = "on"
		desc = "enable " + name
	}
	if suffix != "" && !strings.HasPrefix(nextValue, suffix) {
		return nil
	}
	return []core.ArgCompletion{{Value: name + ":" + nextValue, Description: desc}}
}

func completeToolNames(ctx core.Context, prefix string) []core.ArgCompletion {
	var comps []core.ArgCompletion
	for _, name := range tools.ConfigurableToolNames() {
		if prefix == "" || strings.HasPrefix(name, prefix) {
			comps = append(comps, core.ArgCompletion{Value: name, Description: toolStatusLabel(ctx, name)})
		}
	}
	if ctx.ToolRegistry != nil {
		for _, t := range ctx.ToolRegistry.All() {
			schema := t.Schema()
			if prefix == "" || strings.HasPrefix(schema.Name, prefix) {
				comps = append(comps, core.ArgCompletion{Value: schema.Name, Description: schema.Description})
			}
		}
	}
	return comps
}

func (c *ToolsDocCommand) Run(ctx core.Context, args []string) error {
	if len(args) == 0 {
		return listTools(ctx, ctx.ToolRegistry)
	}

	// Parse "name:on" / "name:off" forms.
	name, onOff, ok := parseToolToggleArgs(args)
	if ok {
		return toggleTool(ctx, name, onOff)
	}

	// Single arg: show tool detail or help
	if len(args) == 1 && !strings.Contains(args[0], "=") {
		return showToolDetail(ctx, ctx.ToolRegistry, args[0])
	}

	// Tool execution: /tools:<name>:<key>=<value>,<key>=<value>,...
	// The router splits on colon, so args = [name, "key=val,key=val,..."]
	return runToolDirect(ctx, args)
}

// parseValue auto-detects booleans and numbers from a string value.
func parseValue(val string) any {
	if b, err := strconv.ParseBool(val); err == nil {
		return b
	}
	if n, err := strconv.Atoi(val); err == nil {
		return n
	}
	if f, err := strconv.ParseFloat(val, 64); err == nil {
		return f
	}
	return val
}

// handleBareValue stores a key=val pair without '=' into the params map.
// First bare value becomes "pattern"; subsequent ones become boolean flags.
func handleBareValue(params map[string]any, pair string) {
	if _, exists := params["pattern"]; !exists {
		params["pattern"] = pair
	} else {
		params[pair] = true
	}
}

// parseKeyValuePairs converts "key=val,key2=val2" into a map, handling
// bare values (no '=') as the "pattern" key and auto-parsing numbers/bools.
func parseKeyValuePairs(raw string) map[string]any {
	params := make(map[string]any)
	if raw == "" {
		return params
	}
	for _, pair := range strings.Split(raw, ",") {
		pair = strings.TrimSpace(pair)
		if pair == "" {
			continue
		}
		eqIdx := strings.IndexByte(pair, '=')
		if eqIdx < 0 {
			handleBareValue(params, pair)
			continue
		}
		key := strings.TrimSpace(pair[:eqIdx])
		val := strings.TrimSpace(pair[eqIdx+1:])
		if key == "" {
			continue
		}
		params[key] = parseValue(val)
	}
	return params
}

// runToolDirect executes a tool directly with parameters from the command line.
func runToolDirect(ctx core.Context, args []string) error {
	if len(args) < 2 {
		writeStr(ctx, "Usage: /tools:<tool-name>:<param1>=<value1>,<param2>=<value2>,...\n")
		return nil
	}

	toolName := args[0]

	if ctx.ToolRegistry == nil {
		writeFmt(ctx, "Tool registry not available.\n")
		return nil
	}
	tool, ok := ctx.ToolRegistry.Get(toolName)
	if !ok {
		writeFmt(ctx, "Tool %q not found.\n", toolName)
		return nil
	}

	schema := tool.Schema()
	params := parseKeyValuePairs(args[1])

	// Validate required parameters from schema
	missing := missingRequiredParams(schema, params)
	if len(missing) > 0 {
		writeFmt(ctx, "Missing required parameter(s): %s\n", strings.Join(missing, ", "))
		writeFmt(ctx, "Usage: /tools:%s:<key>=<value>,...\n", toolName)
		printParamHelp(ctx, schema, missing)
		return nil
	}

	inputBytes, err := json.Marshal(params)
	if err != nil {
		writeFmt(ctx, "Failed to build tool input: %v\n", err)
		return nil
	}

	input := string(inputBytes)
	writeFmt(ctx, "⚡ Running %s...\n", toolName)
	result, err := tool.Execute(input)
	if err != nil {
		writeFmt(ctx, "%s error: %v\n", toolName, err)
		return nil
	}

	writeStr(ctx, result)
	if !strings.HasSuffix(result, "\n") {
		writeStr(ctx, "\n")
	}
	return nil
}

// missingRequiredParams returns param names declared required in schema that
// are absent from params.
func missingRequiredParams(schema agentic.ToolSchema, params map[string]any) []string {
	if schema.Schema == nil {
		return nil
	}
	reqList, ok := schema.Schema["required"].([]any)
	if !ok {
		return nil
	}
	var missing []string
	for _, r := range reqList {
		name, ok := r.(string)
		if !ok {
			continue
		}
		if _, exists := params[name]; !exists {
			missing = append(missing, name)
		}
	}
	return missing
}

// printParamHelp shows expected parameter details for missing params.
func printParamHelp(ctx core.Context, schema agentic.ToolSchema, missing []string) {
	props, ok := schema.Schema["properties"].(map[string]any)
	if !ok {
		return
	}
	for _, name := range missing {
		p, ok := props[name].(map[string]any)
		if !ok {
			continue
		}
		typ, _ := p["type"].(string)
		desc, _ := p["description"].(string)
		writeFmt(ctx, "  --%-20s %s  %s\n", name, typ, desc)
	}
}

// parseToolToggleArgs extracts a tool name and on/off state from arguments.
func parseToolToggleArgs(args []string) (name, onOff string, ok bool) {
	if len(args) == 1 {
		if idx := strings.LastIndex(args[0], ":"); idx >= 0 {
			name = args[0][:idx]
			onOff = args[0][idx+1:]
			if isConfigurableTool(name) && isToolToggleOnOff(onOff) {
				return name, onOff, true
			}
			return "", "", false
		}
	}
	if len(args) == 2 {
		name = args[0]
		onOff = args[1]
		if isConfigurableTool(name) && isToolToggleOnOff(onOff) {
			return name, onOff, true
		}
		return "", "", false
	}
	return "", "", false
}

func isToolToggleOnOff(s string) bool {
	switch strings.ToLower(s) {
	case "on", "off":
		return true
	}
	return false
}

// isConfigurableTool reports whether name is a runtime-toggleable tool.
func isConfigurableTool(name string) bool {
	_, ok := tools.ConfigurableToolByName(name)
	return ok
}

// toolStatusLabel returns a short description of the configured state.
func toolStatusLabel(ctx core.Context, name string) string {
	if ctx.Config == nil {
		return "unknown"
	}
	if !getToolEnabled(ctx.Config, name) {
		return "disabled"
	}
	// An enabled tool can still be gated off by the host (generate_image with no
	// image-capable provider). The completion line is the only place the user sees
	// that before selecting the tool, so it must carry the reason.
	if reason := ToolGateReasonText(ctx, name); reason != "" {
		return "blocked — " + reason
	}
	return "enabled"
}

// getToolEnabled reads the enabled flag for a configurable tool.
//
// The flag is resolved by YAML path from the tool's own metadata
// (ConfigurableTool.FlagPath) via config.BoolFlag, so a tool whose switch lives
// in its own section — tools.image_generation.enabled, tools.smartsearch.enabled —
// or is stored inverted (ask_user_question on clarify_disabled) needs no branch here.
//
// Plain bool leaves (every tools.enabled.* field, including clarify_disabled,
// and tools.smartsearch.enabled) always report stated=true and read the struct
// field value directly (converted by ct.FlagValue when Invert is set): on a
// zero-value &config.Config{} they read that struct's false values (so
// clarify_disabled=false yields ask_user_question enabled), NOT ct.Default.
// The fallback to ct.Default applies ONLY when config.BoolFlag reports
// stated=false — a nil *bool leaf (e.g. tools.image_generation.enabled when
// unset on a bare struct) or a path the struct does not carry.
func getToolEnabled(cfg *config.Config, name string) bool {
	ct, ok := tools.ConfigurableToolByName(name)
	if !ok {
		return false
	}
	stored, stated := config.BoolFlag(cfg, ct.FlagPath())
	if !stated {
		return ct.Default
	}
	return ct.FlagValue(stored)
}

// setToolEnabled updates the enabled flag for a configurable tool.
func setToolEnabled(cfg *config.Config, name string, enabled bool) {
	ct, ok := tools.ConfigurableToolByName(name)
	if !ok {
		return
	}
	config.SetBoolFlag(cfg, ct.FlagPath(), ct.FlagValue(enabled))
}

// toolSaveKeyValue returns the config-saver path and YAML value for a tool's
// enabled flag, taken from the tool's own metadata.
func toolSaveKeyValue(name string, enabled bool) (path []string, value bool) {
	ct, ok := tools.ConfigurableToolByName(name)
	if !ok {
		return []string{"tools", "enabled", name}, enabled
	}
	return strings.Split(ct.FlagPath(), "."), ct.FlagValue(enabled)
}

// toggleTool enables or disables a configurable tool, persists the change,
// and updates the active agent's tool list. It is the /tools:<name>:on|off and
// /docs …:on|off surface of the shared primitive (ApplyToolToggle), so it can
// never disagree with /config → Tools.
func toggleTool(ctx core.Context, name, onOff string) error {
	enabled := parseToolOnOff(onOff)
	outcome, err := ApplyToolToggle(ctx, name, enabled)
	if err != nil {
		if errors.Is(err, errToolToggleNoConfig) {
			return err
		}
		ctx.Writef("%s\n", ToolToggleErrorText(err))
		return nil
	}
	ctx.Writef("%s\n", ToolToggleMessage(name, enabled, outcome))
	if outcome != ToolToggleUnchanged {
		ctx.Flash(fmt.Sprintf("Tool %s %s", name, onOffLabel(enabled)))
	}
	// A config-gated tool whose flag is now on can still be blocked by its live
	// gate. Say which, once, right after the outcome line: "restart to apply"
	// would send the user looking for the wrong problem.
	if enabled {
		if blocked, ok := ToolGateBlockedMessage(ctx, name); ok {
			ctx.Writef("%s\n", blocked)
		}
	}
	return nil
}

// toolSummaryLine returns a clean single-line summary of a tool description
// for list display. Embedded doc files may begin with an SPDX license header
// inside an HTML comment (<!-- ... -->); that leading comment block is stripped
// and the first non-empty content line returned, so a tool whose description is
// loaded from a Markdown file shows a real summary like every other tool.
func toolSummaryLine(desc string) string {
	s := strings.TrimSpace(desc)
	// Strip a single leading HTML comment block (e.g. an SPDX header).
	if strings.HasPrefix(s, "<!--") {
		if end := strings.Index(s, "-->"); end >= 0 {
			s = strings.TrimSpace(s[end+len("-->"):])
		}
	}
	// Return the first non-empty line so multi-paragraph docs collapse to a
	// one-line summary.
	for _, line := range strings.Split(s, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return s
}

func showToolDetail(out core.OutputWriter, reg core.ToolRegistry, name string) error {
	if reg == nil {
		writeStr(out, "Tool registry not available.\n")
		return nil
	}
	tool, found := reg.Get(name)
	if !found {
		writeFmt(out, "Tool not found: %s\n", name)
		writeStr(out, "Use /tools:to list available tools.\n")
		return nil
	}
	schema := tool.Schema()
	writeFmt(out, "🔧 Tool: %s\n", schema.Name)
	writeStr(out, ansi.RepeatHorizontal(40)+"\n")
	if isDeferredTool(tool) {
		writeStr(out, "  🔍 Schema not in the prompt — the model runs it through the `tool` proxy (operation=exec) or asks for its schema (operation=search).\n")
	} else {
		writeStr(out, "  Default part of prompt — schema always shipped to the model.\n")
	}
	writeFmt(out, "  %s\n\n", schema.Description)

	printToolParams(out, schema)
	printToolDocs(out, tool)

	// Show execution example
	props, _ := schema.Schema["properties"].(map[string]any)
	if props != nil {
		writeStr(out, "Execute:\n")
		writeFmt(out, "  /tools:%s:<key>=<value>,...\n\n", schema.Name)
	}
	return nil
}

func printToolParams(out core.OutputWriter, schema agentic.ToolSchema) {
	if schema.Schema == nil {
		return
	}
	props, _ := schema.Schema["properties"].(map[string]any)
	if props == nil {
		return
	}
	required := extractRequired(schema.Schema)
	writeStr(out, "Parameters:\n")
	for paramName, paramVal := range props {
		p, _ := paramVal.(map[string]any)
		desc, _ := p["description"].(string)
		typ, _ := p["type"].(string)
		reqStr := ""
		if _, isReq := required[paramName]; isReq {
			reqStr = " (required)"
		}
		writeFmt(out, "  %-15s %s%s\n", paramName, typ, reqStr)
		if desc != "" {
			writeFmt(out, "     %s\n", desc)
		}
	}
	writeStr(out, "\n")
}

func extractRequired(schema map[string]any) map[string]bool {
	result := make(map[string]bool)
	reqList, ok := schema["required"].([]any)
	if !ok {
		return result
	}
	for _, r := range reqList {
		if name, ok := r.(string); ok {
			result[name] = true
		}
	}
	return result
}

func printToolDocs(out core.OutputWriter, tool agentic.Tool) {
	doc, ok := tool.(tools.Documentable)
	if !ok {
		return
	}
	if ld := doc.LongDoc(); ld != "" {
		writeStr(out, "Description:\n")
		// Render the long doc through the chat markdown pipeline so headers,
		// emphasis, and lists are styled instead of shown literally.
		for _, line := range renderMarkdownForTerminal(ld, 100) {
			writeFmt(out, "  %s\n", line)
		}
		writeStr(out, "\n")
	}
	if ex := doc.Examples(); len(ex) > 0 {
		writeStr(out, "Examples:\n")
		for _, e := range ex {
			writeFmt(out, "  %s\n", e)
		}
	}
}

// renderMarkdownForTerminal renders markdown text to styled terminal lines
// using the shared MDStreamRenderer + active theme. Extracted for testability.
func renderMarkdownForTerminal(md string, width int) []string {
	r := tui.NewMDStreamRenderer(width, tui.TheTheme)
	return r.Render(md)
}

func listTools(out core.OutputWriter, reg core.ToolRegistry) error {
	writeStr(out, "🔧 Goa Tools\n")
	writeStr(out, ansi.RepeatHorizontal(40)+"\n\n")

	if reg == nil {
		knownTools := []string{"read", "write", "edit", "search", "bash", "python", "run_code", "ssh_bash", "bg_exec", "memento", "goa", "run_skill"}
		for _, t := range knownTools {
			writeFmt(out, "  %-20s (use /tools %s for details)\n", t, t)
		}
		writeStr(out, "\n10 tool(s). Tool registry not wired. Use /docs:TOOLS for full reference.\n")
		return nil
	}

	all := reg.All()

	// Partition into the declared set (schema shipped in the tool array on
	// every request) and the withheld set (no schema in the request; reached
	// through the `tool` proxy).
	var eager, deferred []agentic.Tool
	for _, t := range all {
		if isDeferredTool(t) {
			deferred = append(deferred, t)
		} else {
			eager = append(eager, t)
		}
	}

	// Render a markdown table: one tool per row, names in a code column,
	// descriptions in their own column. The TUI renders this via the
	// MDStreamRenderer (renderGoaPanel), giving aligned columns and no
	// mid-sentence wrapping — the fix for the unreadable wall-of-text list.
	writeStr(out, "**Default part of prompt** (always available)\n\n")
	writeStr(out, "| Tool | Description |\n| --- | --- |\n")
	for _, t := range eager {
		writeFmt(out, "| `%s` | %s |\n", t.Schema().Name, mdTableCell(toolSummaryLine(t.Schema().Description)))
	}

	if len(deferred) > 0 {
		writeStr(out, "\n**Withheld from the prompt** (run through the `tool` proxy's exec operation)\n\n")
		writeStr(out, "| Tool | Description |\n| --- | --- |\n")
		for _, t := range deferred {
			writeFmt(out, "| `%s` | 🔍 via `tool` — %s |\n", t.Schema().Name, mdTableCell(toolSummaryLine(t.Schema().Description)))
		}
	}

	writeFmt(out, "\n%d tool(s) available (%d in prompt, %d withheld). Use /tools:name for details, or /docs:TOOLS for the full reference.\n", len(all), len(eager), len(deferred))
	return nil
}

// mdTableCell makes a string safe for a markdown table cell: a literal `|`
// would break the column split, so it is escaped as `\|`.
func mdTableCell(s string) string {
	return strings.ReplaceAll(s, "|", "\\|")
}

// isDeferredTool reports whether a tool's schema is withheld from the
// per-request tool array and reachable through the `tool` proxy.
func isDeferredTool(t agentic.Tool) bool {
	d, ok := t.(agentic.Deferred)
	return ok && d.Deferred()
}

func listDocs(out core.OutputWriter, dp core.DocsProvider) error {
	docList, err := dp.List()
	if err != nil {
		writeErr(out, "Error listing docs: %v", err)
		return nil
	}

	writeStr(out, "📚 Goa Documentation\n")
	writeStr(out, ansi.RepeatHorizontal(40)+"\n\n")
	for _, d := range docList {
		writeFmt(out, "  %-25s %s\n", d.Name, d.Description)
	}
	writeStr(out, "\nUse /docs:name to view a document.")
	return nil
}

func showDoc(out core.OutputWriter, dp core.DocsProvider, query string) error {
	info, err := dp.FindDocFile(query)
	if err != nil {
		writeFmt(out, "Documentation not found: %s\n", query)
		writeStr(out, "Use /docs:to list available documents.\n")
		return nil
	}

	content, err := dp.Get(info.Name)
	if err != nil {
		writeFmt(out, "Error reading %s: %v\n", info.Name, err)
		return nil
	}

	writeFmt(out, "📖 %s\n", info.Path)
	writeStr(out, ansi.RepeatHorizontal(40)+"\n\n")
	writeStr(out, content+"\n")
	return nil
}

// listBuiltinDocs is a fallback when DocsProvider is not wired.
func listBuiltinDocs(out core.OutputWriter) error {
	docList, err := docs.List()
	if err != nil {
		writeErr(out, "Error listing docs: %v", err)
		return nil
	}

	writeStr(out, "📚 Goa Documentation\n")
	writeStr(out, ansi.RepeatHorizontal(40)+"\n\n")
	for _, d := range docList {
		writeFmt(out, "  %-25s %s\n", d.Name, d.Description)
	}
	writeStr(out, "\nUse /docs:name to view a document.")
	return nil
}

// showBuiltinDoc is a fallback when DocsProvider is not wired.
func showBuiltinDoc(out core.OutputWriter, name string) error {
	content, err := docs.Get(name)
	if err != nil {
		writeFmt(out, "Documentation not found: %s\n", name)
		writeStr(out, "Use /docs:to list available documents.\n")
		return nil
	}

	info, _ := docs.FindDocFile(name)
	path := info.Path
	if path == "" {
		path = "docs/" + strings.ToUpper(name) + ".md"
	}
	writeFmt(out, "📖 %s\n", path)
	writeStr(out, ansi.RepeatHorizontal(40)+"\n\n")
	writeStr(out, content+"\n")
	return nil
}
