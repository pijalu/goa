// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/pijalu/agent-mcp/client"

	"github.com/pijalu/goa/internal/agentic"
)

const (
	// defaultListToolsLimit bounds discovery pages when the caller omits
	// limit, matching agent-mcp's bounded-list philosophy while giving room
	// for several schemas on follow-up lookups.
	defaultListToolsLimit = 20
	// maxCompactToolDescRunes caps one-line compact descriptions.
	maxCompactToolDescRunes = 200
	// maxListToolsOutputBytes stays safely below goa's 50,000-byte tool result
	// middle-elision guard (internal/agentic/agent_tools.go) with margin for
	// envelope overhead and daemon notice lines appended by tagResult. Items
	// trimmed by this byte budget are reached via next_cursor/next_offset.
	maxListToolsOutputBytes = 44000
	// maxListToolsUpstreamPages bounds upstream pagination fetches per call so
	// a broken server cannot loop forever.
	maxListToolsUpstreamPages = 50
	// localListCursorPrefix namespaces goa's local continuation cursor so it
	// is never confused with an upstream MCP pagination cursor.
	localListCursorPrefix = "goa-mcp-off:"
)

// listToolsPageBackend fetches one raw upstream list-tools page (no local
// search/limit slicing). Implemented by the real client backend so Goa owns
// local search, offset/limit, and continuation without dropping items beyond
// a local limit inside agent-mcp's FilterDiscovery.
type listToolsPageBackend interface {
	ListToolsPage(ctx context.Context, server, cursor string) (any, error)
}

// ListToolsPage fetches one upstream list-tools page untouched (Raw: true
// disables client.FilterDiscovery limiting/filtering and metadata strip).
func (b backendAdapter) ListToolsPage(ctx context.Context, server, cursor string) (any, error) {
	return b.c.Do(ctx, client.Request{Op: client.OpListTools, Server: server, Cursor: cursor, Raw: true})
}

// listToolsQuery holds resolved local paging and projection options.
type listToolsQuery struct {
	baseCursor string
	offset     int
	limit      int
	compact    bool
	exactTool  string
}

// listTools executes list_tools (non-raw) with compact-by-default projection
// and working local continuation over search/limit/offset.
func (t *AgentMCPTool) listTools(ctx context.Context, be AgentMCPBackend, p agentMCPParams) (agentic.ToolResult, error) {
	q, err := newListToolsQuery(p)
	if err != nil {
		return agentic.ToolResult{}, t.toolError(fmt.Errorf("%w: %v", client.ErrUsage, err))
	}
	matched, total, err := t.fetchMatchedTools(ctx, be, p, q)
	if err != nil {
		return agentic.ToolResult{}, t.toolError(err)
	}
	body, err := renderListToolsPage(matched, total, q)
	if err != nil {
		return agentic.ToolResult{}, t.toolError(fmt.Errorf("%w: encode list_tools result: %v", client.ErrInternal, err))
	}
	return agentic.ToolResult{Output: t.tagResult(body)}, nil
}

// fetchMatchedTools loads tool entries (across upstream pages for the real
// backend) and applies search + exact-name filtering.
func (t *AgentMCPTool) fetchMatchedTools(ctx context.Context, be AgentMCPBackend, p agentMCPParams, q listToolsQuery) ([]any, int, error) {
	if fetcher, ok := be.(listToolsPageBackend); ok {
		raw, err := collectUpstreamTools(ctx, fetcher, p.Server, q.baseCursor)
		matched := filterListToolItems(raw, p.Search, q.exactTool)
		return matched, len(matched), err
	}
	// Plain AgentMCPBackend test doubles without ListToolsPage: carry params
	// through client.Request (so request-mapping contracts stay intact) and
	// apply goa's projection/bounding to the returned tools array.
	r := t.request(p, client.OpListTools)
	r.Cursor = q.baseCursor
	res, err := be.Do(ctx, r)
	if err != nil {
		return nil, 0, err
	}
	raw, reported := extractToolListItems(res)
	matched := filterListToolItems(raw, p.Search, q.exactTool)
	total := len(matched)
	if reported > total {
		total = reported
	}
	return matched, total, nil
}

// collectUpstreamTools pages upstream list-tools results from startCursor.
func collectUpstreamTools(ctx context.Context, fetcher listToolsPageBackend, server, startCursor string) ([]any, error) {
	out := make([]any, 0, 64)
	cur := startCursor
	for page := 0; page < maxListToolsUpstreamPages; page++ {
		res, err := fetcher.ListToolsPage(ctx, server, cur)
		if err != nil {
			return nil, err
		}
		items, next := extractUpstreamToolsPage(res)
		out = append(out, items...)
		if next == "" || next == cur {
			return out, nil
		}
		cur = next
	}
	return out, nil
}

func newListToolsQuery(p agentMCPParams) (listToolsQuery, error) {
	compact := p.Compact == nil || *p.Compact
	q := listToolsQuery{offset: max(0, p.Offset), limit: p.limitOr(defaultListToolsLimit), compact: compact}
	if p.Tool != "" {
		q.exactTool = p.Tool
		// Exact tool lookup exists to fetch the full inputSchema: include it
		// unless the caller explicitly forces compact: true.
		if p.Compact == nil {
			q.compact = false
		}
	}
	uc, off, err := resolveListStartCursor(p.Cursor)
	if err != nil {
		return q, err
	}
	q.baseCursor = uc
	if p.Cursor != "" && p.Offset == 0 {
		q.offset = off
	}
	if q.offset < 0 {
		q.offset = 0
	}
	return q, nil
}

// resolveListStartCursor separates goa's local continuation cursor from a
// caller-supplied upstream MCP pagination cursor.
func resolveListStartCursor(cursor string) (string, int, error) {
	if cursor == "" {
		return "", 0, nil
	}
	if !strings.HasPrefix(cursor, localListCursorPrefix) {
		return cursor, 0, nil
	}
	uc, off, err := decodeLocalListCursor(cursor)
	if err != nil {
		return "", 0, err
	}
	return uc, off, nil
}

func encodeLocalListCursor(baseCursor string, offset int) string {
	raw := []byte(strconv.Itoa(offset) + ":" + baseCursor)
	return localListCursorPrefix + base64.RawURLEncoding.EncodeToString(raw)
}

func decodeLocalListCursor(s string) (string, int, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(s, localListCursorPrefix))
	if err != nil {
		return "", 0, errors.New("invalid list_tools continuation cursor encoding")
	}
	offStr, uc, ok := strings.Cut(string(raw), ":")
	if !ok {
		return "", 0, errors.New("malformed list_tools continuation cursor")
	}
	off, err := strconv.Atoi(offStr)
	if err != nil || off < 0 {
		return "", 0, errors.New("invalid offset in list_tools continuation cursor")
	}
	return uc, off, nil
}

// extractUpstreamToolsPage returns all tool items and next upstream cursor of
// one raw MCP tools/list page.
func extractUpstreamToolsPage(res any) ([]any, string) {
	items, _ := extractToolListItems(res)
	m := toStringMap(res)
	next, _ := m["nextCursor"].(string)
	return items, next
}

// extractToolListItems normalizes a list-tools result into map entries and
// returns its tools slice plus any pre-reported total (-1 when absent).
func extractToolListItems(res any) ([]any, int) {
	m := toStringMap(res)
	rawItems, ok := m["tools"].([]any)
	if !ok {
		return nil, -1
	}
	items := make([]any, 0, len(rawItems))
	for _, it := range rawItems {
		items = append(items, toStringMap(it))
	}
	reported := -1
	switch v := m["total"].(type) {
	case float64:
		reported = int(v)
	case int:
		reported = v
	}
	return items, reported
}

func toStringMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok && m != nil {
		return m
	}
	out := map[string]any{}
	b, err := json.Marshal(v)
	if err == nil {
		_ = json.Unmarshal(b, &out)
	}
	return out
}

// filterListToolItems reuses agent-mcp's discovery search semantics (case-
// insensitive match across name/description/title/uri) with unlimited limit,
// then narrows to exact tool name when requested.
func filterListToolItems(items []any, search, exactTool string) []any {
	_, matched := client.FilterDiscoveryItems(items, client.DiscoveryFilter{Search: search, Limit: 0})
	if exactTool == "" {
		return matched
	}
	out := make([]any, 0, 1)
	for _, it := range matched {
		m, ok := it.(map[string]any)
		if ok && m["name"] == exactTool {
			out = append(out, m)
		}
	}
	return out
}

// renderListToolsPage slices the matched list and marshals a compact JSON
// envelope that never exceeds maxListToolsOutputBytes when avoidable and
// always reports how to continue when items remain.
func renderListToolsPage(matched []any, total int, q listToolsQuery) (string, error) {
	rawItems, nextOff, err := selectListWindow(matched, q.offset, q.limit, q.compact)
	if err != nil {
		return "", err
	}
	out := map[string]any{
		"tools": rawItems,
		"total": total,
		"count": len(rawItems),
	}
	if nextOff < total {
		out["truncated"] = true
		out["next_offset"] = nextOff
		out["next_cursor"] = encodeLocalListCursor(q.baseCursor, nextOff)
	}
	b, err := json.Marshal(out)
	return string(b), err
}

// selectListWindow returns marshaled items for [offset:] bounded by limit and
// maxListToolsOutputBytes, plus the offset of the next unreturned item.
func selectListWindow(matched []any, offset, limit int, compact bool) ([]json.RawMessage, int, error) {
	if offset > len(matched) {
		offset = len(matched)
	}
	end := len(matched)
	if limit > 0 && offset+limit < end {
		end = offset + limit
	}
	rawItems := make([]json.RawMessage, 0, end-offset)
	used := 0
	for i := offset; i < end; i++ {
		b, err := marshalToolListItem(matched[i], compact)
		if err != nil {
			return nil, 0, err
		}
		if len(rawItems) > 0 && used+len(b)+1 > maxListToolsOutputBytes-512 {
			break
		}
		rawItems = append(rawItems, b)
		used += len(b) + 1
	}
	return rawItems, offset + len(rawItems), nil
}

func marshalToolListItem(item any, compact bool) ([]byte, error) {
	if !compact {
		return json.Marshal(item)
	}
	m := toStringMap(item)
	out := map[string]any{"name": m["name"]}
	if title, ok := m["title"].(string); ok && title != "" {
		out["title"] = oneLineCompactText(title, 120)
	}
	if desc, ok := m["description"].(string); ok && desc != "" {
		out["description"] = oneLineCompactText(desc, maxCompactToolDescRunes)
	}
	return json.Marshal(out)
}

// oneLineCompactText collapses whitespace to single spaces and caps length to
// maxRunes runes (including a trailing ellipsis when shortened).
func oneLineCompactText(s string, maxRunes int) string {
	line := strings.Join(strings.Fields(s), " ")
	r := []rune(line)
	if maxRunes > 1 && len(r) > maxRunes {
		return string(r[:maxRunes-1]) + "…"
	}
	return line
}
