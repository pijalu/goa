// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tools"
)

// A tool a plugin registers at runtime must be reachable without ever entering
// the wire tool array: the `tool` proxy discovers it (search) and runs it
// (exec), so registering it cannot bust the prompt cache (bugs.md B57).
func TestPluginRegisteredTool_ReachableThroughToolProxy(t *testing.T) {
	s := newPluginTestSubsystems(t)
	rt := newPluginRuntime(s)
	register := pluginRegisterTool(s)
	_ = rt // runtime owns command/completion wiring; tools register on s directly
	if err := register("py_quota_tool", "Python quota fetcher", func(map[string]any) (interface{}, error) {
		return "ok", nil
	}); err != nil {
		t.Fatalf("register: %v", err)
	}

	// 1. The wrapper must be Deferred so its schema stays off the wire surface.
	tool, ok := s.toolRegistry.Get("py_quota_tool")
	if !ok {
		t.Fatal("plugin tool not in app tool registry")
	}
	d, ok := tool.(agentic.Deferred)
	if !ok || !d.Deferred() {
		t.Fatal("plugin tool is not Deferred: its schema would ship in the wire tool array")
	}

	// 2. The proxy must discover it: keyword query and select:.
	proxy := tools.NewToolMetaTool(s.toolRegistry, 0)
	s.toolRegistry.Register(proxy)
	res, err := proxy.ExecuteWithResult(`{"operation":"search","query":"quota"}`)
	if err != nil {
		t.Fatalf("keyword search: %v", err)
	}
	if !strings.Contains(res.Output, "py_quota_tool") {
		t.Fatalf("keyword search missed plugin tool:\n%s", res.Output)
	}
	sel, err := proxy.ExecuteWithResult(`{"operation":"search","query":"select:py_quota_tool"}`)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if !strings.Contains(sel.Output, `"py_quota_tool"`) {
		t.Fatalf("select: did not return the schema:\n%s", sel.Output)
	}
	// Discovery carries no state: nothing is "loaded", so no Meta is set.
	if sel.Meta != nil {
		t.Fatalf("search set Meta = %v, want none", sel.Meta)
	}
}

// Runtime registration must not change the wire surface once withholding is
// active: the plugin tool's schema goes to the withheld set and the model
// reaches it through the proxy, so the request's tool array stays put.
func TestPluginRegistrationLeavesWireSurfaceStable(t *testing.T) {
	s := newPluginTestSubsystems(t)
	register := pluginRegisterTool(s)
	proxy := tools.NewToolMetaTool(s.toolRegistry, 0)
	s.toolRegistry.Register(proxy)

	// Withholding activates at agentic.WithholdThreshold deferred tools; register
	// that many so the second phase measures the active partition.
	for _, name := range []string{"py_plugin_a", "py_plugin_b"} {
		if err := register(name, "Plugin tool", func(map[string]any) (interface{}, error) {
			return "ok", nil
		}); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}
	before := declaredNames(s)
	if err := register("py_plugin_c", "Plugin tool", func(map[string]any) (interface{}, error) {
		return "ok", nil
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	after := declaredNames(s)
	if strings.Join(before, ",") != strings.Join(after, ",") {
		t.Fatalf("wire surface changed on plugin registration:\nbefore: %v\nafter:  %v", before, after)
	}
	for _, name := range []string{"py_plugin_a", "py_plugin_b", "py_plugin_c"} {
		if _, ok := s.toolRegistry.Get(name); !ok {
			t.Errorf("%s not registered: withheld, not dropped", name)
		}
		if strings.Contains(strings.Join(after, ","), name) {
			t.Errorf("%s leaked into the wire surface: %v", name, after)
		}
	}
}

// declaredNames projects the app tool registry to the names a provider request
// would declare: the wire surface of the same partition the agent applies.
func declaredNames(s *subsystems) []string {
	schemas := agentic.NewToolRegistry(s.toolRegistry.All()).Schemas()
	names := make([]string, 0, len(schemas))
	for _, sc := range schemas {
		names = append(names, sc.Name)
	}
	return names
}
