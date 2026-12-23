// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/event"
)

type cmdSteerAskProbe struct {
	rt      *orchestrator.Runtime
	role    string
	turns   atomic.Int32
	turnCh  chan string
	specRun bool
}

func (p *cmdSteerAskProbe) factory(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
	h := orchestrator.NewAgentHandle("", role, model)
	if role == p.role {
		h.Run = p.coordRun
	} else if p.specRun {
		h.Run = p.execRun
	}
	return h, nil
}

func (p *cmdSteerAskProbe) coordRun(_ context.Context, prompt string) error {
	n := p.turns.Add(1)
	p.turnCh <- prompt
	if n == 1 {
		p.rt.AskUser("choose storage")
	}
	return nil
}

func (p *cmdSteerAskProbe) execRun(_ context.Context, _ string) error {
	return nil
}

func cmdSteerTestConfig(entryRole string) config.OrchestratorConfig {
	roles := map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	}
	if entryRole != "" && entryRole != "orchestrator" {
		delete(roles, "orchestrator")
		roles[entryRole] = config.OrchestratorRole{Model: "m"}
	}
	return config.OrchestratorConfig{
		Roles:    roles,
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 8},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub", EntryRole: entryRole},
	}
}

func startCmdAskUserRuntime(t *testing.T, entryRole string) (*orchestrator.Runtime, *cmdSteerAskProbe, <-chan error) {
	t.Helper()
	cfg := cmdSteerTestConfig(entryRole)
	coordRole := entryRole
	if coordRole == "" {
		coordRole = "orchestrator"
	}
	probe := &cmdSteerAskProbe{role: coordRole, turnCh: make(chan string, 16), specRun: true}
	pool := orchestrator.NewBoundedAgentPool(cfg, probe.factory)
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	probe.rt = rt

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	runDone := make(chan error, 1)
	go func() { runDone <- rt.Run(ctx, "cmd steer target test") }()

	waitCmdSteerEvent(t, rt.Events(), orchestrator.EventLoopState, 2*time.Second)
	return rt, probe, runDone
}

func waitCmdSteerEvent(t *testing.T, ch <-chan orchestrator.Event, want orchestrator.EventType, timeout time.Duration) orchestrator.Event {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatalf("event bus closed before %s", want)
			}
			if ev.Type == want {
				return ev
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for orchestrator event %s", want)
		}
	}
}

func newCmdSteerContext() (core.Context, <-chan event.ChatEvent) {
	ch := make(chan event.ChatEvent, 16)
	ctx := core.Context{EventBus: &event.Bus{Chat: ch}}
	return ctx, ch
}

func readCmdFlash(t *testing.T, ch <-chan event.ChatEvent) string {
	t.Helper()
	select {
	case ev := <-ch:
		if ev.Flash == nil {
			t.Fatalf("chat event has nil Flash: %+v", ev)
		}
		return ev.Flash.Text
	case <-time.After(time.Second):
		t.Fatal("expected flash message, got none")
		return ""
	}
}

func TestDoSteer_CoordinatorTargetRoutingAndResume(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"orchestrator_literal", testDoSteerOrchestratorLiteral},
		{"orch_alias", testDoSteerOrchAlias},
		{"orchestrator_agent_id", testDoSteerOrchestratorAgentID},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func testDoSteerOrchestratorLiteral(t *testing.T) { runDoSteerCoordinatorCase(t, "orchestrator") }
func testDoSteerOrchAlias(t *testing.T)           { runDoSteerCoordinatorCase(t, "orch") }
func testDoSteerOrchestratorAgentID(t *testing.T) { runDoSteerCoordinatorCase(t, "orchestrator-1") }

func runDoSteerCoordinatorCase(t *testing.T, targetID string) {
	t.Helper()
	rt, probe, runDone := startCmdAskUserRuntime(t, "")
	defer rt.Cancel()

	c := &OrchestrateCommand{Active: orchestrator.NewActiveRuntime()}
	c.Active.Set(rt)
	ctx, flashCh := newCmdSteerContext()

	assertDoSteerCall(t, c, ctx, flashCh, OrchestrateInput{ID: targetID, Message: "steer from doSteer"}, "", "Steered orchestrator.\n")

	if p1 := <-probe.turnCh; p1 == "" {
		t.Error("expected non-empty kickoff prompt")
	}
	select {
	case p2 := <-probe.turnCh:
		if got := strings.Count(p2, "steer from doSteer"); got != 1 {
			t.Errorf("turn 2 prompt steer count = %d, want 1 (prompt=%q)", got, p2)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatalf("doSteer(%q) did not resume ask_user pause", targetID)
	}

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("rt.Run err = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("rt.Run did not finish after coordinator steer")
	}
}

func acquireCmdSteerHandle(t *testing.T, pool *orchestrator.BoundedAgentPool, role string) *orchestrator.AgentHandle {
	t.Helper()
	h, err := pool.Acquire(context.Background(), role, orchestrator.AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire %s: %v", role, err)
	}
	t.Cleanup(func() { pool.Release(h) })
	return h
}

func assertDoSteerCall(t *testing.T, c *OrchestrateCommand, ctx core.Context, flashCh <-chan event.ChatEvent, in OrchestrateInput, wantErr, wantFlash string) {
	t.Helper()
	err := c.doSteer(ctx, in)
	if wantErr != "" {
		if err == nil || err.Error() != wantErr {
			t.Errorf("doSteer(%+v) err = %v, want %q", in, err, wantErr)
		}
		return
	}
	if err != nil {
		t.Fatalf("doSteer(%+v) err = %v, want nil", in, err)
	}
	if flash := readCmdFlash(t, flashCh); flash != wantFlash {
		t.Errorf("doSteer(%+v) flash = %q, want %q", in, flash, wantFlash)
	}
}

func TestDoSteer_PreservesFlashAndErrorTexts(t *testing.T) {
	cfg := cmdSteerTestConfig("")
	probe := &cmdSteerAskProbe{role: "orchestrator"}
	pool := orchestrator.NewBoundedAgentPool(cfg, probe.factory)
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	acquireCmdSteerHandle(t, pool, "orchestrator")
	execH := acquireCmdSteerHandle(t, pool, "executor")

	c := &OrchestrateCommand{Active: orchestrator.NewActiveRuntime()}
	ctx, flashCh := newCmdSteerContext()

	assertDoSteerCall(t, c, ctx, flashCh, OrchestrateInput{ID: "all", Message: "hi"}, "no active orchestration to steer", "")

	c.Active.Set(rt)
	assertDoSteerCall(t, c, ctx, flashCh, OrchestrateInput{ID: "all", Message: "hi"}, "", "Broadcast steering to all agents: hi\n")
	assertDoSteerCall(t, c, ctx, flashCh, OrchestrateInput{ID: "orch", Message: "hi"}, "", "Steered orchestrator.\n")
	assertDoSteerCall(t, c, ctx, flashCh, OrchestrateInput{ID: execH.ID, Message: "hi"}, "", "Steered "+execH.ID+".\n")
	assertDoSteerCall(t, c, ctx, flashCh, OrchestrateInput{ID: "ghost-99", Message: "hi"}, `no live agent with id "ghost-99"`, "")

	c.Active.Clear(rt)
	assertDoSteerCall(t, c, ctx, flashCh, OrchestrateInput{ID: "all", Message: "hi"}, "no active orchestration to steer", "")
}

func TestResolveSteerTarget_CanonicalResolution(t *testing.T) {
	t.Run("nil_runtime_static_aliases", testResolveSteerTargetNilRuntime)
	t.Run("live_runtime_targets", testResolveSteerTargetLiveRuntime)
}

func testResolveSteerTargetNilRuntime(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"", "all"}, {"all", "all"}, {"orchestrator", "orchestrator"}, {"orch", "orchestrator"}, {"executor-2", "executor-2"},
	} {
		if got := ResolveSteerTarget(nil, tc.in); got != tc.want {
			t.Errorf("ResolveSteerTarget(nil, %q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func testResolveSteerTargetLiveRuntime(t *testing.T) {
	cfg := cmdSteerTestConfig("")
	probe := &cmdSteerAskProbe{role: "orchestrator"}
	pool := orchestrator.NewBoundedAgentPool(cfg, probe.factory)
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	orchH, err := pool.Acquire(context.Background(), "orchestrator", orchestrator.AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire orchestrator: %v", err)
	}
	defer pool.Release(orchH)
	execH, err := pool.Acquire(context.Background(), "executor", orchestrator.AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire executor: %v", err)
	}
	defer pool.Release(execH)

	for _, tc := range []struct{ in, want string }{
		{"", "all"},
		{"all", "all"},
		{"orchestrator", "orchestrator"},
		{"orch", "orchestrator"},
		{"orchestrator-1", "orchestrator"},
		{orchH.ID, "orchestrator"},
		{execH.ID, execH.ID},
		{"dead-77", "dead-77"},
	} {
		if got := ResolveSteerTarget(rt, tc.in); got != tc.want {
			t.Errorf("ResolveSteerTarget(rt, %q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

type steerTargetCase struct {
	entryRole  string
	idKind     string // "literal" | "coordID" | "specID"
	id         string
	wantErr    bool
	wantResume bool
	deliverTo  string // "coordinator" | "broadcast" | "specialist" | "none"
}

type steerTargetEnv struct {
	rt      *orchestrator.Runtime
	probe   *cmdSteerAskProbe
	runDone <-chan error
	coordH  *orchestrator.AgentHandle
	execH   *orchestrator.AgentHandle
	coordID string
}

func newSteerTargetEnv(t *testing.T, entryRole string) *steerTargetEnv {
	t.Helper()
	rt, probe, runDone := startCmdAskUserRuntime(t, entryRole)
	pool := rt.Pool()
	execH, err := pool.Acquire(context.Background(), "executor", orchestrator.AcquireOptions{})
	if err != nil {
		rt.Cancel()
		t.Fatalf("Acquire executor: %v", err)
	}
	t.Cleanup(func() { pool.Release(execH) })

	var coordH *orchestrator.AgentHandle
	coordRole := entryRole
	if coordRole == "" {
		coordRole = "orchestrator"
	}
	for _, h := range pool.Live() {
		if h.Role == coordRole {
			coordH = h
			break
		}
	}
	if coordH == nil {
		rt.Cancel()
		t.Fatalf("no live coordinator handle for role %q", coordRole)
	}
	return &steerTargetEnv{
		rt: rt, probe: probe, runDone: runDone,
		coordH: coordH, execH: execH, coordID: coordH.ID,
	}
}

func TestSteerRuntime_TargetResolution(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"empty_defaults_to_broadcast", testSteerTargetEmpty},
		{"all_broadcast", testSteerTargetAll},
		{"orchestrator_literal", testSteerTargetOrchestratorLiteral},
		{"orch_alias", testSteerTargetOrchAlias},
		{"orchestrator_agent_id_resumes_ask_user", testSteerTargetOrchestratorAgentIDLiteral},
		{"live_coordinator_agent_id", testSteerTargetLiveCoordID},
		{"custom_entry_role_name", testSteerTargetCustomEntryRoleName},
		{"custom_entry_agent_id", testSteerTargetCustomEntryAgentID},
		{"specialist_agent_id_buffers_without_resume", testSteerTargetSpecialistID},
		{"dead_unknown_id_errors_without_resume", testSteerTargetUnknownID},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func testSteerTargetEmpty(t *testing.T) {
	runSteerTargetCase(t, steerTargetCase{idKind: "literal", id: "", wantResume: true, deliverTo: "broadcast"})
}

func testSteerTargetAll(t *testing.T) {
	runSteerTargetCase(t, steerTargetCase{idKind: "literal", id: "all", wantResume: true, deliverTo: "broadcast"})
}

func testSteerTargetOrchestratorLiteral(t *testing.T) {
	runSteerTargetCase(t, steerTargetCase{idKind: "literal", id: "orchestrator", wantResume: true, deliverTo: "coordinator"})
}

func testSteerTargetOrchAlias(t *testing.T) {
	runSteerTargetCase(t, steerTargetCase{idKind: "literal", id: "orch", wantResume: true, deliverTo: "coordinator"})
}

func testSteerTargetOrchestratorAgentIDLiteral(t *testing.T) {
	runSteerTargetCase(t, steerTargetCase{idKind: "literal", id: "orchestrator-1", wantResume: true, deliverTo: "coordinator"})
}

func testSteerTargetLiveCoordID(t *testing.T) {
	runSteerTargetCase(t, steerTargetCase{entryRole: "orchestrator", idKind: "coordID", wantResume: true, deliverTo: "coordinator"})
}

func testSteerTargetCustomEntryRoleName(t *testing.T) {
	runSteerTargetCase(t, steerTargetCase{entryRole: "entry", idKind: "literal", id: "entry", wantResume: true, deliverTo: "coordinator"})
}

func testSteerTargetCustomEntryAgentID(t *testing.T) {
	runSteerTargetCase(t, steerTargetCase{entryRole: "entry", idKind: "coordID", wantResume: true, deliverTo: "coordinator"})
}

func testSteerTargetSpecialistID(t *testing.T) {
	runSteerTargetCase(t, steerTargetCase{entryRole: "orchestrator", idKind: "specID", deliverTo: "specialist"})
}

func testSteerTargetUnknownID(t *testing.T) {
	runSteerTargetCase(t, steerTargetCase{idKind: "literal", id: "ghost-9", wantErr: true, deliverTo: "none"})
}

func steerTargetCaseID(env *steerTargetEnv, tc steerTargetCase) string {
	switch tc.idKind {
	case "coordID":
		return env.coordID
	case "specID":
		return env.execH.ID
	default:
		return tc.id
	}
}

func runSteerTargetCase(t *testing.T, tc steerTargetCase) {
	t.Helper()
	env := newSteerTargetEnv(t, tc.entryRole)
	defer env.rt.Cancel()
	if tc.idKind == "coordID" && tc.entryRole == "orchestrator" && env.coordID != "orchestrator-1" {
		t.Fatalf("default live coordinator ID = %q, want orchestrator-1", env.coordID)
	}

	id := steerTargetCaseID(env, tc)
	msg := "typed answer, message=keep, id=executor-2"
	ret, err := SteerRuntime(env.rt, OrchestrateInput{ID: id, Message: msg})
	if tc.wantErr {
		if err == nil || !strings.Contains(err.Error(), "no live agent with id") {
			t.Fatalf("SteerRuntime(%q) err = %v, want no live agent error", id, err)
		}
		assertNoSteerTurnRan(t, env)
		return
	}
	if err != nil {
		t.Fatalf("SteerRuntime(%q) err = %v, want nil", id, err)
	}
	if strings.TrimSpace(ret) == "" {
		t.Errorf("SteerRuntime(%q) returned empty success message", id)
	}
	if tc.wantResume {
		assertSteerResumedOutcome(t, env, tc, msg)
		return
	}

	assertSpecialistOnlySteerOutcome(t, env, msg)
}

func assertSteerResumedOutcome(t *testing.T, env *steerTargetEnv, tc steerTargetCase, msg string) {
	t.Helper()
	assertSteerTurnResumedWithText(t, env, msg)
	if tc.deliverTo == "coordinator" && env.execH.Steering.Len() != 0 {
		t.Errorf("coordinator-targeted steer leaked %d items into specialist queue", env.execH.Steering.Len())
	}
	select {
	case runErr := <-env.runDone:
		if runErr != nil {
			t.Errorf("rt.Run err = %v, want nil", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Error("rt.Run did not finish after coordinator steer")
	}
}

func assertSpecialistOnlySteerOutcome(t *testing.T, env *steerTargetEnv, msg string) {
	t.Helper()
	got := env.execH.DrainSteering()
	if len(got) != 1 || got[0] != msg {
		t.Errorf("specialist handle steering = %q, want byte-identical [%q]", got, msg)
	}
	if env.coordH.Steering.Len() != 0 {
		t.Errorf("specialist-targeted steer leaked into coordinator queue")
	}
	assertNoSteerTurnRanForWindow(t, env, 30*time.Millisecond)
}

func assertNoSteerTurnRan(t *testing.T, env *steerTargetEnv) {
	t.Helper()
	_ = recvCmdPrompt(t, env.probe.turnCh, time.Second) // kickoff prompt
	select {
	case p2 := <-env.probe.turnCh:
		t.Errorf("unexpected coordinator turn after non-resuming steer: %q", p2)
	default:
	}
}

func assertNoSteerTurnRanForWindow(t *testing.T, env *steerTargetEnv, window time.Duration) {
	t.Helper()
	_ = recvCmdPrompt(t, env.probe.turnCh, time.Second) // kickoff prompt
	select {
	case p2 := <-env.probe.turnCh:
		t.Errorf("coordinator unexpectedly resumed with prompt %q", p2)
	case <-time.After(window):
	}
}

func assertSteerTurnResumedWithText(t *testing.T, env *steerTargetEnv, msg string) {
	t.Helper()
	_ = recvCmdPrompt(t, env.probe.turnCh, time.Second) // kickoff prompt
	p2 := recvCmdPrompt(t, env.probe.turnCh, time.Second)
	if got := strings.Count(p2, msg); got != 1 {
		t.Errorf("coordinator prompt steer text count = %d, want exactly 1", got)
	}
}

func recvCmdPrompt(t *testing.T, ch <-chan string, timeout time.Duration) string {
	t.Helper()
	select {
	case s := <-ch:
		return s
	case <-time.After(timeout):
		t.Fatal("timed out waiting for coordinator prompt")
		return ""
	}
}

func TestSteerRuntime_ErrorsAndTextVerbatim(t *testing.T) {
	t.Run("nil_runtime_and_inactive_orchestrator_errors", testSteerRuntimeErrors)
	t.Run("comma_and_keyvalue_text_byte_identical", testSteerRuntimeVerbatimText)
	t.Run("doSteer_surfaces_orchestrator_failure_as_error", testDoSteerOrchestratorFalseReturnsError)
}

func testSteerRuntimeErrors(t *testing.T) {
	if _, err := SteerRuntime(nil, OrchestrateInput{ID: "all", Message: "x"}); err == nil ||
		!strings.Contains(err.Error(), "no active orchestration") {
		t.Errorf("SteerRuntime(nil) err = %v, want no active orchestration error", err)
	}

	cfg := cmdSteerTestConfig("")
	probe := &cmdSteerAskProbe{role: "orchestrator"}
	rt, err := orchestrator.NewRuntime(cfg, orchestrator.NewBoundedAgentPool(cfg, probe.factory), nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	_, err = SteerRuntime(rt, OrchestrateInput{ID: "orchestrator", Message: "x"})
	if err == nil || err.Error() != "no orchestrator agent is live right now" {
		t.Errorf("SteerRuntime orchestrator not live err = %v, want %q", err, "no orchestrator agent is live right now")
	}
}

func testSteerRuntimeVerbatimText(t *testing.T) {
	cfg := cmdSteerTestConfig("")
	probe := &cmdSteerAskProbe{role: "orchestrator"}
	pool := orchestrator.NewBoundedAgentPool(cfg, probe.factory)
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	orchH, err := pool.Acquire(context.Background(), "orchestrator", orchestrator.AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire orchestrator: %v", err)
	}
	defer pool.Release(orchH)
	execH, err := pool.Acquire(context.Background(), "executor", orchestrator.AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire executor: %v", err)
	}
	defer pool.Release(execH)

	verbatim := "focus on api, message=wrong, id=executor-2, objective=bad"
	if _, err := SteerRuntime(rt, OrchestrateInput{ID: orchH.ID, Message: verbatim}); err != nil {
		t.Fatalf("SteerRuntime to coordinator AgentID err = %v", err)
	}
	if got := orchH.DrainSteering(); len(got) != 1 || got[0] != verbatim {
		t.Errorf("coordinator steering = %q, want byte-identical [%q]", got, verbatim)
	}
	if got := execH.Steering.Len(); got != 0 {
		t.Errorf("id=executor-2 inside message text hijacked delivery to executor (len=%d)", got)
	}

	if _, err := SteerRuntime(rt, OrchestrateInput{ID: execH.ID, Message: verbatim}); err != nil {
		t.Fatalf("SteerRuntime to specialist err = %v", err)
	}
	if got := execH.DrainSteering(); len(got) != 1 || got[0] != verbatim {
		t.Errorf("specialist steering = %q, want byte-identical [%q]", got, verbatim)
	}
}

func testDoSteerOrchestratorFalseReturnsError(t *testing.T) {
	cfg := cmdSteerTestConfig("")
	probe := &cmdSteerAskProbe{role: "orchestrator"}
	pool := orchestrator.NewBoundedAgentPool(cfg, probe.factory)
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	c := &OrchestrateCommand{Active: orchestrator.NewActiveRuntime()}
	c.Active.Set(rt)
	ctx, flashCh := newCmdSteerContext()

	err = c.doSteer(ctx, OrchestrateInput{ID: "orchestrator", Message: "x"})
	if err == nil || err.Error() != "no orchestrator agent is live right now" {
		t.Errorf("doSteer orchestrator-false err = %v, want no orchestrator agent is live right now", err)
	}
	select {
	case ev := <-flashCh:
		t.Errorf("doSteer emitted dishonest flash on failed steer: %+v", ev.Flash)
	default:
	}
}
