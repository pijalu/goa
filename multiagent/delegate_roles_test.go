// SPDX-License-Identifier: GPL-3.0-or-later

package multiagent

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	gorole "github.com/pijalu/goa/internal/role"
)

func schemaPropEnum(s agentic.ToolSchema, prop string) ([]string, bool) {
	props, ok := s.Schema["properties"].(map[string]any)
	if !ok {
		return nil, false
	}
	p, ok := props[prop].(map[string]any)
	if !ok {
		return nil, false
	}
	enum, ok := p["enum"].([]string)
	return enum, ok
}

func delegateSchemaEnum(t *testing.T, s agentic.ToolSchema, prop string) []string {
	t.Helper()
	enum, ok := schemaPropEnum(s, prop)
	if !ok {
		t.Fatalf("schema property %q enum missing or wrong type", prop)
	}
	return enum
}

func delegateSchemaRequired(s agentic.ToolSchema) []string {
	req, _ := s.Schema["required"].([]string)
	return req
}

func containsRoleNameIn(roleName string, names []string) bool {
	for _, n := range names {
		if n == roleName {
			return true
		}
	}
	return false
}

func newOfflineDelegateTool(t *testing.T, roleNames func() []string) (*DelegateTool, *AgentPool) {
	t.Helper()
	pool := NewAgentPool(testModel("default"), provider.StreamOptions{}, nil)
	orch := NewForegroundOrchestrator(pool)
	pool.SetOrchestrator(orch)
	tool := &DelegateTool{
		Orchestrator: orch,
		Pool:         pool,
		Enabled:      true,
		RoleNamesFunc: roleNames,
	}
	return tool, pool
}

func checkDelegateSchemaDynamicRoles(t *testing.T, tool *DelegateTool, wantAllowed []string) {
	t.Helper()
	if got := tool.AllowedAgentNames(); !reflect.DeepEqual(got, wantAllowed) {
		t.Errorf("AllowedAgentNames() = %v, want %v", got, wantAllowed)
	}

	s := tool.Schema()
	if got := delegateSchemaEnum(t, s, "agent"); !reflect.DeepEqual(got, wantAllowed) {
		t.Errorf("Schema agent enum = %v, want %v", got, wantAllowed)
	}
	if got := delegateSchemaEnum(t, s, "role"); !reflect.DeepEqual(got, wantAllowed) {
		t.Errorf("Schema role alias enum = %v, want %v", got, wantAllowed)
	}
	if containsRoleNameIn("agent", delegateSchemaRequired(s)) {
		t.Errorf("schema static required must not require agent (role alias allowed): %v", delegateSchemaRequired(s))
	}
	if vErr := agentic.Validate(s.Schema, `{"role":"worker-a","task":"do work"}`); vErr != nil {
		t.Errorf("agentic.Validate rejected role-alias payload: %v", vErr)
	}
	props := s.Schema["properties"].(map[string]any)
	agentProp := props["agent"].(map[string]any)
	desc, _ := agentProp["description"].(string)
	if !strings.Contains(desc, "tools.delegate_to") {
		t.Errorf("agent description should reference tools.delegate_to bindings: %q", desc)
	}
}

func checkDelegateExecuteTeamAndAlias(t *testing.T, tool *DelegateTool, pool *AgentPool) {
	t.Helper()
	// Execute with team member agent target creates/runs pool role and returns ack.
	out, err := tool.Execute(`{"agent":"worker-a","task":"implement part A"}`)
	if err != nil {
		t.Fatalf("Execute(agent=worker-a) failed: %v", err)
	}
	if !strings.Contains(out, `"agent":"worker-a"`) || !strings.Contains(out, `"id":"dlg-worker-a-`) {
		t.Errorf("ack for worker-a = %q, want agent worker-a and dlg-worker-a- id", out)
	}
	if pool.Get("worker-a") == nil {
		t.Fatal("pool.Get(worker-a) is nil after Execute — GetOrCreate not called for target role")
	}

	// Optional role alias behaves identically to agent.
	outRole, err := tool.Execute(`{"role":"reviewer-helper","task":"review part A"}`)
	if err != nil {
		t.Fatalf("Execute(role=reviewer-helper) failed: %v", err)
	}
	if !strings.Contains(outRole, `"agent":"reviewer-helper"`) || pool.Get("reviewer-helper") == nil {
		t.Errorf("role alias Execute out = %q, pool role created = %v", outRole, pool.Get("reviewer-helper") != nil)
	}

	// Both set and matching succeed; both set and conflicting fail before GetOrCreate.
	if _, err := tool.Execute(`{"agent":"planner","role":"planner","task":"plan"}`); err != nil {
		t.Errorf("matching agent+role rejected: %v", err)
	}
	if _, err := tool.Execute(`{"agent":"coder","role":"planner","task":"conflict"}`); err == nil {
		t.Error("conflicting agent+role must return an error")
	}
	if pool.Get("coder") != nil {
		t.Error("conflicting agent+role call must not create pool agent")
	}
}

func checkDelegateUnknownAndFallbackTargets(t *testing.T, tool *DelegateTool, pool *AgentPool) {
	t.Helper()
	// Unknown role typos fail with a descriptive error listing valid targets and do NOT pollute pool.
	_, err := tool.Execute(`{"agent":"worker-typo","task":"x"}`)
	if err == nil {
		t.Fatal("unknown agent role must return error")
	}
	if !strings.Contains(err.Error(), "worker-typo") || !strings.Contains(err.Error(), "reviewer-helper") || !strings.Contains(err.Error(), "worker-a") {
		t.Errorf("unknown role error should name bad role and valid targets: %v", err)
	}
	if pool.Get("worker-typo") != nil {
		t.Error("unknown agent typo created a pool role — must validate before GetOrCreate")
	}

	// Built-ins still accepted with nil RoleNamesFunc; pre-existing pool roles also accepted.
	plainTool, plainPool := newOfflineDelegateTool(t, nil)
	if got := plainTool.AllowedAgentNames(); !reflect.DeepEqual(got, []string{"coder", "companion", "planner"}) {
		t.Errorf("nil RoleNamesFunc AllowedAgentNames = %v", got)
	}
	if _, err := plainPool.GetOrCreate("preexisting-pool-role"); err != nil {
		t.Fatalf("seed pool role: %v", err)
	}
	if _, err := plainTool.Execute(fmt.Sprintf(`{"agent":%q,"task":"work"}`, gorole.Coder)); err != nil {
		t.Errorf("built-in coder target rejected: %v", err)
	}
	if _, err := plainTool.Execute(`{"agent":"preexisting-pool-role","task":"work"}`); err != nil {
		t.Errorf("existing pool role target rejected: %v", err)
	}
}

func TestDelegateToolSchemaAndExecuteAcceptTeamMemberRoleTargets(t *testing.T) {
	roleProvider := func() []string {
		return []string{"worker-a", "coder", "reviewer-helper", "worker-a", ""}
	}
	tool, pool := newOfflineDelegateTool(t, roleProvider)
	wantAllowed := []string{"coder", "companion", "planner", "reviewer-helper", "worker-a"}
	checkDelegateSchemaDynamicRoles(t, tool, wantAllowed)
	checkDelegateExecuteTeamAndAlias(t, tool, pool)
	checkDelegateUnknownAndFallbackTargets(t, tool, pool)
}

func checkDelegateSchemaFreshValues(t *testing.T, tool *DelegateTool, setCurrent func([]string)) {
	t.Helper()
	s1 := tool.Schema()
	enum1 := delegateSchemaEnum(t, s1, "agent")
	if !containsRoleNameIn("alpha-worker", enum1) || containsRoleNameIn("beta-worker", enum1) {
		t.Fatalf("initial schema enum = %v", enum1)
	}

	// Changing roles returned by RoleNamesFunc between calls must be reflected immediately.
	setCurrent([]string{"beta-worker", "gamma-worker"})
	s2 := tool.Schema()
	enum2 := delegateSchemaEnum(t, s2, "agent")
	if !containsRoleNameIn("beta-worker", enum2) || !containsRoleNameIn("gamma-worker", enum2) || containsRoleNameIn("alpha-worker", enum2) {
		t.Errorf("updated schema enum = %v, want beta-worker and gamma-worker without alpha-worker", enum2)
	}
	// Prior schema's enum and map must not be mutated by a later Schema() call.
	if !containsRoleNameIn("alpha-worker", delegateSchemaEnum(t, s1, "agent")) {
		t.Error("s1 schema enum was mutated by subsequent Schema() call — shared slice aliasing")
	}
	// Mutating a returned schema's enum must not affect future Schema() calls.
	enum2[0] = "mutated-role"
	if containsRoleNameIn("mutated-role", delegateSchemaEnum(t, tool.Schema(), "agent")) {
		t.Error("mutating Schema() enum leaked into subsequent Schema() calls")
	}
}

func runConcurrentDelegateSchemaChecks(t *testing.T, tool *DelegateTool, want []string) {
	t.Helper()
	const workers = 16
	results := make(chan []string, workers*20)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				enum, ok := schemaPropEnum(tool.Schema(), "agent")
				if !ok {
					results <- nil
					continue
				}
				results <- enum
			}
		}()
	}
	wg.Wait()
	close(results)
	for got := range results {
		if !reflect.DeepEqual(got, want) {
			t.Errorf("concurrent Schema() enum = %v, want %v", got, want)
		}
	}
}

func TestDelegateToolSchemaReflectsRoleProviderUpdates(t *testing.T) {
	current := []string{"alpha-worker"}
	tool, _ := newOfflineDelegateTool(t, func() []string { return current })
	checkDelegateSchemaFreshValues(t, tool, func(v []string) { current = v })
	runConcurrentDelegateSchemaChecks(t, tool, []string{"beta-worker", "coder", "companion", "gamma-worker", "planner"})

	tool.SetRoleNamesFunc(nil)
	if got := tool.AllowedAgentNames(); !reflect.DeepEqual(got, []string{"coder", "companion", "planner"}) {
		t.Errorf("SetRoleNamesFunc(nil) AllowedAgentNames = %v", got)
	}
}
