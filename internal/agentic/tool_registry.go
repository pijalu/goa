// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"sort"
	"sync"
)

// WithholdThreshold is the minimum number of withheld-eligible tools required
// for withholding to activate. Below it, the indirection cost (the model has
// to route the call through the `tool` proxy instead of calling the tool) is
// not worth the bytes saved. 2 (was 8 until B52, 2026-08-26): the B46 minimal
// default tool set leaves only a couple of withheld-eligible tools, so a
// higher threshold kept withholding permanently dormant and shipped those
// schemas eagerly on every request.
const WithholdThreshold = 2

// PartitionWithheld splits a tool set into the names the wire surface declares
// and the names it withholds. A tool is withheld when it implements Deferred
// and reports true — and only when at least WithholdThreshold tools do, so a
// tool set with a single opt-in tool ships it eagerly and the model never pays
// a proxy hop for one schema.
//
// It is pure, so prompt builders and the startup-context report render from
// exactly the same partition the agent registry applies.
func PartitionWithheld(tools []Tool) (declared, withheld []string) {
	var eligible []string
	for _, t := range tools {
		name := t.Schema().Name
		if d, ok := t.(Deferred); ok && d.Deferred() {
			eligible = append(eligible, name)
			continue
		}
		declared = append(declared, name)
	}
	if len(eligible) < WithholdThreshold {
		// Below the threshold nothing is withheld: every tool is declared, and
		// the order must still be deterministic (the wire surface is cached for
		// prompt-cache stability, so map iteration order would bust the prefix).
		all := append(declared, eligible...)
		sort.Strings(all)
		return all, nil
	}
	sort.Strings(declared)
	sort.Strings(eligible)
	return declared, eligible
}

// ToolLookup is the abstraction the agent depends on for resolving tools by
// name and producing stable, cache-friendly tool schemas. Depending on this
// interface (rather than a concrete registry) follows Dependency Inversion:
// the agent no longer owns a parallel registry type, and any implementor
// (the canonical ToolRegistry below, or a mutable catalog in a higher layer)
// can supply the agent's working set.
type ToolLookup interface {
	// Get retrieves a tool by name. Every registered tool is executable,
	// whether or not its schema is declared on the wire.
	Get(name string) (Tool, bool)
	// Schemas returns the WIRE tool surface: the schemas shipped in the
	// provider request. It is the declared block — every tool that is not
	// marked Deferred (see PartitionWithheld) — and it never changes for the
	// life of the registry. The tool array precedes the conversation in the
	// rendered prompt, so any change invalidates the whole prefix cache and
	// rotates prompt_cache_key. Tools whose schema is withheld stay reachable
	// through the `tool` proxy (operation="exec"), which is why registering a
	// tool at runtime — MCP server, plugin, /tools toggle — never has to touch
	// this surface. Alphabetical order keeps repeated requests byte-identical.
	Schemas() []ToolSchema
	// ExecutableSchemas returns the schemas of EVERY registered tool,
	// alpha-sorted, declared or withheld. It is the execution-side view of the
	// tool set (loop-controller gating, healed-call resolution) and must never
	// be used for the request payload.
	ExecutableSchemas() []ToolSchema
	// LoopHints returns LoopAnnotated metadata for tools that supply it.
	LoopHints() map[string]ToolLoopHints
}

// ToolRegistry manages the collection of tools available to an Agent.
// It provides lookup by name and schema aggregation for LLM requests.
// A ToolRegistry is immutable after construction (SetTools builds a fresh one),
// so the declared/withheld partition is computed once and the wire surface is
// byte-stable for the registry's lifetime.
type ToolRegistry struct {
	tools       map[string]Tool
	declared    []ToolSchema
	hintsOnce   sync.Once
	cachedHints map[string]ToolLoopHints
}

// NewToolRegistry creates a registry from a slice of tools.
func NewToolRegistry(tools []Tool) *ToolRegistry {
	m := make(map[string]Tool)
	for _, t := range tools {
		m[t.Schema().Name] = t
	}
	r := &ToolRegistry{tools: m}
	r.buildSchemas()
	return r
}

// Get retrieves a tool by name. Returns false if the tool is not registered.
// Withheld-but-registered tools remain reachable here: the `tool` proxy
// resolves them by name, and every direct call path resolves through this
// method too.
func (r *ToolRegistry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// Schemas returns the wire tool surface: the ToolSchema for every declared
// tool, in alphabetical order. This ensures repeated requests produce
// identical payloads, which is required for prompt-cache hits.
//
// Tools marked Deferred (MCP groups, plugins, heavy optional tools) are NOT
// here: their schemas are withheld so the fixed per-request payload stays
// small. They are still registered and executable — the model reaches them
// through `tool{operation:"exec", name:…, args:…}`, whose own schema is
// constant, so nothing about the request's tool array changes when one is
// used. Use ExecutableSchemas for the execution-side view.
//
// The result is computed once and cached forever. Callers must treat the
// returned slice as read-only.
func (r *ToolRegistry) Schemas() []ToolSchema {
	return r.declared
}

// ExecutableSchemas returns the schemas of EVERY registered tool, alpha-sorted,
// regardless of the wire surface. It is not an execution authorization on its
// own: every registered tool is equally reachable through the `tool` proxy, so
// execution-side consumers (loop-controller gating, healed-call resolution) see
// the full set. Never used for the request payload; that stays Schemas().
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

// buildSchemas computes the cached wire surface: the declared block in
// alphabetical order.
func (r *ToolRegistry) buildSchemas() {
	all := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		all = append(all, t)
	}
	declared, _ := PartitionWithheld(all)
	r.declared = make([]ToolSchema, 0, len(declared))
	for _, name := range declared {
		r.declared = append(r.declared, r.tools[name].Schema())
	}
}

// AllSchemas returns the schemas of EVERY registered tool, declared or
// withheld, in stable alphabetical order. This is the full tool surface for
// consumers that must not see the partition (e.g. the MCP tool publisher,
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
