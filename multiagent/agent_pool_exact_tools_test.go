// SPDX-License-Identifier: GPL-3.0-or-later

package multiagent

import (
	"testing"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
)

func TestCreateEphemeralAgent_ExactAllowedTools(t *testing.T) {
	poolTools := []agentic.Tool{
		&agenticToolMock{name: "read"}, &agenticToolMock{name: "bash"}, &agenticToolMock{name: "edit"},
	}
	cases := []struct {
		name    string
		cfg     AgentConfig
		wantLen int
	}{
		{"legacy nil allowed grants all pool tools", AgentConfig{}, 3},
		{"ExactAllowedTools with empty list grants zero pool tools", AgentConfig{ExactAllowedTools: true}, 0},
		{"ExactAllowedTools with read grants only read", AgentConfig{AllowedTools: []string{"read"}, ExactAllowedTools: true}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := NewAgentPool(testModel("exact-tools-model"), provider.StreamOptions{}, poolTools)
			agent, err := p.CreateEphemeralAgent("role", tc.cfg)
			if err != nil {
				t.Fatalf("CreateEphemeralAgent: %v", err)
			}
			if got := len(agent.Tools()); got != tc.wantLen {
				t.Fatalf("agent tools len = %d, want %d", got, tc.wantLen)
			}
		})
	}
}
