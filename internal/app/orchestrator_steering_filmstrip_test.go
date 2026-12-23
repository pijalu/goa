// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/multiagent"
)

// steerFilmRuntimeBuilder wires a production OrchestratorAdapter (real
// agentic.Agent handles, SetSteeringSource per Run, applyOutputEvent observer)
// backed by a scripted provider and a channel-gated tool so the test controls
// exact mid-turn timing without sleeps.
type steerFilmRuntimeBuilder struct {
	prov        *steeringProbeProvider
	tool        *steeringProbeTool
	toolStarted chan struct{}
	releaseTool chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
}

func newSteerFilmRuntimeBuilder() *steerFilmRuntimeBuilder {
	b := &steerFilmRuntimeBuilder{
		prov:        newSteeringProbeProvider(),
		tool:        newSteeringProbeTool(steeringProbeToolName),
		toolStarted: make(chan struct{}),
		releaseTool: make(chan struct{}),
	}
	return b
}

// steerFilmCtxTool behaves like production bash: cancellable via ExecuteContext
// (turn/run ctx cancellation terminates the in-flight tool promptly).
type steerFilmCtxTool struct {
	*steeringProbeTool
	b *steerFilmRuntimeBuilder
}

func (t *steerFilmCtxTool) ExecuteContext(ctx context.Context, input string) (string, error) {
	t.b.startOnce.Do(func() { close(t.b.toolStarted) })
	select {
	case <-t.b.releaseTool:
		return t.steeringProbeTool.Execute(input)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (b *steerFilmRuntimeBuilder) release() {
	b.releaseOnce.Do(func() { close(b.releaseTool) })
}

func (b *steerFilmRuntimeBuilder) NewRuntime(oCfg config.OrchestratorConfig, rootDir string) (*orchestrator.Runtime, error) {
	if _, exists := provider.GetApiProvider(b.prov.API()); !exists {
		provider.RegisterApiProvider(b.prov)
	}
	mdl := b.prov.model("mock-model")
	opts := provider.StreamOptions{
		RetryPolicy: &provider.RetryPolicy{Mode: provider.RetryModeNormal, MaxRetries: 1, Codes: []string{}},
	}
	ctxTool := &steerFilmCtxTool{steeringProbeTool: b.tool, b: b}
	pool := multiagent.NewAgentPool(mdl, opts, []agentic.Tool{ctxTool})
	pool.ModelFactory = func(string) (provider.Model, error) { return mdl, nil }
	cfg := &config.Config{ActiveProvider: "mock", ActiveModel: "mock-model"}
	pool.SetGoaConfig(cfg)
	adapter := NewOrchestratorAdapter(pool, cfg, "")

	oCfg.Defaults.Topology = "hub"
	for name, rcfg := range oCfg.Roles {
		rcfg.AllowedTools = append(append([]string(nil), rcfg.AllowedTools...), steeringProbeToolName)
		oCfg.Roles[name] = rcfg
	}
	var rt *orchestrator.Runtime
	fac := newRuntimeAgentFactory(adapter, oCfg, &rt)
	bpool := orchestrator.NewBoundedAgentPool(oCfg, fac.build)
	runID := internal.PrefixedHexID("run", 4)
	store := orchestrator.NewFileEventStore(rootDir, runID)
	var err error
	rt, err = orchestrator.NewRuntime(oCfg, bpool, store, rootDir)
	if err != nil {
		return nil, err
	}
	rt.SetIDGenerator(func() string { return runID })
	return rt, nil
}

type steerUIState struct {
	title         string
	editorText    string
	chromePending bool
	viewAttached  bool
	viewFinished  bool
	orchStopping  bool
}

type steerFilmHarness struct {
	t    *testing.T
	sc   *uiScenario
	term *scriptedInputTerminal
	b    *steerFilmRuntimeBuilder
	cmd  *commands.OrchestrateCommand
	cctx core.Context
}

func newSteerFilmHarness(t *testing.T) *steerFilmHarness {
	t.Helper()
	t.Setenv("GOA_HOME", t.TempDir())
	sc, term := newScenarioWithScriptedInput(t, 153, 45)
	subs := sc.app.subs
	subs.agentStreams = newAgentStreamRegistry()
	subs.projectDir = t.TempDir()
	subs.cfg.ActiveProvider = "p1"
	subs.cfg.ActiveModel = "m1"
	subs.cfg.Providers = []config.ProviderConfig{{ID: "p1"}}
	subs.cfg.Models = []config.ModelConfig{{ID: "m1", ProviderID: "p1", Model: "wire-m1"}}
	subs.cfg.Orchestrator = config.OrchestratorConfig{
		Templates: map[string]config.OrchestratorTemplate{
			"review": {
				Topology: "hub",
				Roles: map[string]config.OrchestratorRole{
					"orchestrator": {Model: "m1", Provider: "p1"},
					"executor":     {Model: "m1", Provider: "p1"},
				},
			},
		},
	}

	goalDir := filepath.Join(t.TempDir(), "goals")
	if err := os.MkdirAll(goalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gm := goal.NewGoalMode(goal.NewFileEventStore(filepath.Join(goalDir, "goal-events.jsonl")), incidentGoalEventPublisher{}, nil, nil)

	b := newSteerFilmRuntimeBuilder()
	cmd := &commands.OrchestrateCommand{
		Builder:  b,
		Active:   orchestrator.NewActiveRuntime(),
		RootDir:  filepath.Join(t.TempDir(), "orchestrator"),
		GoalMode: gm,
	}
	subs.orchActive = cmd.Active

	sc.editor.SetOnSubmit(sc.app.makeSubmitHandler(sc.engine, sc.chat))
	sc.editor.OnEscape = func() { sc.app.handleEscape() }
	sc.engine.OnEditSteering = func() { sc.app.handleEditSteering(sc.engine, sc.chat) }

	cctx := coreContextForCommand(subs, sc.app)
	cctx.SelectOptionFunc = nil
	cctx.ShowInputFunc = nil
	cctx.OutputBuffer = &strings.Builder{}

	sc.engine.RunLoops()
	done := sc.app.setupEventHandlers(sc.engine, sc.chat, sc.editor)
	t.Cleanup(func() {
		close(done)
		b.release()
		if rt := cmd.Active.Get(); rt != nil {
			rt.Cancel()
			// Run finalizes bound goals (goal-events.jsonl writes) before
			// closing Done(); wait for it so TempDir removal never races writes.
			select {
			case <-rt.Done():
			case <-time.After(3 * time.Second):
			}
		}
	})
	return &steerFilmHarness{t: t, sc: sc, term: term, b: b, cmd: cmd, cctx: cctx}
}

func (h *steerFilmHarness) uiState() steerUIState {
	var st steerUIState
	h.sc.engine.ApplySync(func() {
		subs := h.sc.app.subs
		st.title = subs.getInput().Title()
		st.editorText = subs.getInput().Text()
		st.chromePending = subs.steeringChrome.HasPending()
		st.orchStopping = h.sc.app.orchStopping.Load()
		if subs.agentView != nil {
			st.viewAttached = subs.agentView.Active()
			st.viewFinished = subs.agentView.Finished()
		}
	})
	return st
}

func (h *steerFilmHarness) waitState(t *testing.T, what string, pred func(steerUIState) bool) {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		if pred(h.uiState()) {
			return
		}
		select {
		case <-ticker.C:
		case <-timer.C:
			t.Fatalf("timed out waiting for %s; state=%+v", what, h.uiState())
		}
	}
}

func (h *steerFilmHarness) launchLive(t *testing.T) {
	t.Helper()
	if err := h.cmd.Run(h.cctx, []string{"new", "template=review", "objective=Build the docs site"}); err != nil {
		t.Fatalf("launch orchestration: %v", err)
	}
	h.waitState(t, "live orchestration steer prompt", predSteerPromptLive)
	select {
	case <-h.b.toolStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("coordinator never entered mock_probe_tool")
	}
}

// typeAndSubmit pushes real terminal bytes through StdinBuffer -> TUI key
// routing -> Editor -> makeSubmitHandler on the command loop.
func (h *steerFilmHarness) typeAndSubmit(t *testing.T, text string) {
	t.Helper()
	h.term.feed(text)
	h.term.feed("\r")
}

func (h *steerFilmHarness) renderAndCapture(label string) ([]string, string) {
	h.sc.engine.RenderNow()
	snap := h.sc.engine.AgentFrame()
	h.sc.engine.ApplySync(func() {
		h.sc.film.Capture(label, snap, h.sc.status.Text())
	})
	rows := h.term.termRows(45, 153)
	return rows, strings.Join(snap.Visible, "\n")
}

func countRowsWith(rows []string, sub string) int {
	n := 0
	for _, r := range rows {
		if strings.Contains(r, sub) {
			n++
		}
	}
	return n
}

func predSteerPromptLive(s steerUIState) bool {
	return s.viewAttached && !s.viewFinished && s.title == "steer all"
}

func predBubblePending(s steerUIState) bool {
	return s.chromePending && s.title == "steer all"
}

func predDrainedRunFinishedClean(s steerUIState) bool {
	return !s.chromePending && s.viewFinished && s.title == "" && !s.orchStopping
}

func predPostEscClean(s steerUIState) bool {
	return !s.chromePending && s.title == "" && !s.orchStopping
}

func (h *steerFilmHarness) waitAltERestored(t *testing.T, want string) {
	t.Helper()
	h.waitState(t, "Alt+E restores text to editor and clears bubble", func(s steerUIState) bool {
		return !s.chromePending && strings.Contains(s.editorText, want)
	})
}

func (h *steerFilmHarness) liveRuntime(t *testing.T) *orchestrator.Runtime {
	t.Helper()
	rt := h.cmd.Active.Get()
	if rt == nil {
		t.Fatal("expected active runtime in holder")
	}
	return rt
}

func (h *steerFilmHarness) assertEngineAlive(t *testing.T) {
	t.Helper()
	select {
	case <-h.sc.engine.Stopped():
		t.Fatal("goa TUI engine stopped — process would have exited")
	default:
	}
}

type screenView struct {
	name string
	text string
}

func assertPendingBubbleAndDivider(t *testing.T, views []screenView, wantText string) {
	t.Helper()
	for _, v := range views {
		if !strings.Contains(v.text, "✎") || !strings.Contains(v.text, wantText) || !strings.Contains(v.text, "alt+e to edit") {
			t.Errorf("%s pending bubble missing ✎/text/(alt+e to edit):\n%s", v.name, v.text)
		}
		if !strings.Contains(v.text, "┨ steer all ┠") {
			t.Errorf("%s missing live steer-all divider ┨ steer all ┠:\n%s", v.name, v.text)
		}
	}
}

func assertDrainedOnceAndNoBubble(t *testing.T, rows []string, views []screenView, steerText string) {
	t.Helper()
	wantLine := "[steer orchestrator] " + steerText
	for _, v := range views {
		if strings.Contains(v.text, "alt+e to edit") || strings.Contains(v.text, "✎") {
			t.Errorf("%s still shows stale steering bubble after mid-turn drain:\n%s", v.name, v.text)
		}
		if !strings.Contains(v.text, wantLine) {
			t.Errorf("%s missing drained steering user line %q:\n%s", v.name, wantLine, v.text)
		}
		if strings.Contains(v.text, "┨ steer") || strings.Contains(v.text, "steer all") {
			t.Errorf("%s still shows steer divider/title after run finish:\n%s", v.name, v.text)
		}
	}
	if got := countRowsWith(rows, steerText); got != 1 {
		t.Errorf("TermEmulator shows steering text %d times, want exactly 1 (bubble cleared):\n%s", got, strings.Join(rows, "\n"))
	}
}

func assertEscScreenClean(t *testing.T, views []screenView, droppedText string) {
	t.Helper()
	for _, v := range views {
		if strings.Contains(v.text, "alt+e to edit") || strings.Contains(v.text, "✎") || strings.Contains(v.text, droppedText) {
			t.Errorf("%s still shows bubble/dropped steering after Esc:\n%s", v.name, v.text)
		}
		if strings.Contains(v.text, "┨ steer") || strings.Contains(v.text, "steer all") {
			t.Errorf("%s still shows steer divider after Esc:\n%s", v.name, v.text)
		}
	}
}

func bothScreens(termRows []string, frameText string) []screenView {
	return []screenView{{"TermEmulator", strings.Join(termRows, "\n")}, {"Filmstrip", frameText}}
}

// testSteerFilmstripMidTurnDrainAndDivider runs a real coordinator turn with
// mid-turn SteeringSource consumption, verifying bubble -> drained line once +
// bubble cleared -> run finish divider removal on both Filmstrip and TermEmulator.
func testSteerFilmstripMidTurnDrainAndDivider(t *testing.T) {
	h := newSteerFilmHarness(t)
	steerText := "focus on the website hosted on github"
	modelID := h.b.prov.model("mock-model").ID
	h.b.prov.script(modelID,
		steeringProbeTurn{toolName: steeringProbeToolName, toolCallID: "tc-1", argsJSON: "{}"},
		steeringProbeTurn{text: "Plan adjusted around the site."},
	)

	h.launchLive(t)
	h.typeAndSubmit(t, steerText)
	h.waitState(t, "steering bubble visible on live run", predBubblePending)

	rows, frameText := h.renderAndCapture("steer-all-bubble")
	assertPendingBubbleAndDivider(t, bothScreens(rows, frameText), steerText)

	// Release tool so agent drains SteeringSource between round 1 and round 2.
	h.b.release()
	rt := h.liveRuntime(t)
	select {
	case <-rt.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("orchestration run did not finish after steering release")
	}
	h.waitState(t, "drained bubble cleared and steer divider removed", predDrainedRunFinishedClean)

	rowsAfter, frameAfter := h.renderAndCapture("drained-and-finished")
	assertDrainedOnceAndNoBubble(t, rowsAfter, bothScreens(rowsAfter, frameAfter), steerText)

	// Verify the mock provider actually received steering at round-2 tail, append-only.
	reqs := h.b.prov.requests()
	if len(reqs) < 2 {
		t.Fatalf("provider received %d requests, want >=2 rounds", len(reqs))
	}
	assertRequestTailHasSteering(t, reqs[1], steerText)
	assertStrictPrefixMessages(t, reqs[0].messages, reqs[1].messages)
}

// testSteerFilmstripAltERestoresBubble verifies Alt+E terminal key bytes move the
// pending steering bubble into the editor without cancelling the live run.
func testSteerFilmstripAltERestoresBubble(t *testing.T) {
	h := newSteerFilmHarness(t)
	steerText := "alt edit steering, message=keep = exact"
	modelID := h.b.prov.model("mock-model").ID
	h.b.prov.script(modelID, steeringProbeTurn{toolName: steeringProbeToolName, toolCallID: "tc-alt", argsJSON: "{}"})
	h.launchLive(t)
	rt := h.liveRuntime(t)
	t.Cleanup(func() { rt.Cancel() })

	h.typeAndSubmit(t, steerText)
	h.waitState(t, "steering bubble before Alt+E", predBubblePending)
	rowsBefore, _ := h.renderAndCapture("alt-e-before")
	if !linesContain(rowsBefore, "alt+e to edit") {
		t.Fatalf("expected steering bubble before Alt+E:\n%s", strings.Join(rowsBefore, "\n"))
	}

	// Kitty keyboard protocol Alt+E (CSI 101;3 u) maps to alt+e through terminal input pipeline.
	h.term.feed("\x1b[101;3u")
	h.waitAltERestored(t, steerText)

	rowsAfter, frameAfter := h.renderAndCapture("alt-e-after")
	if !linesContain(rowsAfter, steerText) {
		t.Errorf("TermEmulator screen missing restored editor text %q:\n%s", steerText, strings.Join(rowsAfter, "\n"))
	}
	if linesContain(rowsAfter, "alt+e to edit") || strings.Contains(frameAfter, "alt+e to edit") {
		t.Errorf("steering bubble still rendered after Alt+E:\n%s", strings.Join(rowsAfter, "\n"))
	}
	if !orchRuntimeRunning(rt) {
		t.Error("Alt+E must not cancel orchestration runtime")
	}
	select {
	case <-rt.Done():
		t.Error("rt.Done() closed on Alt+E — run was cancelled")
	default:
	}
	h.assertEngineAlive(t)
}

// testSteerFilmstripEscCancelsAndKeepsGoAlive verifies Kitty Esc press + release
// cancels orchestration, clears bubble/divider, drops queued orchestrator steering
// and keeps goa alive with a usable editor on both Filmstrip and TermEmulator.
func testSteerFilmstripEscCancelsAndKeepsGoAlive(t *testing.T) {
	h := newSteerFilmHarness(t)
	steerText := "queued orch steering to drop, id=never"
	modelID := h.b.prov.model("mock-model").ID
	h.b.prov.script(modelID, steeringProbeTurn{toolName: steeringProbeToolName, toolCallID: "tc-esc", argsJSON: "{}"})
	h.launchLive(t)
	rt := h.liveRuntime(t)

	h.typeAndSubmit(t, steerText)
	h.waitState(t, "steering bubble before Esc", predBubblePending)
	rowsBefore, _ := h.renderAndCapture("esc-before")
	if !linesContain(rowsBefore, "alt+e to edit") || !linesContain(rowsBefore, "┨ steer all ┠") {
		t.Fatalf("expected bubble and steer divider before Esc:\n%s", strings.Join(rowsBefore, "\n"))
	}

	h.term.feed("\x1b[27u")
	h.term.feed("\x1b[27;1:3u")

	select {
	case <-rt.Done():
	case <-time.After(4 * time.Second):
		t.Fatal("rt.Done() did not close after Esc — orchestration not cancelled")
	}
	h.waitState(t, "post-Esc chrome/divider cleanup", predPostEscClean)

	// Verify all live handle queues were cleared (nothing delivered after cancel).
	for _, live := range rt.Pool().Live() {
		if n := handleSteeringLen(live); n != 0 {
			t.Errorf("handle %s still has %d steering items after Esc", live.ID, n)
		}
	}

	rowsAfter, frameAfter := h.renderAndCapture("esc-after")
	assertEscScreenClean(t, bothScreens(rowsAfter, frameAfter), steerText)

	// Editor still accepts input and engine is alive.
	h.sc.engine.ApplySync(func() {
		h.sc.editor.SetText("after esc still typing")
	})
	rowsUsable, _ := h.renderAndCapture("esc-editor-usable")
	if !linesContain(rowsUsable, "after esc still typing") {
		t.Errorf("editor unusable on terminal after Esc:\n%s", strings.Join(rowsUsable, "\n"))
	}
	h.assertEngineAlive(t)
}

func TestOrchestratorSteeringFilmstrip(t *testing.T) {
	t.Run("steer all bubble drains mid-turn once and run finish clears divider", testSteerFilmstripMidTurnDrainAndDivider)
	t.Run("Alt+E restores bubble to editor with run still live", testSteerFilmstripAltERestoresBubble)
	t.Run("Kitty Esc press and release cancels run, clears chrome, goa alive", testSteerFilmstripEscCancelsAndKeepsGoAlive)
}
