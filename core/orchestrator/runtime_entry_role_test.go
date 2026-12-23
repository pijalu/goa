// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

type leadProbe struct {
	turns       atomic.Int32
	workerTurns atomic.Int32
	mu          sync.Mutex
	kickoff     string
	turn1Start  chan struct{}
	steerSeen   chan string
}

func (p *leadProbe) recordKickoff(s string) {
	p.mu.Lock()
	if p.kickoff == "" {
		p.kickoff = s
	}
	p.mu.Unlock()
}

func (p *leadProbe) firstKickoff() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.kickoff
}

func (p *leadProbe) factory(role, model string, _ AcquireOptions) (*AgentHandle, error) {
	h := NewAgentHandle("", role, model)
	h.Run = func(ctx context.Context, prompt string) error {
		if role != "lead" {
			p.workerTurns.Add(1)
			h.AppendMessage("STATUS: PASS\nSummary: worker done")
			return nil
		}
		p.recordKickoff(prompt)
		if p.turns.Add(1) == 1 {
			close(p.turn1Start)
			return p.runFirstLeadTurn(ctx, h)
		}
		h.AppendMessage("FINAL: lead subsequent turn")
		return nil
	}
	return h, nil
}

func (p *leadProbe) runFirstLeadTurn(ctx context.Context, h *AgentHandle) error {
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if extra := h.DrainSteering(); len(extra) > 0 {
			p.steerSeen <- strings.Join(extra, " ")
			h.AppendMessage("FINAL: lead handled objective with steering")
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Millisecond):
		}
	}
	h.AppendMessage("FINAL: lead finished without steering")
	return nil
}

func TestRuntime_CustomEntryRoleCoordinatorTopologyAndRoster(t *testing.T) {
	cfg := config.OrchestratorConfig{
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub", EntryRole: "Lead"},
		Roles: map[string]config.OrchestratorRole{
			"lead":   {Model: "lead-m"},
			"worker": {Model: "worker-m"},
		},
	}
	rt := &Runtime{topology: TopologyHub, cfg: cfg}
	rt.cfg.Roles = config.NormalizeOrchestratorRoles(rt.cfg.Roles)
	if got := rt.coordinatorRole(); got != "lead" {
		t.Fatalf("coordinatorRole() = %q, want lead", got)
	}
	if managed := rt.managedRoles(); len(managed) != 1 || managed[0] != "worker" {
		t.Fatalf("managedRoles = %v, want [worker]", managed)
	}
	roster := rt.specialistRosterText()
	if strings.Contains(roster, "- lead:") || !strings.Contains(roster, "- worker:") {
		t.Errorf("specialistRosterText for entry_role=lead wrong:\n%s", roster)
	}

	rtNonHub := &Runtime{topology: TopologyFanout, cfg: cfg}
	if got := rtNonHub.coordinatorRole(); got != "orchestrator" {
		t.Errorf("non-hub coordinatorRole = %q, want orchestrator", got)
	}
	rtMissing := &Runtime{topology: TopologyHub, cfg: config.OrchestratorConfig{
		Defaults: config.OrchestratorDefaultsConfig{EntryRole: "ghost"},
		Roles:    map[string]config.OrchestratorRole{"worker": {Model: "m"}},
	}}
	if got := rtMissing.coordinatorRole(); got != "orchestrator" {
		t.Errorf("missing entry_role fallback = %q, want orchestrator", got)
	}
}

func TestRuntime_CustomEntryRoleRunsLoopAndReceivesSteering(t *testing.T) {
	probe := &leadProbe{turn1Start: make(chan struct{}), steerSeen: make(chan string, 1)}
	cfg := config.OrchestratorConfig{
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub", EntryRole: "Lead"},
		Roles: map[string]config.OrchestratorRole{
			"lead":   {Model: "lead-m"},
			"worker": {Model: "worker-m"},
		},
		Pool: config.OrchestratorPoolConfig{MaxTotalAgents: 4},
	}
	rt, err := NewRuntime(cfg, NewBoundedAgentPool(cfg, probe.factory), nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.topology = TopologyHub
	rt.cfg.Roles = config.NormalizeOrchestratorRoles(rt.cfg.Roles)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- rt.Run(ctx, "ship custom-entry feature") }()

	select {
	case <-probe.turn1Start:
	case <-time.After(3 * time.Second):
		t.Fatal("lead coordinator never started turn 1")
	}
	if ok := rt.SteerOrchestrator("include unit tests"); !ok {
		t.Errorf("SteerOrchestrator returned false while lead loop is active")
	}
	select {
	case got := <-probe.steerSeen:
		if !strings.Contains(got, "include unit tests") {
			t.Errorf("steering text delivered to lead = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("lead handle never received live steering")
	}
	if err := <-errCh; err != nil {
		t.Fatalf("rt.Run returned error: %v", err)
	}
	if !strings.Contains(probe.firstKickoff(), "ship custom-entry feature") {
		t.Errorf("lead kickoff prompt missing user objective:\n%s", probe.firstKickoff())
	}
	if probe.turns.Load() != 1 || probe.workerTurns.Load() != 0 {
		t.Errorf("turns: lead=%d worker=%d, want lead=1 worker=0", probe.turns.Load(), probe.workerTurns.Load())
	}
}
