// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"text/template"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/multiagent"
)

type recordedStageCall struct {
	modelID string
	prompt  string
}

type teamWorkflowPromptCaptureProvider struct {
	api provider.Api
	mu  sync.Mutex
	n   int
	log []recordedStageCall
}

func (p *teamWorkflowPromptCaptureProvider) API() provider.Api { return p.api }

func lastUserPromptText(sc provider.Context) string {
	for i := len(sc.Messages) - 1; i >= 0; i-- {
		if sc.Messages[i].Role != provider.RoleUser {
			continue
		}
		var parts []string
		for _, cb := range sc.Messages[i].Content {
			if cb.Type == provider.ContentBlockText {
				parts = append(parts, cb.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func (p *teamWorkflowPromptCaptureProvider) Stream(model provider.Model, sc provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.n++
	n := p.n
	p.log = append(p.log, recordedStageCall{modelID: model.ID, prompt: lastUserPromptText(sc)})
	p.mu.Unlock()
	text := fmt.Sprintf("STAGE_REPLY_%d from %s", n, model.ID)
	stream := provider.NewAssistantMessageEventStream(64)
	go func() {
		stream.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		stream.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: text})
		stream.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		stream.End(&provider.AssistantMessage{Content: []provider.ContentBlock{{Type: provider.ContentBlockText, Text: text}}})
	}()
	return stream, nil
}

func (p *teamWorkflowPromptCaptureProvider) StreamSimple(model provider.Model, sc provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, sc, provider.BuildSimpleOptions(model, opts))
}

func (p *teamWorkflowPromptCaptureProvider) calls() []recordedStageCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]recordedStageCall(nil), p.log...)
}

var teamWorkflowPromptAPINonce atomic.Uint64

func newPromptCapturePool(t *testing.T, liveMainModel string) (*multiagent.AgentPool, *teamWorkflowPromptCaptureProvider) {
	t.Helper()
	api := provider.Api(fmt.Sprintf("test-team-wf-prompts-%d", teamWorkflowPromptAPINonce.Add(1)))
	cp := &teamWorkflowPromptCaptureProvider{api: api}
	provider.RegisterApiProvider(cp)
	mkModel := func(id string) provider.Model {
		return provider.Model{
			ID: id, Name: id, Api: api,
			Provider: provider.ProviderCustom, InputTypes: []string{"text"},
			BaseURL: "http://localhost:9999/v1/chat/completions",
		}
	}
	pool := multiagent.NewAgentPool(mkModel(liveMainModel), provider.StreamOptions{}, nil)
	pool.SetDefaultModelProvider(func() provider.Model { return mkModel(liveMainModel) })
	pool.ModelFactory = func(modelName string) (provider.Model, error) {
		return mkModel(modelName), nil
	}
	pool.ProviderModelFactory = func(_ string, modelName string) (provider.Model, error) {
		return mkModel(modelName), nil
	}
	return pool, cp
}

func renderStageTemplateForTest(t *testing.T, prompt, stageInput string) string {
	t.Helper()
	tmpl, err := template.New("stage").Parse(prompt)
	if err != nil {
		t.Fatalf("parse stage prompt template %q: %v", prompt, err)
	}
	var buf strings.Builder
	if err := tmpl.Execute(&buf, map[string]string{"UserInput": stageInput}); err != nil {
		t.Fatalf("execute stage prompt template: %v", err)
	}
	return buf.String()
}

func TestTeamWorkflowDefaultPromptsRenderWithoutTemplateArtifacts(t *testing.T) {
	const task = "Implement rate limiting for the login endpoint"
	def := config.TeamDefinition{
		Members: map[string]config.TeamMember{
			"lead":    {Role: "main", Model: "m-main"},
			"builder": {Role: "worker", Model: "m-builder"},
			"qa":      {Role: "reviewer", Model: "m-qa"},
			"scribe":  {Role: "worker", Model: "m-scribe"},
		},
		Workflow: []config.TeamWorkflowStage{
			{Member: "lead"},
			{Member: "builder"},
			{Member: "qa", LoopBackTo: "builder", MaxIterations: 2},
			{Member: "scribe", Prompt: "EXPLICIT-STAGE-PROMPT {{.UserInput}}"},
		},
	}
	t.Run("pipeline defaults are role and position aware and template-safe", func(t *testing.T) {
		checkPipelineDefaultsRoleAndPositionAware(t, def, task)
	})
	t.Run("explicit non-empty prompts pass through verbatim", checkExplicitStagePromptVerbatim)
	t.Run("RunPipeline end-to-end renders task and prior output with stage pool role mapping", func(t *testing.T) {
		checkEndToEndStagePromptPipeline(t, task)
	})
}

func mustBuildTestTeamPipeline(t *testing.T, name string, def config.TeamDefinition) *multiagent.Pipeline {
	t.Helper()
	p, err := teamWorkflowPipeline(name, def)
	if err != nil {
		t.Fatalf("teamWorkflowPipeline: %v", err)
	}
	return p
}

func checkPipelineDefaultsRoleAndPositionAware(t *testing.T, def config.TeamDefinition, task string) {
	t.Helper()
	p := mustBuildTestTeamPipeline(t, "qa-pair", def)
	if len(p.Stages) != len(def.Workflow) {
		t.Fatalf("stages = %d, want %d", len(p.Stages), len(def.Workflow))
	}
	for i, s := range p.Stages {
		if s.Agent != def.Workflow[i].Member || s.ID != def.Workflow[i].Member {
			t.Errorf("stage %d agent/id = %q/%q, want %q", i, s.Agent, s.ID, def.Workflow[i].Member)
		}
		if strings.TrimSpace(s.Prompt) == "" {
			t.Fatalf("stage %d prompt empty", i)
		}
	}
	if p.Stages[3].Prompt != "EXPLICIT-STAGE-PROMPT {{.UserInput}}" {
		t.Fatalf("explicit prompt not passed verbatim: %q", p.Stages[3].Prompt)
	}
	if p.Stages[2].Loop.LoopBackTo != "builder" || p.Stages[2].Loop.MaxIterations != 2 {
		t.Fatalf("loop config changed: %+v", p.Stages[2].Loop)
	}
	rendered := renderStagesWithSimulatedOutputs(t, p, task)
	assertRenderedStagePrompts(t, rendered, p, task)
	assertWorkerPromptsPositionAware(t, p)
}

func renderStagesWithSimulatedOutputs(t *testing.T, p *multiagent.Pipeline, task string) []string {
	t.Helper()
	// Render via exact RunPipeline template data map.
	acc := ""
	rendered := make([]string, len(p.Stages))
	for i, s := range p.Stages {
		stageInput := task
		if acc != "" {
			stageInput = "Previous stage output:\n" + acc + "\n\n" + task
		}
		rendered[i] = renderStageTemplateForTest(t, s.Prompt, stageInput)
		if acc != "" {
			acc += "\n\n"
		}
		acc += fmt.Sprintf("output-from-%d", i+1)
	}
	return rendered
}

func assertRenderedStagePrompts(t *testing.T, rendered []string, p *multiagent.Pipeline, task string) {
	t.Helper()
	for i, r := range rendered {
		if strings.Contains(r, "<no value>") {
			t.Errorf("stage %d rendered template contains <no value>: %q", i, r)
		}
		if !strings.Contains(r, task) {
			t.Errorf("stage %d rendered prompt missing user task: %q", i, r)
		}
	}
	// First stage receives the raw task cleanly and has real instruction text.
	if !strings.Contains(rendered[0], task) || strings.TrimSpace(rendered[0]) == task {
		t.Errorf("stage 0 default should wrap task with instructions, got %q", rendered[0])
	}
	// Subsequent default stages see prior-stage output (stage 3 has explicit prompt).
	for i := 1; i < 3; i++ {
		if !strings.Contains(rendered[i], "output-from-1") {
			t.Errorf("stage %d rendered prompt missing prior-stage output: %q", i, rendered[i])
		}
	}
	// Reviewer stage instructs review; non-first worker builds on prior work (not identical to reviewer default).
	if !strings.Contains(strings.ToLower(rendered[2]), "review") {
		t.Errorf("reviewer default prompt should instruct review: %q", rendered[2])
	}
	if p.Stages[1].Prompt == p.Stages[2].Prompt {
		t.Errorf("worker default prompt should differ from reviewer default prompt: %q vs %q", p.Stages[1].Prompt, p.Stages[2].Prompt)
	}
}

func assertWorkerPromptsPositionAware(t *testing.T, p *multiagent.Pipeline) {
	t.Helper()
	// First-stage vs subsequent worker default for the SAME role must differ (stage index awareness).
	pFirst, err := teamWorkflowPipeline("first-worker", config.TeamDefinition{
		Members:  map[string]config.TeamMember{"builder": {Role: "worker", Model: "m1"}},
		Workflow: []config.TeamWorkflowStage{{Member: "builder"}},
	})
	if err != nil {
		t.Fatalf("first-worker pipeline: %v", err)
	}
	if pFirst.Stages[0].Prompt == p.Stages[1].Prompt {
		t.Errorf("first-stage and subsequent worker defaults are identical (%q); want position-aware defaults", p.Stages[1].Prompt)
	}
}

func checkExplicitStagePromptVerbatim(t *testing.T) {
	t.Helper()
	defExplicit := config.TeamDefinition{
		Members: map[string]config.TeamMember{"w": {Role: "worker", Model: "m1"}},
		Workflow: []config.TeamWorkflowStage{
			{Member: "w", Prompt: "  Keep {{.UserInput}} exactly: http://x:y  "},
		},
	}
	p := mustBuildTestTeamPipeline(t, "solo", defExplicit)
	if p.Stages[0].Prompt != defExplicit.Workflow[0].Prompt {
		t.Fatalf("explicit prompt altered: %q", p.Stages[0].Prompt)
	}
}

func checkEndToEndStagePromptPipeline(t *testing.T, task string) {
	t.Helper()
	pool, cp := newPromptCapturePool(t, "live-main-model")
	// Mirror TeamManager.applyPoolMembersLocked: main skipped (inherits live
	// session model), non-main registered under member name rm.Name.
	pool.SetConfig("builder", multiagent.AgentConfig{ModelName: "m-builder"})
	pool.SetConfig("qa", multiagent.AgentConfig{ModelName: "m-qa"})

	wfDef := config.TeamDefinition{
		Members: map[string]config.TeamMember{
			"lead":    {Role: "main", Model: "live-main-model"},
			"builder": {Role: "worker", Model: "m-builder"},
			"qa":      {Role: "reviewer", Model: "m-qa"},
		},
		Workflow: []config.TeamWorkflowStage{
			{Member: "lead"},
			{Member: "builder"},
			{Member: "qa"},
		},
	}
	p := mustBuildTestTeamPipeline(t, "qa-pair", wfDef)
	orch := multiagent.NewForegroundOrchestrator(pool)
	if err := orch.RunPipeline(context.Background(), p, task); err != nil {
		t.Fatalf("RunPipeline: %v", err)
	}
	assertEndToEndStageCalls(t, cp.calls(), task)
}

func assertEndToEndStageCalls(t *testing.T, calls []recordedStageCall, task string) {
	t.Helper()
	if len(calls) != 3 {
		t.Fatalf("Stream calls = %d, want 3 (%+v)", len(calls), calls)
	}
	assertEndToEndStageModelsAndPrompts(t, calls, task)
	assertEndToEndPriorOutputContext(t, calls, task)
}

func assertEndToEndStageModelsAndPrompts(t *testing.T, calls []recordedStageCall, task string) {
	t.Helper()
	// Pool role → model mapping: main stage inherits live session model even
	// though member name is "lead" (not literally "main" and unregistered).
	if calls[0].modelID != "live-main-model" {
		t.Errorf("main stage model = %q, want live-main-model", calls[0].modelID)
	}
	if calls[1].modelID != "m-builder" || calls[2].modelID != "m-qa" {
		t.Errorf("worker/reviewer stage models = %q, %q; want m-builder, m-qa", calls[1].modelID, calls[2].modelID)
	}
	for i, c := range calls {
		if strings.Contains(c.prompt, "<no value>") {
			t.Errorf("call %d prompt has <no value>: %q", i, c.prompt)
		}
		if !strings.Contains(c.prompt, task) {
			t.Errorf("call %d prompt missing task: %q", i, c.prompt)
		}
	}
}

func assertEndToEndPriorOutputContext(t *testing.T, calls []recordedStageCall, task string) {
	t.Helper()
	// Prior-stage output appears in downstream prompts.
	if !strings.Contains(calls[1].prompt, "STAGE_REPLY_1") {
		t.Errorf("stage 2 prompt missing stage 1 output: %q", calls[1].prompt)
	}
	if !strings.Contains(calls[2].prompt, "STAGE_REPLY_1") || !strings.Contains(calls[2].prompt, "STAGE_REPLY_2") {
		t.Errorf("stage 3 prompt missing accumulated prior outputs: %q", calls[2].prompt)
	}
	if !strings.Contains(strings.ToLower(calls[2].prompt), "review") {
		t.Errorf("reviewer stage rendered prompt missing review instruction: %q", calls[2].prompt)
	}
	if calls[0].prompt == task || calls[1].prompt == task {
		t.Errorf("default stage prompts should add role instruction beyond bare task")
	}
}
