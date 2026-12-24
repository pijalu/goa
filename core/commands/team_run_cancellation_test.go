// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/team"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/multiagent"
)

type taskCapture struct {
	mu    sync.Mutex
	tasks []string
	ch    chan string
}

func newTaskCapture() *taskCapture {
	return &taskCapture{ch: make(chan string, 16)}
}

func (c *taskCapture) record(task string) {
	c.mu.Lock()
	c.tasks = append(c.tasks, task)
	c.mu.Unlock()
	c.ch <- task
}

func (c *taskCapture) next(t *testing.T) string {
	t.Helper()
	select {
	case task := <-c.ch:
		return task
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for pipeline runner task")
		return ""
	}
}

func (c *taskCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.tasks)
}

func newTeamRunTestRouter(cmd *TeamCommand) *core.CommandRouter {
	reg := core.NewCommandRegistry()
	reg.Register(cmd)
	return core.NewCommandRouter(reg, nil)
}

func runTeamViaRouter(t *testing.T, router *core.CommandRouter, ctx core.Context, input string) string {
	t.Helper()
	res := router.Parse(input)
	if res == nil || res.Command == nil {
		t.Fatalf("router.Parse(%q) did not resolve command: %+v", input, res)
	}
	out, err := router.Execute(ctx, res)
	if err != nil {
		return out
	}
	return out
}

func newRunTrackingContext(t *testing.T, cfg *config.Config) (core.Context, *team.Manager, *event.Bus, *strings.Builder) {
	t.Helper()
	m := team.NewManager(cfg, &stubSession{providerID: "p0", modelID: "m0"}, nil, nil, nil, nil)
	bus := event.MakeBus(64, 64, 64, 64)
	var out strings.Builder
	ctx := core.Context{
		Config:       cfg,
		TeamManager:  m,
		EventBus:     bus,
		OutputBuffer: &out,
	}
	return ctx, m, bus, &out
}

func waitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for workflow run done channel")
	}
}

func captureTaskRunner(cap *taskCapture) func(context.Context, *multiagent.Pipeline, string) error {
	return func(_ context.Context, _ *multiagent.Pipeline, task string) error {
		cap.record(task)
		return nil
	}
}

func waitForTeamFlash(t *testing.T, bus *event.Bus, wantSub string, failMsg string) {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for {
		select {
		case ev := <-bus.Chat:
			if ev.Flash != nil && strings.Contains(ev.Flash.Text, wantSub) {
				return
			}
		case <-timer.C:
			t.Fatal(failMsg)
		}
	}
}

func TestTeamRunArgumentFormsPreserveTaskTextWithColons(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"/team run qa-pair fix http://x/y", "fix http://x/y"},
		{"/team run:qa-pair fix http://x/y", "fix http://x/y"},
		{"/team:run:qa-pair:fix a:b", "fix a:b"},
		{"/team:run:qa-pair:fix http://x/y?a=b:c", "fix http://x/y?a=b:c"},
		{"/team:run qa-pair fix C:/work/x:y", "fix C:/work/x:y"},
		{"/team:run:qa-pair:colon-only:no-spaces", "colon-only:no-spaces"},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) { checkOneRunArgForm(t, tc.input, tc.want) })
	}
	t.Run("direct Run with space-separated args and colon task", checkDirectRunSpaceArgs)
	t.Run("colon form without task prompts via ShowInput", checkColonFormPromptsViaShowInput)
	t.Run("interactive empty task shows flash and does not run", checkEmptyTaskFlashesWithoutRun)
	t.Run("unknown team and no-workflow team refuse with helpful errors", checkUnknownAndNoWorkflowRefusals)
	t.Run("goa tool missing task returns error and never prompts", checkGoaToolMissingTaskErrorsWithoutPrompt)
}

func checkOneRunArgForm(t *testing.T, input, want string) {
	t.Helper()
	cap := newTaskCapture()
	cmd := &TeamCommand{runPipelineFunc: captureTaskRunner(cap)}
	router := newTeamRunTestRouter(cmd)
	cfg := noRegistryPromptTeamConfig()
	ctx, _, bus, _ := newRunTrackingContext(t, cfg)
	out := runTeamViaRouter(t, router, ctx, input)
	got := cap.next(t)
	_ = waitForTeamInterAgent(t, bus)
	if got != want {
		t.Fatalf("runner userInput = %q, want %q (router out=%q)", got, want, out)
	}
	if cap.count() != 1 {
		t.Fatalf("pipeline runner called %d times, want 1", cap.count())
	}
}

func checkDirectRunSpaceArgs(t *testing.T) {
	t.Helper()
	cap := newTaskCapture()
	cmd := &TeamCommand{runPipelineFunc: captureTaskRunner(cap)}
	cfg := noRegistryPromptTeamConfig()
	ctx, _, bus, _ := newRunTrackingContext(t, cfg)
	if err := cmd.Run(ctx, []string{"run", "qa-pair", "fix a:b and c:d"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := cap.next(t)
	_ = waitForTeamInterAgent(t, bus)
	if got != "fix a:b and c:d" {
		t.Fatalf("task = %q, want %q", got, "fix a:b and c:d")
	}
}

func checkColonFormPromptsViaShowInput(t *testing.T) {
	t.Helper()
	cap := newTaskCapture()
	cmd := &TeamCommand{runPipelineFunc: captureTaskRunner(cap)}
	router := newTeamRunTestRouter(cmd)
	cfg := noRegistryPromptTeamConfig()
	ctx, _, bus, _ := newRunTrackingContext(t, cfg)
	promptSeen := ""
	ctx.ShowInputFunc = func(prompt, _ string, cb func(string, bool)) {
		promptSeen = prompt
		cb("task from prompt: http://z/y", true)
	}
	runTeamViaRouter(t, router, ctx, "/team:run:qa-pair")
	if !strings.Contains(promptSeen, "Esc") {
		t.Errorf("task prompt %q should mention Esc to cancel", promptSeen)
	}
	got := cap.next(t)
	_ = waitForTeamInterAgent(t, bus)
	if got != "task from prompt: http://z/y" {
		t.Fatalf("task from prompt = %q", got)
	}
}

func checkEmptyTaskFlashesWithoutRun(t *testing.T) {
	t.Helper()
	cap := newTaskCapture()
	cmd := &TeamCommand{runPipelineFunc: captureTaskRunner(cap)}
	cfg := noRegistryPromptTeamConfig()
	ctx, m, bus, _ := newRunTrackingContext(t, cfg)
	ctx.ShowInputFunc = func(_ string, _ string, cb func(string, bool)) {
		cb("", true)
	}
	if err := cmd.Run(ctx, []string{"run", "qa-pair"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, running := m.ActiveWorkflowRun(); running || cap.count() != 0 {
		t.Fatalf("empty task started a workflow run (running=%v, calls=%d)", running, cap.count())
	}
	waitForTeamFlash(t, bus, "Task is required", "empty task submit did not flash Task is required")
}

func checkUnknownAndNoWorkflowRefusals(t *testing.T) {
	t.Helper()
	cap := newTaskCapture()
	cmd := &TeamCommand{runPipelineFunc: captureTaskRunner(cap)}
	router := newTeamRunTestRouter(cmd)
	cfg := noRegistryPromptTeamConfig()
	ctx, m, _, _ := newRunTrackingContext(t, cfg)
	got := runTeamViaRouter(t, router, ctx, "/team run ghost do work")
	if !strings.Contains(got, "ghost") || !strings.Contains(got, "qa-pair") {
		t.Errorf("unknown team error should name ghost and workflow teams:\n%s", got)
	}
	got = runTeamViaRouter(t, router, ctx, "/team run beta do work")
	if !strings.Contains(got, "no workflow") || !strings.Contains(got, "qa-pair") {
		t.Errorf("no-workflow team error should mention no workflow and workflow-capable teams:\n%s", got)
	}
	if cap.count() != 0 {
		t.Fatalf("refused runs started pipeline runner %d times", cap.count())
	}
	if _, running := m.ActiveWorkflowRun(); running {
		t.Fatal("refused run left workflow marked running")
	}
}

func checkGoaToolMissingTaskErrorsWithoutPrompt(t *testing.T) {
	t.Helper()
	cap := newTaskCapture()
	cmd := &TeamCommand{runPipelineFunc: captureTaskRunner(cap)}
	router := newTeamRunTestRouter(cmd)
	cfg := noRegistryPromptTeamConfig()
	ctx, _, _, _ := newRunTrackingContext(t, cfg)
	prompted := false
	ctx.ShowInputFunc = func(string, string, func(string, bool)) { prompted = true }
	ctx.ConfigSaver = nil
	tool := core.NewGoaCommandTool(router, ctx)
	_, err := tool.Execute(`{"command_string":"/team run qa-pair"}`)
	if err == nil {
		t.Fatal("goa tool /team run qa-pair without task should return error, not hang")
	}
	if prompted {
		t.Fatal("goa tool opened ShowInput prompt despite NonInteractive")
	}
	if cap.count() != 0 {
		t.Fatal("goa tool missing task started pipeline")
	}
}

func TestTeamRunUsesCancellableContextAndReportsCancellation(t *testing.T) {
	t.Run("CancelWorkflowRun (Esc path) cancels runner ctx and reports cancelled", checkEscPathCancelsRunnerCtx)
	t.Run("session parent context cancel stops run", checkSessionParentContextCancelStopsRun)
}

func checkEscPathCancelsRunnerCtx(t *testing.T) {
	t.Helper()
	entered := make(chan struct{})
	cmd := &TeamCommand{runPipelineFunc: func(ctx context.Context, _ *multiagent.Pipeline, _ string) error {
		close(entered)
		<-ctx.Done()
		return errors.New("transport closed on cancel")
	}}
	cfg := noRegistryPromptTeamConfig()
	ctx, m, bus, _ := newRunTrackingContext(t, cfg)
	if err := cmd.Run(ctx, []string{"run", "qa-pair", "long running task"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("runner never started")
	}
	info, running := m.ActiveWorkflowRun()
	if !running || info.TeamName != "qa-pair" {
		t.Fatalf("ActiveWorkflowRun = %+v/%v, want running qa-pair", info, running)
	}
	done := m.WorkflowRunDone()

	// Status shows running workflow.
	var sOut strings.Builder
	sCtx := ctx
	sCtx.OutputBuffer = &sOut
	_ = teamStatusTo(sCtx, m, "", false)
	if !strings.Contains(strings.ToLower(sOut.String()), "running") || !strings.Contains(sOut.String(), "qa-pair") {
		t.Errorf("status during run missing running state:\n%s", sOut.String())
	}
	cancelAndAssertRunStopped(t, sCtx, &sOut, m, bus, done)
}

func cancelAndAssertRunStopped(t *testing.T, sCtx core.Context, sOut *strings.Builder, m *team.Manager, bus *event.Bus, done <-chan struct{}) {
	t.Helper()
	// Drain startup messages from bus.Chat non-blockingly so next chat msg is outcome.
	drainBusChat(bus)
	if !m.CancelWorkflowRun() {
		t.Fatal("CancelWorkflowRun returned false")
	}
	waitDone(t, done)
	msg := waitForTeamInterAgent(t, bus)
	if !strings.Contains(strings.ToLower(msg), "cancelled") {
		t.Fatalf("completion message = %q, want cancelled status", msg)
	}
	if _, running := m.ActiveWorkflowRun(); running {
		t.Fatal("workflow still reported running after cancel+done")
	}
	sOut.Reset()
	_ = teamStatusTo(sCtx, m, "", false)
	if strings.Contains(strings.ToLower(sOut.String()), "running workflow") {
		t.Errorf("status after cancel still reports running workflow:\n%s", sOut.String())
	}
}

func checkSessionParentContextCancelStopsRun(t *testing.T) {
	t.Helper()
	entered := make(chan struct{})
	cmd := &TeamCommand{runPipelineFunc: func(ctx context.Context, _ *multiagent.Pipeline, _ string) error {
		close(entered)
		<-ctx.Done()
		return ctx.Err()
	}}
	cfg := noRegistryPromptTeamConfig()
	ctx, m, bus, _ := newRunTrackingContext(t, cfg)
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	ctx.Context = parent
	if err := cmd.Run(ctx, []string{"run", "qa-pair", "task via parent"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	<-entered
	done := m.WorkflowRunDone()
	drainBusChat(bus)
	cancelParent()
	waitDone(t, done)
	msg := waitForTeamInterAgent(t, bus)
	if !strings.Contains(strings.ToLower(msg), "cancelled") {
		t.Fatalf("parent-cancel completion message = %q, want cancelled", msg)
	}
}

func drainBusChat(bus *event.Bus) {
	for {
		select {
		case <-bus.Chat:
		default:
			return
		}
	}
}

func TestConcurrentTeamWorkflowRunIsRefused(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	cmd := &TeamCommand{runPipelineFunc: func(ctx context.Context, _ *multiagent.Pipeline, _ string) error {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
			return nil
		}
		<-ctx.Done()
		return ctx.Err()
	}}
	cfg := noRegistryPromptTeamConfig()
	// Add a second workflow-capable team to test cross-team concurrency refusal.
	cfg.Teams.Definitions["other-pair"] = config.TeamDefinition{
		Main:     &config.TeamMember{Model: "m9"},
		Workflow: []config.TeamWorkflowStage{{Member: "main"}},
	}
	ctx, m, bus, out := newRunTrackingContext(t, cfg)
	if err := cmd.Run(ctx, []string{"run", "qa-pair", "first task"}); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first run never entered runner")
	}
	done := m.WorkflowRunDone()
	drainBusChat(bus)

	// Second run on a DIFFERENT team is refused naming the RUNNING team qa-pair.
	out.Reset()
	if err := cmd.Run(ctx, []string{"run", "other-pair", "second task"}); err != nil {
		t.Fatalf("second Run returned err: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "workflow for team qa-pair is already running") || !strings.Contains(got, "Esc") {
		t.Fatalf("concurrent refusal output = %q, want refusal naming running qa-pair and Esc hint", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("runner calls after concurrent refusal = %d, want 1", calls.Load())
	}

	close(release)
	waitDone(t, done)
	msg := waitForTeamInterAgent(t, bus)
	if !strings.Contains(strings.ToLower(msg), "complete") {
		t.Errorf("first run outcome after release = %q, want complete", msg)
	}
}
