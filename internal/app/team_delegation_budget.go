// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"fmt"
	"strings"
)

// wireTeamDelegationRuntime installs the single startup delegation policy hook
// on delegate_to. The hook reads the lock-free effective delegation snapshot
// dynamically on every Execute call, so team switches and deactivation take
// effect immediately without re-registering or stacking callbacks (and never
// re-lock team.Manager.mu re-entrantly during prompt refreshes).
func wireTeamDelegationRuntime(subs *subsystems) {
	if subs == nil || subs.delegateTool == nil {
		return
	}
	subs.delegateTool.SetDelegationAllowedFunc(func(_ string) (bool, string) {
		teamName, off := effectiveDelegationState(subs)
		if !off {
			return true, ""
		}
		return false, fmt.Sprintf("delegation is disabled by active team '%s' (delegation: off)", teamName)
	})
}

func effectiveDelegationState(subs *subsystems) (teamName string, delegationOff bool) {
	if subs == nil || subs.teamManager == nil {
		return "", false
	}
	return subs.teamManager.EffectiveDelegationState()
}

// teamDelegationToolAvailable reports whether delegate_to may be advertised
// and invoked: false iff the effective team sets delegation: off. agent /
// agent_swarm tools and pool member registrations are unaffected. Reads the
// lock-free snapshot so system-prompt refreshes under team.Manager.mu are safe.
func teamDelegationToolAvailable(subs *subsystems) bool {
	_, off := effectiveDelegationState(subs)
	return !off
}

// wireTeamTurnBudgetRuntime installs the single startup lookup used by
// GoalMode.CreateGoal for goals explicitly bound to a team (input.Team).
// Session-level team defaults apply through teamSessionController's session
// turn budget override instead, so bound goals with turn_budget: 0 inherit
// goals.default_turn_budget cleanly.
func wireTeamTurnBudgetRuntime(subs *subsystems) {
	if subs == nil || subs.teamManager == nil || subs.goalManager == nil || subs.goalManager.Mode == nil {
		return
	}
	tm := subs.teamManager
	subs.goalManager.Mode.SetTeamBudgetFunc(func(teamName string) int {
		def, ok := tm.Resolve(strings.TrimSpace(teamName))
		if !ok || def.Defaults.TurnBudget <= 0 {
			return 0
		}
		return def.Defaults.TurnBudget
	})
}
