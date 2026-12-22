// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

func richOrchestratorConfig() config.OrchestratorConfig {
	return config.OrchestratorConfig{
		Templates: map[string]config.OrchestratorTemplate{
			"other-template": {Topology: "hub", Roles: map[string]config.OrchestratorRole{
				"other": {Model: "unrelated-model"},
			}},
		},
		DefaultTemplate: "other-template",
		Roles: map[string]config.OrchestratorRole{
			"worker": {
				Model:         "k3-2-flash",
				Provider:      "kimi",
				AllowedTools:  []string{"read", "write", "bash"},
				ContextWindow: 131072,
				MaxTokens:     8192,
				ThinkingLevel: "xhigh",
				Prompt:        "Implement the change and run focused tests.",
			},
			"reviewer": {
				Model:         "k3-1-pro",
				Provider:      "kimi",
				AllowedTools:  []string{"read"},
				ContextWindow: 262144,
				MaxTokens:     4096,
				ThinkingLevel: "high",
				Prompt:        "Review the diff for concrete correctness issues.",
			},
		},
		Pool: config.OrchestratorPoolConfig{
			MaxTotalAgents:    4,
			MaxAgentsPerModel: map[string]int{"k3-2-flash": 2},
		},
		Defaults: config.OrchestratorDefaultsConfig{
			Topology:        "fanout",
			RunTimeout:      "45m",
			ActivityTimeout: "90s",
		},
		Retention: config.OrchestratorRetentionConfig{Enabled: true, Days: 14},
	}
}

func TestCanonicalConfigDigest_DeterministicAndCatalogIndependent(t *testing.T) {
	a := richOrchestratorConfig()
	// Rebuild roles in reverse insertion order and swap catalog/default.
	b := a.Clone()
	b.Roles = map[string]config.OrchestratorRole{}
	b.Roles["reviewer"] = a.Roles["reviewer"]
	b.Roles["worker"] = a.Roles["worker"]
	b.Templates = map[string]config.OrchestratorTemplate{
		"different": {Topology: "hub", Roles: map[string]config.OrchestratorRole{"x": {Model: "m"}}},
	}
	b.DefaultTemplate = "different"

	dA, dB := CanonicalConfigDigest(a), CanonicalConfigDigest(b)
	if dA == "" || len(dA) != 64 || dA != dB {
		t.Fatalf("digest not deterministic/catalog-independent: %q vs %q", dA, dB)
	}

	mutations := []struct {
		name string
		mut  func(*config.OrchestratorConfig)
	}{
		{"model", func(c *config.OrchestratorConfig) { r := c.Roles["worker"]; r.Model = "other"; c.Roles["worker"] = r }},
		{"provider", func(c *config.OrchestratorConfig) {
			r := c.Roles["worker"]
			r.Provider = "other"
			c.Roles["worker"] = r
		}},
		{"thinking", func(c *config.OrchestratorConfig) {
			r := c.Roles["worker"]
			r.ThinkingLevel = "low"
			c.Roles["worker"] = r
		}},
		{"prompt", func(c *config.OrchestratorConfig) { r := c.Roles["worker"]; r.Prompt += "!"; c.Roles["worker"] = r }},
		{"tools", func(c *config.OrchestratorConfig) {
			r := c.Roles["worker"]
			r.AllowedTools = append(r.AllowedTools, "edit")
			c.Roles["worker"] = r
		}},
		{"context_window", func(c *config.OrchestratorConfig) { r := c.Roles["worker"]; r.ContextWindow++; c.Roles["worker"] = r }},
		{"max_tokens", func(c *config.OrchestratorConfig) { r := c.Roles["worker"]; r.MaxTokens++; c.Roles["worker"] = r }},
		{"topology", func(c *config.OrchestratorConfig) { c.Defaults.Topology = "pipeline" }},
	}
	for _, m := range mutations {
		c := a.Clone()
		m.mut(&c)
		if got := CanonicalConfigDigest(c); got == dA {
			t.Errorf("digest unchanged after %s mutation", m.name)
		}
	}

	// CanonicalResolvedConfig must deep-copy slices and maps.
	clean := CanonicalResolvedConfig(a)
	if clean.Templates != nil || clean.DefaultTemplate != "" {
		t.Errorf("catalog not omitted: %+v", clean)
	}
	r := clean.Roles["worker"]
	r.AllowedTools[0] = "mutated"
	clean.Roles["worker"] = r
	delete(clean.Roles, "reviewer")
	clean.Pool.MaxAgentsPerModel["k3-2-flash"] = 99
	if a.Roles["worker"].AllowedTools[0] != "read" || len(a.Roles) != 2 || a.Pool.MaxAgentsPerModel["k3-2-flash"] != 2 {
		t.Errorf("CanonicalResolvedConfig aliased source: %+v", a)
	}
}

// TestRuntime_PersistsResolvedSnapshotBeforeAgentsExecute proves the durable
// run_started record — with provenance, digest, and deep-copied resolved role/
// topology config — is on disk before the first agent turn runs.
func TestRuntime_PersistsResolvedSnapshotBeforeAgentsExecute(t *testing.T) {
	dir := t.TempDir()
	runID := "run-provenance"
	store := NewFileEventStore(dir, runID)
	cfg := richOrchestratorConfig()
	wantDigest := CanonicalConfigDigest(cfg)

	var sawSnapshotOnDisk atomic.Bool
	factory := func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(_ context.Context, _ string) error {
			// Read via a separate store instance straight from disk: run_started
			// must already be durable here.
			events, err := NewFileEventStore(dir, runID).Replay()
			if err != nil {
				return err
			}
			for _, e := range events {
				if e.Type != EventRunStarted {
					continue
				}
				if e.Payload["config_source"] == SourceTemplate &&
					e.Payload["template"] == "kimi-review" &&
					e.Payload["config_digest"] == wantDigest {
					sawSnapshotOnDisk.Store(true)
				}
			}
			h.AppendMessage("done by " + role)
			return nil
		}
		return h, nil
	}
	pool := NewBoundedAgentPool(cfg, factory)
	rt, err := NewRuntime(cfg, pool, store, dir)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.SetIDGenerator(func() string { return runID })
	rt.SetName("brave.fox")
	rt.SetProvenance(SourceTemplate, "kimi-review")

	// Mutating the caller's config after NewRuntime must not alter runtime snapshot.
	cfg.Roles["worker"] = config.OrchestratorRole{Model: "mutated-after-construction"}

	var busTypes []EventType
	doneCollect := make(chan struct{})
	go func() {
		defer close(doneCollect)
		for ev := range rt.Events() {
			busTypes = append(busTypes, ev.Type)
		}
	}()

	if err := rt.Run(context.Background(), "ship the feature"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	<-doneCollect
	if len(busTypes) == 0 || busTypes[0] != EventRunStarted {
		t.Fatalf("first live bus event = %v, want run_started", busTypes)
	}
	if !sawSnapshotOnDisk.Load() {
		t.Fatal("run_started provenance/snapshot was not durable on disk before agent turns executed")
	}

	snap, err := ReplaySnapshot(store)
	if err != nil {
		t.Fatalf("ReplaySnapshot: %v", err)
	}
	assertReplayedProvenance(t, snap, wantDigest)
	assertNoSecretKeysInSnapshot(t, store)

	// Deep-copy isolation: mutating replayed snapshot or source must not leak
	// into a fresh replay from disk.
	snap.ResolvedConfig.Roles["worker"] = config.OrchestratorRole{Model: "tampered"}
	snap.ResolvedConfig.Defaults.Topology = "hub"
	fresh, err := ReplaySnapshot(NewFileEventStore(dir, runID))
	if err != nil {
		t.Fatalf("second ReplaySnapshot: %v", err)
	}
	if fresh.ResolvedConfig.Roles["worker"].Model != "k3-2-flash" || fresh.ResolvedConfig.Defaults.Topology != "fanout" {
		t.Errorf("replayed snapshot aliased previously mutated snapshot: %+v", fresh.ResolvedConfig)
	}
}

func assertReplayedProvenance(t *testing.T, snap *RunSnapshot, wantDigest string) {
	t.Helper()
	if snap.Source != SourceTemplate || snap.Template != "kimi-review" {
		t.Errorf("provenance = (%q, %q), want (template, kimi-review)", snap.Source, snap.Template)
	}
	if snap.SchemaVersion != 1 {
		t.Errorf("SchemaVersion = %d, want 1", snap.SchemaVersion)
	}
	if snap.Digest != wantDigest {
		t.Errorf("Digest = %q, want %q", snap.Digest, wantDigest)
	}
	if !snap.HasResolvedConfig() {
		t.Fatal("HasResolvedConfig false")
	}
	wantRoles := richOrchestratorConfig().Roles
	if !reflect.DeepEqual(snap.ResolvedConfig.Roles, wantRoles) {
		t.Errorf("resolved roles mismatch:\ngot  %+v\nwant %+v", snap.ResolvedConfig.Roles, wantRoles)
	}
	if snap.ResolvedConfig.Defaults.Topology != "fanout" {
		t.Errorf("resolved topology = %q, want fanout", snap.ResolvedConfig.Defaults.Topology)
	}
	if len(snap.ResolvedConfig.Templates) != 0 || snap.ResolvedConfig.DefaultTemplate != "" {
		t.Errorf("snapshot should omit template catalog: %+v", snap.ResolvedConfig.Templates)
	}
}

func assertNoSecretKeysInSnapshot(t *testing.T, store EventStore) {
	t.Helper()
	events, err := store.Replay()
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	for _, e := range events {
		if e.Type != EventRunStarted {
			continue
		}
		blob, _ := json.Marshal(e.Payload)
		for _, bad := range []string{"api_key", "apiKey", "password", "secret", "access_token", "Authorization"} {
			if strings.Contains(string(blob), bad) {
				t.Errorf("snapshot contains credential-like key %q: %s", bad, string(blob))
			}
		}
	}
}

func TestRuntime_NewLegacyRunDefaultsProvenance(t *testing.T) {
	dir := t.TempDir()
	store := NewFileEventStore(dir, "run-legacy")
	cfg := richOrchestratorConfig()
	rt, err := NewRuntime(cfg, NewBoundedAgentPool(cfg, nopFactory()), store, dir)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.SetIDGenerator(func() string { return "run-legacy" })
	if err := rt.Run(context.Background(), "legacy run"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	snap, err := ReplaySnapshot(NewFileEventStore(dir, "run-legacy"))
	if err != nil {
		t.Fatalf("ReplaySnapshot: %v", err)
	}
	if snap.Source != SourceLegacy || snap.Template != "" || snap.SchemaVersion != 1 || !snap.HasResolvedConfig() {
		t.Fatalf("legacy default provenance wrong: %+v", snap)
	}
	if snap.Digest != CanonicalConfigDigest(cfg) || !reflect.DeepEqual(snap.ResolvedConfig.Roles, cfg.Roles) {
		t.Errorf("legacy resolved config mismatch")
	}
}

// failRunStartStore fails durable writes for run_started and records whether
// any agent event reached the store afterwards.
type failRunStartStore struct {
	inner      *FileEventStore
	agentAppen atomic.Int32
}

func (s *failRunStartStore) Append(evt Event) error {
	if evt.Type == EventRunStarted {
		return errors.New("disk full")
	}
	if evt.Type == EventAgentStarted || evt.Type == EventAgentFinished {
		s.agentAppen.Add(1)
	}
	return s.inner.Append(evt)
}

func (s *failRunStartStore) Replay() ([]Event, error) { return s.inner.Replay() }
func (s *failRunStartStore) Path() string             { return s.inner.Path() }

type abortGoalBinder struct {
	blockedReason string
	completed     bool
}

func (b *abortGoalBinder) Create(string, int) (string, error)                 { return "g1", nil }
func (b *abortGoalBinder) CreateWithName(string, string, int) (string, error) { return "g1", nil }
func (b *abortGoalBinder) RecordTokens(int) (bool, error)                     { return false, nil }
func (b *abortGoalBinder) Complete(string) error                              { b.completed = true; return nil }
func (b *abortGoalBinder) Block(reason string) error                          { b.blockedReason = reason; return nil }
func (b *abortGoalBinder) Delete(string) error                                { return nil }

func TestRuntime_PersistFailureAbortsBeforeAgentsAndClosesDone(t *testing.T) {
	store := &failRunStartStore{inner: NewFileEventStore(t.TempDir(), "run-fail")}
	cfg := richOrchestratorConfig()
	var turns atomic.Int32
	factory := func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(context.Context, string) error { turns.Add(1); return nil }
		return h, nil
	}
	rt, err := NewRuntime(cfg, NewBoundedAgentPool(cfg, factory), store, "")
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	gb := &abortGoalBinder{}
	rt.SetGoalBinder(gb)

	err = rt.Run(context.Background(), "must not start")
	if err == nil || !strings.Contains(err.Error(), "persist run_started") {
		t.Fatalf("expected persist run_started failure, got %v", err)
	}
	if turns.Load() != 0 {
		t.Errorf("agents ran %d turns despite persistence failure", turns.Load())
	}
	if store.agentAppen.Load() != 0 {
		t.Errorf("agent lifecycle events persisted despite aborted startup: %d", store.agentAppen.Load())
	}
	select {
	case <-rt.Done():
	case <-time.After(time.Second):
		t.Fatal("Done() not closed after persistence abort (callers waiting on Done would deadlock)")
	}
	// Bus must be closed so event forwarders terminate.
	for range rt.Events() {
	}
	if gb.completed || gb.blockedReason == "" {
		t.Errorf("bound goal should be blocked on abort, got completed=%v blocked=%q", gb.completed, gb.blockedReason)
	}
}

func TestReplaySnapshot_OldLogsFallBackSafely(t *testing.T) {
	dir := t.TempDir()
	store := NewFileEventStore(dir, "run-old")
	mustAppend := func(e Event) {
		t.Helper()
		if err := store.Append(e); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	mustAppend(Event{Type: EventRunStarted, RunID: "run-old", Payload: map[string]any{
		"objective": "legacy objective", "topology": "pipeline", "name": "old.badger", "goal_id": "goal-7",
	}})
	mustAppend(Event{Type: EventAgentStarted, RunID: "run-old", AgentID: "a-1", Role: "worker", Model: "old-model"})
	mustAppend(Event{Type: EventAgentFinished, RunID: "run-old", AgentID: "a-1", Role: "worker", Payload: map[string]any{"outcome": "ok"}})

	snap, err := ReplaySnapshot(store)
	if err != nil {
		t.Fatalf("old log must decode without error: %v", err)
	}
	if snap.HasResolvedConfig() || snap.ResolvedConfig != nil || snap.Source != "" || snap.SchemaVersion != 0 || snap.Digest != "" {
		t.Errorf("old log unexpectedly gained snapshot fields: %+v", snap)
	}
	if snap.Topology != TopologyPipeline || snap.Objective != "legacy objective" || snap.Finished {
		t.Errorf("old log fields wrong: %+v", snap)
	}

	// Legacy fallback config keeps current roles + old snapshot topology.
	current := config.OrchestratorConfig{
		Roles:    map[string]config.OrchestratorRole{"worker": {Model: "current-model"}},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	oCfg, err := RestoreResumeConfig(snap, current)
	if err != nil {
		t.Fatalf("RestoreResumeConfig: %v", err)
	}
	if oCfg.Defaults.Topology != "pipeline" || oCfg.Roles["worker"].Model != "current-model" {
		t.Errorf("legacy fallback config wrong: %+v", oCfg)
	}
	oCfg.Roles["worker"] = config.OrchestratorRole{Model: "changed"}
	if current.Roles["worker"].Model != "current-model" {
		t.Error("RestoreResumeConfig aliased current roles")
	}
}

func TestReplaySnapshot_MalformedSnapshotDataFailsExplicitly(t *testing.T) {
	validResolved := richOrchestratorConfig()
	cases := []struct {
		name    string
		payload map[string]any
		wantSub string
	}{
		{"string config", map[string]any{"snapshot_version": 1, "resolved_config": "garbage"}, "resolved_config"},
		{"array config", map[string]any{"resolved_config": []any{1, 2}}, "resolved_config"},
		{"null config", map[string]any{"snapshot_version": 1, "resolved_config": json.RawMessage("null")}, "resolved_config"},
		{"bad topology", map[string]any{"resolved_config": config.OrchestratorConfig{
			Roles:    map[string]config.OrchestratorRole{"worker": {Model: "m"}},
			Defaults: config.OrchestratorDefaultsConfig{Topology: "not-a-topology"},
		}}, "topology"},
		{"string version", map[string]any{"snapshot_version": "one", "resolved_config": validResolved}, "snapshot_version"},
		{"float version", map[string]any{"snapshot_version": 1.5, "resolved_config": validResolved}, "snapshot_version"},
		{"unsupported version", map[string]any{"snapshot_version": 99, "resolved_config": validResolved}, "snapshot_version"},
		{"version without config", map[string]any{"snapshot_version": 1}, "resolved_config"},
		{"non-string source", map[string]any{"config_source": 42}, "config_source"},
		{"non-string digest", map[string]any{"config_digest": 7}, "config_digest"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store := NewFileEventStore(dir, "run-bad")
			p := map[string]any{"objective": "obj", "topology": "fanout"}
			for k, v := range tc.payload {
				p[k] = v
			}
			if err := store.Append(Event{Type: EventRunStarted, RunID: "run-bad", Payload: p}); err != nil {
				t.Fatalf("Append: %v", err)
			}
			// Replay keeps the run listable/resolvable/deletable while recording
			// ConfigError so resume fails explicitly rather than with "not found".
			snap, err := ReplaySnapshot(store)
			if err != nil {
				t.Fatalf("ReplaySnapshot should keep run replayable for listing, got %v", err)
			}
			if snap.ConfigError == nil || !strings.Contains(snap.ConfigError.Error(), tc.wantSub) {
				t.Fatalf("expected ConfigError containing %q, got %v", tc.wantSub, snap.ConfigError)
			}
			if _, rerr := RestoreResumeConfig(snap, config.OrchestratorConfig{}); rerr == nil || !strings.Contains(rerr.Error(), tc.wantSub) {
				t.Errorf("RestoreResumeConfig error = %v, want containing %q", rerr, tc.wantSub)
			}
			// Direct runtime Resume must also refuse malformed snapshots.
			cfg := config.OrchestratorConfig{Roles: map[string]config.OrchestratorRole{"w": {Model: "m"}}}
			rt, nerr := NewRuntime(cfg, NewBoundedAgentPool(cfg, nopFactory()), nil, "")
			if nerr != nil {
				t.Fatalf("NewRuntime: %v", nerr)
			}
			if rerr := rt.Resume(store, snap); rerr == nil || !strings.Contains(rerr.Error(), tc.wantSub) {
				t.Errorf("Runtime.Resume error = %v, want containing %q", rerr, tc.wantSub)
			}
			if resolvedID, rerr := ResolveRunID(dir, "run-bad"); rerr != nil || resolvedID != "run-bad" {
				t.Errorf("ResolveRunID on malformed run = (%q, %v), should still resolve run id", resolvedID, rerr)
			}
		})
	}

	if _, err := RestoreResumeConfig(nil, config.OrchestratorConfig{}); err == nil {
		t.Error("nil snapshot should return error")
	}
}

func TestRestoreResumeConfig_SnapshotRolesTopologyAndCurrentOperationalSettings(t *testing.T) {
	orig := richOrchestratorConfig()
	orig.Defaults.Topology = "pipeline"
	snap := &RunSnapshot{
		Topology:       TopologyPipeline,
		Source:         SourceTemplate,
		Template:       "kimi-review",
		SchemaVersion:  1,
		ResolvedConfig: ptrConfig(CanonicalResolvedConfig(orig)),
	}

	// Current global config was edited AND templates deleted.
	current := config.OrchestratorConfig{
		Roles:           map[string]config.OrchestratorRole{"other": {Model: "edited-model"}},
		Templates:       map[string]config.OrchestratorTemplate{},
		DefaultTemplate: "deleted-template",
		Pool:            config.OrchestratorPoolConfig{MaxTotalAgents: 11, MaxAgentsPerModel: map[string]int{"edited-model": 3}},
		Defaults: config.OrchestratorDefaultsConfig{
			Topology:        "hub",
			RunTimeout:      "2h",
			ActivityTimeout: "5m",
		},
		Retention: config.OrchestratorRetentionConfig{Enabled: false, Days: 3},
	}

	got, err := RestoreResumeConfig(snap, current)
	if err != nil {
		t.Fatalf("RestoreResumeConfig: %v", err)
	}
	if !reflect.DeepEqual(got.Roles, orig.Roles) {
		t.Errorf("snapshot roles not restored:\ngot  %+v\nwant %+v", got.Roles, orig.Roles)
	}
	if got.Defaults.Topology != "pipeline" {
		t.Errorf("topology = %q, want pipeline", got.Defaults.Topology)
	}
	// Operational settings come from current global config, not snapshot.
	if got.Pool.MaxTotalAgents != 11 || got.Pool.MaxAgentsPerModel["edited-model"] != 3 ||
		got.Retention.Days != 3 || got.Defaults.RunTimeout != "2h" || got.Defaults.ActivityTimeout != "5m" {
		t.Errorf("operational settings should remain current global: %+v", got)
	}
	// Deep copy: mutating result never touches snapshot or current.
	r := got.Roles["worker"]
	r.AllowedTools[0] = "hacked"
	got.Roles["worker"] = r
	if orig.Roles["worker"].AllowedTools[0] != "read" {
		t.Error("restored roles alias snapshot roles")
	}
}

func ptrConfig(c config.OrchestratorConfig) *config.OrchestratorConfig { return &c }

// TestRuntime_ResumeRestoresSnapshotOntoPrebuiltRuntime proves that even when a
// caller builds a Runtime with stale config and resumes it via Resume, the
// runtime and pool execute snapshot roles/topology rather than stale roles.
func TestRuntime_ResumeRestoresSnapshotOntoPrebuiltRuntime(t *testing.T) {
	dir := t.TempDir()
	store := NewFileEventStore(dir, "run-resume")

	snapRoles := map[string]config.OrchestratorRole{
		"alpha": {Model: "orig-alpha", Provider: "prov-a", ThinkingLevel: "xhigh", Prompt: "orig prompt"},
		"beta":  {Model: "orig-beta", Provider: "prov-b", ThinkingLevel: "low"},
	}
	snapResolved := CanonicalResolvedConfig(config.OrchestratorConfig{
		Roles:    snapRoles,
		Defaults: config.OrchestratorDefaultsConfig{Topology: "pipeline"},
	})
	if err := store.Append(Event{Type: EventRunStarted, RunID: "run-resume", Payload: map[string]any{
		"objective":            "original objective",
		"topology":             "pipeline",
		"name":                 "calm.owl",
		PayloadConfigSource:    SourceTemplate,
		PayloadTemplate:        "saved-tmpl",
		PayloadSnapshotVersion: 1,
		PayloadConfigDigest:    CanonicalConfigDigest(snapResolved),
		PayloadResolvedConfig:  snapResolved,
	}}); err != nil {
		t.Fatalf("Append run_started: %v", err)
	}
	// Alpha already finished before crash; beta never ran.
	_ = store.Append(Event{Type: EventAgentStarted, RunID: "run-resume", AgentID: "alpha-1", Role: "alpha", Model: "orig-alpha"})
	_ = store.Append(Event{Type: EventAgentMessage, RunID: "run-resume", AgentID: "alpha-1", Role: "alpha", Payload: map[string]any{"text": "alpha done"}})
	_ = store.Append(Event{Type: EventAgentFinished, RunID: "run-resume", AgentID: "alpha-1", Role: "alpha", Payload: map[string]any{"outcome": "ok", "text": "alpha done"}})

	snap, err := ReplaySnapshot(store)
	if err != nil {
		t.Fatalf("ReplaySnapshot: %v", err)
	}

	// Prebuild runtime + pool with completely different current roles/topology.
	stale := config.OrchestratorConfig{
		Roles:    map[string]config.OrchestratorRole{"stale-role": {Model: "stale-model"}},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "fanout"},
	}
	var ranRoles, ranModels []string
	factory := func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(_ context.Context, _ string) error {
			ranRoles = append(ranRoles, role)
			ranModels = append(ranModels, model)
			h.AppendMessage("beta output")
			return nil
		}
		return h, nil
	}
	rt, err := NewRuntime(stale, NewBoundedAgentPool(stale, factory), nil, dir)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	if err := rt.Resume(store, snap); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if rt.Topology() != TopologyPipeline {
		t.Errorf("restored runtime topology = %q, want pipeline", rt.Topology())
	}
	if err := rt.Run(context.Background(), snap.Objective); err != nil {
		t.Fatalf("resumed Run: %v", err)
	}

	if !reflect.DeepEqual(ranRoles, []string{"beta"}) || !reflect.DeepEqual(ranModels, []string{"orig-beta"}) {
		t.Fatalf("resumed execution used (%v, %v), want (beta, orig-beta) from snapshot", ranRoles, ranModels)
	}

	// Replayed continued log must still carry original provenance + resolved config.
	after, err := ReplaySnapshot(NewFileEventStore(dir, "run-resume"))
	if err != nil {
		t.Fatalf("replay after resume: %v", err)
	}
	if after.Source != SourceTemplate || after.Template != "saved-tmpl" || after.ResolvedConfig == nil ||
		!reflect.DeepEqual(after.ResolvedConfig.Roles, snapRoles) {
		t.Errorf("continued run log lost or altered snapshot provenance: %+v", after)
	}
}

func TestRunSnapshot_JSONOptionalFieldsBackwardCompatible(t *testing.T) {
	// Old JSON without new fields decodes cleanly with nil ResolvedConfig.
	var legacy RunSnapshot
	if err := json.Unmarshal([]byte(`{"RunID":"r1","Topology":"fanout"}`), &legacy); err != nil {
		t.Fatalf("legacy unmarshal: %v", err)
	}
	if legacy.HasResolvedConfig() {
		t.Error("legacy JSON should not produce ResolvedConfig")
	}
	// New JSON round-trips all provenance fields.
	full := RunSnapshot{
		RunID: "r2", Source: SourceTemplate, Template: "t1", SchemaVersion: 1, Digest: "abc",
		ResolvedConfig: ptrConfig(richOrchestratorConfig()),
	}
	blob, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got RunSnapshot
	if err := json.Unmarshal(blob, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Source != full.Source || got.Template != "t1" || got.SchemaVersion != 1 || got.Digest != "abc" ||
		got.ResolvedConfig == nil || !reflect.DeepEqual(got.ResolvedConfig.Roles, full.ResolvedConfig.Roles) {
		t.Errorf("JSON round trip mismatch: %+v", got)
	}
}
