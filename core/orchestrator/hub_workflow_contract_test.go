// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

// TestHubKickoffAndContinuationPrompts_WorkflowAndRoster pins that hub_orchestrator
// is the SYSTEM prompt (never duplicated as user kickoff), kickoff renders
// hub_objective with roster summaries, and continuation carries the
// "Specialist outputs:" marker plus STATUS/rework guidance.
func TestHubKickoffAndContinuationPrompts_WorkflowAndRoster(t *testing.T) {
	rt := newHubRuntime(t, nopFactory())
	rt.cfg.Roles["coder"] = config.OrchestratorRole{Model: "m", Prompt: "Writes Go code changes"}
	rt.objective = "OBJ-WORKFLOW"

	kickoff := rt.renderRolePrompt("orchestrator", "OBJ-WORKFLOW")
	for _, want := range []string{"Current objective: OBJ-WORKFLOW", "- coder: Writes Go code changes"} {
		if !strings.Contains(kickoff, want) {
			t.Errorf("kickoff missing %q:\n%s", want, kickoff)
		}
	}
	if strings.Contains(kickoff, "Workflow stages and ownership") {
		t.Errorf("kickoff user message must not duplicate system prompt workflow body")
	}
	if strings.Contains(kickoff, "Specialist outputs:") {
		t.Errorf("kickoff must not contain continuation marker")
	}

	rt.setLastMessage("coder", "STATUS: ISSUES\nSummary: build fails in pkg/foo.go")
	cont := rt.buildSpecialistResultsPrompt()
	for _, want := range []string{"Specialist outputs:", "OBJ-WORKFLOW", "STATUS: ISSUES", "STATUS: PASS", "rework", "3 rounds"} {
		if !strings.Contains(cont, want) {
			t.Errorf("continuation prompt missing %q:\n%s", want, cont)
		}
	}
}

// TestHubWorkflow_DelegateReviewReworkSynthesize drives a full hub cycle:
// coordinator delegates implementation -> receives STATUS: PASS -> delegates
// review -> receives STATUS: ISSUES -> reworks executor -> receives PASS ->
// returns final answer. Asserts message ordering and cross-role isolation.
func TestHubWorkflow_DelegateReviewReworkSynthesize(t *testing.T) {
	var mu sync.Mutex
	var orchPrompts []string
	var execInputs, revInputs []string
	var orchFinished []string

	var rt *Runtime
	factory := func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		switch role {
		case "orchestrator":
			h.Run = func(ctx context.Context, prompt string) error {
				mu.Lock()
				orchPrompts = append(orchPrompts, prompt)
				turn := len(orchPrompts)
				mu.Unlock()
				switch turn {
				case 1:
					_, err := rt.DelegateAsync(ctx, "executor", "IMPL BRIEF: edit internal/foo.go", AcquireOptions{})
					return err
				case 2:
					_, err := rt.DelegateAsync(ctx, "reviewer", "REVIEW BRIEF: check internal/foo.go diff", AcquireOptions{})
					return err
				case 3:
					_, err := rt.ReworkAsync(ctx, "executor", "FIX ISSUE-77 in internal/foo.go:42", AcquireOptions{})
					return err
				default:
					h.AppendMessage("FINAL SUMMARY: all done, tests verified")
					return nil
				}
			}
		case "executor":
			h.Run = func(_ context.Context, input string) error {
				mu.Lock()
				execInputs = append(execInputs, input)
				n := len(execInputs)
				mu.Unlock()
				if n == 1 {
					h.AppendMessage("STATUS: PASS\nSummary: edited internal/foo.go\nVerification: build ran ok")
				} else {
					h.AppendMessage("STATUS: PASS\nSummary: fixed ISSUE-77\nVerification: suite green")
				}
				return nil
			}
		case "reviewer":
			h.Run = func(_ context.Context, input string) error {
				mu.Lock()
				revInputs = append(revInputs, input)
				mu.Unlock()
				h.AppendMessage("STATUS: ISSUES\nIssues: ISSUE-77 nil dereference at internal/foo.go:42")
				return nil
			}
		}
		return h, nil
	}

	oCfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m"},
			"executor":     {Model: "m", Prompt: "Implements changes"},
			"reviewer":     {Model: "m", Prompt: "Reviews changes"},
		},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 4},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	var err error
	rt, err = NewRuntime(oCfg, NewBoundedAgentPool(oCfg, factory), nil, "")
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	runDone := make(chan error, 1)
	go func() { runDone <- rt.Run(context.Background(), "OBJ-FULL Implement and review feature") }()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case ev, ok := <-rt.Events():
			if !ok {
				goto drained
			}
			if ev.Type == EventAgentFinished && ev.Role == "orchestrator" {
				mu.Lock()
				orchFinished = append(orchFinished, textOf(ev))
				mu.Unlock()
			}
		case <-timeout:
			t.Fatal("hub workflow run timed out")
		}
	}

drained:
	select {
	case runErr := <-runDone:
		if runErr != nil {
			t.Fatalf("Run returned error: %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit after events closed")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(orchPrompts) != 4 {
		t.Fatalf("orchestrator turns = %d, want 4; prompts=%v", len(orchPrompts), orchPrompts)
	}
	for i, want := range []string{
		"OBJ-FULL Implement and review feature",
		"STATUS: PASS",
		"ISSUE-77",
		"fixed ISSUE-77",
	} {
		if !strings.Contains(orchPrompts[i], want) {
			t.Errorf("orchestrator turn %d missing %q:\n%s", i+1, want, orchPrompts[i])
		}
	}
	for i := 1; i < 4; i++ {
		if !strings.Contains(orchPrompts[i], "Specialist outputs:") {
			t.Errorf("continuation turn %d missing 'Specialist outputs:'", i+1)
		}
	}
	if len(execInputs) != 2 || !strings.Contains(execInputs[0], "IMPL BRIEF: edit internal/foo.go") ||
		!strings.Contains(execInputs[1], "FIX ISSUE-77") {
		t.Errorf("executor inputs = %q", execInputs)
	}
	if len(revInputs) != 1 || !strings.Contains(revInputs[0], "REVIEW BRIEF") {
		t.Fatalf("reviewer inputs = %q", revInputs)
	}
	// Context isolation: reviewer never received executor's report text in its
	// delegated task prompt — only what coordinator explicitly passed.
	if strings.Contains(revInputs[0], "Verification: build ran ok") {
		t.Errorf("reviewer prompt leaked executor internal report text: %q", revInputs[0])
	}
	if len(orchFinished) != 4 || !strings.Contains(orchFinished[3], "FINAL SUMMARY") {
		t.Errorf("expected 4 orchestrator finished events ending with final summary, got %q", orchFinished)
	}
	if !strings.Contains(rt.MessageFor("orchestrator"), "FINAL SUMMARY") {
		t.Errorf("MessageFor(orchestrator) = %q, want final summary", rt.MessageFor("orchestrator"))
	}
}
