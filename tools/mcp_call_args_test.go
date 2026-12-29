package tools

import (
	"context"
	"encoding/json"
	"reflect"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/pijalu/agent-mcp/client"

	"github.com/pijalu/goa/internal/agentic"
)

func TestMCPCallArgsSchemaAcceptsAnyJSONValue(t *testing.T) {
	sch := (&AgentMCPTool{}).Schema().Schema
	valid := []string{
		`{"action":"call_tool","server":"s","tool":"t","args":{"a":1}}`,
		`{"action":"call_tool","server":"s","tool":"t","args":[1,2]}`,
		`{"action":"call_tool","server":"s","tool":"t","args":"hello"}`,
		`{"action":"call_tool","server":"s","tool":"t","args":42}`,
		`{"action":"call_tool","server":"s","tool":"t","args":true}`,
		`{"action":"call_tool","server":"s","tool":"t","args":null}`,
	}
	for _, in := range valid {
		if verr := agentic.Validate(sch, in); verr != nil {
			t.Errorf("schema rejected valid call_tool input %s: %v", in, verr)
		}
	}
	// Non-call_tool actions and required fields still validated.
	if verr := agentic.Validate(sch, `{"action":"not_a_real_action","args":[1,2]}`); verr == nil {
		t.Error("action enum must still be enforced")
	}
	if verr := agentic.Validate(sch, `{"args":[1,2]}`); verr == nil {
		t.Error("required action must still be enforced")
	}
}

func TestMCPCallArgsNonObjectReachesBackendUnchanged(t *testing.T) {
	for _, rawArgs := range []string{`{"x":"y"}`, `[1,2]`, `"text value"`, `true`, `12`} {
		var got json.RawMessage
		be := &fakeBackend{do: func(r client.Request) (any, error) {
			got = r.Args
			return map[string]any{"content": []any{map[string]any{"type": "text", "text": "ok"}}}, nil
		}}
		tool := newAgentMCPTestTool(be)
		sch := tool.Schema().Schema
		input := `{"action":"call_tool","server":"s","tool":"t","args":` + rawArgs + `}`
		if verr := agentic.Validate(sch, input); verr != nil {
			t.Errorf("validation rejected %s: %v", rawArgs, verr)
			continue
		}
		if _, err := tool.Execute(input); err != nil {
			t.Errorf("Execute(%s) error: %v", rawArgs, err)
			continue
		}
		if string(got) != rawArgs {
			t.Errorf("backend Args = %s, want %s", got, rawArgs)
		}
	}
}

type nonObjArgsCapture struct {
	mu    sync.Mutex
	items []string
}

func (c *nonObjArgsCapture) add(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = append(c.items, s)
}

func (c *nonObjArgsCapture) last() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.items) == 0 {
		return ""
	}
	return c.items[len(c.items)-1]
}

func newNonObjArgsLiveTool(t *testing.T, capture *nonObjArgsCapture) *AgentMCPTool {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "nonobj-fixture", Version: "v1"}, nil)
	srv.AddTool(&mcp.Tool{
		Name:        "rawargs",
		Description: "echoes the JSON type and value of arguments",
		InputSchema: map[string]any{"type": "object"},
	}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		b, _ := json.Marshal(req.Params.Arguments)
		capture.add(string(b))
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ARGS=" + string(b)}}}, nil
	})

	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	mgr, err := client.NewSessionManager(
		map[string]client.ServerEntry{"alpha": {Command: "alpha"}},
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

func assertCallArgsRoundTrip(t *testing.T, tool *AgentMCPTool, capture *nonObjArgsCapture, argsRaw string, want any) {
	t.Helper()
	input := `{"action":"call_tool","server":"alpha","tool":"rawargs","args":` + argsRaw + `}`
	if verr := agentic.Validate(tool.Schema().Schema, input); verr != nil {
		t.Errorf("goa schema rejected args %s: %v", argsRaw, verr)
	}
	out, err := tool.Execute(input)
	if err != nil {
		t.Fatalf("Execute with args %s failed: %v", argsRaw, err)
	}
	got := capture.last()
	var decoded any
	if err := json.Unmarshal([]byte(got), &decoded); err != nil {
		t.Fatalf("decode server-captured arguments %q: %v", got, err)
	}
	if !reflect.DeepEqual(decoded, want) {
		t.Errorf("server received arguments %s, want %v", got, want)
	}
	if out == "" {
		t.Error("empty tool output")
	}
}

// TestMCPCallArgsNonObjectThroughRealClient drives goa's mcp tool through the
// real agent-mcp client library into an in-process MCP server and asserts the
// server receives non-object top-level arguments without ErrUsage.
func TestMCPCallArgsNonObjectThroughRealClient(t *testing.T) {
	capture := &nonObjArgsCapture{}
	tool := newNonObjArgsLiveTool(t, capture)

	cases := []struct {
		name string
		args string
		want any
	}{
		{"object", `{"a":1}`, map[string]any{"a": float64(1)}},
		{"array", `[1,2]`, []any{float64(1), float64(2)}},
		{"string", `"hello world"`, "hello world"},
		{"number", `42`, float64(42)},
		{"bool", `true`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertCallArgsRoundTrip(t, tool, capture, tc.args, tc.want)
		})
	}
}
