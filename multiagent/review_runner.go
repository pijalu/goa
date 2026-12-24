// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pijalu/goa/internal/agentic"
	gorole "github.com/pijalu/goa/internal/role"
	"github.com/pijalu/goa/prompts"
)

var roleReviewIDs delegationIDMinter

// RunRoleReview runs one review turn on a pooled reviewer role and returns the
// reviewer text WITHOUT sending it to main or requiring RequestReviewTool to
// be enabled. It holds the pool's per-role run lock across the turn so shared
// role agents never interleave concurrent turns, and appends the embedded
// verdict-marker instruction so non-companion roles follow the exact contract.
func RunRoleReview(ctx context.Context, pool *AgentPool, orch *ForegroundOrchestrator, role, prompt string) (string, error) {
	if pool == nil {
		return "", errors.New("agent pool not configured for review")
	}
	if role == "" {
		role = gorole.Companion
	}
	if ctx == nil {
		ctx = delegationContext(orch)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}

	releaseRun := pool.LockRoleRun(role)
	defer releaseRun()

	a, err := pool.GetOrCreate(role)
	if err != nil {
		return "", fmt.Errorf("create reviewer %s: %w", role, err)
	}
	instruction, err := prompts.LoadTeamReviewQuorumPrompt()
	if err != nil {
		return "", err
	}
	fullPrompt := strings.TrimSpace(prompt) + "\n\n" + strings.TrimSpace(instruction)

	delegationID := roleReviewIDs.mint(role)
	defer beginDelegation(orch, role, delegationID)()

	if err := runFreshRoleTurn(ctx, a, fullPrompt); err != nil {
		emitDelegationState(orch, role, delegationID, DelegationFailed, err.Error())
		return "", fmt.Errorf("reviewer %s run: %w", role, err)
	}
	review := collectAgentOutput(pool, role)
	emitDelegationState(orch, role, delegationID, DelegationCompleted, "")
	return review, nil
}

// DeliverReviewFeedback delivers review findings to main through the same
// AgentBus -> main inbox (CommConnector) channel WorkflowCompanionMinor uses.
// It honors ctx cancellation and max companion cycles, uses ctx (never
// context.Background()) for the send, and never rewrites main history.
func (o *ForegroundOrchestrator) DeliverReviewFeedback(ctx context.Context, feedback string) error {
	if o == nil {
		return errors.New("foreground orchestrator not configured")
	}
	if ctx == nil {
		ctx = delegationContext(o)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if o.companionCountExceeded() {
		o.emit("system", "main", "Companion: max cycles reached")
		return nil
	}
	o.companionCountMu.Lock()
	o.companionMsgCount++
	o.companionCountMu.Unlock()
	o.emitKind("system", "main", "", "companion_cycle")
	if o.agentBus == nil {
		return errors.New("no agent bus configured")
	}
	labeled := fmt.Sprintf("Message from companion:\n```\n%s\n```", feedback)
	return o.agentBus.Send(ctx, agentic.CommMessage{
		From:    gorole.Companion,
		To:      gorole.Main,
		Content: labeled,
	})
}
