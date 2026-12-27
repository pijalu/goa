// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/core/orchestrator"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
	"github.com/pijalu/goa/multiagent"
)

type snapRecordedTurn struct {
	Role          string
	Model         string
	Provider      string
	Thinking      string
	Prompt        string
	Tools         []string
	ContextWindow int
	MaxTokens     int
}

type snapBuilt struct {
	cfg   config.OrchestratorConfig
	rt    *orchestrator.Runtime
	runID string
}

// snapTestBuilder mirrors OrchestratorAdapter.NewRuntime: it builds a real
// orchestrator.Runtime backed by a real FileEventStore and a pool built from
// the passed oCfg, with an in-process fake AgentFactory that records the exact
// role configuration each turn executes with.
type snapTestBuilder struct {
	mu    sync.Mutex
	built []snapBuilt
	turns []snapRecordedTurn
}

func (b *snapTestBuilder) NewRuntime(oCfg config.OrchestratorConfig, rootDir string) (*orchestrator.Runtime, error) {
	b.mu.Lock()
	runID := fmt.Sprintf("run-built-%d", len(b.built)+1)
	b.mu.Unlock()

	factory := func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		rcfg := oCfg.Roles[role]
		h := orchestrator.NewAgentHandle("", role, model)
		h.Provider = rcfg.Provider
		h.Thinking = rcfg.ThinkingLevel
		h.Run = func(_ context.Context, _ string) error {
			b.mu.Lock()
			b.turns = append(b.turns, snapRecordedTurn{
				Role:          role,
				Model:         model,
				Provider:      rcfg.Provider,
				Thinking:      rcfg.ThinkingLevel,
				Prompt:        rcfg.Prompt,
				Tools:         append([]string(nil), rcfg.AllowedTools...),
				ContextWindow: rcfg.ContextWindow,
				MaxTokens:     rcfg.MaxTokens,
			})
			b.mu.Unlock()
			h.AppendMessage("snapshot result from " + role)
			return nil
		}
		return h, nil
	}
	pool := orchestrator.NewBoundedAgentPool(oCfg, factory)
	store := orchestrator.NewFileEventStore(rootDir, runID)
	rt, err := orchestrator.NewRuntime(oCfg, pool, store, rootDir)
	if err != nil {
		return nil, err
	}
	rt.SetIDGenerator(func() string { return runID })

	b.mu.Lock()
	b.built = append(b.built, snapBuilt{cfg: oCfg.Clone(), rt: rt, runID: runID})
	b.mu.Unlock()
	return rt, nil
}

func (b *snapTestBuilder) snapshotBuilt() []snapBuilt {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]snapBuilt, len(b.built))
	copy(out, b.built)
	return out
}

func (b *snapTestBuilder) resetRecords() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.built = nil
	b.turns = nil
}

func (b *snapTestBuilder) turnsByRole() map[string]snapRecordedTurn {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make(map[string]snapRecordedTurn, len(b.turns))
	for _, t := range b.turns {
		out[t.Role] = t
	}
	return out
}

func templateTestConfig() *config.Config {
	roles := map[string]config.OrchestratorRole{
		"worker": {
			Model:         "model-worker-v1",
			Provider:      "prov-worker",
			AllowedTools:  []string{"read", "write"},
			ContextWindow: 100000,
			MaxTokens:     4000,
			ThinkingLevel: "xhigh",
			Prompt:        "WORKER ORIGINAL PROMPT",
		},
		"reviewer": {
			Model:         "model-rev-v1",
			Provider:      "prov-reviewer",
			AllowedTools:  []string{"read"},
			ContextWindow: 200000,
			MaxTokens:     3000,
			ThinkingLevel: "high",
			Prompt:        "REVIEWER ORIGINAL PROMPT",
		},
	}
	return &config.Config{
		ActiveModel:    "session-active-model",
		ActiveProvider: "session-active-provider",
		Orchestrator: config.OrchestratorConfig{
			Roles: map[string]config.OrchestratorRole{
				"legacy-role": {Model: "legacy-global-model", Provider: "legacy-provider"},
			},
			Templates: map[string]config.OrchestratorTemplate{
				"review-tmpl": {Topology: "fanout", Roles: roles},
			},
			DefaultTemplate: "review-tmpl",
			Pool:            config.OrchestratorPoolConfig{MaxTotalAgents: 4},
			Defaults: config.OrchestratorDefaultsConfig{
				Topology:        "fanout",
				RunTimeout:      "30s",
				ActivityTimeout: "5s",
			},
		},
	}
}

func templateExpectedRoles(cfg *config.Config) map[string]config.OrchestratorRole {
	return cfg.Orchestrator.Templates["review-tmpl"].Roles
}

func waitSnapRuntimeDone(t *testing.T, rt *orchestrator.Runtime) {
	t.Helper()
	select {
	case <-rt.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("orchestration runtime did not finish within 5s")
	}
}

// startTemplateNewRun starts a real new run through OrchestrateCommand with the
// literal :template: marker and returns its persisted run ID and run_started event.
func startTemplateNewRun(t *testing.T, cfg *config.Config, rootDir string) (string, orchestrator.Event, *snapTestBuilder) {
	t.Helper()
	b := &snapTestBuilder{}
	cmd := &commands.OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: rootDir}
	err := cmd.Run(core.Context{Config: cfg}, []string{":template:review-tmpl", "objective=build the artifact", "name=orig.otter"})
	if err != nil {
		t.Fatalf("start new template run: %v", err)
	}
	built := b.snapshotBuilt()
	if len(built) != 1 {
		t.Fatalf("expected 1 built runtime, got %d", len(built))
	}
	rt := built[0].rt
	waitSnapRuntimeDone(t, rt)

	runID := built[0].runID
	store := orchestrator.NewFileEventStore(rootDir, runID)
	events, err := store.Replay()
	if err != nil || len(events) == 0 {
		t.Fatalf("Replay new run events: %v (len=%d)", err, len(events))
	}
	if events[0].Type != orchestrator.EventRunStarted {
		t.Fatalf("first persisted event = %s, want run_started", events[0].Type)
	}
	return runID, events[0], b
}

// seedUnfinishedRun clones a real persisted run_started record into a fresh
// crashed run directory (same provenance + resolved snapshot, NO run_finished)
// with an optional set of already-finished roles so resume skips only those.
func seedUnfinishedRun(t *testing.T, rootDir, runID string, runStarted orchestrator.Event, finishedRoles ...string) *orchestrator.FileEventStore {
	t.Helper()
	store := orchestrator.NewFileEventStore(rootDir, runID)
	startCopy := runStarted
	startCopy.RunID = runID
	startCopy.Seq = 0
	if err := store.Append(startCopy); err != nil {
		t.Fatalf("seed run_started: %v", err)
	}
	for i, role := range finishedRoles {
		agentID := fmt.Sprintf("%s-fin-%d", role, i+1)
		for _, ev := range []orchestrator.Event{
			{Type: orchestrator.EventAgentStarted, AgentID: agentID, Role: role, Model: "orig"},
			{Type: orchestrator.EventAgentMessage, AgentID: agentID, Role: role, Payload: map[string]any{"text": "prior " + role}},
			{Type: orchestrator.EventAgentFinished, AgentID: agentID, Role: role, Payload: map[string]any{"outcome": "ok", "text": "prior " + role}},
		} {
			ev.RunID = runID
			if err := store.Append(ev); err != nil {
				t.Fatalf("seed agent event: %v", err)
			}
		}
	}
	return store
}

func resumeInteractive(t *testing.T, ctx core.Context, rootDir, runID string, b *snapTestBuilder) (*orchestrator.Runtime, config.OrchestratorConfig) {
	t.Helper()
	before := len(b.snapshotBuilt())
	cmd := &commands.OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: rootDir}
	if err := cmd.Run(ctx, []string{"resume", "id=" + runID}); err != nil {
		t.Fatalf("interactive resume %s: %v", runID, err)
	}
	after := b.snapshotBuilt()
	if len(after) != before+1 {
		t.Fatalf("interactive resume built %d runtimes, want 1", len(after)-before)
	}
	rt := after[before].rt
	waitSnapRuntimeDone(t, rt)
	return rt, after[before].cfg
}

func resumeHeadless(t *testing.T, projectDir string, cfg *config.Config, runID string, b *snapTestBuilder) (*orchestrator.Runtime, config.OrchestratorConfig) {
	t.Helper()
	before := len(b.snapshotBuilt())
	subs := &subsystems{
		cfg:        cfg,
		projectDir: projectDir,
		orchActive: orchestrator.NewActiveRuntime(),
	}
	h := &HeadlessApp{subs: subs, opts: RuntimeOptions{Orchestrate: runID}, renderer: noopHeadlessRenderer{}}
	rt, err := h.startOrchestrate(context.Background(), runID, b)
	if err != nil {
		t.Fatalf("headless resume %s: %v", runID, err)
	}
	after := b.snapshotBuilt()
	if len(after) != before+1 {
		t.Fatalf("headless resume built %d runtimes, want 1", len(after)-before)
	}
	waitSnapRuntimeDone(t, rt)
	return rt, after[before].cfg
}

func decodeResolvedFromPayload(t *testing.T, p map[string]any) config.OrchestratorConfig {
	t.Helper()
	raw, ok := p[orchestrator.PayloadResolvedConfig]
	if !ok {
		t.Fatal("run_started payload missing resolved_config")
	}
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal resolved_config: %v", err)
	}
	var out config.OrchestratorConfig
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal resolved_config: %v", err)
	}
	return out
}

func TestOrchestrate_NewRunPersistsTemplateProvenanceAndResolvedConfig(t *testing.T) {
	projectDir := t.TempDir()
	rootDir := filepath.Join(projectDir, ".goa", "orchestrator")
	cfg := templateTestConfig()
	origRoles := templateExpectedRoles(cfg)
	wantTopology := "fanout"

	_, startEvt, _ := startTemplateNewRun(t, cfg, rootDir)
	runID := startEvt.RunID

	digest, resolved := assertPersistedProvenancePayload(t, startEvt.Payload, origRoles, wantTopology)
	assertReplayedSnapshotProvenance(t, rootDir, runID, origRoles, digest, resolved)
	assertLiveCatalogUnmutated(t, cfg, origRoles)
	assertLiveMutationNotLeaked(t, rootDir, runID, cfg)
}

func assertPersistedProvenancePayload(t *testing.T, p map[string]any, origRoles map[string]config.OrchestratorRole, wantTopology string) (string, config.OrchestratorConfig) {
	t.Helper()
	// Inspect raw persisted run_started payload fields.
	if p[orchestrator.PayloadConfigSource] != "template" {
		t.Errorf("config_source = %v, want template", p[orchestrator.PayloadConfigSource])
	}
	if p[orchestrator.PayloadTemplate] != "review-tmpl" {
		t.Errorf("template = %v, want review-tmpl", p[orchestrator.PayloadTemplate])
	}
	if v, ok := p[orchestrator.PayloadSnapshotVersion].(float64); !ok || int(v) != 1 {
		t.Errorf("snapshot_version = %v (%T), want 1", p[orchestrator.PayloadSnapshotVersion], p[orchestrator.PayloadSnapshotVersion])
	}
	digest, _ := p[orchestrator.PayloadConfigDigest].(string)
	if len(digest) != 64 {
		t.Errorf("config_digest = %q, want 64-char hex SHA-256", digest)
	}
	resolved := decodeResolvedFromPayload(t, p)
	assertPersistedResolvedConfig(t, resolved, origRoles, wantTopology)
	return digest, resolved
}

func assertPersistedResolvedConfig(t *testing.T, resolved config.OrchestratorConfig, origRoles map[string]config.OrchestratorRole, wantTopology string) {
	t.Helper()
	if !reflect.DeepEqual(resolved.Roles, origRoles) {
		t.Errorf("persisted resolved roles do not match template roles:\ngot  %+v\nwant %+v", resolved.Roles, origRoles)
	}
	if resolved.Defaults.Topology != wantTopology {
		t.Errorf("persisted resolved topology = %q, want %s", resolved.Defaults.Topology, wantTopology)
	}
	if len(resolved.Templates) != 0 || resolved.DefaultTemplate != "" {
		t.Errorf("persisted resolved config should omit template catalog: templates=%v default=%q", resolved.Templates, resolved.DefaultTemplate)
	}
}

func assertReplayedSnapshotProvenance(t *testing.T, rootDir, runID string, origRoles map[string]config.OrchestratorRole, digest string, resolved config.OrchestratorConfig) {
	t.Helper()
	// Replayed snapshot exposes all provenance fields and deep copy.
	store := orchestrator.NewFileEventStore(rootDir, runID)
	snap, err := orchestrator.ReplaySnapshot(store)
	if err != nil {
		t.Fatalf("ReplaySnapshot: %v", err)
	}
	if snap.Source != "template" || snap.Template != "review-tmpl" || snap.SchemaVersion != 1 || snap.Digest != digest {
		t.Errorf("replayed provenance wrong: %+v", snap)
	}
	if snap.ResolvedConfig == nil || !reflect.DeepEqual(snap.ResolvedConfig.Roles, origRoles) {
		t.Fatalf("replayed ResolvedConfig mismatch: %+v", snap.ResolvedConfig)
	}
	if got := orchestrator.CanonicalConfigDigest(resolved); got != digest {
		t.Errorf("digest %q != canonical digest of persisted resolved config %q", digest, got)
	}
}

func assertLiveCatalogUnmutated(t *testing.T, cfg *config.Config, origRoles map[string]config.OrchestratorRole) {
	t.Helper()
	// Active session model/provider and live template catalog not mutated.
	if cfg.ActiveModel != "session-active-model" || cfg.ActiveProvider != "session-active-provider" {
		t.Errorf("active session model/provider changed: %s/%s", cfg.ActiveProvider, cfg.ActiveModel)
	}
	if !reflect.DeepEqual(cfg.Orchestrator.Templates["review-tmpl"].Roles, origRoles) {
		t.Errorf("template catalog mutated by run: %+v", cfg.Orchestrator.Templates["review-tmpl"].Roles)
	}
}

func assertLiveMutationNotLeaked(t *testing.T, rootDir, runID string, cfg *config.Config) {
	t.Helper()
	// Mutating live catalog after run does not mutate the already persisted snapshot.
	tmpl := cfg.Orchestrator.Templates["review-tmpl"]
	r := tmpl.Roles["worker"]
	r.Prompt = "MUTATED LIVE PROMPT"
	tmpl.Roles["worker"] = r
	cfg.Orchestrator.Templates["review-tmpl"] = tmpl
	again, err := orchestrator.ReplaySnapshot(orchestrator.NewFileEventStore(rootDir, runID))
	if err != nil || again.ResolvedConfig.Roles["worker"].Prompt != "WORKER ORIGINAL PROMPT" {
		t.Fatalf("live template mutation leaked into persisted run snapshot: %+v (err=%v)", again.ResolvedConfig, err)
	}
}

func TestOrchestrate_ResumeRestoresAfterTemplateEditInteractiveAndHeadless(t *testing.T) {
	projectDir := t.TempDir()
	rootDir := filepath.Join(projectDir, ".goa", "orchestrator")
	cfg := templateTestConfig()
	origRoles := templateExpectedRoles(cfg)

	_, startEvt, b := startTemplateNewRun(t, cfg, rootDir)

	// Edit template AND legacy global roles AND active session model.
	editedRoles := map[string]config.OrchestratorRole{
		"worker":   {Model: "edited-worker-model", Provider: "edited-prov", ThinkingLevel: "off", Prompt: "EDITED PROMPT", AllowedTools: []string{"bash"}},
		"new-role": {Model: "brand-new-model", Provider: "edited-prov"},
	}
	cfg.Orchestrator.Templates["review-tmpl"] = config.OrchestratorTemplate{Topology: "hub", Roles: editedRoles}
	cfg.Orchestrator.Roles = map[string]config.OrchestratorRole{"other": {Model: "other-model"}}
	cfg.Orchestrator.Defaults.Topology = "hub"
	cfg.ActiveModel = "edited-session-model"

	seedUnfinishedRun(t, rootDir, "run-edit-int", startEvt)
	seedUnfinishedRun(t, rootDir, "run-edit-head", startEvt)

	b.resetRecords()
	rtInt, cfgInt := resumeInteractive(t, core.Context{Config: cfg}, rootDir, "run-edit-int", b)
	turnsInt := b.turnsByRole()

	b.resetRecords()
	rtHead, cfgHead := resumeHeadless(t, projectDir, cfg, "run-edit-head", b)
	turnsHead := b.turnsByRole()

	assertResumedMatchesOriginal(t, rtInt, cfgInt, turnsInt, origRoles, "fanout")
	assertResumedMatchesOriginal(t, rtHead, cfgHead, turnsHead, origRoles, "fanout")

	if !reflect.DeepEqual(cfgInt.Roles, cfgHead.Roles) || cfgInt.Defaults.Topology != cfgHead.Defaults.Topology {
		t.Errorf("interactive and headless restored configs differ:\n%+v\n%+v", cfgInt, cfgHead)
	}
	if !reflect.DeepEqual(turnsInt, turnsHead) {
		t.Errorf("interactive and headless executed role bindings differ:\n%+v\n%+v", turnsInt, turnsHead)
	}

	// Both continued logs retain original provenance + snapshot data on replay.
	for _, id := range []string{"run-edit-int", "run-edit-head"} {
		snap, err := orchestrator.ReplaySnapshot(orchestrator.NewFileEventStore(rootDir, id))
		if err != nil {
			t.Fatalf("replay resumed log %s: %v", id, err)
		}
		if snap.Source != "template" || snap.Template != "review-tmpl" || snap.ResolvedConfig == nil ||
			!reflect.DeepEqual(snap.ResolvedConfig.Roles, origRoles) {
			t.Errorf("resumed log %s lost snapshot provenance/config: %+v", id, snap)
		}
	}
	assertOnlyExpectedRunDirs(t, rootDir, startEvt.RunID, "run-edit-int", "run-edit-head")
}

func TestOrchestrate_ResumeRestoresAfterTemplateDeletionInteractiveAndHeadless(t *testing.T) {
	projectDir := t.TempDir()
	rootDir := filepath.Join(projectDir, ".goa", "orchestrator")
	cfg := templateTestConfig()
	origRoles := templateExpectedRoles(cfg)

	_, startEvt, b := startTemplateNewRun(t, cfg, rootDir)

	// Delete selected template and clear default reference.
	delete(cfg.Orchestrator.Templates, "review-tmpl")
	cfg.Orchestrator.DefaultTemplate = ""
	cfg.Orchestrator.Templates["unrelated"] = config.OrchestratorTemplate{
		Topology: "hub",
		Roles:    map[string]config.OrchestratorRole{"x": {Model: "unrelated-model"}},
	}

	seedUnfinishedRun(t, rootDir, "run-del-int", startEvt, "worker") // worker already finished before crash
	seedUnfinishedRun(t, rootDir, "run-del-head", startEvt, "worker")

	b.resetRecords()
	rtInt, cfgInt := resumeInteractive(t, core.Context{Config: cfg}, rootDir, "run-del-int", b)
	turnsInt := b.turnsByRole()

	b.resetRecords()
	rtHead, cfgHead := resumeHeadless(t, projectDir, cfg, "run-del-head", b)
	turnsHead := b.turnsByRole()

	assertResumedMatchesOriginal(t, rtInt, cfgInt, turnsInt, origRoles, "fanout")
	assertResumedMatchesOriginal(t, rtHead, cfgHead, turnsHead, origRoles, "fanout")

	// Role "worker" finished before crash in fanout → skipped on resume; only reviewer runs.
	if _, ran := turnsInt["worker"]; ran {
		t.Errorf("previously finished worker role should be skipped on resume: %+v", turnsInt)
	}
	if !reflect.DeepEqual(turnsInt, turnsHead) {
		t.Errorf("interactive and headless post-deletion resume differ:\n%+v\n%+v", turnsInt, turnsHead)
	}
}

func assertResumedMatchesOriginal(t *testing.T, rt *orchestrator.Runtime, oCfg config.OrchestratorConfig, turns map[string]snapRecordedTurn, wantRoles map[string]config.OrchestratorRole, wantTopo string) {
	t.Helper()
	if !reflect.DeepEqual(oCfg.Roles, wantRoles) {
		t.Errorf("builder received wrong roles:\ngot  %+v\nwant %+v", oCfg.Roles, wantRoles)
	}
	if oCfg.Defaults.Topology != wantTopo {
		t.Errorf("builder received topology %q, want %q", oCfg.Defaults.Topology, wantTopo)
	}
	if rt.Topology() != orchestrator.Topology(wantTopo) {
		t.Errorf("runtime topology = %q, want %q", rt.Topology(), wantTopo)
	}
	if !reflect.DeepEqual(rt.Config().Roles, wantRoles) {
		t.Errorf("runtime Config().Roles not restored from snapshot")
	}
	for name, want := range wantRoles {
		got, ok := turns[name]
		if !ok {
			continue // role may legitimately be skipped if finished before crash
		}
		assertRecordedTurnMatchesRole(t, name, got, want)
	}
}

func assertRecordedTurnMatchesRole(t *testing.T, name string, got snapRecordedTurn, want config.OrchestratorRole) {
	t.Helper()
	if got.Model != want.Model || got.Provider != want.Provider || got.Thinking != want.ThinkingLevel {
		t.Errorf("executed role %q binding mismatch:\ngot  %+v\nwant %+v", name, got, want)
	}
	if got.Prompt != want.Prompt || !reflect.DeepEqual(got.Tools, want.AllowedTools) {
		t.Errorf("executed role %q binding mismatch:\ngot  %+v\nwant %+v", name, got, want)
	}
	if got.ContextWindow != want.ContextWindow || got.MaxTokens != want.MaxTokens {
		t.Errorf("executed role %q binding mismatch:\ngot  %+v\nwant %+v", name, got, want)
	}
}

func TestOrchestrate_ResumeOldLogsFallBackToCurrentConfigBothPaths(t *testing.T) {
	projectDir := t.TempDir()
	rootDir := filepath.Join(projectDir, ".goa", "orchestrator")
	cfg := templateTestConfig()
	// Change current global roles/topology to verify old logs use current roles.
	currentRoles := map[string]config.OrchestratorRole{
		"cur-a": {Model: "cur-model-a", Provider: "cur-prov", ThinkingLevel: "medium"},
		"cur-b": {Model: "cur-model-b", Provider: "cur-prov"},
	}
	cfg.Orchestrator.Roles = currentRoles
	cfg.Orchestrator.Defaults.Topology = "fanout"

	// Templates exist with default_template set, but old logs predate snapshots
	// and must keep legacy current-config resume semantics (not template selection).
	for _, id := range []string{"run-old-int", "run-old-head"} {
		store := orchestrator.NewFileEventStore(rootDir, id)
		if err := store.Append(orchestrator.Event{Type: orchestrator.EventRunStarted, RunID: id, Payload: map[string]any{
			"objective": "legacy objective", "topology": "pipeline", "name": "legacy.name",
		}}); err != nil {
			t.Fatalf("seed old run_started: %v", err)
		}
		snap, err := orchestrator.ReplaySnapshot(store)
		if err != nil || snap.ResolvedConfig != nil {
			t.Fatalf("old log should replay with nil ResolvedConfig: snap=%+v err=%v", snap, err)
		}
	}

	b := &snapTestBuilder{}
	rtInt, cfgInt := resumeInteractive(t, core.Context{Config: cfg}, rootDir, "run-old-int", b)
	_, cfgHead := resumeHeadless(t, projectDir, cfg, "run-old-head", b)

	if !reflect.DeepEqual(cfgInt.Roles, currentRoles) || cfgInt.Defaults.Topology != "pipeline" {
		t.Errorf("old-log interactive fallback wrong: %+v", cfgInt)
	}
	if !reflect.DeepEqual(cfgInt.Roles, cfgHead.Roles) || cfgInt.Defaults.Topology != cfgHead.Defaults.Topology {
		t.Errorf("old-log interactive and headless configs differ")
	}
	if rtInt.Topology() != orchestrator.TopologyPipeline {
		t.Errorf("old-log runtime topology = %q, want pipeline", rtInt.Topology())
	}
	// Current global config roles map was not mutated by topology override.
	if cfg.Orchestrator.Defaults.Topology != "fanout" {
		t.Errorf("resume mutated current global Defaults.Topology: %q", cfg.Orchestrator.Defaults.Topology)
	}
	assertOnlyExpectedRunDirs(t, rootDir, "run-old-int", "run-old-head")
}

type malformedSnapshotCase struct {
	name    string
	payload map[string]any
}

func malformedSnapshotCases() []malformedSnapshotCase {
	return []malformedSnapshotCase{
		{"corrupt resolved_config", map[string]any{"snapshot_version": float64(1), "resolved_config": "not-a-config"}},
		{"unsupported version", map[string]any{"snapshot_version": float64(99), "resolved_config": map[string]any{"roles": map[string]any{"w": map[string]any{"model": "m"}}}}},
		{"version missing resolved_config", map[string]any{"snapshot_version": float64(1)}},
	}
}

func TestOrchestrate_ResumeMalformedSnapshotFailsBothPathsWithoutBuilding(t *testing.T) {
	for _, tc := range malformedSnapshotCases() {
		t.Run(tc.name, func(t *testing.T) {
			runMalformedSnapshotCase(t, tc.payload)
		})
	}
}

func runMalformedSnapshotCase(t *testing.T, payload map[string]any) {
	t.Helper()
	projectDir := t.TempDir()
	rootDir := filepath.Join(projectDir, ".goa", "orchestrator")
	cfg := templateTestConfig()
	seedMalformedRun(t, rootDir, "run-bad-int", payload)
	seedMalformedRun(t, rootDir, "run-bad-head", payload)

	b := &snapTestBuilder{}
	cmd := &commands.OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: rootDir}
	errInt := cmd.Run(core.Context{Config: cfg}, []string{"resume", "id=run-bad-int"})
	if errInt == nil || !strings.Contains(errInt.Error(), "resume run-bad-int") {
		t.Errorf("interactive malformed resume error = %v, want explicit resume error", errInt)
	}

	errHead := runHeadlessMalformedResume(t, cfg, projectDir, "run-bad-head", b)
	if errHead == nil || !strings.Contains(errHead.Error(), "resume run-bad-head") {
		t.Errorf("headless malformed resume error = %v, want explicit resume error", errHead)
	}
	if len(b.snapshotBuilt()) != 0 {
		t.Errorf("NewRuntime was called %d times for malformed snapshot; must fail before runtime/agent creation", len(b.snapshotBuilt()))
	}
}

func seedMalformedRun(t *testing.T, rootDir, id string, payload map[string]any) {
	t.Helper()
	store := orchestrator.NewFileEventStore(rootDir, id)
	p := map[string]any{"objective": "obj", "topology": "fanout"}
	for k, v := range payload {
		p[k] = v
	}
	if err := store.Append(orchestrator.Event{Type: orchestrator.EventRunStarted, RunID: id, Payload: p}); err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func runHeadlessMalformedResume(t *testing.T, cfg *config.Config, projectDir, runID string, b *snapTestBuilder) error {
	t.Helper()
	subs := &subsystems{cfg: cfg, projectDir: projectDir, orchActive: orchestrator.NewActiveRuntime()}
	h := &HeadlessApp{subs: subs, opts: RuntimeOptions{Orchestrate: runID}, renderer: noopHeadlessRenderer{}}
	_, err := h.startOrchestrate(context.Background(), runID, b)
	return err
}

func assertOnlyExpectedRunDirs(t *testing.T, rootDir string, want ...string) {
	t.Helper()
	runs, err := orchestrator.ListRuns(rootDir)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	gotIDs := make(map[string]bool, len(runs))
	for _, r := range runs {
		gotIDs[r.RunID] = true
	}
	wantSet := make(map[string]bool, len(want))
	for _, id := range want {
		wantSet[id] = true
	}
	if !reflect.DeepEqual(gotIDs, wantSet) {
		t.Errorf("run dirs = %v, want %v (resume must not fork runs)", gotIDs, wantSet)
	}
}

// TestOrchestratorAdapter_RestoredSnapshotBindingsReachPoolAndHandles proves
// through the real OrchestratorAdapter + multiagent.AgentPool wiring that a
// restored snapshot's provider, model, thinking level, prompt, and tools reach
// StreamOptionsForRole, ProviderModelFactory, multiagent.AgentConfig, and the
// effective orchestrator AgentHandle — even after the template is deleted.
func TestOrchestratorAdapter_RestoredSnapshotBindingsReachPoolAndHandles(t *testing.T) {
	fx := seedAdapterResumeFixture(t)
	rec := newRecordingAgentPool(t, fx.fullCfg)
	adapter := NewOrchestratorAdapter(rec.AgentPool, fx.fullCfg, "")
	rt, err := adapter.NewRuntime(fx.oCfg, fx.rootDir)
	if err != nil {
		t.Fatalf("adapter.NewRuntime: %v", err)
	}
	rt.Resume(fx.store, fx.snap)
	assertRestoredRuntimeConfig(t, rt, fx.resolvedCfg)

	// Acquire worker handle through the real bounded pool + adapter factory.
	h, err := rt.Pool().Acquire(context.Background(), "worker", orchestrator.AcquireOptions{Fresh: true})
	if err != nil {
		t.Fatalf("pool.Acquire(worker): %v", err)
	}
	defer rt.Pool().Release(h)
	assertWorkerHandleBinding(t, h.Model, h.Provider, h.Thinking)
	assertRecordedStreamCalls(t, rec, fx.fullCfg.ActiveModel)
	assertRecordedProviderModelCalls(t, rec)
	assertAgentConfigBindings(t, adapter, fx.oCfg, &rt)
}

// adapterResumeFixture is a project whose run_started carries a resolved
// template snapshot, with the template deleted and the live config changed.
type adapterResumeFixture struct {
	fullCfg     *config.Config
	rootDir     string
	store       *orchestrator.FileEventStore
	resolvedCfg config.OrchestratorConfig
	snap        *orchestrator.RunSnapshot
	oCfg        config.OrchestratorConfig
}

func seedAdapterResumeFixture(t *testing.T) adapterResumeFixture {
	t.Helper()
	// Build a real resolved template config via the pure command resolver, then
	// persist its run_started and delete the template.
	fullCfg := templateTestConfig()
	res, needsPicker, err := commands.ResolveOrchestrateConfig(fullCfg, commands.OrchestrateInput{Template: "review-tmpl"}, false)
	if err != nil || needsPicker {
		t.Fatalf("ResolveOrchestrateConfig: err=%v needsPicker=%v", err, needsPicker)
	}
	projectDir := t.TempDir()
	rootDir := filepath.Join(projectDir, ".goa", "orchestrator")
	store := orchestrator.NewFileEventStore(rootDir, "run-adapter-resume")
	resolvedCfg := orchestrator.CanonicalResolvedConfig(res.Config)
	seedAdapterRunStarted(t, store, resolvedCfg)
	snap, err := orchestrator.ReplaySnapshot(store)
	if err != nil {
		t.Fatalf("ReplaySnapshot: %v", err)
	}
	// Delete template and change current global config before resume.
	delete(fullCfg.Orchestrator.Templates, "review-tmpl")
	fullCfg.Orchestrator.Roles = map[string]config.OrchestratorRole{"wrong": {Model: "wrong-model"}}
	fullCfg.Orchestrator.Defaults.Topology = "pipeline"
	oCfg, err := orchestrator.RestoreResumeConfig(snap, fullCfg.Orchestrator)
	if err != nil {
		t.Fatalf("RestoreResumeConfig: %v", err)
	}
	return adapterResumeFixture{
		fullCfg:     fullCfg,
		rootDir:     rootDir,
		store:       store,
		resolvedCfg: resolvedCfg,
		snap:        snap,
		oCfg:        oCfg,
	}
}

func seedAdapterRunStarted(t *testing.T, store *orchestrator.FileEventStore, resolvedCfg config.OrchestratorConfig) {
	t.Helper()
	if err := store.Append(orchestrator.Event{Type: orchestrator.EventRunStarted, RunID: "run-adapter-resume", Payload: map[string]any{
		"objective":                         "adapter resume obj",
		"topology":                          resolvedCfg.Defaults.Topology,
		orchestrator.PayloadConfigSource:    "template",
		orchestrator.PayloadTemplate:        "review-tmpl",
		orchestrator.PayloadSnapshotVersion: 1,
		orchestrator.PayloadConfigDigest:    orchestrator.CanonicalConfigDigest(resolvedCfg),
		orchestrator.PayloadResolvedConfig:  resolvedCfg,
	}}); err != nil {
		t.Fatalf("seed run_started: %v", err)
	}
}

// recordingAgentPool wires a real multiagent.AgentPool with recording hooks (no
// network calls).
type recordingAgentPool struct {
	*multiagent.AgentPool
	mu             sync.Mutex
	streamCalls    [][3]string
	provModelCalls [][2]string
}

func newRecordingAgentPool(t *testing.T, fullCfg *config.Config) *recordingAgentPool {
	t.Helper()
	mdl := agenticprovider.Model{ID: "default-model", Name: "default-model", Api: schema.Api("mock")}
	r := &recordingAgentPool{AgentPool: multiagent.NewAgentPool(mdl, agenticprovider.StreamOptions{}, nil)}
	r.AgentPool.SetGoaConfig(fullCfg)
	r.AgentPool.StreamOptionsForRole = func(providerID, modelID, roleThinking string) agenticprovider.StreamOptions {
		r.mu.Lock()
		r.streamCalls = append(r.streamCalls, [3]string{providerID, modelID, roleThinking})
		r.mu.Unlock()
		return agenticprovider.StreamOptions{}
	}
	r.AgentPool.ProviderModelFactory = func(providerID, modelName string) (agenticprovider.Model, error) {
		r.mu.Lock()
		r.provModelCalls = append(r.provModelCalls, [2]string{providerID, modelName})
		r.mu.Unlock()
		return agenticprovider.Model{ID: modelName, Name: modelName, Provider: schema.Provider(providerID), Api: schema.Api("mock")}, nil
	}
	return r
}

func assertRestoredRuntimeConfig(t *testing.T, rt *orchestrator.Runtime, resolvedCfg config.OrchestratorConfig) {
	t.Helper()
	if !reflect.DeepEqual(rt.Config().Roles, resolvedCfg.Roles) {
		t.Errorf("runtime config after Resume not restored from snapshot: %+v", rt.Config())
	}
	if rt.Topology() != orchestrator.Topology(resolvedCfg.Defaults.Topology) {
		t.Errorf("runtime config after Resume not restored from snapshot: %+v", rt.Config())
	}
}

func assertWorkerHandleBinding(t *testing.T, model, provider, thinking string) {
	t.Helper()
	if model != "model-worker-v1" {
		t.Errorf("handle binding = model=%q provider=%q thinking=%q, want model-worker-v1/prov-worker/xhigh", model, provider, thinking)
	}
	if provider != "prov-worker" {
		t.Errorf("handle binding = model=%q provider=%q thinking=%q, want model-worker-v1/prov-worker/xhigh", model, provider, thinking)
	}
	if thinking != "xhigh" {
		t.Errorf("handle binding = model=%q provider=%q thinking=%q, want model-worker-v1/prov-worker/xhigh", model, provider, thinking)
	}
}

func assertRecordedStreamCalls(t *testing.T, r *recordingAgentPool, activeModel string) {
	t.Helper()
	r.mu.Lock()
	calls := append([][3]string(nil), r.streamCalls...)
	r.mu.Unlock()
	wantTriple := [3]string{"prov-worker", "model-worker-v1", "xhigh"}
	foundStream := false
	for _, c := range calls {
		if c == wantTriple {
			foundStream = true
		}
		if c[1] == "wrong-model" || c[1] == activeModel {
			t.Errorf("role fell back to wrong/active model: %v", c)
		}
	}
	if !foundStream {
		t.Errorf("StreamOptionsForRole did not receive restored snapshot binding %v; got %v", wantTriple, calls)
	}
}

func assertRecordedProviderModelCalls(t *testing.T, r *recordingAgentPool) {
	t.Helper()
	r.mu.Lock()
	calls := append([][2]string(nil), r.provModelCalls...)
	r.mu.Unlock()
	wantPair := [2]string{"prov-worker", "model-worker-v1"}
	foundPair := false
	for _, p := range calls {
		if p == wantPair {
			foundPair = true
		}
	}
	if !foundPair {
		t.Errorf("ProviderModelFactory did not receive restored provider/model %v; got %v", wantPair, calls)
	}
}

func assertAgentConfigBindings(t *testing.T, adapter *OrchestratorAdapter, oCfg config.OrchestratorConfig, rtp **orchestrator.Runtime) {
	t.Helper()
	// Also assert multiagent.AgentConfig translation directly (prompt + tools).
	fac := newRuntimeAgentFactory(adapter, oCfg, rtp)
	maCfg := fac.agentConfig("worker", oCfg.Roles["worker"].Model)
	if maCfg.ProviderID != "prov-worker" || maCfg.ModelName != "model-worker-v1" {
		t.Errorf("multiagent.AgentConfig missing snapshot role bindings: %+v (prompt=%q)", maCfg, maCfg.SystemPrompt)
	}
	if string(maCfg.ReasoningEffort) != "xhigh" {
		t.Errorf("multiagent.AgentConfig missing snapshot role bindings: %+v (prompt=%q)", maCfg, maCfg.SystemPrompt)
	}
	if !reflect.DeepEqual(maCfg.AllowedTools, []string{"read", "write"}) {
		t.Errorf("multiagent.AgentConfig missing snapshot role bindings: %+v (prompt=%q)", maCfg, maCfg.SystemPrompt)
	}
	if !strings.Contains(maCfg.SystemPrompt, "WORKER ORIGINAL PROMPT") {
		t.Errorf("multiagent.AgentConfig missing snapshot role bindings: %+v (prompt=%q)", maCfg, maCfg.SystemPrompt)
	}
}
