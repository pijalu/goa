// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/pijalu/goa/internal/agentic"
)

// ToolMetaName is the registered name of the core proxy primitive. The name
// lives in the arguments channel ("name" property), never in the function-name
// channel, which is what makes every tool reachable without ever changing the
// wire tool array (bugs.md B57).
const ToolMetaName = "tool"

const (
	// catalogBudget caps the compact catalog text (the name list) served in
	// search RESULTS. The catalog is the model's discovery surface; it must
	// stay small. It rides in a result (an append to the conversation), never
	// in the wire tool array, so growing it cannot bust the prompt cache.
	catalogBudget = 1024
	// selectPrefix marks an exact-name search query.
	selectPrefix = "select:"
)

// ToolMetaTool is the core `tool` primitive: one always-declared function with
// an `operation` discriminator.
//
//	operation:"search" — discovery. Empty query returns the compact catalog
//	                     (every registered tool, names only),
//	                     "select:Name1,Name2" returns exact schemas, anything
//	                     else matches names/descriptions. Discovery carries NO
//	                     state: nothing is "loaded", nothing becomes callable,
//	                     the reply is information only.
//	operation:"exec"   — run any registered tool by name. The call re-enters the
//	                     agent's guarded pipeline through agentic.ToolDispatcher,
//	                     so guard policy, solo policy, confirmation, jail, hooks
//	                     and registry lookup all apply exactly as for a direct
//	                     call. Args are validated with agentic.Validate against
//	                     the inner tool's own schema first.
//
// Hooks and gating: this proxy hop is TRANSPARENT at the agent boundary
// (agentic.ToolProxy). The outer `tool` call fires no tool-call:pre/post hook, no
// confirmation and reads no loop hints; the INNER call — which re-enters the same
// guarded pipeline under its own name — fires them exactly once, and the loop
// controller resolves OneShot/status hints on that inner name. History is
// untouched: the emitted outer call and its result stay paired by tool_call_id.
//
// Two guards keep a proxy chain finite: the proxy refuses to exec itself, and a
// context-carried chain depth (agentic.WithToolDepth / agentic.CheckToolDepth) is
// capped by maxChainDepth so exec → run_code → exec → … cannot recurse without
// bound.
//
// The resolver answers one question: which tools are searchable, and what do
// their schemas look like?
type ToolMetaTool struct {
	agentic.BaseTool
	// reg is the app-level live registry: catalog, schema lookup and the inner
	// tool's validation schema all come from it on every call, so runtime
	// register/unregister is reflected immediately.
	reg *ToolRegistry
	// maxChainDepth caps nested proxy hops; <= 0 means
	// agentic.DefaultToolDepth.
	maxChainDepth int
	// seq numbers synthesized inner call IDs so a nested exec is traceable in
	// the transcript ("tool:1", "tool:2", …).
	seq atomic.Uint64
}

// Compile-time assurance that the proxy is transparent at the agent boundary:
// ToolProxy is what lets internal/agentic run hooks, confirmation and loop hints
// on the INNER tool instead of on this hop (bugs.md B57).
var _ agentic.ToolProxy = (*ToolMetaTool)(nil)

// NewToolMetaTool creates the proxy bound to the app-level registry.
// maxChainDepth <= 0 selects agentic.DefaultToolDepth; the configured
// value comes from tools.tool.max_chain_depth.
func NewToolMetaTool(reg *ToolRegistry, maxChainDepth int) *ToolMetaTool {
	if maxChainDepth <= 0 {
		maxChainDepth = agentic.DefaultToolDepth
	}
	return &ToolMetaTool{reg: reg, maxChainDepth: maxChainDepth}
}

// Schema returns the proxy schema. Its shape AND description are constant: the
// request's tool array sits before every message, so anything volatile here
// (a live tool-name list, a count, an "and N more" tail) would invalidate the
// whole prefix cache the moment a tool is registered or removed. Freshness
// lives in the search RESULT instead, which is an append to the conversation.
func (t *ToolMetaTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name:        ToolMetaName,
		Description: t.description(),
		Schema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"operation": map[string]interface{}{
					"type": "string",
					"enum": []string{"search", "exec"},
					"description": "search: discover tools (catalog, keywords, or 'select:Name1,Name2'). " +
						"exec: run one registered tool by name.",
				},
				"query": map[string]interface{}{
					"type": "string",
					"description": "search only. Empty returns the catalog; 'select:Name1,Name2' returns " +
						"exact schemas; anything else matches tool names and descriptions.",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "exec only: exact registered tool name.",
				},
				"args": map[string]interface{}{
					"type":        []string{"object", "string"},
					"description": "exec only: the inner tool's arguments as an object (a JSON string is also accepted).",
				},
			},
			"required": []string{"operation"},
		},
	}
}

// description returns the constant proxy schema description. It names both
// operations and how to discover the rest; the tool set itself is never
// embedded here (see Schema).
func (t *ToolMetaTool) description() string {
	return "Discover and run any registered tool. operation=search: empty query returns the catalog of every " +
		"tool you can run, 'select:Name1,Name2' returns exact schemas, keywords match names and descriptions " +
		"(discovery only, nothing is loaded). operation=exec: run one tool by name with args, validated against " +
		"its own schema. Use exec for any tool whose schema is not in your tool list."
}

// ShortDoc implements tools/common.Documentable.
func (t *ToolMetaTool) ShortDoc() string {
	return "Discover or run any registered tool (operation=search|exec)"
}

// LongDoc implements tools/common.Documentable.
func (t *ToolMetaTool) LongDoc() string {
	return "The `tool` primitive is the single entry point for every tool that is not in the " +
		"always-declared core set. It keeps the provider's function-name vocabulary fixed: the tool " +
		"you want is named in the `name` argument, not in the function name, so registering a tool " +
		"at runtime (MCP server, plugin, /tools toggle) never changes the wire tool array and never " +
		"invalidates the prompt cache.\n\n" +
		"operation=search is discovery only. An empty query returns the compact catalog (name plus a " +
		"one-line description). 'select:Name1,Name2' returns the full JSON schemas of the exactly " +
		"named tools, in the order given. Any other query is a case-insensitive substring match over " +
		"tool names and descriptions. Nothing is loaded or made callable by a search.\n\n" +
		"operation=exec runs one registered tool. `args` is the inner tool's argument object (a JSON " +
		"string is accepted too). Arguments are validated against the inner tool's own schema before " +
		"anything runs: a violation returns a validation error naming the failing field and executes " +
		"nothing. Execution re-enters the full guarded pipeline — guard policy, solo policy, user " +
		"confirmation, jail and hooks all apply to the inner call. The proxy cannot exec itself, and " +
		"nested chains (exec → run_code → exec …) are capped by tools.tool.max_chain_depth."
}

// Examples implements tools/common.Documentable.
func (t *ToolMetaTool) Examples() []string {
	return []string{
		`{"operation":"search","query":"webfetch"}`,
		`{"operation":"search","query":"select:python,webfetch"}`,
		`{"operation":"exec","name":"webfetch","args":{"url":"https://example.com"}}`,
	}
}

// ProxyTarget implements agentic.ToolProxy: an exec call displaces the tool named
// in the arguments, so the agent boundary treats this hop as transparent — hooks,
// confirmation and loop hints belong to the inner call. A search call (or a call
// without a name) is not a dispatch and reports ok=false.
func (t *ToolMetaTool) ProxyTarget(_, input string) (string, string, bool) {
	params, err := parseToolMetaParams(input)
	if err != nil || params.Operation != "exec" {
		return "", "", false
	}
	name := strings.TrimSpace(params.Name)
	if name == "" || name == ToolMetaName {
		return "", "", false
	}
	args, err := normalizeToolArgs(params.Args)
	if err != nil {
		// Leave argument diagnostics to exec: the projection only needs the raw
		// text when it is decodable.
		args = strings.TrimSpace(string(params.Args))
		if args == "" {
			args = "{}"
		}
	}
	return name, args, true
}

// checkDepth refuses a nested proxy hop that would exceed the cap. It is the
// single place the chain limit is enforced, so `exec` and any future dispatch
// path share one rule.
func (t *ToolMetaTool) checkDepth(ctx context.Context) error {
	if err := agentic.CheckToolDepth(ctx, t.maxChainDepth); err != nil {
		return fmt.Errorf("tool: %w", err)
	}
	return nil
}

// Execute runs the proxy with a background context (base Tool contract): search
// works, exec fails with the missing-dispatch error because there is no guarded
// pipeline to re-enter.
func (t *ToolMetaTool) Execute(input string) (string, error) {
	res, err := t.ExecuteWithResult(input)
	if err != nil {
		return "", err
	}
	return res.Output, nil
}

// ExecuteWithResult runs the proxy with a background context.
func (t *ToolMetaTool) ExecuteWithResult(input string) (agentic.ToolResult, error) {
	return t.ExecuteContextWithResult(context.Background(), input)
}

// ExecuteContextWithResult runs the requested operation. The context carries
// both the nested dispatcher and the chain depth, so this is the interface the
// agent loop must use (ContextResultTool).
func (t *ToolMetaTool) ExecuteContextWithResult(ctx context.Context, input string) (agentic.ToolResult, error) {
	params, err := parseToolMetaParams(input)
	if err != nil {
		return agentic.ToolResult{}, err
	}
	switch params.Operation {
	case "search":
		return t.search(params.Query)
	case "exec":
		return t.exec(ctx, params)
	default:
		return agentic.ToolResult{}, fmt.Errorf(
			"tool: unknown operation %q: use \"search\" to discover tools or \"exec\" to run one", params.Operation)
	}
}

// toolMetaParams is the decoded proxy input. Args stays raw so an object and a
// JSON string are both accepted.
type toolMetaParams struct {
	Operation string          `json:"operation"`
	Query     string          `json:"query"`
	Name      string          `json:"name"`
	Args      json.RawMessage `json:"args"`
}

// parseToolMetaParams decodes and normalizes the proxy input. Operation is
// case-insensitive and trimmed; a missing operation is an error that names the
// valid values instead of a bare JSON schema failure.
func parseToolMetaParams(input string) (toolMetaParams, error) {
	var params toolMetaParams
	if err := json.Unmarshal([]byte(input), &params); err != nil {
		return toolMetaParams{}, fmt.Errorf("tool: invalid input: %w", err)
	}
	params.Operation = strings.ToLower(strings.TrimSpace(params.Operation))
	if params.Operation == "" {
		return toolMetaParams{}, fmt.Errorf(
			"tool: operation is required: use \"search\" to discover tools or \"exec\" to run one")
	}
	return params, nil
}

// search resolves a discovery query without any load state.
func (t *ToolMetaTool) search(query string) (agentic.ToolResult, error) {
	c := t.catalog()
	m := c.match(query)
	switch m.kind {
	case matchCatalog:
		return agentic.ToolResult{Output: c.catalogText()}, nil
	case matchSelect:
		if len(m.names) == 0 {
			return agentic.ToolResult{Output: "No tool matches that selection. " + c.catalogText()}, nil
		}
	default:
		if len(m.names) == 0 {
			return agentic.ToolResult{Output: fmt.Sprintf("No tool matches %q. %s", query, c.catalogText())}, nil
		}
	}
	out, err := c.schemaJSON(m.names)
	if err != nil {
		return agentic.ToolResult{}, err
	}
	return agentic.ToolResult{Output: out}, nil
}

// exec runs one registered tool through the guarded pipeline.
func (t *ToolMetaTool) exec(ctx context.Context, params toolMetaParams) (agentic.ToolResult, error) {
	name := strings.TrimSpace(params.Name)
	if name == "" {
		return agentic.ToolResult{}, fmt.Errorf(
			"tool: exec needs a tool name. %s", t.catalog().catalogText())
	}
	if name == ToolMetaName {
		return agentic.ToolResult{}, fmt.Errorf(
			"tool: refusing self-recursion: %s cannot exec itself", ToolMetaName)
	}
	inner, ok := t.reg.Get(name)
	if !ok {
		return agentic.ToolResult{}, fmt.Errorf(
			"tool: unknown tool %q. %s", name, t.catalog().catalogText())
	}
	argsJSON, err := normalizeToolArgs(params.Args)
	if err != nil {
		return agentic.ToolResult{}, fmt.Errorf("tool: args for %q must be an object or a JSON string: %w", name, err)
	}
	// Validate against the INNER tool's schema: a proxy must not hand a tool
	// arguments the direct path would have rejected.
	if ve := agentic.Validate(inner.Schema().Schema, argsJSON); ve != nil {
		return agentic.ToolResult{}, fmt.Errorf("tool: invalid args for %q: %w", name, ve)
	}
	dispatcher, ok := agentic.ToolDispatcherFrom(ctx)
	if !ok {
		return agentic.ToolResult{}, fmt.Errorf(
			"tool: no agent dispatch context for %q: exec must run through the guarded pipeline", name)
	}
	depth := agentic.ToolDepthFrom(ctx)
	if err := t.checkDepth(ctx); err != nil {
		return agentic.ToolResult{}, err
	}
	callID := fmt.Sprintf("%s:%d", ToolMetaName, t.seq.Add(1))
	innerRes, runErr := dispatcher(agentic.WithToolDepth(ctx, depth+1), name, argsJSON, callID)
	res := agentic.ToolResult{
		Output:   wrapToolExecOutput(name, innerRes.Output),
		Images:   innerRes.Images,
		StopTurn: innerRes.StopTurn,
	}
	if runErr != nil {
		return res, runErr
	}
	return res, innerRes.Error
}

// wrapToolExecOutput prefixes the inner tool's output with its name so a
// transcript read back later still attributes the text to the executed tool.
// The inner Meta is intentionally dropped: a proxied call must not smuggle
// control signals (e.g. the retired load list) past the outer call.
func wrapToolExecOutput(name, out string) string {
	if out == "" {
		return name + ":"
	}
	return name + ":\n" + out
}

// normalizeToolArgs returns compact JSON for the inner call, accepting an object
// or a JSON string (models emit both) and defaulting to an empty object.
func normalizeToolArgs(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "{}", nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return "", err
		}
		trimmed = bytes.TrimSpace([]byte(s))
		if len(trimmed) == 0 {
			return "{}", nil
		}
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return "", err
	}
	return compact.String(), nil
}

// catalog returns the shared resolver view for this proxy.
func (t *ToolMetaTool) catalog() *searchCatalog {
	return newSearchCatalog(t.reg, "Tools available through "+ToolMetaName+" (exec them by name):", ToolMetaName)
}

// --- shared discovery resolver -------------------------------------------
//
// searchCatalog is the resolver behind the `tool` proxy's discovery operation.
// It answers one question: which tools are searchable, and what do their
// schemas look like?

// matchKind classifies a discovery query.
type matchKind int

const (
	// matchCatalog means "no query": return the compact catalog.
	matchCatalog matchKind = iota
	// matchSelect means "select:...": exact-name selection.
	matchSelect
	// matchKeywords means a name/description substring query.
	matchKeywords
)

// catalogMatch is a resolved discovery query.
type catalogMatch struct {
	kind  matchKind
	names []string
}

// searchCatalog resolves discovery queries against the live registry. skip
// names are never listed (a proxy must not advertise itself).
type searchCatalog struct {
	reg    *ToolRegistry
	skip   map[string]bool
	header string
}

// newSearchCatalog builds a resolver over reg; names in skip are hidden.
func newSearchCatalog(reg *ToolRegistry, header string, skip ...string) *searchCatalog {
	c := &searchCatalog{reg: reg, header: header, skip: make(map[string]bool, len(skip))}
	for _, name := range skip {
		c.skip[name] = true
	}
	return c
}

// searchable returns the discovery-visible tools: every registered tool the
// proxy can run (itself excluded — a proxy must not advertise itself as an
// exec target). Declared and withheld tools are both listed: the catalog tells
// the model what it CAN run, which is exactly what exec accepts.
func (c *searchCatalog) searchable() []agentic.Tool {
	if c.reg == nil {
		return nil
	}
	var out []agentic.Tool
	for _, tool := range c.reg.All() {
		if c.skip[tool.Schema().Name] {
			continue
		}
		out = append(out, tool)
	}
	return out
}

// byName indexes the searchable tools.
func (c *searchCatalog) byName() map[string]agentic.Tool {
	tools := c.searchable()
	m := make(map[string]agentic.Tool, len(tools))
	for _, tool := range tools {
		m[tool.Schema().Name] = tool
	}
	return m
}

// match resolves a query into a catalogMatch.
func (c *searchCatalog) match(query string) catalogMatch {
	query = strings.TrimSpace(query)
	if query == "" {
		return catalogMatch{kind: matchCatalog}
	}
	if sel, ok := strings.CutPrefix(query, selectPrefix); ok {
		return catalogMatch{kind: matchSelect, names: c.selectNames(sel)}
	}
	return catalogMatch{kind: matchKeywords, names: c.keywordNames(query)}
}

// selectNames keeps the exactly-matching names, in the order given.
func (c *searchCatalog) selectNames(sel string) []string {
	byName := c.byName()
	var names []string
	for _, n := range strings.Split(sel, ",") {
		n = strings.TrimSpace(n)
		if n == "" {
			continue
		}
		if _, ok := byName[n]; ok {
			names = append(names, n)
		}
	}
	return names
}

// keywordNames matches names and descriptions case-insensitively, sorted.
func (c *searchCatalog) keywordNames(query string) []string {
	q := strings.ToLower(query)
	var names []string
	for name, tool := range c.byName() {
		if strings.Contains(strings.ToLower(name), q) ||
			strings.Contains(strings.ToLower(tool.Schema().Description), q) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// schemaJSON marshals the full schemas of names, order preserved.
func (c *searchCatalog) schemaJSON(names []string) (string, error) {
	byName := c.byName()
	schemas := make([]agentic.ToolSchema, 0, len(names))
	for _, n := range names {
		schemas = append(schemas, byName[n].Schema())
	}
	out, err := json.Marshal(schemas)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// catalogText returns the compact catalog: the header, then one comma-wrapped
// name list of every tool the proxy can run, with a hint line naming the two
// query forms. Names only — descriptions are one `search <keyword>` away, and
// keeping the catalog to names means it stays inside catalogBudget however many
// MCP servers or plugins are registered.
func (c *searchCatalog) catalogText() string {
	tools := c.searchable()
	var b strings.Builder
	b.WriteString(c.header)
	b.WriteString("\n")
	if len(tools) == 0 {
		b.WriteString("(none registered)\n")
		b.WriteString(catalogHint)
		return b.String()
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Schema().Name)
	}
	body := b.String() + wrapNameList(names, catalogLineWidth)
	if len(body) > catalogBudget {
		// Extremely wide tool sets (many MCP servers): keep the head of the
		// list, drop the tail, and say how to reach the rest.
		body = body[:catalogBudget] + "\n… catalog truncated: search by keyword\n"
	}
	return body + catalogHint
}

// catalogLineWidth is the soft wrap width of the catalog name list.
const catalogLineWidth = 76

// wrapNameList renders names as an indented, comma-separated list wrapped at
// width.
func wrapNameList(names []string, width int) string {
	var b strings.Builder
	col := 2
	for i, name := range names {
		if i > 0 {
			if col+2+len(name) > width {
				b.WriteString("\n")
				col = 2
			} else {
				b.WriteString(", ")
				col += 2
			}
		}
		b.WriteString(name)
		col += len(name)
	}
	b.WriteString("\n")
	return b.String()
}

// catalogHint closes the catalog with the query forms that turn a name into an
// invocation (select:) and a name into a schema (keyword / select:).
const catalogHint = "Quote a name in select:Name1,Name2 for its full schema; any keyword matches names and descriptions. " +
	"Run one with {\"operation\":\"exec\",\"name\":\"<name>\",\"args\":{...}}."
