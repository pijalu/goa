// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider"
)

// --- helpers ---------------------------------------------------------------

// probeDeferredTool is a minimal Deferred tool for registry tests.
type probeDeferredTool struct {
	BaseTool
	name string
}

func (p *probeDeferredTool) Deferred() bool { return true }

func (p *probeDeferredTool) Schema() ToolSchema {
	return ToolSchema{Name: p.name, Description: "deferred probe " + p.name}
}

func (p *probeDeferredTool) Execute(input string) (string, error) { return "", nil }

// probeEagerTool is a minimal non-deferred tool.
type probeEagerTool struct {
	BaseTool
	name string
}

func (p *probeEagerTool) Schema() ToolSchema {
	return ToolSchema{Name: p.name, Description: "eager probe " + p.name}
}

func (p *probeEagerTool) Execute(input string) (string, error) { return "", nil }

// probeLoader is the DeferredToolLoader for registry tests.
type probeLoader struct {
	BaseTool
}

func (*probeLoader) IsDeferredToolLoader() bool { return true }

func (*probeLoader) Schema() ToolSchema {
	return ToolSchema{Name: "tool_search", Description: "load deferred tools"}
}

func (*probeLoader) Execute(input string) (string, error) { return "", nil }

// deferralProbeTools builds a tool set with threshold-1 eager tools, one
// loader, and exactly DeferralThreshold deferred tools so deferral activates.
func deferralProbeTools() []Tool {
	tools := []Tool{
		&probeEagerTool{name: "read"},
		&probeEagerTool{name: "write"},
		&probeLoader{},
	}
	// DeferralThreshold deferred tools (d0..d{threshold-1}) so the count is ≥
	// threshold.
	for i := 0; i < DeferralThreshold; i++ {
		tools = append(tools, &probeDeferredTool{name: fmt.Sprintf("d%d", i)})
	}
	return tools
}

// deferredProbeNames lists the deferred probe names deferralProbeTools
// registers, in registry order (d0..d{threshold-1}). Tests index into this
// instead of hardcoding names, so the suite stays valid if
// DeferralThreshold changes.
func deferredProbeNames() []string {
	names := make([]string, DeferralThreshold)
	for i := range names {
		names[i] = fmt.Sprintf("d%d", i)
	}
	return names
}

// deferralProbeRegistry builds a registry from deferralProbeTools().
func deferralProbeRegistry() *ToolRegistry {
	return NewToolRegistry(deferralProbeTools())
}

func schemaNames(schemas []ToolSchema) []string {
	names := make([]string, len(schemas))
	for i, s := range schemas {
		names[i] = s.Name
	}
	return names
}

func marshalSchemas(schemas []ToolSchema) [][]byte {
	out := make([][]byte, len(schemas))
	for i, s := range schemas {
		b, err := json.Marshal(s)
		if err != nil {
			panic(err)
		}
		out[i] = b
	}
	return out
}

func equalBytes(a, b [][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if string(a[i]) != string(b[i]) {
			return false
		}
	}
	return true
}

// --- registry partition ----------------------------------------------------

// Deferral activates (deferred count ≥ threshold + loader present): the
// eager view is [eager block][loader] and excludes every deferred tool.
func TestDeferralPartitionEagerBlock(t *testing.T) {
	reg := deferralProbeRegistry()
	schemas := reg.Schemas()

	// 2 eager + loader; the deferred tools are withheld.
	if len(schemas) != 3 {
		t.Fatalf("partitioned view has %d schemas, want 3 (2 eager + loader); names=%v",
			len(schemas), schemaNames(schemas))
	}
	want := []string{"read", "write", "tool_search"}
	got := schemaNames(schemas)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("eager block order = %v, want %v", got, want)
		}
	}
}

// Deferral does NOT activate when the deferred count is below the threshold:
// every schema ships eagerly (pre-deferral behavior).
func TestDeferralInactiveBelowThreshold(t *testing.T) {
	tools := []Tool{
		&probeEagerTool{name: "read"},
		&probeLoader{},
	}
	for i := 0; i < DeferralThreshold-1; i++ {
		tools = append(tools, &probeDeferredTool{name: fmt.Sprintf("d%d", i)})
	}
	reg := NewToolRegistry(tools)
	if len(reg.Schemas()) != len(tools) {
		t.Errorf("below-threshold set must ship all schemas, got %d of %d",
			len(reg.Schemas()), len(tools))
	}
}

// Deferral does NOT activate when the loader is absent: withheld tools would
// be unreachable, so everything ships eagerly.
func TestDeferralInactiveWithoutLoader(t *testing.T) {
	tools := []Tool{}
	for i := 0; i < DeferralThreshold; i++ {
		tools = append(tools, &probeDeferredTool{name: fmt.Sprintf("d%d", i)})
	}
	reg := NewToolRegistry(tools)
	if len(reg.Schemas()) != len(tools) {
		t.Errorf("no-loader set must ship all schemas, got %d of %d",
			len(reg.Schemas()), len(tools))
	}
}

// --- load + cache stability ------------------------------------------------

// Loading a deferred tool must NOT change the wire tool surface. The rendered
// prompt is [system][tools…][messages…]: appending a schema lands before every
// message, so the provider invalidates the whole prefix and (because the tool
// hash feeds prompt_cache_key) the request lands on a cold cache — the export
// goa-export-20261208-204715 regression (4 unexpected misses, the R17 bust being
// a `tool_search select:bg_exec` load). The load is a reply-only operation: it
// flips the tool to callable and leaves the payload byte-identical.
func TestDeferralLoadLeavesWireSurfaceIntact(t *testing.T) {
	reg := deferralProbeRegistry()
	before := marshalSchemas(reg.Schemas())
	beforeNames := schemaNames(reg.Schemas())

	names := deferredProbeNames()
	firstLoad, secondLoad := names[len(names)-1], names[0]
	loaded := reg.LoadDeferred([]string{firstLoad, secondLoad})
	if len(loaded) != 2 {
		t.Fatalf("LoadDeferred returned %v, want [%s %s]", loaded, firstLoad, secondLoad)
	}

	after := reg.Schemas()
	if !equalBytes(before, marshalSchemas(after)) {
		t.Errorf("wire tool surface changed after load:\n before=%v\n after=%v",
			beforeNames, schemaNames(after))
	}

	// The execution-side view does grow, in load order.
	callable := schemaNames(reg.CallableSchemas())
	wantCallable := append(append([]string{}, beforeNames...), firstLoad, secondLoad)
	if !reflect.DeepEqual(callable, wantCallable) {
		t.Errorf("CallableSchemas names = %v, want %v", callable, wantCallable)
	}
}

// Loaded tools stay out of the request payload but are immediately executable:
// the wire surface is frozen, yet runTool reaches the tool instead of answering
// with the deferred redirect.
func TestDeferralLoadedToolExecutableButUndeclared(t *testing.T) {
	agent := newDeferralProbeAgent(deferralProbeTools())
	name := deferredProbeNames()[0]
	agent.reg.LoadDeferred([]string{name})

	for _, s := range agent.reg.Schemas() {
		if s.Name == name {
			t.Fatalf("%s is declared on the wire after a reply-only load", name)
		}
	}
	if _, err := agent.runTool(context.Background(), toolHop{name: name, input: `{}`}); err != nil {
		t.Errorf("runTool(%s) after load: %v", name, err)
	}
}

// The text-heal path (XML/DSML tool calls recovered from content) gates calls
// through the tool-loop controller. It must see loaded deferred tools too,
// otherwise a model that emits markup for a tool it just loaded is told the
// tool is not enabled.
func TestDeferralHealPathAllowsLoadedTool(t *testing.T) {
	agent := newDeferralProbeAgent(deferralProbeTools())
	name := deferredProbeNames()[1]

	controller := NewToolLoopController(agent.reg.CallableSchemas(), agent.reg.LoopHints(), true, agent.proxyTarget)
	if got := controller.PrepareCall(name, `{}`, "call-1"); got.Action != ActionDisabled {
		t.Fatalf("precondition: unloaded %s PrepareCall = %v, want ActionDisabled", name, got.Action)
	}

	agent.reg.LoadDeferred([]string{name})
	controller = NewToolLoopController(agent.reg.CallableSchemas(), agent.reg.LoopHints(), true, agent.proxyTarget)
	if got := controller.PrepareCall(name, `{}`, "call-2"); got.Action != ActionExecute {
		t.Errorf("loaded %s PrepareCall = %v, want ActionExecute", name, got.Action)
	}
	if !agent.registeredToolName(name) {
		t.Errorf("registeredToolName(%s) = false after load", name)
	}
}

// The request identity (prompt_cache_key, which hashes the tool surface) must
// survive a load: equal tools array ⇒ equal key ⇒ same provider cache.
func TestDeferralLoadKeepsPromptCacheKey(t *testing.T) {
	agent := newDeferralProbeAgent(deferralProbeTools())
	model := agent.cfg.Model

	beforeTools, err := json.Marshal(migrateSchemas(agent.reg.Schemas(), model))
	if err != nil {
		t.Fatalf("marshal tools: %v", err)
	}
	beforeKey := agent.cacheKey(model)

	agent.reg.LoadDeferred(deferredProbeNames())

	afterTools, err := json.Marshal(migrateSchemas(agent.reg.Schemas(), model))
	if err != nil {
		t.Fatalf("marshal tools: %v", err)
	}
	afterKey := agent.cacheKey(model)

	if !bytes.Equal(beforeTools, afterTools) {
		t.Errorf("request tools changed after load:\n before=%s\n after=%s", beforeTools, afterTools)
	}
	if beforeKey != afterKey {
		t.Errorf("prompt_cache_key rotated after load: %s -> %s", beforeKey, afterKey)
	}
}
// The forensics sequence identity must NOT follow the wire key. prompt_cache_key
// legitimately rotates when the tool set changes (a real toggle, MCP connect);
// if the journal keyed on it, that rotation would start a new sequence and the
// resulting cold request would look like a legitimate first call — exactly the
// blindness in export goa-export-20261208-204715, where 4 unexpected misses left
// cache_miss_requests.json empty. The sequence id follows the conversation
// instead: stable across tool-surface changes, rotated by a context/generation
// change (Hard Rule 7).
func TestAgentCacheSeqIgnoresToolSurface(t *testing.T) {
	agent := newDeferralProbeAgent(deferralProbeTools())
	model := agent.cfg.Model
	key0, seq0 := agent.cacheKey(model), agent.cacheSeqID(model)
	if key0 == seq0 {
		t.Fatalf("cacheKey and cacheSeqID are indistinguishable (%q); the key must include the tool hash", key0)
	}

	// A genuine tool-surface change (runtime toggle, MCP connect, plugin load).
	agent.SetTools(append(deferralProbeTools(), &probeEagerTool{name: "extra"}))
	if agent.cacheKey(model) == key0 {
		t.Fatal("precondition: a tool-surface change must rotate prompt_cache_key")
	}
	if got := agent.cacheSeqID(model); got != seq0 {
		t.Errorf("cache sequence id rotated with the tool surface: %s -> %s; forensics would go blind", seq0, got)
	}

	// A conversation change rotates both: the prefix is no longer an append.
	agent.SetHistory([]Message{{Role: User, Content: "fresh context"}})
	if got := agent.cacheSeqID(model); got == seq0 {
		t.Error("cache sequence id did not rotate after the conversation changed")
	}
}

// Loading the same tool twice is idempotent: no duplicate tail entry.
func TestDeferralLoadIdempotent(t *testing.T) {
	reg := deferralProbeRegistry()
	name := deferredProbeNames()[1]
	reg.LoadDeferred([]string{name})
	second := reg.LoadDeferred([]string{name})
	if len(second) != 0 {
		t.Errorf("second load of %s returned %v, want none", name, second)
	}
	if len(reg.Schemas()) != 3 { // 2 eager + loader; the load does not expand it
		t.Errorf("after idempotent load: %d wire schemas, want 3", len(reg.Schemas()))
	}
	if len(reg.CallableSchemas()) != 4 {
		t.Errorf("after idempotent load: %d callable schemas, want 4", len(reg.CallableSchemas()))
	}
}

// Loading an unknown or non-deferred name is a no-op.
func TestDeferralLoadIgnoresNonDeferred(t *testing.T) {
	reg := deferralProbeRegistry()
	loaded := reg.LoadDeferred([]string{"read", "nope"})
	if len(loaded) != 0 {
		t.Errorf("LoadDeferred(non-deferred) = %v, want none", loaded)
	}
	if len(reg.Schemas()) != 3 {
		t.Errorf("schema count changed after non-deferred load: %d", len(reg.Schemas()))
	}
}

// --- gating ----------------------------------------------------------------

// DeferredStatus reports unloaded deferred tools with the loader name for the
// redirect hint; eager/unknown/loaded tools report false.
func TestDeferralStatus(t *testing.T) {
	reg := deferralProbeRegistry()
	name := deferredProbeNames()[0]

	if loader, unloaded := reg.DeferredStatus(name); !unloaded || loader != "tool_search" {
		t.Errorf("DeferredStatus(%s) = (%q, %v), want (tool_search, true)", name, loader, unloaded)
	}
	if _, unloaded := reg.DeferredStatus("read"); unloaded {
		t.Error("DeferredStatus(read) unloaded = true, want false (eager)")
	}
	if _, unloaded := reg.DeferredStatus("nope"); unloaded {
		t.Error("DeferredStatus(nope) unloaded = true, want false (unknown)")
	}

	reg.LoadDeferred([]string{name})
	if _, unloaded := reg.DeferredStatus(name); unloaded {
		t.Errorf("DeferredStatus(%s) after load = unloaded, want false", name)
	}
}

// AllSchemas exposes the full tool set regardless of the deferred partition
// (used by the MCP publisher).
func TestDeferralAllSchemas(t *testing.T) {
	reg := deferralProbeRegistry()
	all := reg.AllSchemas()
	if len(all) != 2+1+DeferralThreshold {
		t.Errorf("AllSchemas() = %d, want full set %d", len(all), 2+1+DeferralThreshold)
	}
}

// --- SetTools tail preservation (bugs.md C2) -----------------------------

// newDeferralProbeAgent builds an agent whose registry has deferral active.
func newDeferralProbeAgent(tools []Tool) *Agent {
	return NewAgent(Config{
		Model:              testModel(provider.ApiOpenAICompletions),
		SystemPrompt:       "test",
		Tools:              tools,
		ContextCompression: ContextCompressionConfig{MaxTokens: 0},
	})
}

// Every runtime tool-set push (AgentManager.SetTools from /config, /tools, MCP
// connect/disconnect, plugin load) rebuilds the agent registry. The deferred
// loaded-tail must survive that rebuild: otherwise tools the model pulled with
// tool_search silently revert to "deferred, not loaded", and the next call is
// answered by the deferred-status redirect instead of executing (bugs.md "Tools
// are disabled out of the blue", C2).
func TestAgentSetTools_PreservesDeferredLoadedTail(t *testing.T) {
	agent := newDeferralProbeAgent(deferralProbeTools())

	first, last := deferredProbeNames()[0], deferredProbeNames()[len(deferredProbeNames())-1]
	if _, unloaded := agent.reg.DeferredStatus(first); !unloaded {
		t.Fatalf("precondition: %s should start deferred and unloaded", first)
	}
	if got := agent.reg.LoadDeferred([]string{first, last}); !reflect.DeepEqual(got, []string{first, last}) {
		t.Fatalf("LoadDeferred = %v, want [%s %s]", got, first, last)
	}
	before := marshalSchemas(agent.reg.Schemas())

	// The same set pushed at runtime (toggle, MCP reconnect, …).
	agent.SetTools(deferralProbeTools())

	for _, name := range []string{first, last} {
		if _, unloaded := agent.reg.DeferredStatus(name); unloaded {
			t.Errorf("DeferredStatus(%q) unloaded = true after SetTools; the loaded-tail was discarded", name)
		}
	}
	if got := agent.reg.LoadedDeferred(); !reflect.DeepEqual(got, []string{first, last}) {
		t.Errorf("LoadedDeferred() = %v, want [%s %s] (load order preserved)", got, first, last)
	}

	// Cache stability: the request payload must be byte-identical across the
	// rebuild, otherwise the provider prefix cache is evicted.
	after := marshalSchemas(agent.reg.Schemas())
	if len(after) != len(before) {
		t.Fatalf("Schemas() = %d entries after SetTools, want %d", len(after), len(before))
	}
	for i := range before {
		if !bytes.Equal(before[i], after[i]) {
			t.Errorf("Schemas()[%d] changed across SetTools:\n before=%s\n after=%s", i, before[i], after[i])
		}
	}

	// And the loaded tool is callable again: no deferred redirect.
	if _, err := agent.runTool(context.Background(), toolHop{name: "d0", input: `{}`}); err != nil {
		t.Errorf("d0 call after SetTools failed: %v", err)
	}
}

// SetTools must be safe when the agent has no registry yet (nil, or a typed-nil
// *ToolRegistry): the loaded-tail snapshot is nil-safe and a fresh registry is
// installed.
func TestAgentSetTools_NilRegistryTailSnapshotIsSafe(t *testing.T) {
	var nilReg *ToolRegistry
	if got := nilReg.LoadedDeferred(); got != nil {
		t.Errorf("(*ToolRegistry)(nil).LoadedDeferred() = %v, want nil", got)
	}

	for _, setup := range []struct {
		name string
		set  func(a *Agent)
	}{
		{"interface nil", func(a *Agent) { a.reg = nil }},
		{"typed nil", func(a *Agent) { a.reg = (*ToolRegistry)(nil) }},
	} {
		t.Run(setup.name, func(t *testing.T) {
			agent := newDeferralProbeAgent(deferralProbeTools())
			setup.set(agent)
			agent.SetTools(deferralProbeTools())
			if agent.reg == nil {
				t.Fatal("SetTools did not install a registry")
			}
			if got := len(agent.reg.Schemas()); got != 3 {
				t.Errorf("Schemas() = %d, want 3 (2 eager + loader)", got)
			}
		})
	}
}

// A tool that was genuinely removed is not resurrected by the tail replay:
// LoadDeferred skips names that are unknown or no longer deferred.
func TestAgentSetTools_DoesNotResurrectRemovedTool(t *testing.T) {
	removed := deferredProbeNames()[0]
	replacement := "dz"
	agent := newDeferralProbeAgent(deferralProbeTools())
	agent.reg.LoadDeferred([]string{removed})
	if _, unloaded := agent.reg.DeferredStatus(removed); unloaded {
		t.Fatalf("precondition: %s should be loaded", removed)
	}

	// Drop the loaded tool, keep the deferred count at the threshold with a
	// brand-new deferred tool.
	next := deferralProbeTools()
	for i, tool := range next {
		if tool.Schema().Name == removed {
			next[i] = &probeDeferredTool{name: replacement}
		}
	}
	agent.SetTools(next)

	if _, ok := agent.reg.Get(removed); ok {
		t.Errorf("%s is still resolvable after being removed from the tool set", removed)
	}
	if got := agent.reg.LoadedDeferred(); len(got) != 0 {
		t.Errorf("LoadedDeferred() = %v, want empty (%s no longer exists)", got, removed)
	}
	for _, s := range agent.reg.Schemas() {
		if s.Name == removed {
			t.Errorf("removed tool %s still ships a schema", removed)
		}
	}
	if _, unloaded := agent.reg.DeferredStatus(replacement); !unloaded {
		t.Errorf("precondition: the new tool %s should be deferred and unloaded", replacement)
	}
}

// --- agent loop Meta wiring ------------------------------------------------

// runTool rejects an unloaded deferred tool with a clear redirect error.
func TestRunToolDeferredRedirect(t *testing.T) {
	agent := NewAgent(Config{
		Model:              testModel(provider.ApiOpenAICompletions),
		SystemPrompt:       "test",
		Tools:              []Tool{&probeEagerTool{name: "read"}, &probeEagerTool{name: "write"}, &probeLoader{}, &probeDeferredTool{name: "d0"}},
		ContextCompression: ContextCompressionConfig{MaxTokens: 0},
	})
	// Build a registry that has deferral active (≥ threshold deferred tools +
	// loader) and swap it in.
	agent.reg = deferralProbeRegistry()

	_, err := agent.runTool(context.Background(), toolHop{name: "d0", input: `{}`})
	if err == nil {
		t.Fatal("expected deferred redirect error for unloaded d0")
	}
	if !strings.Contains(err.Error(), "deferred") || !strings.Contains(err.Error(), "tool_search") {
		t.Errorf("redirect error = %q, want a 'deferred ... tool_search' redirect", err)
	}

	// After loading, the same call reaches the tool (no redirect).
	reg := deferralProbeRegistry()
	agent.reg = reg
	reg.LoadDeferred([]string{"d0"})
	if _, err := agent.runTool(context.Background(), toolHop{name: "d0", input: `{}`}); err != nil {
		t.Errorf("d0 call after load failed: %v", err)
	}
}

// applyToolLoadRequests reads Meta[MetaLoadTools] from results and loads the
// named deferred tools.
func TestApplyToolLoadRequests(t *testing.T) {
	reg := deferralProbeRegistry()
	agent := NewAgent(Config{
		Model:              testModel(provider.ApiOpenAICompletions),
		SystemPrompt:       "test",
		Tools:              []Tool{&probeEagerTool{name: "read"}, &probeLoader{}, &probeDeferredTool{name: "d0"}, &probeDeferredTool{name: "d1"}},
		ContextCompression: ContextCompressionConfig{MaxTokens: 0},
	})
	agent.reg = reg

	agent.applyToolLoadRequests([]ToolCallResult{
		{Name: "tool_search", Output: `[{"name":"d0"}]`, Meta: map[string]string{MetaLoadTools: "d0, d1"}},
		{Name: "read", Output: "ok"},
	})

	if _, unloaded := reg.DeferredStatus("d0"); unloaded {
		t.Error("d0 not loaded after Meta load_tools request")
	}
	if _, unloaded := reg.DeferredStatus("d1"); unloaded {
		t.Error("d1 not loaded after Meta load_tools request")
	}
	if len(reg.Schemas()) != 3 { // 2 eager + loader; the load does not expand it
		t.Errorf("wire schema count = %d, want 3", len(reg.Schemas()))
	}
	if len(reg.CallableSchemas()) != 5 { // …plus the two loaded tools
		t.Errorf("callable schema count = %d, want 5", len(reg.CallableSchemas()))
	}
}

// PartitionDeferred is the single partition source of truth shared with the
// prompt builder: same activation rules, alpha-sorted names.
func TestPartitionDeferred_ActivatesLikeRegistry(t *testing.T) {
	loader, deferred := PartitionDeferred([]Tool{
		&probeEagerTool{name: "read"},
		&probeLoader{},
		&probeDeferredTool{name: "zeta"},
		&probeDeferredTool{name: "alpha"},
		&probeDeferredTool{name: "mid"},
		&probeDeferredTool{name: "d3"},
		&probeDeferredTool{name: "d4"},
		&probeDeferredTool{name: "d5"},
		&probeDeferredTool{name: "d6"},
		&probeDeferredTool{name: "d7"},
		&probeDeferredTool{name: "d8"},
	})
	if loader != "tool_search" {
		t.Errorf("loader = %q, want tool_search", loader)
	}
	if len(deferred) != 9 {
		t.Fatalf("deferred = %v (%d), want 9 entries", deferred, len(deferred))
	}
	for i := 1; i < len(deferred); i++ {
		if deferred[i-1] > deferred[i] {
			t.Errorf("deferred not sorted: %v", deferred)
			break
		}
	}
}

func TestPartitionDeferred_BelowThresholdNil(t *testing.T) {
	_, deferred := PartitionDeferred([]Tool{
		&probeLoader{},
		&probeEagerTool{name: "read"},
		&probeDeferredTool{name: "only-one"},
	})
	if deferred != nil {
		t.Errorf("below threshold deferred = %v, want nil", deferred)
	}
}

func TestPartitionDeferred_NoLoaderNil(t *testing.T) {
	var many []Tool
	for i := 0; i < DeferralThreshold+2; i++ {
		many = append(many, &probeDeferredTool{name: fmt.Sprintf("p%d", i)})
	}
	loader, deferred := PartitionDeferred(many)
	if loader != "" || deferred != nil {
		t.Errorf("no-loader partition = (%q, %v), want empty", loader, deferred)
	}
}
