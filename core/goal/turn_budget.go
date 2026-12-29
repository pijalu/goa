// SPDX-License-Identifier: GPL-3.0-or-later

package goal

// SetSessionTurnBudget sets the session-only turn budget override applied to
// newly created unbound goals while an active team governs the session. Values
// <= 0 clear the override (falling back to goals.default_turn_budget). It never
// mutates existing goals and never persists to state store or YAML.
func (m *GoalMode) SetSessionTurnBudget(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n < 0 {
		n = 0
	}
	m.sessionTurnBudget = n
}

// SessionTurnBudget returns the current session-only turn budget override
// (0 = no session override; goals.default_turn_budget applies).
func (m *GoalMode) SessionTurnBudget() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.sessionTurnBudget
}

// SetTeamBudgetFunc wires a lookup resolving defaults.turn_budget for an
// explicitly goal-bound team name. The function is invoked without m.mu held.
func (m *GoalMode) SetTeamBudgetFunc(fn func(teamName string) int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.teamBudgetFn = fn
}

func (m *GoalMode) teamBudgetFor(teamName string) int {
	if teamName == "" {
		return 0
	}
	m.mu.RLock()
	fn := m.teamBudgetFn
	m.mu.RUnlock()
	if fn == nil {
		return 0
	}
	return fn(teamName)
}

// resolveNewGoalTurnBudgetLocked computes the initial turn budget for a new
// goal (caller holds m.mu):
//   - goal explicitly bound to a team: that team's budget when > 0, else
//     defaultTurnBudget (team turn_budget: 0 inherits goals.default_turn_budget);
//   - unbound goal: sessionTurnBudget when > 0, else defaultTurnBudget.
//
// Existing goals are never touched, and explicit SetBudgetLimits afterwards
// always overrides the initial value.
func (m *GoalMode) resolveNewGoalTurnBudgetLocked(teamName string, teamBudget int) int {
	if teamName != "" {
		if teamBudget > 0 {
			return teamBudget
		}
	} else if m.sessionTurnBudget > 0 {
		return m.sessionTurnBudget
	}
	if m.defaultTurnBudget > 0 {
		return m.defaultTurnBudget
	}
	return 0
}
