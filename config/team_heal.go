// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/pijalu/goa/internal"
	"gopkg.in/yaml.v3"
)

// teamFieldHeal describes one deterministic field correction applied to a
// team definition in memory (or on a repaired YAML node).
type teamFieldHeal struct {
	Field  string // dotted field path relative to teams.definitions.<name>
	Bad    string
	Fixed  string
	Reason string
}

// namedTeamFieldHeals groups one team's field corrections for reporting.
type namedTeamFieldHeals struct {
	Name  string
	Heals []teamFieldHeal
}

func isKnownTeamTrigger(t string) bool {
	switch t {
	case TeamTriggerTurnEnd, TeamTriggerGoalComplete, TeamTriggerGoalTurn, TeamTriggerFileCommit, TeamTriggerRunComplete:
		return true
	default:
		return false
	}
}

// healTeamReviewPolicy heals invalid review-policy/reviewer combinations
// without touching or removing any member. The resulting Review satisfies
// validateTeamReview's reviewer-presence contract.
func healTeamReviewPolicy(def TeamDefinition) (TeamDefinition, *teamFieldHeal) {
	hasReviewers := len(def.Reviewers()) > 0
	orig := def.Review
	switch orig {
	case "", TeamReviewOff, TeamReviewAgent, TeamReviewFramework, TeamReviewGated:
	default:
		if hasReviewers {
			def.Review = TeamReviewAgent
		} else {
			def.Review = TeamReviewOff
		}
		return def, &teamFieldHeal{
			Field: "review", Bad: orig, Fixed: def.Review,
			Reason: "unknown review policy; selected a valid policy matching reviewer presence (member roles/models kept)",
		}
	}
	switch def.Review {
	case TeamReviewAgent, TeamReviewFramework, TeamReviewGated:
		if !hasReviewers {
			def.Review = TeamReviewOff
			return def, &teamFieldHeal{
				Field: "review", Bad: orig, Fixed: TeamReviewOff,
				Reason: "review policy requires at least one reviewer member and none are configured",
			}
		}
	case TeamReviewOff:
		if hasReviewers {
			def.Review = TeamReviewAgent
			return def, &teamFieldHeal{
				Field: "review", Bad: orig, Fixed: TeamReviewAgent,
				Reason: "'off' with reviewer members is not allowed (off means no reviewers); kept reviewer members/models and applied default 'agent' (switch reviewer roles to worker to disable review)",
			}
		}
	}
	return def, nil
}

// healTeamTriggers drops unknown trigger entries and guarantees a non-empty
// trigger list for the gated policy.
func healTeamTriggers(def TeamDefinition) (TeamDefinition, *teamFieldHeal) {
	orig := def.ReviewGates.Triggers
	var valid, unknown []string
	for _, t := range orig {
		if isKnownTeamTrigger(t) {
			valid = append(valid, t)
		} else {
			unknown = append(unknown, t)
		}
	}
	if len(unknown) > 0 {
		def.ReviewGates.Triggers = append([]string(nil), valid...)
		fixed := strings.Join(valid, ", ")
		reason := "dropped unknown trigger names"
		if len(valid) == 0 && def.Review == TeamReviewGated {
			def.ReviewGates.Triggers = []string{TeamTriggerTurnEnd}
			fixed = TeamTriggerTurnEnd
			reason = "no valid trigger names remain and 'gated' review requires at least one trigger; defaulted to 'turn_end'"
		} else if fixed == "" {
			fixed = "(cleared)"
		}
		return def, &teamFieldHeal{
			Field: "review_gates.triggers", Bad: strings.Join(unknown, ", "), Fixed: fixed, Reason: reason,
		}
	}
	if def.Review == TeamReviewGated && len(orig) == 0 {
		def.ReviewGates.Triggers = []string{TeamTriggerTurnEnd}
		return def, &teamFieldHeal{
			Field: "review_gates.triggers", Bad: "[]", Fixed: TeamTriggerTurnEnd,
			Reason: "'gated' review requires at least one trigger; defaulted to 'turn_end'",
		}
	}
	return def, nil
}

// healTeamGatesAndDelegation resets invalid quorum and delegation values to
// the inherited defaults (effective values "all" and "agent").
func healTeamGatesAndDelegation(def TeamDefinition) (TeamDefinition, []teamFieldHeal) {
	var heals []teamFieldHeal
	switch def.ReviewGates.Quorum {
	case "", TeamQuorumAll, TeamQuorumAny:
	default:
		heals = append(heals, teamFieldHeal{
			Field: "review_gates.quorum", Bad: def.ReviewGates.Quorum, Fixed: TeamQuorumAll,
			Reason: "quorum must be 'all' or 'any'; reset to default 'all'",
		})
		def.ReviewGates.Quorum = ""
	}
	switch def.Delegation {
	case "", TeamDelegationAgent, TeamDelegationOff:
	default:
		heals = append(heals, teamFieldHeal{
			Field: "delegation", Bad: def.Delegation, Fixed: TeamDelegationAgent,
			Reason: "delegation must be 'agent' or 'off'; reset to default 'agent'",
		})
		def.Delegation = ""
	}
	return def, heals
}

// healTeamTurnBudget clamps a negative defaults.turn_budget to 0 (inherit).
func healTeamTurnBudget(def TeamDefinition) (TeamDefinition, *teamFieldHeal) {
	if def.Defaults.TurnBudget >= 0 {
		return def, nil
	}
	orig := strconv.Itoa(def.Defaults.TurnBudget)
	def.Defaults.TurnBudget = 0
	return def, &teamFieldHeal{
		Field: "defaults.turn_budget", Bad: orig, Fixed: "0",
		Reason: "turn_budget must be >= 0 (0 inherits goals.default_turn_budget)",
	}
}

// healTeamReviewFields applies all deterministic field heals to one team
// definition. Review policy heals first so trigger defaulting sees the
// healed policy. Members, models, and providers are never modified.
func healTeamReviewFields(def TeamDefinition) (TeamDefinition, []teamFieldHeal) {
	if _, err := def.ResolvedMembers(); err != nil {
		// Shorthand/members mix is structural: leave for single-team recovery.
		return def, nil
	}
	var heals []teamFieldHeal
	appendHeal := func(h *teamFieldHeal) {
		if h != nil {
			heals = append(heals, *h)
		}
	}
	var h *teamFieldHeal
	def, h = healTeamReviewPolicy(def)
	appendHeal(h)
	def, h = healTeamTriggers(def)
	appendHeal(h)
	var enumHeals []teamFieldHeal
	def, enumHeals = healTeamGatesAndDelegation(def)
	heals = append(heals, enumHeals...)
	def, h = healTeamTurnBudget(def)
	appendHeal(h)
	return def, heals
}

// healTeamsSectionFields applies field heals across all definitions in a
// deterministic (sorted team name) order.
func healTeamsSectionFields(tc *TeamsConfig) []namedTeamFieldHeals {
	if tc == nil || len(tc.Definitions) == 0 {
		return nil
	}
	names := make([]string, 0, len(tc.Definitions))
	for name := range tc.Definitions {
		names = append(names, name)
	}
	sort.Strings(names)

	var out []namedTeamFieldHeals
	for _, name := range names {
		healed, heals := healTeamReviewFields(tc.Definitions[name])
		if len(heals) == 0 {
			continue
		}
		tc.Definitions[name] = healed
		out = append(out, namedTeamFieldHeals{Name: name, Heals: heals})
	}
	return out
}

// emitTeamHeal records a heal in LoadReport and surfaces a warning through
// the standard diagnostic path (stderr or diagnostic sink).
func (cl *CascadeLoader) emitTeamHeal(rep *LoadReport, h Heal) {
	if rep != nil {
		rep.Healed = append(rep.Healed, h)
	}
	cl.ReportDiagnostic(rep, DiagnosticWarning, h.Describe())
}

// healTeamReviewFieldsWithReport heals narrow team fields in memory during
// normalizeWithReport, leaving every layer file on disk untouched.
func (cl *CascadeLoader) healTeamReviewFieldsWithReport(cfg *Config, rep *LoadReport) {
	for _, group := range healTeamsSectionFields(&cfg.Teams) {
		for _, fh := range group.Heals {
			cl.emitTeamHeal(rep, Heal{
				Source: cl.teamHealSource(group.Name),
				Key:    "teams.definitions." + group.Name + "." + fh.Field,
				Bad:    fh.Bad,
				Fixed:  fh.Fixed,
				Reason: fh.Reason,
			})
		}
	}
}

// teamHealSource returns the cascade layer file path that defines teamName
// (local → project/explicit → home), falling back to the home config path so
// repair offers always target a real config file.
func (cl *CascadeLoader) teamHealSource(teamName string) string {
	var candidates []string
	if cl.configPath != "" {
		candidates = append(candidates, cl.configPath)
	} else {
		candidates = append(candidates,
			filepath.Join(cl.projectDir, ".goa", "config.local.yaml"),
			filepath.Join(cl.projectDir, ".goa", "config.yaml"),
		)
	}
	homePath := filepath.Join(cl.homeDir, ".goa", "config.yaml")
	candidates = append(candidates, homePath)

	for _, p := range candidates {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var layer struct {
			Teams struct {
				Definitions map[string]yaml.Node `yaml:"definitions"`
			} `yaml:"teams"`
		}
		if err := yaml.Unmarshal(data, &layer); err != nil {
			continue
		}
		if _, ok := layer.Teams.Definitions[teamName]; ok {
			return p
		}
	}
	return homePath
}

// recoverInvalidTeamsOnly is the loader's last-resort safety net for team
// errors that have no narrow field heal (bad workflow loops, member role
// typos, mixed shorthand+members, etc.). It drops only the still-invalid team
// definitions on a candidate copy and commits them to memory ONLY when the
// whole candidate then validates: non-team errors never drop teams, and
// tools.delegate_to.roles keys are validated against the candidate's
// surviving team member names (never wiped, never left dangling by a drop).
// Never touches models/providers/valid teams and never writes files.
func (cl *CascadeLoader) recoverInvalidTeamsOnly(cfg *Config, rep *LoadReport) bool {
	if ValidateTeamsSection(cfg) == nil {
		return false
	}
	cand := cfg.DeepCopy()
	var dropped []string
	reasons := make(map[string]string)
	for _, name := range cand.TeamNames() {
		if err := cand.validateSingleTeamDefinition(name, cand.Teams.Definitions[name]); err != nil {
			delete(cand.Teams.Definitions, name)
			dropped = append(dropped, name)
			reasons[name] = singleLineReason(err)
		}
	}
	if len(dropped) == 0 {
		return false
	}
	droppedActive := cand.Teams.Active
	activeCleared := false
	if droppedActive != "" {
		if _, ok := cand.Teams.Definitions[droppedActive]; !ok {
			cand.Teams.Active = ""
			activeCleared = true
		}
	}
	if cand.Validate() != nil {
		return false
	}
	for _, name := range dropped {
		delete(cfg.Teams.Definitions, name)
		cl.emitTeamHeal(rep, Heal{
			Source: cl.teamHealSource(name),
			Key:    "teams.definitions." + name,
			Bad:    name,
			Fixed:  "removed",
			Reason: "invalid team definition dropped in memory only to preserve user layers: " + reasons[name],
		})
	}
	if activeCleared {
		cfg.Teams.Active = ""
		cl.ReportDiagnostic(rep, DiagnosticWarning, fmt.Sprintf("teams.active %q cleared because its team definition was dropped in memory", droppedActive))
	}
	return true
}

func singleLineReason(err error) string {
	return strings.Join(strings.Fields(err.Error()), " ")
}

// ── Confirmed file repair (RepairLayerFile) ────────────────────────────────

// teamDefinitionStructuralProblem reports a team-local structural defect
// independent of cross-layer model/provider catalogs (bad names, roles,
// main count, member mix, thinking level, workflow). Such teams can never
// pass Config.Validate on reload even after cross-layer model rebinding.
func teamDefinitionStructuralProblem(name string, def TeamDefinition) string {
	if !IsValidTeamName(name) {
		return "invalid team name"
	}
	members, err := def.ResolvedMembers()
	if err != nil {
		return err.Error()
	}
	mains := 0
	for _, rm := range members {
		if problem := memberStructuralProblem(rm); problem != "" {
			return problem
		}
		if rm.Member.Role == TeamRoleMain {
			mains++
		}
	}
	if mains != 1 {
		return fmt.Sprintf("exactly one member with role 'main' is required (got %d)", mains)
	}
	if err := def.ValidateWorkflow(); err != nil {
		return err.Error()
	}
	return ""
}

func memberStructuralProblem(rm ResolvedMember) string {
	mp := "members." + rm.Name
	if !IsValidMemberName(rm.Name) {
		return mp + ": member name must match [a-z0-9][a-z0-9-]{0,63}"
	}
	switch rm.Member.Role {
	case TeamRoleMain, TeamRoleReviewer, TeamRoleWorker:
	default:
		return fmt.Sprintf("%s.role: must be 'main', 'reviewer', or 'worker' (got %q)", mp, rm.Member.Role)
	}
	if rm.Member.ThinkingLevel != "" && !internal.IsValidThinkingLevel(rm.Member.ThinkingLevel) {
		return fmt.Sprintf("%s.thinking_level: unknown level %q", mp, rm.Member.ThinkingLevel)
	}
	return ""
}

// repairTeamNodes applies the exact same team field heals and structural
// last-resort removals to a config YAML document tree so accepting the
// repair offer makes subsequent loads converge with zero heals.
func repairTeamNodes(root *yaml.Node, source string, report func(string)) bool {
	defsNode := findYamlNode(root, []string{"teams", "definitions"})
	if defsNode == nil || defsNode.Kind != yaml.MappingNode {
		return false
	}
	defs, ok := decodeTeamDefinitionsNode(defsNode)
	if !ok {
		return false
	}
	healedChanged := applyTeamFieldHealsToNodes(defsNode, defs, source, report)
	deleted, pruneChanged := pruneUnhealableTeamNodes(root, defs, source, report)
	if pruneChanged {
		if activeNode := findYamlNode(root, []string{"teams", "active"}); activeNode != nil && deleted[activeNode.Value] {
			deleteYamlNode(root, []string{"teams", "active"})
		}
	}
	return healedChanged || pruneChanged
}

func applyTeamFieldHealsToNodes(defsNode *yaml.Node, defs map[string]TeamDefinition, source string, report func(string)) bool {
	changed := false
	tc := TeamsConfig{Definitions: defs}
	for _, group := range healTeamsSectionFields(&tc) {
		for _, fh := range group.Heals {
			val := healedTeamFieldValue(tc.Definitions[group.Name], fh.Field)
			path := append([]string{group.Name}, strings.Split(fh.Field, ".")...)
			if err := setYamlNodeValue(defsNode, path, val); err != nil {
				continue
			}
			changed = true
			report(fmt.Sprintf("teams.definitions.%s.%s in %s: %q is invalid — %s; corrected to %q", group.Name, fh.Field, source, fh.Bad, fh.Reason, fh.Fixed))
		}
	}
	return changed
}

func pruneUnhealableTeamNodes(root *yaml.Node, defs map[string]TeamDefinition, source string, report func(string)) (map[string]bool, bool) {
	names := make([]string, 0, len(defs))
	for name := range defs {
		names = append(names, name)
	}
	sort.Strings(names)
	deleted := map[string]bool{}
	for _, name := range names {
		problem := teamDefinitionStructuralProblem(name, defs[name])
		if problem == "" {
			continue
		}
		deleteYamlNode(root, []string{"teams", "definitions", name})
		delete(defs, name)
		deleted[name] = true
		report(fmt.Sprintf("teams.definitions.%s in %s removed — invalid team definition (%s); other layers and catalog kept", name, source, problem))
	}
	return deleted, len(deleted) > 0
}

func decodeTeamDefinitionsNode(defsNode *yaml.Node) (map[string]TeamDefinition, bool) {
	data, err := yaml.Marshal(defsNode)
	if err != nil {
		return nil, false
	}
	var defs map[string]TeamDefinition
	if err := yaml.Unmarshal(data, &defs); err != nil {
		return nil, false
	}
	if defs == nil {
		defs = map[string]TeamDefinition{}
	}
	return defs, true
}

func healedTeamFieldValue(def TeamDefinition, field string) any {
	switch field {
	case "review":
		return def.Review
	case "review_gates.triggers":
		return def.ReviewGates.Triggers
	case "review_gates.quorum":
		return def.ReviewGates.Quorum
	case "delegation":
		return def.Delegation
	case "defaults.turn_budget":
		return def.Defaults.TurnBudget
	default:
		return ""
	}
}
