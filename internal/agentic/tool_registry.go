// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"sort"
	"strings"
	"sync"
)

// DeferralThreshold is the minimum number of deferred-eligible tools required
// for deferral to activate. Below it, the indirection cost (the tool_search
// loader + catalog) is not worth the bytes saved by withholding schemas.
// 2 (was 8 until B52, 2026-08-26): the B46 minimal default tool set leaves
// only mcp + webfetch deferred-eligible, so an 8-tool threshold kept deferral
// permanently dormant and shipped both schemas eagerly on every request —
// ~2.6KB of per-request payload the deferred design already meant to
// withhold (the embedded default config even documents mcp as deferred).
// At 2 the catalog overhead (~0.5KB, bounded by catalogBudget) is paid only
// when at least two schemas are actually withheld.
const DeferralThreshold = 2

// PartitionDeferred splits a tool set into its deferred-tool loader name and
// the alpha-sorted deferred-eligible tool names. It applies exactly the same
// activation rules as NewToolRegistry: deferral requires BOTH a
// DeferredToolLoader in the set AND at least DeferralThreshold
// deferred-eligible tools; otherwise loader is "" and deferred is nil.
// Exported so prompt builders can render the deferred-tool listing from the
// same source of truth the agent registry will use (single partition logic).
func PartitionDeferred(tools []Tool) (loader string, deferred []string) {
	var deferredAll []string
	for _, t := range tools {
		name := t.Schema().Name
		if l, ok := t.(DeferredToolLoader); ok && l.IsDeferredToolLoader() && loader == "" {
			loader = name
		}
		if d, ok := t.(Deferred); ok && d.Deferred() {
			deferredAll = append(deferredAll, name)
		}
	}
	if loader == "" || len(deferredAll) < DeferralThreshold {
		return "", nil
	}
	sort.Strings(deferredAll)
	return loader, deferredAll
}

// ToolLookup is the abstraction the agent depends on for resolving tools by
// name and producing stable, cache-friendly tool schemas. Depending on this
// interface (rather than a concrete registry) follows Dependency Inversion:// the agent no longer owns a parallel registry type, and any implementor
// (the canonical ToolRegistry below, or a mutable catalog in a higher layer)
// can supply the agent's working set.
type ToolLookup interface {
	// Get retrieves a tool by name.
	Get(name string) (Tool, bool)
	// Schemas returns the WIRE tool surface: the schemas shipped in the
	// provider request. When deferred loading is active that is the eager
	// block + the tool_search loader, and it never changes for the life of
	// the registry — loading a deferred tool must not append to it (the tool
	// array precedes the conversation in the rendered prompt, so any append
	// invalidates the whole prefix cache and rotates prompt_cache_key).
	// Alphabetical order keeps repeated requests byte-identical.
	Schemas() []ToolSchema
	// CallableSchemas returns the schemas of every tool the agent may execute
	// right now: the wire surface (Schemas) plus the deferred tools loaded
	// this session, in load order. Execution-side consumers (tool-loop
	// gating, healed-call name resolution) use this view; only Schemas is
	// allowed near the request payload.
	CallableSchemas() []ToolSchema
	// LoopHints returns LoopAnnotated metadata for tools that supply it.
	LoopHints() map[string]ToolLoopHints
	// LoadDeferred marks deferred tools as callable by name, in load order.
	// It deliberately does NOT alter the wire tool surface (see Schemas): the
	// model learns the schema from the tool_search result that is appended to
	// the conversation, so the prompt prefix stays byte-identical. Unknown,
	// non-deferred, and already loaded names are skipped. Returns the names
	// actually loaded.
	LoadDeferred(names []string) []string
	// DeferredStatus reports whether name names a deferred tool that has not
	// yet been loaded, and the loader tool name for the redirect hint.
	// unloaded is false for eager tools, unknown names, and loaded tools.
	DeferredStatus(name string) (loaderName string, unloaded bool)
	// LoadedDeferred returns the names of the deferred tools loaded this
	// session, in load order (the append-only loaded-tail). It lets a caller
	// that rebuilds the tool set (Agent.SetTools) re-apply the tail to the
	// fresh registry instead of silently reverting loaded tools to deferred.
	// Empty when deferral is inactive or nothing has been loaded.
	LoadedDeferred() []string
}

// ToolRegistry manages the collection of tools available to an Agent.
// It provides lookup by name and schema aggregation for LLM requests.
// A ToolRegistry is immutable after construction (SetTools builds a fresh one)
// except for the deferred-loading loaded set, which is append-only and
// mutex-protected. The loaded set affects execution only: the wire tool
// surface (Schemas) is fixed at construction.
type ToolRegistry struct {
	tools       map[string]Tool
	once        sync.Once
	cached      []ToolSchema
	hintsOnce   sync.Once
	cachedHints map[string]ToolLoopHints

	// Deferred-loading state (P1): configured once at construction.
	deferralActive bool
	loaderName     string          // loader tool name ("" when no loader)
	deferred       []string        // deferred tool names, alpha-sorted
	deferredSet    map[string]bool // deferred name → true

	// Loaded-tool state: append-only, mutated by LoadDeferred. Feeds the
	// execution-side view (CallableSchemas), never the wire surface.
	mu            sync.Mutex
	loadedSet     map[string]bool
	loadedOrder   []string
	loadedSchemas []ToolSchema
}

// NewToolRegistry creates a registry from a slice of tools.
func NewToolRegistry(tools []Tool) *ToolRegistry {
	m := make(map[string]Tool)
	for _, t := range tools {
		m[t.Schema().Name] = t
	}
	r := &ToolRegistry{
		tools:       m,
		deferredSet: make(map[string]bool),
		loadedSet:   make(map[string]bool),
	}
	r.configureDeferral()
	return r
}

// configureDeferral partitions the tool set into eager vs deferred and records
// the loader. Deferral activates only when BOTH conditions hold: (1) a
// DeferredToolLoader is part of the exposed tool set (the "loader runnable in
// the current permission mode" gate — a mode-filtered tool set simply has no
// loader, so nothing is withheld), and (2) the deferred-eligible count meets
// the threshold. Otherwise every schema ships eagerly, which is the
// pre-deferral behavior. The partition rules live in PartitionDeferred so
// prompt builders render listings from the same source of truth.
func (r *ToolRegistry) configureDeferral() {
	all := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		all = append(all, t)
	}
	loaderName, deferred := PartitionDeferred(all)
	if loaderName == "" {
		return
	}
	r.deferralActive = true
	r.loaderName = loaderName
	r.deferred = deferred
	for _, name := range deferred {
		r.deferredSet[name] = true
	}
}

// Get retrieves a tool by name. Returns false if the tool is not registered.
// Deferred-but-unloaded tools remain reachable here so the MCP publisher and
// access-resolution paths keep working; execution gating happens in the agent
// loop via DeferredStatus.
func (r *ToolRegistry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// Schemas returns the wire tool surface: the ToolSchema for every tool the
// request declares, in a stable, alphabetical order. This ensures repeated
// requests produce identical payloads, which is required for prompt-cache hits.
//
// When deferred loading is active the surface is:
//
//  1. eager block: every non-deferred tool (core tools), alpha-sorted;
//  2. the tool_search loader (always present, compact catalog).
//
// Deferred tools loaded this session are NOT appended here, not even to a
// tail. The rendered prompt is [system][tools…][messages…]: the tool array
// sits before every message, so appending a schema invalidates the prefix for
// the entire conversation — the model re-reads (and re-bills) all of it. The
// loaded tool's schema reaches the model through the tool_search result, which
// is an append to the message history and therefore cache-safe. Use
// CallableSchemas for execution-side authorization.
//
// The result is computed once and cached forever. Callers must treat the
// returned slice as read-only.
func (r *ToolRegistry) Schemas() []ToolSchema {
	r.once.Do(func() { r.buildSchemas() })
	return r.cached
}

// ExecutableSchemas returns the schemas of EVERY registered tool, alpha-sorted,
// regardless of the wire surface or the loaded set. It is not an execution
// authorization on its own: the agent asks for it only when fix-tool-calls
// (auto-heal) is enabled, where the `tool` proxy can run any registered tool by
// name — so a model that names one in text is asking for the same thing the
// proxy would do. Never used for the request payload; that stays Schemas().
func (r *ToolRegistry) ExecutableSchemas() []ToolSchema {
	keys := make([]string, 0, len(r.tools))
	for k := range r.tools {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ToolSchema, len(keys))
	for i, k := range keys {
		out[i] = r.tools[k].Schema()
	}
	return out
}

// CallableSchemas returns the schemas of every tool the agent may execute: the
// wire surface plus the deferred tools loaded this session, in load order. It
// is the execution-side view (tool-loop gating, healed-call resolution) and is
// never used for the request payload.
func (r *ToolRegistry) CallableSchemas() []ToolSchema {
	r.once.Do(func() { r.buildSchemas() })
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.loadedSchemas) == 0 {
		return r.cached
	}
	out := make([]ToolSchema, 0, len(r.cached)+len(r.loadedSchemas))
	out = append(out, r.cached...)
	out = append(out, r.loadedSchemas...)
	return out
}

// buildSchemas computes the cached prefix: either the full alpha-sorted set
// (deferral inactive) or the eager block + loader (deferral active).
func (r *ToolRegistry) buildSchemas() {
	if !r.deferralActive {
		keys := make([]string, 0, len(r.tools))
		for k := range r.tools {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		r.cached = make([]ToolSchema, len(keys))
		for i, k := range keys {
			r.cached[i] = r.tools[k].Schema()
		}
		return
	}
	eager := make([]string, 0, len(r.tools))
	for k := range r.tools {
		if k == r.loaderName || r.deferredSet[k] {
			continue
		}
		eager = append(eager, k)
	}
	sort.Strings(eager)
	r.cached = make([]ToolSchema, 0, len(eager)+1)
	for _, k := range eager {
		r.cached = append(r.cached, r.tools[k].Schema())
	}
	// The loader always follows the eager block: a fixed position keeps the
	// eager region byte-stable regardless of which tools load.
	r.cached = append(r.cached, r.tools[r.loaderName].Schema())
}

// AllSchemas returns the schemas of EVERY registered tool, deferred or not,
// in stable alphabetical order. This is the full tool surface for consumers
// that must not see the deferred partition (e.g. the MCP tool publisher,
// which exposes goa's complete tool set over MCP regardless of what the LLM
// request ships).
func (r *ToolRegistry) AllSchemas() []ToolSchema {
	keys := make([]string, 0, len(r.tools))
	for k := range r.tools {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ToolSchema, len(keys))
	for i, k := range keys {
		out[i] = r.tools[k].Schema()
	}
	return out
}

// LoadDeferred marks deferred tools callable by name, in the given order. The
// wire tool surface is untouched (see Schemas); the schemas recorded here only
// feed CallableSchemas. Names that are unknown, not deferred, or already loaded
// are skipped. Returns the names actually loaded.
func (r *ToolRegistry) LoadDeferred(names []string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.deferralActive {
		return nil
	}
	loaded := make([]string, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if !r.deferredSet[n] || r.loadedSet[n] {
			continue
		}
		t, ok := r.tools[n]
		if !ok {
			continue
		}
		r.loadedSet[n] = true
		r.loadedOrder = append(r.loadedOrder, n)
		r.loadedSchemas = append(r.loadedSchemas, t.Schema())
		loaded = append(loaded, n)
	}
	return loaded
}

// LoadedDeferred returns the names of the deferred tools loaded this session,
// in load order (the append-only loaded-tail). The returned slice is a copy:
// callers may retain or mutate it freely.
func (r *ToolRegistry) LoadedDeferred() []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.loadedOrder) == 0 {
		return nil
	}
	out := make([]string, len(r.loadedOrder))
	copy(out, r.loadedOrder)
	return out
}

// DeferredStatus reports whether name names a deferred tool that has not yet
// been loaded, and the loader tool name for the redirect hint. unloaded is
// false for eager tools, unknown names, and already-loaded tools.
func (r *ToolRegistry) DeferredStatus(name string) (loaderName string, unloaded bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.deferralActive || !r.deferredSet[name] || r.loadedSet[name] {
		return "", false
	}
	return r.loaderName, true
}

// LoopHints returns the LoopAnnotated metadata for every tool that supplies it.
// The result is computed once and cached (a ToolRegistry is immutable after
// construction). Used by the tool-loop controller so it can stay name-agnostic.
func (r *ToolRegistry) LoopHints() map[string]ToolLoopHints {
	r.hintsOnce.Do(func() {
		r.cachedHints = make(map[string]ToolLoopHints, len(r.tools))
		for name, t := range r.tools {
			if la, ok := t.(LoopAnnotated); ok {
				r.cachedHints[name] = la.LoopHints()
			}
		}
	})
	return r.cachedHints
}

// Compile-time assurance that ToolRegistry satisfies the ToolLookup
// abstraction the agent depends on.
var _ ToolLookup = (*ToolRegistry)(nil)
