// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	agentprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
	"gopkg.in/yaml.v3"
)

// mg6NullTerm is a zero-shared-state tui.Terminal so the real TUI renderLoop can
// write concurrently with the test goroutine without racing on a byte slice.
type mg6NullTerm struct{}

func (t *mg6NullTerm) Start(onInput func(string), onResize func()) {}
func (t *mg6NullTerm) Stop()                                       {}
func (t *mg6NullTerm) Write(p []byte) (int, error)                 { return len(p), nil }
func (t *mg6NullTerm) WriteString(s string)                        {}
func (t *mg6NullTerm) Size() (int, int)                            { return 80, 24 }
func (t *mg6NullTerm) SetRaw() (func(), error)                     { return func() {}, nil }
func (t *mg6NullTerm) HideCursor()                                 {}
func (t *mg6NullTerm) ShowCursor()                                 {}
func (t *mg6NullTerm) ClearScreen()                                {}
func (t *mg6NullTerm) SetTitle(title string)                       {}

// startRigTUICommandLoop attaches a real tui.TUI command loop to s using the
// exact production runner wiring from tui.go (ApplySync via loopGoroutine guard).
func startRigTUICommandLoop(t *testing.T, s *subsystems) *tui.TUI {
	t.Helper()
	eng := tui.NewTUI(&mg6NullTerm{})
	eng.AddChild(tui.NewChatViewport())
	if err := eng.Start(); err != nil {
		t.Fatalf("tui engine Start: %v", err)
	}
	eng.RunLoops()
	s.tuiEngine = eng
	s.setCommandLoopRunner(func(fn func() error) error {
		return applyLiveConfigOnTUIEngine(eng, fn)
	})
	t.Cleanup(func() {
		eng.Stop()
		select {
		case <-eng.Stopped():
		case <-time.After(2 * time.Second):
			t.Errorf("tui loops did not stop within 2s")
		}
	})
	return eng
}

func atomicWriteMG6File(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".mg6-cfg-*.yaml")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func atomicWriteYAMLDoc(path string, doc any) error {
	data, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	return atomicWriteMG6File(path, data)
}

func cleanMG6LoadReport(rep *config.LoadReport) bool {
	return rep != nil && rep.FallbackErr == nil && !rep.UsedDefaults && len(rep.Dropped) == 0
}

// seedRigCascadeFromDisk writes liveConfigTestBase to the home layer plus any
// extra project/local layer docs, then loads the real cascade via LoadWithReport
// and publishes it as the initial live snapshot so every consumer (pool, team
// manager, orchestrator getter, cfgStore) starts on the same baseline.
func seedRigCascadeFromDisk(t *testing.T, r *liveConfigTestRig, projDoc, localDoc map[string]any) *config.Config {
	t.Helper()
	homeFile := filepath.Join(r.homeDir, ".goa", "config.yaml")
	if err := atomicWriteYAMLDoc(homeFile, liveConfigTestBase()); err != nil {
		t.Fatalf("seed home yaml: %v", err)
	}
	if projDoc != nil {
		if err := atomicWriteYAMLDoc(filepath.Join(r.projDir, ".goa", "config.yaml"), projDoc); err != nil {
			t.Fatalf("seed project yaml: %v", err)
		}
	}
	if localDoc != nil {
		if err := atomicWriteYAMLDoc(filepath.Join(r.projDir, ".goa", "config.local.yaml"), localDoc); err != nil {
			t.Fatalf("seed local yaml: %v", err)
		}
	}
	cfg, rep, err := r.cl.LoadWithReport()
	if err != nil || !cleanMG6LoadReport(rep) || cfg == nil {
		t.Fatalf("baseline cascade load failed: cfg=%v err=%v report=%+v", cfg != nil, err, rep)
	}
	r.s.publishConfigSnapshot(cfg.DeepCopy())
	r.s.providerMgr.SetConfig(cfg.DeepCopy())
	return r.s.liveConfig()
}

func descGen(desc string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(desc, "gen-"))
	if err != nil {
		return -1
	}
	return n
}

type mg6SnapView struct {
	model     string
	desc      string
	maxAgents int
	maxTokens int
}

func snapshotViewOf(c *config.Config) mg6SnapView {
	if c == nil {
		return mg6SnapView{}
	}
	return mg6SnapView{
		model:     c.Tools.Agent.Model,
		desc:      c.Teams.Definitions["qa-pair"].Description,
		maxAgents: c.Orchestrator.Pool.MaxTotalAgents,
		maxTokens: c.ContextCompression.MaxTokens,
	}
}

// mg6SnapTracker records every published *config.Config pointer and the field
// values seen when first observed, proving snapshots are never mutated in place.
type mg6SnapTracker struct {
	mu   sync.Mutex
	seen map[*config.Config]mg6SnapView
	bad  string
}

func (tr *mg6SnapTracker) check(c *config.Config) {
	v := snapshotViewOf(c)
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if c == nil {
		tr.bad = "observed nil live snapshot"
		return
	}
	if tr.seen == nil {
		tr.seen = make(map[*config.Config]mg6SnapView)
	}
	if prev, ok := tr.seen[c]; ok && prev != v {
		tr.bad = fmt.Sprintf("snapshot %p changed between reads: %+v vs %+v", c, prev, v)
		return
	}
	tr.seen[c] = v
}

func (tr *mg6SnapTracker) verifyAll() string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	if tr.bad != "" {
		return tr.bad
	}
	for ptr, want := range tr.seen {
		if got := snapshotViewOf(ptr); got != want {
			return fmt.Sprintf("published snapshot %p mutated after Store: recorded %+v now %+v", ptr, want, got)
		}
	}
	return ""
}

type splitBrainHarness struct {
	r         *liveConfigTestRig
	cmdCtx    core.Context
	projFile  string
	localFile string
	tracker   *mg6SnapTracker
	errCh     chan error
	initMax   int
	initDesc  int
}

func (h *splitBrainHarness) reportErr(err error) {
	if err == nil {
		return
	}
	select {
	case h.errCh <- err:
	default:
	}
}

func (h *splitBrainHarness) externalReloadWriter() {
	for i := 1; i <= 30; i++ {
		doc := map[string]any{"orchestrator": map[string]any{"pool": map[string]any{"max_total_agents": 100 + i}}}
		if err := atomicWriteYAMLDoc(h.projFile, doc); err != nil {
			h.reportErr(fmt.Errorf("write project layer #%d: %w", i, err))
			return
		}
		if err := h.cmdCtx.ReloadConfigFunc(); err != nil {
			h.reportErr(fmt.Errorf("ReloadConfigFunc #%d: %w", i, err))
			return
		}
	}
}

func (h *splitBrainHarness) watcherReloadWriter() {
	for i := 1; i <= 30; i++ {
		doc := map[string]any{
			"context_compression": map[string]any{"max_tokens": 12000 + i},
			"teams": map[string]any{
				"definitions": map[string]any{
					"qa-pair": map[string]any{
						"main":        map[string]any{"model": "m-b1"},
						"description": fmt.Sprintf("gen-%04d", i),
					},
				},
			},
		}
		if err := atomicWriteYAMLDoc(h.localFile, doc); err != nil {
			h.reportErr(fmt.Errorf("write local layer #%d: %w", i, err))
			return
		}
		cfg, rep, err := h.r.cl.LoadWithReport()
		if err != nil || !cleanMG6LoadReport(rep) || cfg == nil {
			h.reportErr(fmt.Errorf("watcher LoadWithReport #%d failed on atomic rename write: err=%v report=%+v", i, err, rep))
			return
		}
		// Exact inner pipeline of applyReloadedConfig (watcher consumer on loop).
		if err := h.r.s.applyLiveConfigSnapshot(cfg, keepSessionSelection()); err != nil {
			h.reportErr(fmt.Errorf("watcher applyLiveConfigSnapshot #%d: %w", i, err))
			return
		}
	}
}

func (h *splitBrainHarness) checkIntMonotonic(key string, got int, last *int) bool {
	if got < *last {
		h.reportErr(fmt.Errorf("%s regressed: got %d, previous %d", key, got, *last))
		return false
	}
	*last = got
	return true
}

func (h *splitBrainHarness) readerLiveSnapshot(done <-chan struct{}) {
	lastMax, lastDesc := h.initMax, h.initDesc
	for {
		select {
		case <-done:
			return
		default:
		}
		c := h.r.s.liveConfig()
		h.tracker.check(c)
		if c == nil {
			h.reportErr(fmt.Errorf("liveConfig() returned nil"))
			return
		}
		d := c.Teams.Definitions["qa-pair"].Description
		maxOK := h.checkIntMonotonic("live.max_total_agents", c.Orchestrator.Pool.MaxTotalAgents, &lastMax)
		descOK := h.checkIntMonotonic("live.qa-pair.description", descGen(d), &lastDesc)
		if !maxOK || !descOK {
			return
		}
		runtime.Gosched()
	}
}

func (h *splitBrainHarness) readerPoolAndOrch(done <-chan struct{}) {
	lastPoolMax, lastOrchDesc := h.initMax, h.initDesc
	for {
		select {
		case <-done:
			return
		default:
		}
		pc := h.r.pool.GoaConfig()
		oc := h.r.s.orchAdapter.liveCfg()
		h.tracker.check(pc)
		h.tracker.check(oc)
		if pc == nil || oc == nil {
			h.reportErr(fmt.Errorf("nil pool/orch live config: pool=%v orch=%v", pc != nil, oc != nil))
			return
		}
		pm := pc.Orchestrator.Pool.MaxTotalAgents
		if !h.checkIntMonotonic("pool.max_total_agents", pm, &lastPoolMax) {
			return
		}
		od := descGen(oc.Teams.Definitions["qa-pair"].Description)
		if !h.checkIntMonotonic("orch.qa-pair.description", od, &lastOrchDesc) {
			return
		}
		runtime.Gosched()
	}
}

func (h *splitBrainHarness) readerTeamAndGetter(done <-chan struct{}) {
	lastTeamDesc, lastGetMax := h.initDesc, h.initMax
	for {
		select {
		case <-done:
			return
		default:
		}
		def, ok := h.r.s.teamManager.Resolve("qa-pair")
		if !ok {
			h.reportErr(fmt.Errorf("teamManager.Resolve(qa-pair) missing defined team"))
			return
		}
		td := descGen(def.Description)
		if !h.checkIntMonotonic("team.qa-pair.description", td, &lastTeamDesc) {
			return
		}
		raw, err := h.cmdCtx.GetConfigKeyFunc("orchestrator.pool.max_total_agents")
		if err != nil {
			h.reportErr(fmt.Errorf("GetConfigKeyFunc max_total_agents: %w", err))
			return
		}
		gm, aerr := strconv.Atoi(strings.TrimSpace(raw))
		if aerr != nil {
			h.reportErr(fmt.Errorf("GetConfigKeyFunc max_total_agents returned non-int %q: %v", raw, aerr))
			return
		}
		if !h.checkIntMonotonic("get.max_total_agents", gm, &lastGetMax) {
			return
		}
		runtime.Gosched()
	}
}

func waitClosedOrFatal(t *testing.T, ch <-chan struct{}, timeout time.Duration, label string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(timeout):
		t.Fatalf("timeout waiting for %s after %s", label, timeout)
	}
}

func drainMG6Errors(t *testing.T, ch <-chan error) {
	t.Helper()
	for err := range ch {
		t.Errorf("concurrent error: %v", err)
	}
	if t.Failed() {
		t.FailNow()
	}
}

func verifyBrokenReloadKeepsLastGood(t *testing.T, h *splitBrainHarness) {
	t.Helper()
	lastGood := h.r.s.liveConfig()
	werr := os.WriteFile(h.projFile, []byte("{{{{: [broken\n"), 0o644)
	assertTrueCLI(t, werr == nil, "write broken yaml: %v", werr)
	relErr := h.cmdCtx.ReloadConfigFunc()
	assertTrueCLI(t, relErr != nil, "broken reload unexpectedly succeeded")
	assertTrueCLI(t, h.r.s.liveConfig() == lastGood, "broken reload replaced liveConfig snapshot")
	assertTrueCLI(t, h.r.pool.GoaConfig() == lastGood, "broken reload replaced pool snapshot")
}

func verifyFinalSplitBrainConvergence(t *testing.T, h *splitBrainHarness) {
	t.Helper()
	finalProj := map[string]any{"orchestrator": map[string]any{"pool": map[string]any{"max_total_agents": 130}}}
	assertTrueCLI(t, atomicWriteYAMLDoc(h.projFile, finalProj) == nil, "write final project yaml")
	assertTrueCLI(t, h.cmdCtx.ReloadConfigFunc() == nil, "final convergence reload failed")

	live := h.r.s.liveConfig()
	assertTrueCLI(t, live == h.r.pool.GoaConfig(), "pool.GoaConfig != s.liveConfig pointer")
	assertTrueCLI(t, h.r.s.orchAdapter.liveCfg() == live, "orchAdapter.liveCfg != s.liveConfig pointer")
	assertTrueCLI(t, live.Orchestrator.Pool.MaxTotalAgents == 130, "live maxAgents=%d want 130", live.Orchestrator.Pool.MaxTotalAgents)
	assertTrueCLI(t, live.ContextCompression.MaxTokens == 12030, "live maxTokens=%d want 12030", live.ContextCompression.MaxTokens)
	assertTrueCLI(t, live.Teams.Definitions["qa-pair"].Description == "gen-0030", "live team desc mismatch")

	teamDef, teamOK := h.r.s.teamManager.Resolve("qa-pair")
	assertTrueCLI(t, teamOK && teamDef.Description == "gen-0030", "teamManager desc = %q (ok=%v)", teamDef.Description, teamOK)
	getMax, getMaxErr := h.cmdCtx.GetConfigKeyFunc("orchestrator.pool.max_total_agents")
	assertTrueCLI(t, getMaxErr == nil && getMax == "130", "GetConfigKeyFunc max = %q err %v", getMax, getMaxErr)
	getTok, getTokErr := h.cmdCtx.GetConfigKeyFunc("context_compression.max_tokens")
	assertTrueCLI(t, getTokErr == nil && getTok == "12030", "GetConfigKeyFunc tokens = %q err %v", getTok, getTokErr)
	getDesc, getDescErr := h.cmdCtx.GetConfigKeyFunc("teams.definitions.qa-pair.description")
	assertTrueCLI(t, getDescErr == nil && getDesc == "gen-0030", "GetConfigKeyFunc desc = %q err %v", getDesc, getDescErr)
	assertTrueCLI(t, h.tracker.verifyAll() == "", "snapshot immutability violated: %s", h.tracker.verifyAll())
}

func TestExternalReloadUpdatesAllLiveConsumersWithoutSplitBrain(t *testing.T) {
	r := newLiveConfigTestRig(t)
	startRigTUICommandLoop(t, r.s)
	projDoc := map[string]any{"orchestrator": map[string]any{"pool": map[string]any{"max_total_agents": 100}}}
	localDoc := map[string]any{
		"context_compression": map[string]any{"max_tokens": 12000},
		"teams": map[string]any{
			"definitions": map[string]any{
				"qa-pair": map[string]any{"main": map[string]any{"model": "m-b1"}, "description": "gen-0000"},
			},
		},
	}
	initCfg := seedRigCascadeFromDisk(t, r, projDoc, localDoc)
	assertTrueCLI(t, initCfg.Orchestrator.Pool.MaxTotalAgents == 100, "baseline maxAgents=%d", initCfg.Orchestrator.Pool.MaxTotalAgents)
	assertTrueCLI(t, initCfg.ContextCompression.MaxTokens == 12000, "baseline maxTokens=%d", initCfg.ContextCompression.MaxTokens)
	assertTrueCLI(t, descGen(initCfg.Teams.Definitions["qa-pair"].Description) == 0, "baseline team description not applied")

	h := &splitBrainHarness{
		r:         r,
		cmdCtx:    r.commandContext(),
		projFile:  filepath.Join(r.projDir, ".goa", "config.yaml"),
		localFile: filepath.Join(r.projDir, ".goa", "config.local.yaml"),
		tracker:   &mg6SnapTracker{},
		errCh:     make(chan error, 64),
		initMax:   initCfg.Orchestrator.Pool.MaxTotalAgents,
		initDesc:  descGen(initCfg.Teams.Definitions["qa-pair"].Description),
	}
	runSplitBrainConcurrentPhase(t, h)
	drainMG6Errors(t, h.errCh)
	verifyBrokenReloadKeepsLastGood(t, h)
	verifyFinalSplitBrainConvergence(t, h)
}

func runSplitBrainConcurrentPhase(t *testing.T, h *splitBrainHarness) {
	t.Helper()
	readersDone := make(chan struct{})
	var rwg sync.WaitGroup
	rwg.Add(3)
	go func() { defer rwg.Done(); h.readerLiveSnapshot(readersDone) }()
	go func() { defer rwg.Done(); h.readerPoolAndOrch(readersDone) }()
	go func() { defer rwg.Done(); h.readerTeamAndGetter(readersDone) }()

	var wwg sync.WaitGroup
	wwg.Add(2)
	go func() { defer wwg.Done(); h.externalReloadWriter() }()
	go func() { defer wwg.Done(); h.watcherReloadWriter() }()

	writersDone := make(chan struct{})
	go func() { wwg.Wait(); close(writersDone) }()
	waitClosedOrFatal(t, writersDone, 30*time.Second, "concurrent external reload writers")
	close(readersDone)
	readersExited := make(chan struct{})
	go func() { rwg.Wait(); close(readersExited) }()
	waitClosedOrFatal(t, readersExited, 10*time.Second, "live consumer readers exit")
	close(h.errCh)
}

// mg6BlockingStreamProvider blocks the model stream on a channel until released,
// holding an agent turn in active streaming state deterministically.
type mg6BlockingStreamProvider struct {
	api         agentprovider.Api
	started     chan struct{}
	release     chan struct{}
	startOnce   sync.Once
	releaseOnce sync.Once
}

func (p *mg6BlockingStreamProvider) API() agentprovider.Api { return p.api }

func (p *mg6BlockingStreamProvider) releaseStream() {
	p.releaseOnce.Do(func() { close(p.release) })
}

func (p *mg6BlockingStreamProvider) Stream(_ agentprovider.Model, _ agentprovider.Context, _ agentprovider.StreamOptions) (*agentprovider.AssistantMessageEventStream, error) {
	result := agentprovider.NewAssistantMessageEventStream(64)
	p.startOnce.Do(func() { close(p.started) })
	go func() {
		<-p.release
		result.Push(agentprovider.AssistantMessageEvent{Type: agentprovider.EventTextStart, ContentIndex: 0})
		result.Push(agentprovider.AssistantMessageEvent{Type: agentprovider.EventTextDelta, ContentIndex: 0, Delta: "done"})
		result.Push(agentprovider.AssistantMessageEvent{Type: agentprovider.EventTextEnd, ContentIndex: 0})
		result.End(&agentprovider.AssistantMessage{
			Content:    []agentprovider.ContentBlock{{Type: agentprovider.ContentBlockText, Text: "done"}},
			StopReason: agentprovider.StopReasonEndTurn,
		})
	}()
	return result, nil
}

func (p *mg6BlockingStreamProvider) StreamSimple(_ agentprovider.Model, _ agentprovider.Context, _ agentprovider.SimpleStreamOptions) (*agentprovider.AssistantMessageEventStream, error) {
	return p.Stream(agentprovider.Model{}, agentprovider.Context{}, agentprovider.StreamOptions{})
}

var mg6BlockingAPICounter atomic.Int64

type goaExecRes struct {
	out string
	err error
}

func runGoaToolCmdAsync(tool *core.GoaCommandTool, cmd string, ch chan<- goaExecRes) {
	out, err := tool.Execute(cmd)
	ch <- goaExecRes{out: out, err: err}
}

func waitGoaExecRes(t *testing.T, ch <-chan goaExecRes, label string) goaExecRes {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(3 * time.Second):
		t.Fatalf("deadlock: %s did not complete within 3s", label)
	}
	return goaExecRes{}
}

type midTurnFixture struct {
	r        *liveConfigTestRig
	bp       *mg6BlockingStreamProvider
	am       *core.AgentManager
	turnCtx  context.Context
	turnDone chan error
}

func setupMidTurnFixture(t *testing.T) *midTurnFixture {
	t.Helper()
	r := newGoaToolLiveTestRig(t)
	seedRigCascadeFromDisk(t, r, nil, nil)

	bp := &mg6BlockingStreamProvider{
		api:     agentprovider.Api(fmt.Sprintf("mg6-midturn-%d", mg6BlockingAPICounter.Add(1))),
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	agentprovider.RegisterApiProvider(bp)
	t.Cleanup(bp.releaseStream)

	cfg := r.s.liveConfig().DeepCopy()
	am := core.NewAgentManager(cfg, nil, nil, core.NewSessionState(cfg.DefaultModeState()), event.MakeBus(64, 64, 64, 64), r.projDir)
	mdl := agentprovider.Model{ID: "m-a1", Name: "m-a1", Api: bp.api, Provider: agentprovider.ProviderCustom}
	if _, err := am.StartSession(mdl, agentprovider.StreamOptions{}, "sys", nil, cfg); err != nil {
		t.Fatalf("StartSession fake provider: %v", err)
	}
	r.s.agentMgr = am
	r.am = am
	startRigTUICommandLoop(t, r.s)
	_ = New(r.s)

	turnCtx, turnCancel := context.WithCancel(context.Background())
	t.Cleanup(turnCancel)
	f := &midTurnFixture{r: r, bp: bp, am: am, turnCtx: turnCtx, turnDone: make(chan error, 1)}
	go func() { f.turnDone <- am.CurrentAgent().Run(turnCtx, "say done") }()

	select {
	case <-bp.started:
	case <-time.After(2 * time.Second):
		t.Fatal("model turn did not reach blocked provider stream within 2s")
	}
	assertTrueCLI(t, am.IsBusy(), "agent must be busy while provider stream is channel-blocked")
	return f
}

func (f *midTurnFixture) assertTurnStillStreaming(t *testing.T) {
	t.Helper()
	assertTrueCLI(t, f.turnCtx.Err() == nil, "turn context cancelled by config set/help: %v", f.turnCtx.Err())
	select {
	case turnErr := <-f.turnDone:
		t.Fatalf("model turn ended prematurely before stream release (err=%v)", turnErr)
	default:
	}
	assertTrueCLI(t, f.am.IsBusy(), "agent must still be busy after mid-turn config set/help")
}

func TestConfigSetDuringActiveModelTurnCompletesWithoutDeadlock(t *testing.T) {
	f := setupMidTurnFixture(t)
	r := f.r

	setCh := make(chan goaExecRes, 1)
	helpCh := make(chan goaExecRes, 1)
	go runGoaToolCmdAsync(r.s.goaTool, `{"command_string":"/config:set tools.agent.model m-a2"}`, setCh)
	go runGoaToolCmdAsync(r.s.goaTool, `{"command_string":"/help"}`, helpCh)

	setRes := waitGoaExecRes(t, setCh, "goa tool /config:set during active turn")
	helpRes := waitGoaExecRes(t, helpCh, "goa tool /help during active turn")
	assertTrueCLI(t, setRes.err == nil, "/config:set mid-turn err: %v out=%q", setRes.err, setRes.out)
	assertTrueCLI(t, strings.Contains(setRes.out, "m-a2"), "/config:set confirmation missing value: %q", setRes.out)
	assertTrueCLI(t, helpRes.err == nil, "/help mid-turn err: %v out=%q", helpRes.err, helpRes.out)
	assertTrueCLI(t, strings.Contains(helpRes.out, "Commands:"), "/help mid-turn output: %q", helpRes.out)

	f.assertTurnStillStreaming(t)
	live := r.s.liveConfig()
	assertTrueCLI(t, live.Tools.Agent.Model == "m-a2", "live tools.agent.model = %q, want m-a2", live.Tools.Agent.Model)
	assertTrueCLI(t, r.pool.GoaConfig() == live, "pool snapshot pointer differs after mid-turn set")
	got, getErr := r.commandContext().GetConfigKeyFunc("tools.agent.model")
	assertTrueCLI(t, getErr == nil, "GetConfigKeyFunc err: %v", getErr)
	assertTrueCLI(t, got == "m-a2", "GetConfigKeyFunc = %q, want m-a2", got)

	f.bp.releaseStream()
	select {
	case runErr := <-f.turnDone:
		assertTrueCLI(t, runErr == nil, "turn Run returned error: %v", runErr)
	case <-time.After(3 * time.Second):
		t.Fatal("model turn did not finish within 3s after stream release")
	}
	assertTrueCLI(t, f.turnCtx.Err() == nil, "turn context cancelled unexpectedly: %v", f.turnCtx.Err())
	assertTrueCLI(t, !f.am.IsBusy(), "agent still busy after Run returned")
}

type concurrentStress50 struct {
	r              *liveConfigTestRig
	cmdCtx         core.Context
	projFile       string
	errCh          chan error
	watcherApplied atomic.Int32
	watcherSkipped atomic.Int32
}

func (w *concurrentStress50) reportErr(err error) {
	select {
	case w.errCh <- err:
	default:
	}
}

func (w *concurrentStress50) setViaGoaTool50() {
	models := []string{"m-a1", "m-a2"}
	for i := 0; i < 50; i++ {
		cmd := fmt.Sprintf("/config:set tools.agent.model %s", models[i%2])
		out, err := w.r.s.goaTool.Execute(cmd)
		if err != nil {
			w.reportErr(fmt.Errorf("goa tool /config:set #%d failed: %w (out=%q)", i, err, out))
			return
		}
	}
}

func (w *concurrentStress50) setViaStrictCB50() {
	levels := []string{"low", "high"}
	for i := 0; i < 50; i++ {
		if err := w.cmdCtx.SetConfigKeyFunc("thinking_levels.coder", levels[i%2]); err != nil {
			w.reportErr(fmt.Errorf("SetConfigKeyFunc thinking_levels.coder #%d failed: %w", i, err))
			return
		}
	}
}

func (w *concurrentStress50) reloadFromDiskWithExtWrites50() {
	for i := 0; i < 50; i++ {
		doc := map[string]any{"orchestrator": map[string]any{"pool": map[string]any{"max_total_agents": 300 + i}}}
		if err := atomicWriteYAMLDoc(w.projFile, doc); err != nil {
			w.reportErr(fmt.Errorf("external atomic project write #%d: %w", i, err))
			return
		}
		if err := w.cmdCtx.ReloadConfigFunc(); err != nil {
			w.reportErr(fmt.Errorf("ReloadConfigFunc #%d failed: %w", i, err))
			return
		}
	}
}

func (w *concurrentStress50) watcherReloadOnLoop50() {
	for i := 0; i < 50; i++ {
		// Mirror ConfigWatcher (config/watcher.go): load off-loop, skip partial
		// reads that report dropped/fallback layers, apply on command loop.
		cfg, rep, err := w.r.cl.LoadWithReport()
		if err != nil || !cleanMG6LoadReport(rep) || cfg == nil {
			w.watcherSkipped.Add(1)
			continue
		}
		if err := w.r.s.applyLiveConfigSnapshot(cfg, keepSessionSelection()); err != nil {
			w.reportErr(fmt.Errorf("watcher applyLiveConfigSnapshot #%d failed: %w", i, err))
			return
		}
		w.watcherApplied.Add(1)
	}
}

func TestConcurrentConfigSetAndWatcherReload50IterationsNoSplitBrain(t *testing.T) {
	r := newGoaToolLiveTestRig(t)
	startRigTUICommandLoop(t, r.s)
	seedRigCascadeFromDisk(t, r, nil, nil)
	_ = New(r.s)

	w := &concurrentStress50{
		r:        r,
		cmdCtx:   r.commandContext(),
		projFile: filepath.Join(r.projDir, ".goa", "config.yaml"),
		errCh:    make(chan error, 64),
	}

	startGate := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); <-startGate; w.setViaGoaTool50() }()
	go func() { defer wg.Done(); <-startGate; w.setViaStrictCB50() }()
	go func() { defer wg.Done(); <-startGate; w.reloadFromDiskWithExtWrites50() }()
	go func() { defer wg.Done(); <-startGate; w.watcherReloadOnLoop50() }()

	allDone := make(chan struct{})
	go func() {
		close(startGate)
		wg.Wait()
		close(allDone)
	}()
	waitClosedOrFatal(t, allDone, 60*time.Second, "50-iteration concurrent set/reload workers")
	close(w.errCh)
	for err := range w.errCh {
		t.Errorf("concurrent stress error: %v", err)
	}
	if t.Failed() {
		t.FailNow()
	}
	t.Logf("50-iteration stress stats: watcherApplied=%d watcherSkipped=%d", w.watcherApplied.Load(), w.watcherSkipped.Load())
	assertTrueCLI(t, w.watcherApplied.Load() > 0, "watcher reload loop never applied a snapshot (applied=%d skipped=%d)",
		w.watcherApplied.Load(), w.watcherSkipped.Load())

	// Quiesced convergence: reload disk and assert zero split-brain.
	assertTrueCLI(t, w.cmdCtx.ReloadConfigFunc() == nil, "final ReloadConfigFunc after stress failed")
	live := r.s.liveConfig()
	disk, rep, err := r.cl.LoadWithReport()
	assertTrueCLI(t, err == nil && cleanMG6LoadReport(rep) && disk != nil, "final disk cascade load failed: err=%v", err)

	assertTrueCLI(t, live == r.pool.GoaConfig() && r.s.orchAdapter.liveCfg() == live,
		"final live snapshot pointer split: live=%p pool=%p orch=%p", live, r.pool.GoaConfig(), r.s.orchAdapter.liveCfg())
	assertTrueCLI(t, live.Tools.Agent.Model == disk.Tools.Agent.Model &&
		live.ThinkingLevels.Coder == disk.ThinkingLevels.Coder &&
		live.Orchestrator.Pool.MaxTotalAgents == disk.Orchestrator.Pool.MaxTotalAgents,
		"final live snapshot diverges from disk cascade: live=(agent=%q coderThink=%q maxA=%d) disk=(agent=%q coderThink=%q maxA=%d)",
		live.Tools.Agent.Model, live.ThinkingLevels.Coder, live.Orchestrator.Pool.MaxTotalAgents,
		disk.Tools.Agent.Model, disk.ThinkingLevels.Coder, disk.Orchestrator.Pool.MaxTotalAgents)

	getModel, getModelErr := w.cmdCtx.GetConfigKeyFunc("tools.agent.model")
	getCoder, getCoderErr := w.cmdCtx.GetConfigKeyFunc("thinking_levels.coder")
	assertTrueCLI(t, getModelErr == nil && getCoderErr == nil &&
		getModel == live.Tools.Agent.Model && getCoder == live.ThinkingLevels.Coder,
		"GetConfigKeyFunc diverges from live snapshot: model=%q coder=%q errs=%v/%v", getModel, getCoder, getModelErr, getCoderErr)
}
