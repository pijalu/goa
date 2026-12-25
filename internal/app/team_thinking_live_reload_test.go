// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/prompts"
	"github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/tools"
	"gopkg.in/yaml.v3"
)

type thinkingWireRecorder struct {
	mu    sync.Mutex
	bodies []map[string]any
}

func (r *thinkingWireRecorder) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		raw, _ := io.ReadAll(req.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		r.mu.Lock()
		r.bodies = append(r.bodies, body)
		r.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"mock\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"mock\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	})
}

func (r *thinkingWireRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bodies)
}

func (r *thinkingWireRecorder) at(i int) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	if i < 0 || i >= len(r.bodies) {
		return nil
	}
	return r.bodies[i]
}

type teamThinkingRig struct {
	srv   *httptest.Server
	wire  *thinkingWireRecorder
	s     *subsystems
	cl    *config.CascadeLoader
	pm    *provider.ProviderManager
	am    *core.AgentManager
	proj  string
	home  string
	t     *testing.T
}

func teamThinkingBaseConfig(baseURL string) *config.Config {
	return &config.Config{
		ActiveProvider: "local",
		ActiveModel:    "main-model",
		Providers: []config.ProviderConfig{
			{ID: "local", Provider: "openai", API: "openai-completions", Endpoint: baseURL + "/v1", APIKey: "k", Preferred: true},
		},
		Models: []config.ModelConfig{
			{ID: "main-model", ProviderID: "local", Model: "wire-main", ThinkingLevel: "off", ContextWindow: 128000},
			{ID: "pro-model", ProviderID: "local", Model: "wire-pro", ThinkingLevel: "high", ContextWindow: 128000},
		},
		ThinkingLevels: config.ThinkingLevelConfig{Default: "off", MainAgent: "off"},
		Teams: config.TeamsConfig{
			Definitions: map[string]config.TeamDefinition{
				"qa-pair": {
					Main:   &config.TeamMember{Model: "pro-model", Provider: "local", ThinkingLevel: "medium"},
					Review: "off",
				},
			},
		},
	}
}

func newTeamThinkingRig(t *testing.T) *teamThinkingRig {
	t.Helper()
	rec := &thinkingWireRecorder{}
	srv := httptest.NewServer(rec.handler())
	t.Cleanup(srv.Close)

	home := t.TempDir()
	proj := t.TempDir()
	cl := config.NewCascadeLoader(proj, "", nil)
	cl.SetHomeDir(home)

	cfg := teamThinkingBaseConfig(srv.URL)
	writeLiveTestYAML(t, home+"/.goa/config.yaml", mustYAMLMap(t, cfg))
	fresh, rep, err := cl.LoadWithReport()
	if err != nil || rep.FallbackErr != nil || rep.UsedDefaults || len(rep.Dropped) > 0 {
		t.Fatalf("initial cascade not clean: err=%v rep=%+v", err, rep)
	}

	pm := provider.NewProviderManager(fresh)
	mdl, err := pm.ResolveActiveModel()
	if err != nil {
		t.Fatalf("ResolveActiveModel: %v", err)
	}
	am := core.NewAgentManager(fresh, nil, nil, core.NewSessionState(internal.ModeState{Major: internal.MajorCoder, Autonomy: internal.AutonomySolo}), event.MakeBus(64, 64, 64, 64), proj)
	if _, err := am.StartSession(mdl, pm.BuildStreamOptions(), "sys", nil, fresh); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if err := am.RestoreThinkingLevel(string(fresh.GetThinkingLevel("main_agent"))); err != nil {
		t.Fatalf("initial thinking: %v", err)
	}
	pool := multiagent.NewAgentPool(mdl, pm.BuildStreamOptions(), nil)
	s := &subsystems{
		cfg:          fresh,
		loader:       cl,
		providerMgr:  pm,
		agentMgr:     am,
		toolRegistry: tools.NewToolRegistry(),
		agentPool:    pool,
		events:       event.MakeBus(64, 64, 64, 64),
		projectDir:   proj,
		headless:     true,
	}
	snap := fresh.DeepCopy()
	s.publishConfigSnapshot(snap)
	modeReg := core.NewModeRegistry(prompts.NewRegistry(prompts.EmbeddedFS()))
	s.teamManager = newTeamManager(snap, pm, am, pool, nil, modeReg, nil)
	s.wireLiveConfigProviders()

	return &teamThinkingRig{srv: srv, wire: rec, s: s, cl: cl, pm: pm, am: am, proj: proj, home: home, t: t}
}

func mustYAMLMap(t *testing.T, cfg *config.Config) map[string]any {
	t.Helper()
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return m
}

func (r *teamThinkingRig) ctx() core.Context {
	r.t.Helper()
	ctx := coreContextForCommand(r.s, nil)
	ctx.NonInteractive = true
	return ctx
}

func (r *teamThinkingRig) runTeam(line string) {
	r.t.Helper()
	ctx := r.ctx()
	ctx.CommandLine = line
	err := r.s.runOnCommandLoop(func() error {
		return (&commands.TeamCommand{}).Run(ctx, nil)
	})
	if err != nil {
		r.t.Fatalf("run %s: %v", line, err)
	}
}

func (r *teamThinkingRig) runThinking(line string, args ...string) {
	r.t.Helper()
	ctx := r.ctx()
	ctx.CommandLine = line
	err := r.s.runOnCommandLoop(func() error {
		return (&commands.ThinkingCommand{}).Run(ctx, args)
	})
	if err != nil {
		r.t.Fatalf("run %s: %v", line, err)
	}
}

func (r *teamThinkingRig) reloadFromDisk() {
	r.t.Helper()
	r.reloadFromDiskWith(nil)
}

func (r *teamThinkingRig) reloadFromDiskWith(mutate func(*config.Config)) {
	r.t.Helper()
	fresh, rep, err := r.cl.LoadWithReport()
	if err != nil || rep.FallbackErr != nil || rep.UsedDefaults || len(rep.Dropped) > 0 {
		r.t.Fatalf("reload cascade: err=%v", err)
	}
	if mutate != nil {
		mutate(fresh)
	}
	if err := r.s.applyLiveConfigSnapshot(fresh, keepSessionSelection()); err != nil {
		r.t.Fatalf("applyLiveConfigSnapshot: %v", err)
	}
}

func (r *teamThinkingRig) turnWireBody(prompt string) map[string]any {
	r.t.Helper()
	before := r.wire.count()
	if err := r.am.SendUserInput(prompt); err != nil {
		r.t.Fatalf("SendUserInput: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if r.wire.count() > before && !r.am.IsRunning() {
			time.Sleep(20 * time.Millisecond)
			return r.wire.at(before)
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.t.Fatalf("turn timed out (wire bodies before=%d after=%d)", before, r.wire.count())
	return nil
}

func assertWireModelAndEffort(t *testing.T, body map[string]any, wantModel string, wantEffort string) {
	t.Helper()
	if body == nil {
		t.Fatalf("nil wire body")
	}
	gotModel, _ := body["model"].(string)
	effVal, hasEff := body["reasoning_effort"]
	gotEff, _ := effVal.(string)
	if gotModel != wantModel || (wantEffort == "" && hasEff) || (wantEffort != "" && (!hasEff || gotEff != wantEffort)) {
		t.Errorf("wire model=%q reasoning_effort=%v (present=%v), want model=%q reasoning_effort=%q (absent when want=%q); last msgs=%s",
			gotModel, effVal, hasEff, wantModel, wantEffort, wantEffort, lastUserSnippet(body))
	}
}

func lastUserSnippet(body map[string]any) string {
	msgs, _ := body["messages"].([]any)
	for i := len(msgs) - 1; i >= 0; i-- {
		m, _ := msgs[i].(map[string]any)
		if m["role"] == "user" {
			s := fmt.Sprint(m["content"])
			if len(s) > 60 {
				return s[:60]
			}
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func TestTeamThinkingSurvivesLocalPersistReloadOnWire(t *testing.T) {
	r := newTeamThinkingRig(t)

	assertWireModelAndEffort(t, r.turnWireBody("B3BASEMAIN"), "wire-main", "")

	r.runTeam("/team:activate:qa-pair")
	r.reloadFromDisk() // simulate ConfigWatcher firing on config.local.yaml write
	assertWireModelAndEffort(t, r.turnWireBody("B3QAMAIN"), "wire-pro", "medium")

	r.runThinking("/thinking:low", "low")
	assertWireModelAndEffort(t, r.turnWireBody("B3THINKLOW"), "wire-pro", "low")

	r.runThinking("/thinking:off", "off")
	assertWireModelAndEffort(t, r.turnWireBody("B3THINKOFF"), "wire-pro", "")

	r.runTeam("/team:off")
	r.reloadFromDisk()
	assertWireModelAndEffort(t, r.turnWireBody("B3AFTEROFF"), "wire-main", "")
}

func TestUserThinkingSurvivesUnrelatedLiveReloadOnWire(t *testing.T) {
	r := newTeamThinkingRig(t)

	r.runThinking("/thinking:off", "off")
	assertWireModelAndEffort(t, r.turnWireBody("USER_OFF_1"), "wire-main", "")

	// Unrelated provider-profile edit (providers slice changes -> pair sync runs).
	err := r.cl.SaveHomeFieldValue([]string{"execution", "activity_timeout"}, "45s")
	if err != nil {
		r.t.Fatalf("save activity_timeout: %v", err)
	}
	r.reloadFromDisk()
	assertWireModelAndEffort(t, r.turnWireBody("USER_OFF_2"), "wire-main", "")

	r.runThinking("/thinking:low", "low")
	assertWireModelAndEffort(t, r.turnWireBody("USER_LOW_1"), "wire-main", "low")

	r.reloadFromDisk()
	assertWireModelAndEffort(t, r.turnWireBody("USER_LOW_2"), "wire-main", "low")
}

func TestUserThinkingSurvivesTimeoutAndProviderReloadOnWire(t *testing.T) {
	r := newTeamThinkingRig(t)
	r.runTeam("/team:activate:qa-pair")
	assertWireModelAndEffort(t, r.turnWireBody("PRO_DEFAULT"), "wire-pro", "medium")

	r.runThinking("/thinking:off", "off")
	assertWireModelAndEffort(t, r.turnWireBody("PRO_USER_OFF"), "wire-pro", "")

	// execution.activity_timeout leaf diff -> syncStreamOptions -> SetStreamOptions.
	r.reloadFromDiskWith(func(c *config.Config) { c.Execution.ActivityTimeout = "45s" })
	assertWireModelAndEffort(t, r.turnWireBody("PRO_OFF_AFTER_TIMEOUT"), "wire-pro", "")

	// Provider profile edit -> pairChanged=false branch of pair sync.
	r.reloadFromDiskWith(func(c *config.Config) { c.Providers[0].IdleTimeout = "50s" })
	assertWireModelAndEffort(t, r.turnWireBody("PRO_OFF_AFTER_PROVIDER"), "wire-pro", "")

	r.runThinking("/thinking:low", "low")
	assertWireModelAndEffort(t, r.turnWireBody("PRO_USER_LOW"), "wire-pro", "low")

	r.reloadFromDiskWith(func(c *config.Config) {
		c.Execution.ActivityTimeout = "50s"
		c.Providers[0].IdleTimeout = "55s"
	})
	assertWireModelAndEffort(t, r.turnWireBody("PRO_LOW_AFTER_RELOAD"), "wire-pro", "low")
}
