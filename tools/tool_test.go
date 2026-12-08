// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tools"
)

// metaProbeTool is a controllable inner tool: one required string field
// ("text") so validation failures carry a stable field path.
type metaProbeTool struct {
	agentic.BaseTool
	name     string
	desc     string
	deferred bool
	free     bool // schema accepts any object (no required fields)
	execFn   func(input string) (string, error)
	execs    int
	lastIn   string
}

func (p *metaProbeTool) Schema() agentic.ToolSchema {
	if p.free {
		return agentic.ToolSchema{
			Name:        p.name,
			Description: p.desc,
			Schema:      map[string]interface{}{"type": "object"},
		}
	}
	return agentic.ToolSchema{
		Name:        p.name,
		Description: p.desc,
		Schema: map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"text": map[string]interface{}{
					"type":        "string",
					"description": "text to echo",
				},
			},
			"required": []string{"text"},
		},
	}
}

func (p *metaProbeTool) Execute(input string) (string, error) {
	p.execs++
	p.lastIn = input
	if p.execFn != nil {
		return p.execFn(input)
	}
	return p.name + "-ok", nil
}

func (p *metaProbeTool) Deferred() bool { return p.deferred }

// metaProbeSet builds a registry with two deferred probes (echo, crash) and one
// eager probe (eager) so the searchable-set filter is observable.
func metaProbeSet() (*tools.ToolRegistry, *metaProbeTool, *metaProbeTool, *metaProbeTool) {
	reg := tools.NewToolRegistry()
	echo := &metaProbeTool{name: "echo", desc: "echo a text payload back", deferred: true}
	crash := &metaProbeTool{name: "crash", desc: "always fails", deferred: true, execFn: func(string) (string, error) {
		return "half output", errors.New("crash exploded")
	}}
	eager := &metaProbeTool{name: "eager", desc: "always declared, never searchable"}
	free := &metaProbeTool{name: "free", desc: "takes any arguments", deferred: true, free: true}
	for _, p := range []*metaProbeTool{echo, crash, eager, free} {
		reg.Register(p)
	}
	return reg, echo, crash, eager
}

// dispatchRec records one nested dispatch observed by the fake dispatcher.
type dispatchRec struct {
	name   string
	input  string
	callID string
	depth  int
}

func recordingDispatcher(recs *[]dispatchRec, res agentic.ToolResult, runErr error) agentic.ToolDispatcher {
	return func(ctx context.Context, name, input, callID string) (agentic.ToolResult, error) {
		*recs = append(*recs, dispatchRec{
			name:   name,
			input:  input,
			callID: callID,
			depth:  agentic.ToolDepthFrom(ctx),
		})
		return res, runErr
	}
}

// search runs a discovery query with a background context (no dispatch).
func search(t *testing.T, tr *tools.ToolMetaTool, input string) (agentic.ToolResult, error) {
	t.Helper()
	return tr.ExecuteContextWithResult(context.Background(), input)
}

// --- schema ---------------------------------------------------------------

func TestToolMetaTool_Schema(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	s := tools.NewToolMetaTool(reg, 4).Schema()

	if s.Name != tools.ToolMetaName {
		t.Fatalf("name = %q, want %q", s.Name, tools.ToolMetaName)
	}
	props := assertProxyProperties(t, s)
	assertOperationEnum(t, props["operation"])
}

// assertProxyProperties checks the four argument slots plus the single required
// field, and returns the properties for further assertions.
func assertProxyProperties(t *testing.T, s agentic.ToolSchema) map[string]interface{} {
	t.Helper()
	props, ok := s.Schema["properties"].(map[string]interface{})
	if !ok {
		t.Fatalf("schema properties = %T", s.Schema["properties"])
	}
	for _, want := range []string{"operation", "query", "name", "args"} {
		if _, ok := props[want]; !ok {
			t.Errorf("schema missing property %q", want)
		}
	}
	req, _ := s.Schema["required"].([]string)
	if len(req) != 1 || req[0] != "operation" {
		t.Errorf("required = %v, want [operation]", s.Schema["required"])
	}
	return props
}

// assertOperationEnum checks the search|exec discriminator and the single
// required field.
func assertOperationEnum(t *testing.T, raw interface{}) {
	t.Helper()
	op, ok := raw.(map[string]interface{})
	if !ok {
		t.Fatalf("operation property = %T", raw)
	}
	rawEnum, err := json.Marshal(op["enum"])
	if err != nil {
		t.Fatal(err)
	}
	var enum []string
	if err := json.Unmarshal(rawEnum, &enum); err != nil {
		t.Fatalf("operation enum = %s: %v", rawEnum, err)
	}
	if len(enum) != 2 || enum[0] != "search" || enum[1] != "exec" {
		t.Fatalf("operation enum = %v, want [search exec]", enum)
	}
}

// The description is CONSTANT: the tool array precedes the conversation, so a
// live name catalog here would invalidate the prefix cache whenever a tool is
// registered or removed (bugs.md B57). It must still name both operations.
func TestToolMetaTool_DescriptionIsConstant(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	desc := tools.NewToolMetaTool(reg, 4).Schema().Description

	if strings.Contains(desc, "echo") {
		t.Errorf("description embeds a live tool name (must be constant):\n%s", desc)
	}
	for _, want := range []string{"search", "exec"} {
		if !strings.Contains(desc, want) {
			t.Errorf("description does not name operation %q:\n%s", want, desc)
		}
	}
}

// The schema is CONSTANT — shape and description both. The request's tool array
// precedes every message, so a live catalog here would invalidate the whole
// prefix cache whenever a tool is registered or removed (bugs.md B57);
// freshness belongs in the search RESULT, which is an append.
func TestToolMetaTool_SchemaConstantAcrossRegistrations(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)
	before := tr.Schema()
	reg.Register(&metaProbeTool{name: "late", desc: "registered at runtime", deferred: true})
	after := tr.Schema()

	if strings.Contains(after.Description, "late") {
		t.Errorf("description picked up a runtime registration (must stay constant):\n%s", after.Description)
	}
	if after.Description != before.Description {
		t.Errorf("description changed with the registry:\nbefore %q\nafter  %q", before.Description, after.Description)
	}
	beforeJSON, err := json.Marshal(before.Schema)
	if err != nil {
		t.Fatal(err)
	}
	afterJSON, err := json.Marshal(after.Schema)
	if err != nil {
		t.Fatal(err)
	}
	if string(beforeJSON) != string(afterJSON) {
		t.Errorf("parameter schema changed with the registry:\nbefore %s\nafter  %s", beforeJSON, afterJSON)
	}

	// Freshness lands where it is free: the search result.
	res, err := search(t, tr, `{"operation":"search"}`)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if !strings.Contains(res.Output, "late") {
		t.Errorf("catalog did not pick up the runtime registration:\n%s", res.Output)
	}
}

func TestToolMetaTool_Docs(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)
	if got := strings.TrimSpace(tr.ShortDoc()); got == "" || strings.Contains(got, "\n") {
		t.Errorf("ShortDoc = %q, want a single non-empty line", got)
	}
	if len(strings.Split(strings.TrimSpace(tr.LongDoc()), "\n")) < 2 {
		t.Errorf("LongDoc = %q, want multi-line guidance", tr.LongDoc())
	}
	if len(tr.Examples()) == 0 {
		t.Error("Examples() is empty")
	}
}

// --- search ---------------------------------------------------------------

func TestToolMetaTool_SearchCatalog(t *testing.T) {
	reg, _, _, eager := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)

	res, err := search(t, tr, `{"operation":"search"}`)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	for _, want := range []string{"echo", "crash", eager.name} {
		if !strings.Contains(res.Output, want) {
			t.Errorf("catalog missing %q (every registered tool is exec-able):\n%s", want, res.Output)
		}
	}
	if strings.Contains(res.Output, tools.ToolMetaName+",") || strings.Contains(res.Output, ", "+tools.ToolMetaName) {
		t.Errorf("catalog lists the proxy itself:\n%s", res.Output)
	}
	if res.Meta != nil {
		t.Errorf("search must carry no load state, got Meta=%v", res.Meta)
	}
}

func TestToolMetaTool_SearchSelect(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)

	res, err := search(t, tr, `{"operation":"search","query":"select:echo,crash"}`)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	var schemas []agentic.ToolSchema
	if err := json.Unmarshal([]byte(res.Output), &schemas); err != nil {
		t.Fatalf("output is not a schema array: %v\n%s", err, res.Output)
	}
	if len(schemas) != 2 || schemas[0].Name != "echo" || schemas[1].Name != "crash" {
		t.Fatalf("schemas = %v, want [echo crash]", namesOf(schemas))
	}
	if res.Meta != nil {
		t.Errorf("select: must not request a load, got Meta=%v", res.Meta)
	}
}

func TestToolMetaTool_SearchKeywords(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)

	res, err := search(t, tr, `{"operation":"search","query":"fails"}`)
	if err != nil {
		t.Fatalf("keywords: %v", err)
	}
	if !strings.Contains(res.Output, "crash") {
		t.Errorf("description keyword match missed %q:\n%s", "crash", res.Output)
	}
	if strings.Contains(res.Output, `"echo"`) {
		t.Errorf("keyword match over-matched echo:\n%s", res.Output)
	}
}

func TestToolMetaTool_SearchNoMatch(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)

	res, err := search(t, tr, `{"operation":"search","query":"nonexistent-xyz"}`)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if !strings.Contains(res.Output, "echo") || !strings.Contains(res.Output, "crash") {
		t.Errorf("no-match reply must fall back to the catalog:\n%s", res.Output)
	}
}

// --- exec -----------------------------------------------------------------

func TestToolMetaTool_ExecDispatch(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)
	var recs []dispatchRec
	ctx := agentic.WithToolDispatcher(context.Background(), recordingDispatcher(&recs,
		agentic.ToolResult{Output: "hi there", Images: []string{"pic.png"}, StopTurn: true,
			Meta: map[string]string{"inner-control": "leaked"}}, nil))

	res, err := tr.ExecuteContextWithResult(ctx, `{"operation":"exec","name":"echo","args":{"text":"hi"}}`)
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if len(recs) != 1 {
		t.Fatalf("dispatches = %d, want 1", len(recs))
	}
	if recs[0].name != "echo" {
		t.Errorf("dispatched name = %q, want echo", recs[0].name)
	}
	if recs[0].input != `{"text":"hi"}` {
		t.Errorf("dispatched args = %q, want compacted object", recs[0].input)
	}
	if recs[0].callID == "" {
		t.Error("dispatched callID is empty")
	}
	if !strings.HasPrefix(res.Output, "echo:") || !strings.Contains(res.Output, "hi there") {
		t.Errorf("output = %q, want the inner tool name prefixed", res.Output)
	}
	if len(res.Images) != 1 || res.Images[0] != "pic.png" {
		t.Errorf("images = %v, want forwarded", res.Images)
	}
	if !res.StopTurn {
		t.Error("StopTurn not forwarded")
	}
	if _, ok := res.Meta["inner-control"]; ok {
		t.Errorf("inner Meta leaked to the outer result: %v", res.Meta)
	}
}

// args may arrive as a JSON string (models do this); it must be normalised.
func TestToolMetaTool_ExecArgsJSONString(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)
	var recs []dispatchRec
	ctx := agentic.WithToolDispatcher(context.Background(), recordingDispatcher(&recs,
		agentic.ToolResult{Output: "ok"}, nil))

	if _, err := tr.ExecuteContextWithResult(ctx, `{"operation":"exec","name":"echo","args":"{\"text\":\"hi\"}"}`); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if len(recs) != 1 || recs[0].input != `{"text":"hi"}` {
		t.Fatalf("dispatch = %+v, want normalized args object", recs)
	}
}

func TestToolMetaTool_ExecNoArgs(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)
	var recs []dispatchRec
	ctx := agentic.WithToolDispatcher(context.Background(), recordingDispatcher(&recs,
		agentic.ToolResult{Output: "ok"}, nil))

	if _, err := tr.ExecuteContextWithResult(ctx, `{"operation":"exec","name":"free"}`); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if len(recs) != 1 || recs[0].input != `{}` {
		t.Fatalf("dispatch = %+v, want empty object", recs)
	}
}

func TestToolMetaTool_ExecUnknownNameListsCatalog(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)
	var recs []dispatchRec
	ctx := agentic.WithToolDispatcher(context.Background(), recordingDispatcher(&recs,
		agentic.ToolResult{Output: "should not run"}, nil))

	_, err := tr.ExecuteContextWithResult(ctx, `{"operation":"exec","name":"nope","args":{}}`)
	if err == nil {
		t.Fatal("unknown inner name must fail")
	}
	if !strings.Contains(err.Error(), "echo") || !strings.Contains(err.Error(), "crash") {
		t.Errorf("error must list the catalog, got: %v", err)
	}
	if len(recs) != 0 {
		t.Errorf("nothing may be dispatched, got %+v", recs)
	}
}

func TestToolMetaTool_ExecValidationError(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)
	var recs []dispatchRec
	ctx := agentic.WithToolDispatcher(context.Background(), recordingDispatcher(&recs,
		agentic.ToolResult{Output: "should not run"}, nil))

	// "text" is required and must be a string: {"text": 5} violates both.
	_, err := tr.ExecuteContextWithResult(ctx, `{"operation":"exec","name":"echo","args":{"text":5}}`)
	if err == nil {
		t.Fatal("schema-violating args must fail")
	}
	var ve *agentic.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("error type = %T (%v), want *agentic.ValidationError", err, err)
	}
	if len(ve.Fields) == 0 || ve.Fields[0].Field != "text" {
		t.Errorf("field path = %+v, want the failing field \"text\"", ve.Fields)
	}
	if len(recs) != 0 {
		t.Errorf("a validation failure must execute nothing, got %+v", recs)
	}
}

func TestToolMetaTool_ExecRefusesSelf(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)
	reg.Register(tr)
	var recs []dispatchRec
	ctx := agentic.WithToolDispatcher(context.Background(), recordingDispatcher(&recs,
		agentic.ToolResult{Output: "should not run"}, nil))

	_, err := tr.ExecuteContextWithResult(ctx, `{"operation":"exec","name":"tool","args":{}}`)
	if err == nil {
		t.Fatal("self-exec must be refused")
	}
	if !strings.Contains(err.Error(), "recursion") && !strings.Contains(err.Error(), "itself") {
		t.Errorf("error should name the recursion refusal, got: %v", err)
	}
	if len(recs) != 0 {
		t.Errorf("nothing may be dispatched, got %+v", recs)
	}
}

func TestToolMetaTool_ExecNoDispatcher(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)

	_, err := tr.ExecuteContextWithResult(context.Background(), `{"operation":"exec","name":"echo","args":{"text":"x"}}`)
	if err == nil {
		t.Fatal("exec without a dispatcher must fail")
	}
	if !strings.Contains(err.Error(), "dispatch") {
		t.Errorf("error should explain the missing dispatch context, got: %v", err)
	}
}

func TestToolMetaTool_ExecInnerError(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)
	var recs []dispatchRec
	ctx := agentic.WithToolDispatcher(context.Background(), recordingDispatcher(&recs,
		agentic.ToolResult{Output: "half output"}, errors.New("crash exploded")))

	res, err := tr.ExecuteContextWithResult(ctx, `{"operation":"exec","name":"crash","args":{"text":"x"}}`)
	if err == nil || !strings.Contains(err.Error(), "crash exploded") {
		t.Fatalf("inner error not propagated: %v", err)
	}
	if !strings.Contains(res.Output, "half output") {
		t.Errorf("partial output dropped: %q", res.Output)
	}
}

// --- chain depth ----------------------------------------------------------

func TestToolMetaTool_ExecDepthIncrements(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)
	var recs []dispatchRec
	ctx := agentic.WithToolDispatcher(context.Background(), recordingDispatcher(&recs,
		agentic.ToolResult{Output: "ok"}, nil))
	ctx = agentic.WithToolDepth(ctx, 1)

	if _, err := tr.ExecuteContextWithResult(ctx, `{"operation":"exec","name":"echo","args":{"text":"x"}}`); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if len(recs) != 1 || recs[0].depth != 2 {
		t.Fatalf("inner depth = %+v, want 2", recs)
	}
}

func TestToolMetaTool_ExecDepthCap(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 2)
	var recs []dispatchRec
	ctx := agentic.WithToolDispatcher(context.Background(), recordingDispatcher(&recs,
		agentic.ToolResult{Output: "ok"}, nil))
	ctx = agentic.WithToolDepth(ctx, 2)

	_, err := tr.ExecuteContextWithResult(ctx, `{"operation":"exec","name":"echo","args":{"text":"x"}}`)
	if err == nil {
		t.Fatal("depth cap must be enforced")
	}
	if len(recs) != 0 {
		t.Errorf("nothing may be dispatched at the cap, got %+v", recs)
	}
}

func TestToolMetaTool_DefaultDepthCap(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 0) // 0 = default
	var recs []dispatchRec
	ctx := agentic.WithToolDispatcher(context.Background(), recordingDispatcher(&recs,
		agentic.ToolResult{Output: "ok"}, nil))
	ctx = agentic.WithToolDepth(ctx, agentic.DefaultToolDepth)

	if _, err := tr.ExecuteContextWithResult(ctx, `{"operation":"exec","name":"echo","args":{"text":"x"}}`); err == nil {
		t.Fatal("the default cap must be enforced when the constructor gets 0")
	}
}

// --- operation handling ---------------------------------------------------

func TestToolMetaTool_InvalidOperation(t *testing.T) {
	reg, _, _, _ := metaProbeSet()
	tr := tools.NewToolMetaTool(reg, 4)

	_, err := tr.ExecuteContextWithResult(context.Background(), `{"operation":"frobnicate"}`)
	if err == nil {
		t.Fatal("unknown operation must fail")
	}
	if !strings.Contains(err.Error(), "search") || !strings.Contains(err.Error(), "exec") {
		t.Errorf("error should list the valid operations, got: %v", err)
	}
}

func namesOf(schemas []agentic.ToolSchema) []string {
	out := make([]string, len(schemas))
	for i, s := range schemas {
		out[i] = s.Name
	}
	return out
}
