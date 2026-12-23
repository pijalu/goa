// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/swarm"
	"github.com/pijalu/goa/internal"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	promptgoal "github.com/pijalu/goa/prompts/goal"
)

// goalPlanningLLM is a loopback OpenAI-completions SSE server recording raw
// request bodies so tests assert on the exact model-visible wire payload.
type goalPlanningLLM struct {
	mu     sync.Mutex
	bodies [][]byte
	srv    *httptest.Server
}

func newGoalPlanningLLM(t *testing.T) *goalPlanningLLM {
	t.Helper()
	m := &goalPlanningLLM{}
	m.srv = httptest.NewServer(http.HandlerFunc(m.serveHTTP))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *goalPlanningLLM) serveHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	m.bodies = append(m.bodies, body)
	n := len(m.bodies)
	m.mu.Unlock()
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, `data: {"choices":[{"index":0,"delta":{"content":%q},"finish_reason":"stop"}]}`+"\n\n", fmt.Sprintf("ok-%d", n))
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func (m *goalPlanningLLM) requests(t *testing.T) [][]map[string]any {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([][]map[string]any, 0, len(m.bodies))
	for i, raw := range m.bodies {
		var req struct {
			Messages []map[string]any `json:"messages"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Fatalf("unmarshal request %d: %v", i, err)
		}
		out = append(out, req.Messages)
	}
	return out
}

type goalPlanningWiringFixture struct {
	cfg      *config.Config
	am       *core.AgentManager
	llm      *goalPlanningLLM
	runner   *agentManagerRunner
	guidance string
}

func newGoalPlanningWiringFixture(t *testing.T, flagOn bool, opts RuntimeOptions) *goalPlanningWiringFixture {
	t.Helper()
	llm := newGoalPlanningLLM(t)
	cfg := &config.Config{}
	cfg.Tools.Enabled.SetEnabled("goal", flagOn)
	dir := t.TempDir()
	bus := event.MakeBus(64, 64, 64, 64)
	am := core.NewAgentManager(cfg, core.NewSessionStore(dir), nil,
		core.NewSessionState(internal.ModeState{Major: internal.MajorCoder}), bus, dir)

	initGoalSystem(cfg, dir, nil, am, swarm.NewState(), nil, goalCreateGate(cfg, opts))

	mdl := agenticprovider.Model{
		ID:         "mock-model",
		Api:        agenticprovider.ApiOpenAICompletions,
		Provider:   agenticprovider.ProviderLMStudio,
		BaseURL:    llm.srv.URL + "/v1/chat/completions",
		InputTypes: []string{"text"},
	}
	if _, err := am.StartSession(mdl, agenticprovider.StreamOptions{APIKey: "test-key"}, "wiring test system prompt", nil, cfg); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	guidance := promptgoal.GoalPlanningGuidance()
	if guidance == "" {
		t.Fatal("GoalPlanningGuidance returned empty string")
	}
	return &goalPlanningWiringFixture{
		cfg:      cfg,
		am:       am,
		llm:      llm,
		runner:   &agentManagerRunner{agentMgr: am},
		guidance: guidance,
	}
}

func (f *goalPlanningWiringFixture) runTurn(t *testing.T, input string) {
	t.Helper()
	if err := f.runner.Run(context.Background(), input); err != nil {
		t.Fatalf("turn %q: %v", input, err)
	}
}

func TestInitGoalSystem_LiveGateInjectsPlanningGuidance(t *testing.T) {
	t.Run("flag on injects once and turn 2 preserves prefix", testWiringFlagOnInjectsOnce)
	t.Run("flag off injects nothing then live toggle on injects without restart", testWiringFlagOffThenLiveOn)
	t.Run("live toggle off stops new guidance without rewriting history", testWiringLiveToggleOff)
	t.Run("opts.Goal force-enables injection when config flag off", testWiringOptsGoalForceOn)
}

func testWiringFlagOnInjectsOnce(t *testing.T) {
	fx := newGoalPlanningWiringFixture(t, true, RuntimeOptions{})
	fx.runTurn(t, "Plan a 3-part refactor of auth")
	fx.runTurn(t, "also add tests")

	reqs := fx.llm.requests(t)
	if len(reqs) != 2 {
		t.Fatalf("expected 2 model requests, got %d", len(reqs))
	}
	assertWireHasPlanningGuidanceOnce(t, reqs[0], fx.guidance)
	assertWireHasPlanningGuidanceOnce(t, reqs[1], fx.guidance)
	assertWirePrefixPreserved(t, reqs[0], reqs[1])
}

func testWiringFlagOffThenLiveOn(t *testing.T) {
	fx := newGoalPlanningWiringFixture(t, false, RuntimeOptions{})
	fx.runTurn(t, "Plan a 3-part refactor of auth")

	reqs := fx.llm.requests(t)
	if len(reqs) != 1 {
		t.Fatalf("expected 1 model request before toggle, got %d", len(reqs))
	}
	if n := countWirePlanningGuidance(reqs[0], fx.guidance); n != 0 {
		t.Fatalf("tools.enabled.goal=false must not inject pre-goal guidance, found %d", n)
	}
	assertWireSystemClean(t, reqs[0], fx.guidance)

	// In-session flip ON (/tools:goal:on, /config → Tools, /config:set) — no restart.
	fx.cfg.Tools.Enabled.SetEnabled("goal", true)
	fx.runTurn(t, "still planning")

	reqs = fx.llm.requests(t)
	if len(reqs) != 2 {
		t.Fatalf("expected 2 model requests after toggle, got %d", len(reqs))
	}
	assertWirePrefixPreserved(t, reqs[0], reqs[1])
	assertWireHasPlanningGuidanceOnce(t, reqs[1], fx.guidance)
}

func testWiringLiveToggleOff(t *testing.T) {
	fx := newGoalPlanningWiringFixture(t, true, RuntimeOptions{})
	fx.runTurn(t, "Plan a 3-part refactor of auth")
	fx.cfg.Tools.Enabled.SetEnabled("goal", false)
	fx.runTurn(t, "second turn after toggling goal creation off")

	reqs := fx.llm.requests(t)
	if len(reqs) != 2 {
		t.Fatalf("expected 2 model requests, got %d", len(reqs))
	}
	assertWirePrefixPreserved(t, reqs[0], reqs[1])
	// Turn 1's persisted [goal] message stays in history (append-only), but
	// turning the flag off must not append a second copy.
	assertWireHasPlanningGuidanceOnce(t, reqs[1], fx.guidance)
}

func testWiringOptsGoalForceOn(t *testing.T) {
	fx := newGoalPlanningWiringFixture(t, false, RuntimeOptions{Goal: true})
	fx.runTurn(t, "Plan a 3-part refactor of auth")

	reqs := fx.llm.requests(t)
	if len(reqs) != 1 {
		t.Fatalf("expected 1 model request, got %d", len(reqs))
	}
	assertWireHasPlanningGuidanceOnce(t, reqs[0], fx.guidance)
}

func wireMessageText(m map[string]any) string {
	switch c := m["content"].(type) {
	case string:
		return c
	case []any:
		var b strings.Builder
		for _, item := range c {
			if part, ok := item.(map[string]any); ok {
				if s, ok := part["text"].(string); ok {
					b.WriteString(s)
				}
			}
		}
		return b.String()
	}
	return ""
}

func countWirePlanningGuidance(msgs []map[string]any, guidance string) int {
	n := 0
	for _, m := range msgs {
		role, _ := m["role"].(string)
		if role != "user" {
			continue
		}
		text := wireMessageText(m)
		if strings.Contains(text, "[goal]\n") && strings.Contains(text, guidance) {
			n++
		}
	}
	return n
}

func assertWireHasPlanningGuidanceOnce(t *testing.T, msgs []map[string]any, guidance string) {
	t.Helper()
	assertWireSystemClean(t, msgs, guidance)
	if n := countWirePlanningGuidance(msgs, guidance); n != 1 {
		t.Fatalf("user [goal] planning guidance count = %d, want 1", n)
	}
	for _, m := range msgs {
		text := wireMessageText(m)
		if strings.Contains(text, guidance) && strings.Contains(text, "completionCriterion") && strings.Contains(text, "verifyCommand") && strings.Contains(text, "add_todo") {
			return
		}
	}
	t.Fatal("planning guidance message missing completionCriterion/verifyCommand/add_todo")
}

func assertWireSystemClean(t *testing.T, msgs []map[string]any, guidance string) {
	t.Helper()
	for i, m := range msgs {
		role, _ := m["role"].(string)
		if role != "system" {
			continue
		}
		text := wireMessageText(m)
		if strings.Contains(text, guidance) || strings.Contains(text, "[goal]") {
			t.Errorf("system message %d contains goal planning guidance", i)
		}
	}
}

func assertWirePrefixPreserved(t *testing.T, prev, next []map[string]any) {
	t.Helper()
	if len(next) <= len(prev) {
		t.Fatalf("next request message count %d must exceed previous %d", len(next), len(prev))
	}
	for i := range prev {
		pb, _ := json.Marshal(prev[i])
		nb, _ := json.Marshal(next[i])
		if string(pb) != string(nb) {
			t.Fatalf("message %d changed between requests (append-only violated):\nprev=%s\nnext=%s", i, pb, nb)
		}
	}
}
