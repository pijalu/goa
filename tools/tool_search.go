// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pijalu/goa/internal/agentic"
)

// toolSearchHeader is the catalog header used by the legacy loader. The loader
// is on its way out (bugs.md B57): the `tool` primitive supersedes it, and this
// type keeps only the load-state layer on top of the shared resolver in
// tools/tool.go.
const toolSearchHeader = "Deferred tools available to load (call with \"select:Name1,Name2\"):"

// ToolSearchTool is the deferred-tool loader (P1 deferred tool loading).
// Its schema is tiny (one query string) and its description embeds the
// compact NAME-ONLY list of deferred tools. The model calls it to discover
// and pull deferred tool schemas on demand instead of shipping every schema
// with every request.
//
// The name list is recomputed from the live registry on EVERY Schema() call:
// tools can be registered/unregistered at runtime (/tools, /config, MCP,
// plugins), and a once-cached list went stale after such toggles
// (bugs.md 2026-08-26). The full catalog with descriptions is served in tool
// RESULTS (fallback paths below); the schema description stays lean.
//
// Query semantics (all resolved by the shared searchCatalog):
//
//	select:Name1,Name2  — load the named deferred tools (exact match);
//	                      returns their full schemas and sets
//	                      Meta[MetaLoadTools] so the agent loop exposes them
//	                      next round.
//	<keywords>           — discovery only: returns matching deferred tool
//	                      schemas without loading them.
//	unknown name         — fallback: lists all available deferred tools.
//
// The loader is model-free: resolving a query never calls an LLM.
type ToolSearchTool struct {
	agentic.BaseTool
	// reg is the app-level registry the loader queries lazily for the
	// deferred tool set (the tool set is fully registered by the time the
	// loader's schema is first built).
	reg *ToolRegistry
}

// NewToolSearchTool creates the loader bound to the app-level registry. The
// deferred-tool listing is derived from the live registry on every access so
// runtime toggles are reflected immediately.
func NewToolSearchTool(reg *ToolRegistry) *ToolSearchTool {
	return &ToolSearchTool{reg: reg}
}

// IsDeferredToolLoader identifies tool_search as the deferred-tool loader
// (agentic.DeferredToolLoader).
func (t *ToolSearchTool) IsDeferredToolLoader() bool { return true }

// Schema returns the tiny loader schema. The description embeds the compact
// name-only list of deferred tools so the model can discover and pull them.
func (t *ToolSearchTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name:        "tool_search",
		Description: t.description(),
		Schema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"query": map[string]interface{}{
					"type": "string",
					"description": "Tool name or keyword to search for. " +
						"Prefix with 'select:' to load exact tools, e.g. 'select:webfetch,memento'. " +
						"Plain keywords match names and descriptions (discovery only). " +
						"Unknown names list all available deferred tools.",
				},
			},
			"required": []string{"query"},
		},
	}
}

// Execute runs the loader with a background context (base Tool contract).
func (t *ToolSearchTool) Execute(input string) (string, error) {
	res, err := t.ExecuteWithResult(input)
	if err != nil {
		return "", err
	}
	return res.Output, nil
}

// ExecuteWithResult resolves the query and returns the matched tool schemas
// as JSON. For select: queries it also sets Meta[MetaLoadTools] to the
// comma-separated loaded names so the agent loop marks them callable for the
// next round. The schemas in the reply ARE the delivery mechanism: the wire
// tool array is never extended, so the prompt prefix (and prompt_cache_key)
// stay byte-identical across a load.
func (t *ToolSearchTool) ExecuteWithResult(input string) (agentic.ToolResult, error) {
	var params struct {
		Query string `json:"query"`
	}
	if err := json.Unmarshal([]byte(input), &params); err != nil {
		return agentic.ToolResult{}, fmt.Errorf("tool_search: invalid input: %w", err)
	}
	query := strings.TrimSpace(params.Query)
	c := t.catalog()
	m := c.match(query)
	switch m.kind {
	case matchCatalog:
		return agentic.ToolResult{Output: c.catalogText()}, nil
	case matchSelect:
		if len(m.names) == 0 {
			return agentic.ToolResult{Output: "No matching deferred tools. " + c.catalogText()}, nil
		}
		out, err := c.schemaJSON(m.names)
		if err != nil {
			return agentic.ToolResult{}, err
		}
		return agentic.ToolResult{
			Output: out,
			Meta:   map[string]string{agentic.MetaLoadTools: strings.Join(m.names, ",")},
		}, nil
	default:
		if len(m.names) == 0 {
			return agentic.ToolResult{Output: fmt.Sprintf("No deferred tools match %q. %s", query, c.catalogText())}, nil
		}
		out, err := c.schemaJSON(m.names)
		if err != nil {
			return agentic.ToolResult{}, err
		}
		return agentic.ToolResult{Output: out}, nil
	}
}

// description returns the loader schema description: query semantics plus a
// compact name-only list of deferred tools. The name list is the fallback
// discovery surface for contexts without goa's app system prompt (sub-agents,
// skill runners); the full annotated catalog ships in tool results instead.
func (t *ToolSearchTool) description() string {
	return "Search and load deferred tools. Deferred tools are withheld from the main tool set to save context; load them here before calling them.\n\n" +
		t.catalog().nameCatalog()
}

// catalog returns the shared resolver view for the loader.
func (t *ToolSearchTool) catalog() *searchCatalog {
	return newSearchCatalog(t.reg, toolSearchHeader)
}
