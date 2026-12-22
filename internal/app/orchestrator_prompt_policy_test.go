// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
)

func TestToolsForRole_Policy(t *testing.T) {
	poolTools := []string{"bash", "edit", "write", "read", "search", "grep", "lsp"}
	cases := []struct {
		name      string
		allowed   []string
		poolTools []string
		isCoord   bool
		want      []string
	}{
		{
			name: "coordinator default read-only intersection", poolTools: poolTools, isCoord: true,
			want: []string{"grep", "lsp", "read", "search"},
		},
		{
			name: "coordinator explicit allowed_tools honored verbatim", allowed: []string{"bash", "edit"},
			poolTools: poolTools, isCoord: true, want: []string{"bash", "edit"},
		},
		{
			name: "coordinator default with zero read-only pool tools yields empty slice", poolTools: []string{"bash", "edit"},
			isCoord: true, want: []string{},
		},
		{
			name: "specialist nil allowed_tools stays unrestricted", allowed: nil, poolTools: poolTools, isCoord: false, want: nil,
		},
		{
			name: "specialist explicit allowed_tools preserved", allowed: []string{"read", "bash"}, poolTools: poolTools, isCoord: false,
			want: []string{"read", "bash"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toolsForRole(tc.allowed, tc.poolTools, tc.isCoord)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("toolsForRole = %v (nil=%v), want %v (nil=%v)", got, got == nil, tc.want, tc.want == nil)
			}
		})
	}
}

func TestCoordinatorHandleTools_DedupesAndBindsOrchestrationTools(t *testing.T) {
	cur := []agentic.Tool{
		&staticTool{name: "read"}, &staticTool{name: "read"},
		&staticTool{name: "delegate"}, &staticTool{name: "bash"},
	}
	out := coordinatorHandleTools(cur, nil, []string{"executor", "reviewer"}, map[string]string{"executor": "implements"})
	names := map[string]int{}
	for _, tool := range out {
		names[tool.Schema().Name]++
	}
	for _, want := range []string{"read", "delegate", "rework", "ask_user", "bash"} {
		if names[want] != 1 {
			t.Errorf("tool %q count = %d, want exactly 1 (all: %+v)", want, names[want], names)
		}
	}
	// Verify delegate schema carries sorted role descriptions and enum.
	for _, tool := range out {
		if tool.Schema().Name == "delegate" {
			desc := tool.Schema().Description
			iExec := strings.Index(desc, "- executor: implements")
			iRev := strings.Index(desc, "- reviewer: ")
			if !strings.Contains(desc, "Available roles:") || iExec < 0 || iRev < 0 || iExec > iRev {
				t.Errorf("delegate description missing sorted Available roles block:\n%s", desc)
			}
		}
	}
}

func TestOrchestratorSystemPrompt_RolePromptFileAndTemplateOverride(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "orchestrate", "roles"), 0o755); err != nil {
		t.Fatal(err)
	}
	orchRoleBody := "You are the staff lead; require benchmarks before approving performance claims."
	if err := os.WriteFile(filepath.Join(dir, "orchestrate", "roles", "orchestrator.md"), []byte(orchRoleBody), 0o644); err != nil {
		t.Fatal(err)
	}
	spec := coordinatorPromptSpec{
		Role:      "orchestrator",
		PromptDir: dir,
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m"},
			"executor":     {Model: "m", Prompt: "Writes production Go code"},
		},
		BaseContext: "<project_context>AGENTS BODY</project_context>",
	}
	p := orchestratorSystemPrompt(spec)
	for _, want := range []string{orchRoleBody, "Workflow stages", "- executor: Writes production Go code", "AGENTS BODY"} {
		if !strings.Contains(p, want) {
			t.Errorf("coordinator prompt missing %q", want)
		}
	}

	// Inline prompt beats file and still lands even when user overrides
	// hub_orchestrator.md without an {{.Instructions}} placeholder.
	customTpl := "CUSTOM COORDINATOR TEMPLATE for {{.Coordinator}}\n"
	if err := os.WriteFile(filepath.Join(dir, "orchestrate", "hub_orchestrator.md"), []byte(customTpl), 0o644); err != nil {
		t.Fatal(err)
	}
	spec.InlinePrompt = "INLINE ORCH PROMPT WINS"
	p2 := orchestratorSystemPrompt(spec)
	if !strings.Contains(p2, "CUSTOM COORDINATOR TEMPLATE") || !strings.Contains(p2, "INLINE ORCH PROMPT WINS") {
		t.Errorf("custom template or inline prompt lost; got:\n%s", p2)
	}
	if strings.Contains(p2, orchRoleBody) {
		t.Errorf("inline prompt must take precedence over role file; got:\n%s", p2)
	}
}

func TestSpecialistSystemPrompt_HandoffContractAndCoderFocus(t *testing.T) {
	coder := specialistSystemPrompt("coder", "", "")
	for _, want := range []string{"STATUS: PASS", "STATUS: ISSUES", "STATUS: BLOCKED", "Handoff report contract", "Role focus"} {
		if !strings.Contains(coder, want) {
			t.Errorf("coder prompt missing %q", want)
		}
	}
	if strings.Contains(coder, "go test") {
		t.Errorf("coder focus must not hardcode 'go test'")
	}
}

func TestBuildOrchestratorBaseContext_ProjectAndToolsAndWorkdir(t *testing.T) {
	subs := &subsystems{
		projectDir:   "/work/project",
		contextFiles: []internal.ContextFile{{Content: "PROJECT RULES FROM AGENTS"}},
	}
	got := buildOrchestratorBaseContext(subs)
	for _, want := range []string{"<project_context>", "PROJECT RULES FROM AGENTS", "</project_context>", "<workspace_scope>", "/work/project"} {
		if !strings.Contains(got, want) {
			t.Errorf("base context missing %q; got:\n%s", want, got)
		}
	}
}

func TestDelegationToolDescriptions_DeterministicWithNilSummaries(t *testing.T) {
	d := (&OrchestratorDelegateTool{Roles: []string{"b-role", "a-role"}}).Schema()
	r := (&OrchestratorReworkTool{Roles: []string{"b-role", "a-role"}}).Schema()
	for _, s := range []agentic.ToolSchema{d, r} {
		ia := strings.Index(s.Description, "- a-role:")
		ib := strings.Index(s.Description, "- b-role:")
		if ia < 0 || ib < 0 || ia > ib {
			t.Errorf("roles not sorted in description: %s", s.Description)
		}
	}
}
