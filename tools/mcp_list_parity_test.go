package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pijalu/agent-mcp/client"

	"github.com/pijalu/goa/internal"
)

const testListToolsOutputBudget = 50000

func parityFakeTools(n int) []any {
	out := make([]any, 0, n)
	for i := 0; i < n; i++ {
		desc := fmt.Sprintf("Regular tool %03d description about widgets and geometry", i)
		if i%10 == 0 {
			desc = fmt.Sprintf("Needle tool %03d finds things quickly.\nExtra multi-line detail: %s",
				i, strings.Repeat("verbose padding words ", 30))
		}
		out = append(out, map[string]any{
			"name":        fmt.Sprintf("tool_%03d", i),
			"description": desc,
			"inputSchema": map[string]any{
				"type":        "object",
				"description": strings.Repeat("schema-padding-", 120),
				"properties": map[string]any{
					"query": map[string]any{
						"type":        "string",
						"description": strings.Repeat("q", 200),
					},
				},
			},
		})
	}
	return out
}

func wantToolNames(start, end int) []string {
	names := make([]string, 0, max(0, end-start))
	for i := start; i < end; i++ {
		names = append(names, fmt.Sprintf("tool_%03d", i))
	}
	return names
}

func newParityListTool(t *testing.T, items []any) *AgentMCPTool {
	t.Helper()
	be := &fakeBackend{do: func(r client.Request) (any, error) {
		if r.Op != client.OpListTools {
			t.Errorf("op = %s, want list-tools", r.Op)
		}
		return map[string]any{"tools": items}, nil
	}}
	return newAgentMCPTestTool(be)
}

type listToolsPageResult struct {
	Tools      []map[string]any `json:"tools"`
	Total      int              `json:"total"`
	Count      int              `json:"count"`
	NextCursor string           `json:"next_cursor"`
	NextOffset *int             `json:"next_offset"`
}

func runListToolsJSON(t *testing.T, tool *AgentMCPTool, params string) (string, listToolsPageResult) {
	t.Helper()
	out, err := tool.Execute(params)
	if err != nil {
		t.Fatalf("Execute(%s): %v", params, err)
	}
	var res listToolsPageResult
	// json.Decoder reads the first JSON value and ignores any daemon notice
	// lines tagResult appended after it.
	if err := json.NewDecoder(strings.NewReader(out)).Decode(&res); err != nil {
		t.Fatalf("parse list_tools result (%d bytes): %v\nbody head: %.300s", len(out), err, out)
	}
	if res.Tools == nil {
		t.Fatalf("tools array missing in result (body head: %.300s)", out)
	}
	return out, res
}

func assertNoElision(t *testing.T, out string) {
	t.Helper()
	if len(out) >= testListToolsOutputBudget {
		t.Fatalf("list_tools output = %d bytes, must stay well below %d-byte tool guard budget", len(out), testListToolsOutputBudget)
	}
	for _, marker := range []string{"... (truncated", "[truncated", "middle-truncated", "elided"} {
		if strings.Contains(strings.ToLower(out), marker) {
			t.Fatalf("list_tools output contains elision marker %q", marker)
		}
	}
}

func assertCompactToolItem(t *testing.T, item map[string]any) {
	t.Helper()
	if _, ok := item["inputSchema"]; ok {
		t.Errorf("compact list_tools item includes inputSchema: %v", item["name"])
	}
	name, _ := item["name"].(string)
	if name == "" {
		t.Errorf("compact item missing name: %v", item)
	}
	desc, _ := item["description"].(string)
	if strings.ContainsAny(desc, "\n\r\t") {
		t.Errorf("compact description not single-line: %q", desc)
	}
	if len([]rune(desc)) > 201 {
		t.Errorf("compact description runes = %d, want capped near 200: %q", len([]rune(desc)), desc)
	}
}

func assertCompactItemsShape(t *testing.T, items []map[string]any) {
	t.Helper()
	for _, item := range items {
		assertCompactToolItem(t, item)
	}
}

func toolNames(items []map[string]any) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		s, _ := it["name"].(string)
		out = append(out, s)
	}
	return out
}

func firstToolName(items []map[string]any) string {
	names := toolNames(items)
	if len(names) == 0 {
		return "<none>"
	}
	return names[0]
}

func lastToolName(items []map[string]any) string {
	names := toolNames(items)
	if len(names) == 0 {
		return "<none>"
	}
	return names[len(names)-1]
}

func listToolsParamsWithCursor(extra map[string]any, cur string) map[string]any {
	in := map[string]any{"action": "list_tools", "server": "rea"}
	for k, v := range extra {
		in[k] = v
	}
	if cur != "" {
		in["cursor"] = cur
	}
	return in
}

// collectByCursor follows next_cursor until the server reports no continuation,
// returning all visited names in order and asserting non-elided pages.
func collectByCursor(t *testing.T, tool *AgentMCPTool, extra map[string]any) []string {
	t.Helper()
	var got []string
	cur, _ := extra["cursor"].(string)
	for page := 0; page < 60; page++ {
		b, _ := json.Marshal(listToolsParamsWithCursor(extra, cur))
		out, res := runListToolsJSON(t, tool, string(b))
		assertNoElision(t, out)
		got = append(got, toolNames(res.Tools)...)
		if res.NextCursor == "" {
			return got
		}
		if res.NextCursor == cur {
			t.Fatalf("cursor did not advance: %q", cur)
		}
		cur = res.NextCursor
	}
	t.Fatal("cursor paging did not terminate within 60 pages")
	return nil
}

// collectByOffset pages by next_offset until no continuation is reported.
func collectByOffset(t *testing.T, tool *AgentMCPTool, limit int) []string {
	t.Helper()
	var got []string
	for offset := 0; ; {
		in := fmt.Sprintf(`{"action":"list_tools","server":"rea","limit":%d,"offset":%d}`, limit, offset)
		out, res := runListToolsJSON(t, tool, in)
		assertNoElision(t, out)
		got = append(got, toolNames(res.Tools)...)
		if res.NextCursor == "" && res.NextOffset == nil {
			return got
		}
		offset += res.Count
		if offset > 2000 {
			t.Fatal("offset paging failed to terminate")
		}
	}
}

func TestMCPListToolsDefaultCompactOmitsSchemasAndBoundsCount(t *testing.T) {
	tools295 := parityFakeTools(295)
	fullRaw, err := json.Marshal(tools295)
	if err != nil || len(fullRaw) < 300000 {
		t.Fatalf("fixture must exceed 50KB to reproduce bug (len=%d, err=%v)", len(fullRaw), err)
	}
	tool := newParityListTool(t, tools295)
	out, res := runListToolsJSON(t, tool, `{"action":"list_tools","server":"rea"}`)
	assertNoElision(t, out)
	if len(res.Tools) != 20 || res.Count != 20 {
		t.Errorf("default page size = %d (count=%d), want documented default 20", len(res.Tools), res.Count)
	}
	if res.Total != 295 {
		t.Errorf("total = %d, want 295 matches before limit", res.Total)
	}
	assertCompactItemsShape(t, res.Tools)
	if res.NextCursor == "" && (res.NextOffset == nil || *res.NextOffset <= 0) {
		t.Errorf("expected continuation cursor/offset when 275 tools remain, got next_cursor=%q next_offset=%v", res.NextCursor, res.NextOffset)
	}
}

func TestMCPListToolsCursorPagingVisitsAllItemsExactlyOnce(t *testing.T) {
	tool := newParityListTool(t, parityFakeTools(295))
	got := collectByCursor(t, tool, nil)
	if !reflect.DeepEqual(got, wantToolNames(0, 295)) {
		t.Fatalf("cursor paging visited %d tools, want all 295 in order (first=%v last=%v)", len(got), got[:min(3, len(got))], lastToolNames(got, 3))
	}
}

func TestMCPListToolsOffsetPagingVisitsAllItemsExactlyOnce(t *testing.T) {
	tool := newParityListTool(t, parityFakeTools(295))
	got := collectByOffset(t, tool, 17)
	if !reflect.DeepEqual(got, wantToolNames(0, 295)) {
		t.Fatalf("offset paging visited %d tools, want all 295 in order (first=%v last=%v)", len(got), got[:min(3, len(got))], lastToolNames(got, 3))
	}
}

func lastToolNames(s []string, n int) []string {
	if len(s) < n {
		return s
	}
	return s[len(s)-n:]
}

func TestMCPListToolsSearchFiltersCaseInsensitivelyWithContinuation(t *testing.T) {
	tools295 := parityFakeTools(295)
	var want []string
	for i := 3; i < 295; i += 10 {
		caseDesc := "needlesearch lower"
		if i%2 == 1 {
			caseDesc = "NEEDLESEARCH UPPER"
		}
		tools295[i].(map[string]any)["description"] = "Tool " + caseDesc
		want = append(want, fmt.Sprintf("tool_%03d", i))
	}
	tool := newParityListTool(t, tools295)

	got := collectByCursor(t, tool, map[string]any{"search": "NeEdLeSeArCh", "limit": 7})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("search matches = %d items (%v...), want all %d in order", len(got), got[:min(3, len(got))], len(want))
	}
	out, firstPage := runListToolsJSON(t, tool, `{"action":"list_tools","server":"rea","search":"NeEdLeSeArCh","limit":7}`)
	assertNoElision(t, out)
	if firstPage.Total != len(want) || firstPage.Count != 7 {
		t.Errorf("first search page total=%d count=%d, want total=%d count=7", firstPage.Total, firstPage.Count, len(want))
	}
}

func TestMCPListToolsExplicitLimitPagination(t *testing.T) {
	tools295 := parityFakeTools(295)
	tool := newParityListTool(t, tools295)

	_, first := runListToolsJSON(t, tool, `{"action":"list_tools","server":"rea","limit":7}`)
	if len(first.Tools) != 7 || first.Tools[0]["name"] != "tool_000" || lastToolName(first.Tools) != "tool_006" {
		t.Fatalf("limit 7 page count=%d first=%s last=%s, want 7 tool_000..tool_006", len(first.Tools), firstToolName(first.Tools), lastToolName(first.Tools))
	}
	b2, _ := json.Marshal(map[string]any{"action": "list_tools", "server": "rea", "limit": 7, "cursor": first.NextCursor})
	_, second := runListToolsJSON(t, tool, string(b2))
	if len(second.Tools) != 7 || second.Tools[0]["name"] != "tool_007" || lastToolName(second.Tools) != "tool_013" {
		t.Fatalf("second limit-7 page count=%d first=%s last=%s, want 7 tool_007..tool_013 (local cursor must not drop locally limited items)", len(second.Tools), firstToolName(second.Tools), lastToolName(second.Tools))
	}
}

func TestMCPListToolsExplicitLimitZeroWithContinuationReachesAll(t *testing.T) {
	tools295 := parityFakeTools(295)
	tool := newParityListTool(t, tools295)
	// Explicit limit: 0 = unlimited, bounded only by the output byte budget
	// with continuation tokens for any items trimmed by that byte budget.
	got := collectByCursor(t, tool, map[string]any{"limit": 0})
	wantSeen := map[string]bool{}
	for _, n := range got {
		wantSeen[n] = true
	}
	// Also assert no duplicates when byte-budget trimming paged limit:0.
	if len(got) != 295 || len(wantSeen) != 295 {
		t.Errorf("limit:0 plus continuation yielded %d items (%d distinct), want all 295 exactly once", len(got), len(wantSeen))
	}
	out, _ := runListToolsJSON(t, tool, `{"action":"list_tools","server":"rea","limit":0}`)
	assertNoElision(t, out)
}

func assertFullSchemasPresent(t *testing.T, items []map[string]any) {
	t.Helper()
	for _, it := range items {
		if it["inputSchema"] == nil {
			t.Errorf("compact:false item missing inputSchema: %v", it["name"])
		}
	}
}

func TestMCPListToolsExactToolLookupReturnsFullSchema(t *testing.T) {
	tool := newParityListTool(t, parityFakeTools(295))

	out, res := runListToolsJSON(t, tool, `{"action":"list_tools","server":"rea","tool":"tool_123"}`)
	assertNoElision(t, out)
	if len(res.Tools) != 1 || res.Tools[0]["name"] != "tool_123" {
		t.Fatalf("exact tool lookup returned %d items (%v...), want single tool_123", len(res.Tools), toolNames(res.Tools)[:min(5, len(res.Tools))])
	}
	sch, ok := res.Tools[0]["inputSchema"].(map[string]any)
	if !ok || sch["type"] != "object" {
		t.Fatalf("exact tool lookup must include full inputSchema, got keys %v", res.Tools[0])
	}

	outMissing, missing := runListToolsJSON(t, tool, `{"action":"list_tools","server":"rea","tool":"missing_tool_xyz"}`)
	assertNoElision(t, outMissing)
	if len(missing.Tools) != 0 {
		t.Errorf("missing exact tool returned %d tools, want 0", len(missing.Tools))
	}
}

func TestMCPListToolsCompactFalseReturnsBoundedFullSchemas(t *testing.T) {
	tool := newParityListTool(t, parityFakeTools(295))

	out, full := runListToolsJSON(t, tool, `{"action":"list_tools","server":"rea","compact":false,"limit":5}`)
	assertNoElision(t, out)
	if len(full.Tools) != 5 {
		t.Fatalf("compact:false limit:5 returned %d items, want 5", len(full.Tools))
	}
	assertFullSchemasPresent(t, full.Tools)

	// Huge compact:false limit must still respect byte budget via continuation, never elision.
	outBig, big := runListToolsJSON(t, tool, `{"action":"list_tools","server":"rea","compact":false,"limit":500}`)
	assertNoElision(t, outBig)
	if len(big.Tools) < 1 {
		t.Fatal("compact:false large limit must return at least one tool")
	}
	if len(big.Tools) < 295 && big.NextCursor == "" {
		t.Fatalf("compact:false byte-budget-trimmed page (returned %d of 295) must provide next_cursor", len(big.Tools))
	}
	assertFullSchemasPresent(t, big.Tools)
}

func TestMCPListToolsRawPreservesFullPayload(t *testing.T) {
	tools295 := parityFakeTools(295)
	tool := newParityListTool(t, tools295)
	out, err := tool.Execute(`{"action":"list_tools","server":"rea","raw":true}`)
	if err != nil {
		t.Fatalf("Execute raw: %v", err)
	}
	if !strings.Contains(out, `"inputSchema"`) {
		t.Error("raw:true list_tools must preserve full inputSchema bodies")
	}
}

// pagedListToolsBackend emulates an MCP server that returns tools in upstream
// pages (nextCursor) without applying local limit/search itself.
type pagedListToolsBackend struct {
	*fakeBackend
	items    []any
	pageSize int
}

func (b *pagedListToolsBackend) ListToolsPage(ctx context.Context, server, cursor string) (any, error) {
	start := 0
	if cursor != "" {
		_, _ = fmt.Sscanf(cursor, "up-%d", &start)
	}
	end := start + b.pageSize
	if end > len(b.items) {
		end = len(b.items)
	}
	res := map[string]any{"tools": b.items[start:end]}
	if end < len(b.items) {
		res["nextCursor"] = fmt.Sprintf("up-%d", end)
	}
	return res, nil
}

func TestMCPListToolsMultiPageUpstreamContinuation(t *testing.T) {
	items := parityFakeTools(100)
	be := &pagedListToolsBackend{fakeBackend: &fakeBackend{}, items: items, pageSize: 37}
	tool := newAgentMCPTestTool(be)

	got := collectByCursor(t, tool, map[string]any{"limit": 15})
	if !reflect.DeepEqual(got, wantToolNames(0, 100)) {
		t.Fatalf("multi-page upstream visited %d tools, want all 100 in order", len(got))
	}
	_, first := runListToolsJSON(t, tool, `{"action":"list_tools","server":"rea","limit":15}`)
	if first.Total != 100 {
		t.Errorf("total across upstream pages = %d, want 100", first.Total)
	}
	assertCompactItemsShape(t, first.Tools)
}

func TestMCPListToolsNonLocalUpstreamCursorPassthroughAndContinuation(t *testing.T) {
	items := parityFakeTools(100)
	be := &pagedListToolsBackend{fakeBackend: &fakeBackend{}, items: items, pageSize: 37}
	tool := newAgentMCPTestTool(be)

	_, res := runListToolsJSON(t, tool, `{"action":"list_tools","server":"rea","cursor":"up-37","limit":10}`)
	if !reflect.DeepEqual(toolNames(res.Tools), wantToolNames(37, 47)) {
		t.Fatalf("upstream cursor up-37 first page names mismatch: first=%s last=%s count=%d", firstToolName(res.Tools), lastToolName(res.Tools), len(res.Tools))
	}
	// Continuation from upstream cursor still pages without dropping items.
	got := collectByCursor(t, tool, map[string]any{"cursor": "up-37", "limit": 10})
	if !reflect.DeepEqual(got, wantToolNames(37, 100)) {
		t.Fatalf("continuation from upstream cursor returned %d items, want 63 tool_037..tool_099", len(got))
	}
}

func TestMCPListToolsRejectsMalformedLocalCursorAsInvalidParams(t *testing.T) {
	tool := newParityListTool(t, parityFakeTools(10))
	for _, bad := range []string{
		`{"action":"list_tools","server":"s","cursor":"goa-mcp-off:!!!not-base64"}`,
		`{"action":"list_tools","server":"s","cursor":"goa-mcp-off:` + "YWJj" + `"}`, // base64("abc") missing ':off'
	} {
		_, err := tool.Execute(bad)
		if err == nil {
			t.Fatalf("expected invalid_params error for %s", bad)
		}
		var te *internal.ToolError
		if !errors.As(err, &te) || te.Type != "invalid_params" {
			t.Fatalf("err = %v, want ToolError invalid_params", err)
		}
	}
}

func newPagedLiveListTool(t *testing.T, nTools, pageSize int) *AgentMCPTool {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "paged-fixture", Version: "v1"}, &mcp.ServerOptions{PageSize: pageSize})
	for i := 0; i < nTools; i++ {
		srv.AddTool(&mcp.Tool{
			Name:        fmt.Sprintf("tool_%03d", i),
			Description: fmt.Sprintf("Fixture tool %03d", i),
			InputSchema: map[string]any{
				"type":        "object",
				"description": strings.Repeat("x", 1500),
			},
		}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil
		})
	}
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	mgr, err := client.NewSessionManager(
		map[string]client.ServerEntry{"rea": {Command: "rea"}},
		func(ctx context.Context, _ string, _ client.ServerEntry) (*mcp.ClientSession, error) {
			c := mcp.NewClient(&mcp.Implementation{Name: "goa-test", Version: "v0.0.1"}, nil)
			return c.Connect(ctx, ct, nil)
		})
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}
	c := client.NewWithManager(mgr)
	tool := &AgentMCPTool{
		NewBackend: func(client.Options) (AgentMCPBackend, error) { return backendAdapter{c: c}, nil },
	}
	t.Cleanup(func() { _ = tool.Close() })
	return tool
}

// TestMCPListToolsLiveBackendCompactPaging exercises the real agent-mcp client
// backend (backendAdapter) over an in-memory MCP server that paginates tools/list.
func TestMCPListToolsLiveBackendCompactPaging(t *testing.T) {
	tool := newPagedLiveListTool(t, 95, 33)

	out, first := runListToolsJSON(t, tool, `{"action":"list_tools","server":"rea"}`)
	assertNoElision(t, out)
	if first.Total != 95 {
		t.Errorf("live total = %d, want 95 across 3 upstream pages", first.Total)
	}
	assertCompactItemsShape(t, first.Tools)

	got := collectByCursor(t, tool, nil)
	if !reflect.DeepEqual(got, wantToolNames(0, 95)) {
		t.Fatalf("live backend paging returned %d tools, want all 95 in order", len(got))
	}
}
