// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"context"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands/help"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/tui"
)

// OrchestrateBuilder builds a Runtime for one orchestration run. The production
// implementation (internal/app.OrchestratorAdapter) bridges to a real agent
// pool; the interface keeps this package free of internal/app (no import cycle).
type OrchestrateBuilder = orchestrator.Builder

// OrchestrateCommand runs multi-agent orchestrations: per-run topology
// selection (hub/fanout/pipeline), goal binding, listing, resuming, and
// per-target steering. It is the user-facing surface over core/orchestrator.
type OrchestrateCommand struct {
	Builder  OrchestrateBuilder // builds a wired Runtime per run
	Active   *orchestrator.ActiveRuntime
	RootDir  string         // event-store root, typically ".goa/orchestrator"
	GoalMode *goal.GoalMode // optional; enables goal binding
	// ShowBrowser is set by the TUI host to open the dedicated orchestrator
	// browser overlay. When nil, /orchestrate:browser returns an error.
	ShowBrowser func()
	// SelectAgentTab selects a tab of the persistent multi-agent run view by
	// key (or 1-based index) and returns the selected tab's label. Set by the
	// TUI host; when nil, /orchestrate:tab returns an error. Named generically
	// so pipeline/swarm reuse it later.
	SelectAgentTab func(key string) (label string, ok bool)
}

func (c *OrchestrateCommand) Name() string { return "orchestrate" }
func (c *OrchestrateCommand) Aliases() []string {
	return []string{"orch", "orchestration", "orchestrator"}
}
func (c *OrchestrateCommand) ShortHelp() string {
	return "Run a multi-agent orchestration (bare /orchestrate or :template:<id>; manage with :manage)"
}
func (c *OrchestrateCommand) LongHelp() string { return help.LongHelp(c.Name()) }

// flashFmt flashes a formatted status message to the user. Use this for
// messages that must be visible after an asynchronous callback returns.
func flashFmt(ctx core.Context, format string, args ...interface{}) {
	ctx.Flash(fmt.Sprintf(format, args...))
}

// flashStr flashes a literal status message to the user. Use this for
// messages that must be visible after an asynchronous callback returns.
func flashStr(ctx core.Context, s string) {
	ctx.Flash(s)
}

// CompleteArgs implements core.ArgCompleter.
func (c *OrchestrateCommand) CompleteArgs(ctx core.Context, prefix string) []core.ArgCompletion {
	return orchestrateArgCompletions(ctx, prefix)
}

// Run dispatches to the parsed subcommand. Missing required fields trigger
// interactive prompts instead of hard errors.
func (c *OrchestrateCommand) Run(ctx core.Context, args []string) error {
	if c.Builder == nil || c.Active == nil {
		writeStr(ctx, "Orchestration subsystem not available.\n")
		return nil
	}
	in, err := parseOrchestrateInput(args)
	if err != nil {
		return err
	}
	switch in.Subcommand {
	case "":
		if isInteractive(ctx) {
			return c.runNewInteractive(ctx, OrchestrateInput{})
		}
		return c.usage(ctx)
	case "manage":
		return c.showManageMenu(ctx)
	default:
		return c.runSubcommand(ctx, in)
	}
}

func (c *OrchestrateCommand) runSubcommand(ctx core.Context, in OrchestrateInput) error {
	switch in.Subcommand {
	case "new":
		return c.runNewInteractive(ctx, in)
	case "list":
		return c.runListInteractive(ctx)
	case "resume":
		return c.runResumeInteractive(ctx, in)
	case "delete":
		return c.runDeleteInteractive(ctx, in)
	case "steer":
		return c.runSteerInteractive(ctx, in)
	case "tab":
		return c.runTab(ctx, in)
	case "browser":
		return c.runBrowser(ctx)
	default:
		c.usage(ctx)
		return fmt.Errorf("unknown /orchestrate subcommand: %s", in.Subcommand)
	}
}

func (c *OrchestrateCommand) usage(ctx core.Context) error {
	writeStr(ctx, "Usage:\n")
	writeStr(ctx, "  /orchestrate (or /orchestrator)   Select template → objective → run (active session model for model: main roles).\n")
	writeStr(ctx, "  /orchestrate:manage              Open orchestration management (new/templates/roles/entry role/resume/list/delete/browser/steer).\n")
	writeStr(ctx, "  /orchestrate:template:xyz        New run using template xyz (literal :template:xyz marker).\n")
	writeStr(ctx, "  /orchestrate:new:template=xyz[,topology=hub][,name=alias][,objective=<text>]\n")
	writeStr(ctx, "  /orchestrate:new:[topology=hub][,name=alias][,objective=<text>]\n")
	writeStr(ctx, "  Template selection never changes the active session model. Aliases: /orch, /orchestration, /orchestrator.\n")
	writeStr(ctx, "  /orchestrate:list\n")
	writeStr(ctx, "  /orchestrate:resume:id=<run-id>\n")
	writeStr(ctx, "  /orchestrate:delete:id=<run-id|*>[,confirm=true]\n")
	writeStr(ctx, "  /orchestrate:steer:id=<agent-id|all|orchestrator>,message=<text>\n")
	writeStr(ctx, "  /orchestrate:tab:<stats|conversation|1|2>  Select internal run-view tab (flashes its label).\n")
	writeStr(ctx, "  /orchestrate:browser            Open the dedicated run browser overlay.\n")
	return nil
}

// --- interactive entry points ------------------------------------------------

func isInteractive(ctx core.Context) bool {
	return ctx.SelectOptionFunc != nil && ctx.ShowInputFunc != nil
}

// showManageMenu renders management actions under /orchestrate:manage (and
// /orchestrate manage when invoked through argument parsing). Bare interactive
// /orchestrate and /orchestrator go straight to template selection instead.
func (c *OrchestrateCommand) showManageMenu(ctx core.Context) error {
	if !isInteractive(ctx) {
		return c.usage(ctx)
	}
	items := []tui.SelectorItem{
		{Value: "new", Label: "new", Description: "start a new orchestration (template → objective → run)", PreserveOrder: true, NonDeletable: true},
		{Value: "templates", Label: "templates", Description: "manage orchestration templates and built-in default", PreserveOrder: true, NonDeletable: true},
		{Value: "roles", Label: "roles", Description: "manage global roles (name / provider / model / thinking / prompt / tools)", PreserveOrder: true, NonDeletable: true},
		{Value: "entry_role", Label: "request role (entry_role)", Description: "choose the role that receives the user objective", PreserveOrder: true, NonDeletable: true},
		{Value: "resume", Label: "resume", Description: "resume an existing run", PreserveOrder: true, NonDeletable: true},
		{Value: "list", Label: "list", Description: "list all runs", PreserveOrder: true, NonDeletable: true},
		{Value: "delete", Label: "delete", Description: "delete a run or all runs", PreserveOrder: true, NonDeletable: true},
		{Value: "browser", Label: "browser", Description: "open the orchestrator browser overlay", PreserveOrder: true, NonDeletable: true},
		{Value: "steer", Label: "steer", Description: "steer a live agent or role", PreserveOrder: true, NonDeletable: true},
	}
	ctx.SelectOption("Orchestrate manage:", items, "", func(selected string, ok bool) {
		c.onManageMenuSelected(ctx, selected, ok)
	})
	return nil
}

// manageConfigOpeners maps manage-menu keys to config sub-page methods (method
// expressions keep the mapping declarative without per-item closures).
var manageConfigOpeners = map[string]func(*configMenu){
	"templates":  (*configMenu).openOrchestratorTemplates,
	"roles":      (*configMenu).openOrchestratorRoles,
	"entry_role": (*configMenu).openOrchestratorEntryRole,
}

func (c *OrchestrateCommand) onManageMenuSelected(ctx core.Context, selected string, ok bool) {
	if !ok || selected == "" {
		return
	}
	if openPage, found := manageConfigOpeners[selected]; found {
		c.openManageConfigPage(ctx, openPage)
		return
	}
	if err := c.runManageAction(ctx, selected); err != nil {
		flashStr(ctx, err.Error())
	}
}

func (c *OrchestrateCommand) runManageAction(ctx core.Context, selected string) error {
	in := OrchestrateInput{Subcommand: selected}
	switch selected {
	case "new":
		return c.runNewInteractive(ctx, in)
	case "resume":
		return c.runResumeInteractive(ctx, in)
	case "delete":
		return c.runDeleteInteractive(ctx, in)
	case "list":
		return c.runListInteractive(ctx)
	case "browser":
		return c.runBrowser(ctx)
	case "steer":
		return c.runSteerInteractive(ctx, in)
	}
	return nil
}

// openManageConfigPage opens a config sub-page on a standalone menu stack whose
// single parent is this management menu, so Escape returns cleanly to
// "Orchestrate manage:" instead of a /config root page.
func (c *OrchestrateCommand) openManageConfigPage(ctx core.Context, openPage func(*configMenu)) {
	m := newConfigMenu(ctx)
	m.history = []func(){func() { _ = c.showManageMenu(ctx) }}
	m.current = nil
	openPage(m)
}

func (c *OrchestrateCommand) runNewInteractive(ctx core.Context, in OrchestrateInput) error {
	if in.Template == "" && isInteractive(ctx) && ctx.Config != nil {
		if _, needsPicker, err := ResolveOrchestrateConfig(ctx.Config, in, true); err != nil {
			return err
		} else if needsPicker {
			c.pickNewRunTemplate(ctx, in, func(cctx core.Context, pin OrchestrateInput, templateID string, legacy bool) {
				if err := c.promptNewObjective(cctx, pin, templateID, legacy); err != nil {
					flashStr(cctx, err.Error())
				}
			})
			return nil
		}
	}
	return c.promptNewObjective(ctx, in, in.Template, false)
}

// promptNewObjective collects an objective if needed, then resolves and starts
// the new run. When templateID is empty and !legacy, standard noninteractive
// default/legacy selection rules apply.
func (c *OrchestrateCommand) promptNewObjective(ctx core.Context, in OrchestrateInput, templateID string, legacy bool) error {
	if strings.TrimSpace(in.Objective) == "" {
		if !isInteractive(ctx) {
			return fmt.Errorf("missing required argument 'objective'")
		}
		ctx.ShowInput("Objective:", "", func(value string, ok bool) {
			if !ok {
				return
			}
			if strings.TrimSpace(value) == "" {
				flashStr(ctx, "Objective is required; no orchestration started.")
				return
			}
			in.Objective = value
			if err := c.promptNewObjective(ctx, in, templateID, legacy); err != nil {
				flashStr(ctx, err.Error())
			}
		})
		return nil
	}
	return c.startNewWithChoice(ctx, in, templateID, legacy)
}

func (c *OrchestrateCommand) startNewWithChoice(ctx core.Context, in OrchestrateInput, templateID string, legacy bool) error {
	if !legacy && templateID == in.Template {
		return c.doNew(ctx, in)
	}
	var res ResolvedOrchestrateConfig
	var err error
	if legacy {
		res, err = resolveLegacyOrchestrateConfig(ctx.Config, in.Topology)
	} else {
		res, err = resolveTemplateOrchestrateConfig(ctx.Config, templateID, in.Topology)
	}
	if err != nil {
		return err
	}
	return c.startResolvedNew(ctx, in, res)
}

func (c *OrchestrateCommand) runResumeInteractive(ctx core.Context, in OrchestrateInput) error {
	if in.ID != "" {
		return c.doResume(ctx, in)
	}
	if !isInteractive(ctx) {
		return fmt.Errorf("missing required argument 'id'")
	}
	runs, err := c.listableRuns()
	if err != nil {
		return err
	}
	return c.selectRunInteractive(ctx, in, "Resume run:", "No resumable runs found.\n",
		runSelectorItems(runs, true), c.runResumeInteractive)
}

// selectRunInteractive prompts for a run id and re-enters the calling step with the
// selection. Resume and delete want the same flow — list, prompt, re-enter, report —
// so it lives here once and each caller supplies only its items and its next step.
func (c *OrchestrateCommand) selectRunInteractive(ctx core.Context, in OrchestrateInput, prompt, emptyMsg string, items []tui.SelectorItem, reenter func(core.Context, OrchestrateInput) error) error {
	if len(items) == 0 {
		flashStr(ctx, emptyMsg)
		return nil
	}
	ctx.SelectOption(prompt, items, "", func(selected string, ok bool) {
		if !ok || selected == "" {
			return
		}
		in.ID = selected
		if err := reenter(ctx, in); err != nil {
			ctx.Flash(err.Error())
		}
	})
	return nil
}

func (c *OrchestrateCommand) runDeleteInteractive(ctx core.Context, in OrchestrateInput) error {
	if in.ID == "" {
		return c.promptDeleteID(ctx, in)
	}
	if !in.Confirm {
		c.promptDeleteConfirm(ctx, in)
		return nil
	}
	if err := c.doDelete(ctx, in); err != nil {
		return err
	}
	return nil
}

func (c *OrchestrateCommand) promptDeleteID(ctx core.Context, in OrchestrateInput) error {
	if !isInteractive(ctx) {
		return fmt.Errorf("missing required argument 'id'")
	}
	runs, err := c.listableRuns()
	if err != nil {
		return err
	}
	if len(runs) == 0 {
		flashStr(ctx, "No runs to delete.\n")
		return nil
	}
	items := append(runSelectorItems(runs, false), tui.SelectorItem{
		Value:       "*",
		Label:       "— delete all —",
		Description: "remove every orchestration run",
	})
	return c.selectRunInteractive(ctx, in, "Delete run:", "No runs to delete.\n", items, c.runDeleteInteractive)
}

func (c *OrchestrateCommand) promptDeleteConfirm(ctx core.Context, in OrchestrateInput) {
	ctx.SelectOption("Delete "+in.ID+"?", confirmItems(), "no", func(v string, ok bool) {
		if !ok || v != "yes" {
			return
		}
		in.Confirm = true
		if err := c.runDeleteInteractive(ctx, in); err != nil {
			ctx.Flash(err.Error())
		}
	})
}

func (c *OrchestrateCommand) runListInteractive(ctx core.Context) error {
	runs, err := c.listableRuns()
	if err != nil {
		return err
	}
	items := runSelectorItems(runs, false)
	if len(items) == 0 {
		flashStr(ctx, "No orchestration runs found.\n")
		return nil
	}
	ctx.SelectOption("Orchestration runs:", items, "", func(selected string, ok bool) {
		if !ok || selected == "" {
			return
		}
		if err := c.runResumeInteractive(ctx, OrchestrateInput{Subcommand: "resume", ID: selected}); err != nil {
			ctx.Flash(err.Error())
		}
	})
	return nil
}

func (c *OrchestrateCommand) runSteerInteractive(ctx core.Context, in OrchestrateInput) error {
	if in.ID == "" {
		return c.promptSteerID(ctx, in)
	}
	if in.Message == "" {
		return c.promptSteerMessage(ctx, in)
	}
	if err := c.doSteer(ctx, in); err != nil {
		return err
	}
	return nil
}

func (c *OrchestrateCommand) promptSteerID(ctx core.Context, in OrchestrateInput) error {
	if !isInteractive(ctx) {
		return fmt.Errorf("missing required argument 'id'")
	}
	ctx.ShowInput("Agent ID (or all/orchestrator):", "", func(value string, ok bool) {
		if !ok || value == "" {
			return
		}
		in.ID = value
		if err := c.runSteerInteractive(ctx, in); err != nil {
			ctx.Flash(err.Error())
		}
	})
	return nil
}

func (c *OrchestrateCommand) promptSteerMessage(ctx core.Context, in OrchestrateInput) error {
	if !isInteractive(ctx) {
		return fmt.Errorf("missing required argument 'message'")
	}
	ctx.ShowInput("Steer "+in.ID+":", "", func(value string, ok bool) {
		if !ok || value == "" {
			return
		}
		in.Message = value
		if err := c.runSteerInteractive(ctx, in); err != nil {
			ctx.Flash(err.Error())
		}
	})
	return nil
}

func (c *OrchestrateCommand) runBrowser(ctx core.Context) error {
	if !isInteractive(ctx) {
		return fmt.Errorf("browser requires an interactive TUI")
	}
	if c.ShowBrowser == nil {
		return fmt.Errorf("browser overlay not available")
	}
	c.ShowBrowser()
	return nil
}

// runTab selects a tab of the persistent multi-agent run view. It requires an
// active orchestration run and a TUI host that supplies SelectAgentTab.
func (c *OrchestrateCommand) runTab(ctx core.Context, in OrchestrateInput) error {
	if c.SelectAgentTab == nil {
		return fmt.Errorf("tab navigation not available")
	}
	if c.Active.Get() == nil {
		flashStr(ctx, "No active orchestration run.\n")
		return nil
	}
	if in.Tab == "" {
		flashStr(ctx, "Usage: /orchestrate:tab:<key|index>\n")
		return nil
	}
	label, ok := c.SelectAgentTab(in.Tab)
	if !ok {
		flashFmt(ctx, "Unknown tab %q.\n", in.Tab)
		return nil
	}
	flashFmt(ctx, "tab: %s\n", label)
	return nil
}

// --- synchronous execution ---------------------------------------------------

func (c *OrchestrateCommand) doNew(ctx core.Context, in OrchestrateInput) error {
	res, _, err := ResolveOrchestrateConfig(ctx.Config, in, false)
	if err != nil {
		return err
	}
	return c.startResolvedNew(ctx, in, res)
}

func (c *OrchestrateCommand) startResolvedNew(ctx core.Context, in OrchestrateInput, res ResolvedOrchestrateConfig) error {
	oCfg := res.Config
	topology := oCfg.Defaults.Topology
	if res.DefaultedRoles {
		ctx.Flash("No orchestrator roles configured; using default coder/reviewer/orchestrator roles mapped to " + ctx.Config.ActiveModel + ". Run /config → Orchestrator → Roles to customize.")
	}

	rt, err := c.Builder.NewRuntime(oCfg, c.RootDir)
	if err != nil {
		return fmt.Errorf("build runtime: %w", err)
	}

	name := c.resolveRunName(in.Name)
	rt.SetName(name)
	rt.SetProvenance(res.Source, res.Template)

	entryRole := config.ResolveEntryRole(oCfg, oCfg.Roles)
	if _, exists := oCfg.Roles[entryRole]; !exists && topology == config.OrchestratorTopologyHub {
		flashStr(ctx, fmt.Sprintf("Note: hub topology works best with an %q entry role; running fanout-style fallback.\n", entryRole))
	}

	if c.GoalMode != nil {
		if err := BindGoalToRuntime(rt, c.GoalMode, in.Objective, name, ""); err != nil {
			flashFmt(ctx, "Warning: goal bind failed (%v); running goal-less.\n", err)
		}
	}

	if prev := c.Active.Set(rt); prev != nil {
		// An older run is still active; leave it running but stop surfacing it.
	}

	flashFmt(ctx, "Started orchestration [%s] %s: %s\n", topology, name, in.Objective)
	c.launch(ctx, rt, in.Objective)
	return nil
}

func (c *OrchestrateCommand) doResume(ctx core.Context, in OrchestrateInput) error {
	internalID, err := orchestrator.ResolveRunID(c.RootDir, in.ID)
	if err != nil {
		return err
	}
	store := orchestrator.NewFileEventStore(c.RootDir, internalID)
	snap, err := orchestrator.ReplaySnapshot(store)
	if err != nil {
		return fmt.Errorf("resume %s: %w", internalID, err)
	}
	var currentCfg config.OrchestratorConfig
	if ctx.Config != nil {
		currentCfg = ctx.Config.Orchestrator
	}
	oCfg, err := orchestrator.RestoreResumeConfig(snap, currentCfg)
	if err != nil {
		return fmt.Errorf("resume %s: %w", internalID, err)
	}
	if snap.Finished {
		flashFmt(ctx, "Run %s is already finished — nothing to resume.\n", internalID)
		return nil
	}
	rt, err := c.Builder.NewRuntime(oCfg, c.RootDir)
	if err != nil {
		return err
	}
	if snap.Name != "" {
		rt.SetName(snap.Name)
	}
	// Continue the same run (same run-id + event log) and skip roles that
	// already finished, instead of re-running everything under a new id.
	if err := rt.Resume(store, snap); err != nil {
		return fmt.Errorf("resume %s: %w", internalID, err)
	}
	c.flashMissingTemplateProvenance(ctx, snap)
	// Re-bind the run's goal when it had one: resume otherwise emits a fresh
	// run_started without goal_id and runs goal-less (no token accrual, the
	// original goal is never completed/blocked). Adopt the existing goal rather
	// than creating a replacement so its history is preserved.
	if snap.GoalID != "" && c.GoalMode != nil {
		if err := BindGoalToRuntime(rt, c.GoalMode, snap.Objective, snap.Name, snap.GoalID, BindGoalOptions{ResumeGoal: true}); err != nil {
			flashFmt(ctx, "Warning: goal re-bind failed (%v); running goal-less.\n", err)
		}
	}
	c.Active.Set(rt)
	flashFmt(ctx, "Resuming %s: %s\n", snap.NameOrID(), snap.Objective)
	c.launch(ctx, rt, snap.Objective)
	return nil
}

// flashMissingTemplateProvenance notes template deletion as informational
// provenance only — role bindings come from the persisted snapshot.
func (c *OrchestrateCommand) flashMissingTemplateProvenance(ctx core.Context, snap *orchestrator.RunSnapshot) {
	if snap == nil || snap.ResolvedConfig == nil || ctx.Config == nil {
		return
	}
	if snap.Source != orchestrator.SourceTemplate || snap.Template == "" {
		return
	}
	if _, ok := ctx.Config.Orchestrator.Templates[snap.Template]; !ok {
		flashFmt(ctx, "Note: template %q was deleted; resuming with the run's saved configuration.\n", snap.Template)
	}
}

func (c *OrchestrateCommand) doDelete(ctx core.Context, in OrchestrateInput) error {
	if in.ID == "*" {
		return c.deleteAll(ctx)
	}
	internalID, err := orchestrator.ResolveRunID(c.RootDir, in.ID)
	if err != nil {
		return err
	}
	store := orchestrator.NewFileEventStore(c.RootDir, internalID)
	snap, _ := orchestrator.ReplaySnapshot(store)
	orchestrator.StopActiveRun(c.Active, internalID, 5*time.Second)
	if err := orchestrator.DeleteRun(c.RootDir, internalID); err != nil {
		return err
	}
	if snap.GoalID != "" && c.GoalMode != nil {
		_, _ = c.GoalMode.CancelGoalByID(snap.GoalID, goal.GoalActorRuntime)
	}
	flashFmt(ctx, "Deleted run %s.\n", internalID)
	return nil
}

func (c *OrchestrateCommand) deleteAll(ctx core.Context) error {
	if rt := c.Active.Get(); rt != nil {
		c.Active.Clear(rt)
		rt.Cancel()
		select {
		case <-rt.Done():
		case <-time.After(5 * time.Second):
		}
	}
	runs, _ := orchestrator.ListRuns(c.RootDir)
	deleted, err := orchestrator.DeleteAllRuns(c.RootDir)
	if err != nil {
		return err
	}
	if c.GoalMode != nil {
		for _, r := range runs {
			if r.GoalID == "" {
				continue
			}
			_, _ = c.GoalMode.CancelGoalByID(r.GoalID, goal.GoalActorRuntime)
		}
	}
	flashFmt(ctx, "Deleted %d run(s).\n", deleted)
	return nil
}

// ResolveSteerTarget maps a steering target selector to the canonical routing
// key used by SteerRuntime: "all" (broadcast), "orchestrator" (coordinator
// semantics — "orchestrator", "orch", configured entry role name, or a live
// coordinator handle's AgentID such as "orchestrator-1"), or the specialist
// agent ID for SteerAgent. Nil-safe on rt for static aliases.
func ResolveSteerTarget(rt *orchestrator.Runtime, id string) string {
	if rt != nil {
		return rt.ResolveSteerTarget(id)
	}
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "", "all":
		return "all"
	case "orchestrator", "orch":
		return "orchestrator"
	default:
		return id
	}
}

// SteerRuntime delivers typed steering to rt without passing Message through
// the slash key=value parser, so commas and key=value text arrive byte-exact.
// It validates a live rt, resolves the canonical target, and calls SteerAll,
// SteerOrchestrator, or SteerAgent, returning the exact user-facing flash text
// on success or an honest error when the target could not receive the message.
func SteerRuntime(rt *orchestrator.Runtime, in OrchestrateInput) (string, error) {
	if !steerRuntimeLive(rt) {
		return "", errors.New("no active orchestration to steer")
	}
	switch ResolveSteerTarget(rt, in.ID) {
	case "all":
		rt.SteerAll(in.Message)
		return fmt.Sprintf("Broadcast steering to all agents: %s\n", in.Message), nil
	case "orchestrator":
		if !rt.SteerOrchestrator(in.Message) {
			return "", errors.New("no orchestrator agent is live right now")
		}
		return "Steered orchestrator.\n", nil
	default:
		if !rt.SteerAgent(in.ID, in.Message) {
			return "", fmt.Errorf("no live agent with id %q", in.ID)
		}
		return fmt.Sprintf("Steered %s.\n", in.ID), nil
	}
}

func steerRuntimeLive(rt *orchestrator.Runtime) bool {
	if rt == nil {
		return false
	}
	select {
	case <-rt.Done():
		return false
	default:
		return true
	}
}

func (c *OrchestrateCommand) doSteer(ctx core.Context, in OrchestrateInput) error {
	var rt *orchestrator.Runtime
	if c.Active != nil {
		rt = c.Active.Get()
	}
	msg, err := SteerRuntime(rt, in)
	if err != nil {
		return err
	}
	flashStr(ctx, msg)
	return nil
}

// --- helpers -----------------------------------------------------------------

func (c *OrchestrateCommand) resolveRunName(requested string) string {
	if requested != "" && internal.IsValidRunName(requested) {
		if _, err := orchestrator.ResolveRunID(c.RootDir, requested); err == nil {
			// Collision: fall back to generated name below.
		} else {
			return requested
		}
	}
	return orchestrator.GenerateRunName(c.RootDir)
}

// effectiveOrchestratorConfig returns a copy of the orchestrator config with
// default roles synthesized from the active model when no roles are configured.
// It also reports whether defaults were synthesized so the caller can warn the user.
func effectiveOrchestratorConfig(cfg *config.Config) (config.OrchestratorConfig, bool) {
	oCfg := cfg.Orchestrator
	if len(oCfg.Roles) > 0 || cfg.ActiveModel == "" {
		return oCfg, false
	}
	model := cfg.ActiveModel
	oCfg.Roles = map[string]config.OrchestratorRole{
		"orchestrator": {Model: model},
		"coder":        {Model: model},
		"reviewer":     {Model: model},
	}
	return oCfg, true
}

func (c *OrchestrateCommand) listableRuns() ([]orchestrator.RunSummary, error) {
	return orchestrator.ListRuns(c.RootDir)
}

// BindGoalOptions controls optional goal-binding behavior for BindGoalToRuntime.
type BindGoalOptions struct {
	// ResumeGoal resumes a paused adopted goal (goalID != "") via
	// mode.ResumeGoalByID. Set on explicit run resume (/orchestrate:resume and
	// headless --orchestrate resume). When false, adopting an existing goal
	// leaves it in its current status (e.g. paused after agent resume).
	ResumeGoal bool
}

// BindGoalToRuntime attaches a goal binder to a runtime for the given
// objective. When goalID is non-empty the existing goal is adopted without
// creating or replacing it; otherwise a fresh goal managed by the orchestrator
// is created. With BindGoalOptions{ResumeGoal: true} on the adopt path, a
// currently paused matching goal is resumed via ResumeGoalByID (an already
// active goal stays active; a mismatched goal ID never touches the current
// goal); with ResumeGoal false (default) a paused adopted goal stays paused.
// A nil mode leaves the run goal-less. Must be called before Run.
func BindGoalToRuntime(rt *orchestrator.Runtime, mode *goal.GoalMode, objective, name, goalID string, opts ...BindGoalOptions) error {
	if mode == nil {
		return nil
	}
	var opt BindGoalOptions
	for _, o := range opts {
		opt = o
	}
	if goalID != "" {
		if opt.ResumeGoal {
			reason := "Resumed with orchestration"
			if _, err := mode.ResumeGoalByID(goalID, goal.GoalReasonInput{Reason: &reason}, goal.GoalActorRuntime); err != nil {
				return fmt.Errorf("resume adopted goal: %w", err)
			}
		}
		rt.SetGoalBinder(NewGoalBinderForID(mode, goalID))
		rt.SetGoalID(goalID)
		return nil
	}
	gb := NewGoalBinder(mode)
	id, err := gb.CreateWithName(objective, name, 0)
	if err != nil {
		return err
	}
	rt.SetGoalBinder(gb)
	rt.SetGoalID(id)
	return nil
}

func (c *OrchestrateCommand) launch(ctx core.Context, rt *orchestrator.Runtime, objective string) {
	go c.forwardEvents(ctx, rt)
	go c.runLaunched(ctx, rt, objective)
}

// runLaunched drives rt.Run in the launch background goroutine and guarantees
// cleanup on every exit: defer c.Active.Clear(rt) always runs (and only clears
// rt if it is still the active runtime), and <-rt.Done() is awaited after
// rt.Run before returning. Run defers closeDone so <-rt.Done() never hangs.
func (c *OrchestrateCommand) runLaunched(ctx core.Context, rt *orchestrator.Runtime, objective string) {
	defer c.Active.Clear(rt)
	runCtx, cancel := runContextWithActivityTimeout(
		rt,
		orchestrateActivityTimeout(ctx),
		orchestrateRunTimeout(ctx),
	)
	defer cancel()
	runLaunchedRuntime(runCtx, rt, objective)
	<-rt.Done()
}

// runLaunchedRuntime runs rt.Run inside an outer recover so a panic escaping
// Run never kills the process on the launch goroutine: it logs the stack,
// cancels the runtime so run context/subs tear down, and returns normally so
// runLaunched still executes <-rt.Done() and deferred cleanup.
func runLaunchedRuntime(runCtx context.Context, rt *orchestrator.Runtime, objective string) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("orchestrate: recovered panic in rt.Run: %v\n%s", rec, debug.Stack())
			rt.Cancel()
		}
	}()
	_ = rt.Run(runCtx, objective)
}

// runContextWithActivityTimeout returns a context that is cancelled when no
// orchestrator events flow for activityTimeout, or when the absolute maxTimeout
// is reached (or the caller cancels). Any event from the runtime (agent messages,
// stats, tool calls, thinking, ...) updates the atomic last-activity timestamp,
// so long-running runs that keep producing output are not killed by a fixed
// wall-clock limit. The watcher unsubscribes its runtime subscription on every
// exit path (no timer goroutine or subscription leaks).
func runContextWithActivityTimeout(rt *orchestrator.Runtime, activityTimeout, maxTimeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	events := rt.Subscribe()
	deadline := time.Now().Add(maxTimeout)
	go watchActivity(ctx, cancel, rt, events, activityTimeout, deadline)
	return ctx, cancel
}

// watchActivity records event arrival times in an atomic lastActivity timestamp
// (one atomic store per event, zero per-event timer syscalls) and checks it from
// a single ticker alongside maxTimeout, ctx.Done(), and a guarded <-events read.
//
// Defer LIFO order: Unsubscribe runs BEFORE cancel, so once ctx.Done() is
// observable the subscription is already removed from the runtime and events
// is closed.
func watchActivity(ctx context.Context, cancel context.CancelFunc, rt *orchestrator.Runtime, events <-chan orchestrator.Event, activityTimeout time.Duration, deadline time.Time) {
	defer cancel()
	defer rt.Unsubscribe(events)

	var lastActivity atomic.Int64
	lastActivity.Store(time.Now().UnixNano())
	maxTimer := time.NewTimer(time.Until(deadline))
	defer maxTimer.Stop()
	ticker := time.NewTicker(activityTickInterval(activityTimeout))
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-maxTimer.C:
			return
		case <-ticker.C:
			if activityDeadlineReached(lastActivity.Load(), time.Now(), deadline, activityTimeout) {
				return
			}
		case _, ok := <-events:
			if !ok {
				return
			}
			lastActivity.Store(time.Now().UnixNano())
		}
	}
}

// activityTickInterval derives the single watcher ticker period from the
// inactivity budget (timeout/4, clamped to [1ms, 5s]) so both sub-second and
// multi-minute budgets are checked promptly without busy spinning.
func activityTickInterval(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return time.Millisecond
	}
	tick := timeout / 4
	if tick < time.Millisecond {
		return time.Millisecond
	}
	if tick > 5*time.Second {
		return 5 * time.Second
	}
	return tick
}

// activityDeadlineReached reports whether the absolute deadline has passed or
// at least timeout nanoseconds elapsed since the last observed event. Pure
// function over atomic timestamp value — safe to call concurrently.
func activityDeadlineReached(lastUnixNano int64, now time.Time, deadline time.Time, timeout time.Duration) bool {
	return now.After(deadline) || now.UnixNano()-lastUnixNano >= int64(timeout)
}

// orchestrateRunTimeout derives the per-run absolute wall-clock budget from
// config (orchestrator.defaults.run_timeout, e.g. "1h"). Empty or unparseable
// values fall back to 1h so long-running multi-agent runs are not killed
// mid-turn, while still providing a hard safety ceiling.
const defaultOrchestrateRunTimeout = 1 * time.Hour

func orchestrateRunTimeout(ctx core.Context) time.Duration {
	if ctx.Config != nil {
		if s := ctx.Config.Orchestrator.Defaults.RunTimeout; s != "" {
			if d, err := time.ParseDuration(s); err == nil && d > 0 {
				return d
			}
		}
	}
	return defaultOrchestrateRunTimeout
}

// orchestrateActivityTimeout derives the inactivity budget from config
// (orchestrator.defaults.activity_timeout, e.g. "2m"). The timer resets on
// every event from the runtime; only a true stall (no events for this long)
// cancels the run. Empty or unparseable values fall back to 2m.
const defaultOrchestrateActivityTimeout = 2 * time.Minute

func orchestrateActivityTimeout(ctx core.Context) time.Duration {
	if ctx.Config != nil {
		if s := ctx.Config.Orchestrator.Defaults.ActivityTimeout; s != "" {
			if d, err := time.ParseDuration(s); err == nil && d > 0 {
				return d
			}
		}
	}
	return defaultOrchestrateActivityTimeout
}

func (c *OrchestrateCommand) forwardEvents(ctx core.Context, rt *orchestrator.Runtime) {
	starts := map[string]int{}
	for ev := range rt.Events() {
		c.handleOrchEvent(ctx, rt, ev, starts)
	}
}

// handleOrchEvent forwards the run's LIFECYCLE to the chat as system lines:
// agent start (first start, then one marker per turn — the hub orchestrator
// is one persistent agent that starts a new turn per loop iteration),
// per-turn outcome, questions and the finish banner. Agent CONTENT is
// deliberately not forwarded here — the view forwarder
// (internal/app/orchestrator_view_forwarder.go) already streams every agent
// message as a labelled block; forwarding it again as InterAgent chat lines
// rendered each answer twice. Lifecycle markers use the "system" source so
// they are shown as status lines, not as words put in the role's mouth.
// starts counts agent_started events per AgentID.
func (c *OrchestrateCommand) handleOrchEvent(ctx core.Context, rt *orchestrator.Runtime, ev orchestrator.Event, starts map[string]int) {
	switch ev.Type {
	case orchestrator.EventRunStarted:
		ctx.Flash(fmt.Sprintf("▷ orchestration %s started", rt.NameOrID()))
	case orchestrator.EventAgentStarted:
		// The delegated task itself is displayed by the view forwarder
		// (applyAgentStarted); here only the start marker.
		starts[ev.AgentID]++
		if starts[ev.AgentID] == 1 {
			ctx.InterAgent("system", "user", fmt.Sprintf("▶ %s (%s) started", ev.Role, ev.Model))
		} else {
			ctx.InterAgent("system", "user", fmt.Sprintf("↻ %s · turn %d", ev.Role, starts[ev.AgentID]))
		}
	case orchestrator.EventAskUser:
		// The question itself is displayed by the view forwarder
		// (displayOrchestratorQuestion); here only the pause notice is flashed.
		ctx.Flash("⏸ orchestrator is waiting for your answer")
	case orchestrator.EventLoopState:
		if stringValOr(ev.Payload, "state", "") == "paused_for_user" {
			ctx.Flash("⏸ orchestrator is waiting for your answer")
		}
	case orchestrator.EventAgentFinished:
		emitAgentFinished(ctx, ev)
	case orchestrator.EventRunFinished:
		emitRunFinished(ctx, rt, ev)
	}
}

// emitAgentFinished marks the end of one turn of the agent. Every turn gets
// its marker: the hub orchestrator finishes once per loop iteration on the
// same persistent agent.
//
// "system" here is the chat DISPLAY source (event.InterAgent.From), not a
// wire role: handleInterAgentEvent routes From=="system" to a TUI status line
// and nothing else consumes the event, so the marker never enters the
// conversation history or the provider request — no model needs to accept a
// system-role follow-up for this.
func emitAgentFinished(ctx core.Context, ev orchestrator.Event) {
	outcome := stringValOr(ev.Payload, "outcome", "done")
	if outcome == "cancelled" {
		ctx.InterAgent("system", "user", fmt.Sprintf("■ %s cancelled", ev.Role))
		return
	}
	msg := fmt.Sprintf("■ %s %s", ev.Role, outcome)
	if outcome != "ok" {
		if reason := agentFailureReason(ev.Payload); reason != "" {
			msg += ": " + reason
		}
	}
	ctx.InterAgent("system", "user", msg)
}

// agentFailureReason extracts a concise non-ok outcome explanation from the
// event payload so crashes like MissingSessionID are visible in chat instead
// of a bare "■ executor crashed".
func agentFailureReason(p map[string]any) string {
	for _, k := range []string{"error", "reason"} {
		if s := strings.TrimSpace(stringValOr(p, k, "")); s != "" {
			return s
		}
	}
	return ""
}

func emitRunFinished(ctx core.Context, rt *orchestrator.Runtime, ev orchestrator.Event) {
	ok := boolValOr(ev.Payload, "ok", true)
	status := "finished"
	if !ok {
		status = "finished with errors"
	}
	if boolValOr(ev.Payload, "cancelled", false) {
		status = "cancelled"
	}
	ctx.Flash("■ orchestration " + rt.NameOrID() + " " + status)
	for _, r := range rt.Snapshot() {
		writeFmt(ctx, "  %-12s %-8s turns=%d in=%d out=%d tools=%d\n",
			r.Role, r.Status, r.Turns, r.TokensIn, r.TokensOut, r.ToolCalls)
	}
}

func stringValOr(p map[string]any, k, fallback string) string {
	if v, ok := p[k].(string); ok {
		return v
	}
	return fallback
}

func boolValOr(p map[string]any, k string, fallback bool) bool {
	if v, ok := p[k].(bool); ok {
		return v
	}
	return fallback
}

func truncStr(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// --- selector builders -------------------------------------------------------

var orchestrateSubcommands = []struct {
	value, desc string
}{
	{"new", "start a new run: /orchestrate:new:[template=<id>|:template:<id>][,topology=...][,name=...][,objective=...]"},
	{"manage", "open orchestration management: /orchestrate:manage (new/templates/roles/entry_role/resume/list/delete/browser/steer)"},
	{"list", "list all runs"},
	{"resume", "resume a run: /orchestrate:resume:id=<run-id>"},
	{"delete", "delete: /orchestrate:delete:id=<run-id|*>[,confirm=true]"},
	{"steer", "steer: /orchestrate:steer:id=<agent-id|all|orchestrator>,message=<text>"},
	{"tab", "switch view tab: /orchestrate:tab:<key|index>"},
	{"browser", "open the run browser overlay"},
}

func runSelectorItems(runs []orchestrator.RunSummary, onlyUnfinished bool) []tui.SelectorItem {
	items := make([]tui.SelectorItem, 0, len(runs))
	for _, r := range runs {
		if onlyUnfinished && r.Finished {
			continue
		}
		label := r.NameOrID()
		desc := fmt.Sprintf("%s %s  agents=%d  %s", r.Topology, statusLabel(r.Finished), r.AgentCount, truncStr(r.Objective, 40))
		items = append(items, tui.SelectorItem{Value: r.RunID, Label: label, Description: desc})
	}
	return items
}

func confirmItems() []tui.SelectorItem {
	return []tui.SelectorItem{
		{Value: "yes", Label: "Yes", Description: "confirm deletion"},
		{Value: "no", Label: "No", Description: "cancel"},
	}
}

func statusLabel(finished bool) string {
	if finished {
		return "finished"
	}
	return "running"
}
