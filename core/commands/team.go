// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/team"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/tui"
)

// TeamCommand selects and manages agent teams (TEAMS.md §8.1). It behaves
// like /model: bare /team opens an interactive team selector; /team:<name>
// switches directly with persistence and a footer refresh.
// runPipelineFunc is an optional test seam; when nil, runs execute on the
// foreground orchestrator (RunPipeline with the run's cancellable context).
type TeamCommand struct {
	runPipelineFunc func(ctx context.Context, p *multiagent.Pipeline, userInput string) error
}

func (c *TeamCommand) Name() string           { return "team" }
func (c *TeamCommand) Aliases() []string      { return []string{} }
func (c *TeamCommand) AcceptsSpaceArgs() bool { return true }
func (c *TeamCommand) ShortHelp() string {
	return "Inspect and manage agent teams (activate, run workflow, status, off) — activation starts no turn"
}

func (c *TeamCommand) LongHelp() string {
	return `/team manages agent teams. Activating a team switches session model/mode/thinking/review and pool members; it does NOT start a turn or send a model message.

Usage:
  (colon "/team:sub:arg" and space "/team sub arg" forms both work)
  /team                       Interactive picker of teams → explicit action menu (non-interactive: usage + team summary)
  /team activate <name>       Activate a team for this session (also /team activate:<name>, /team:<name>, /team:use:<name>)
                              Persists teams.active to .goa/config.local.yaml so the choice survives restart.
  /team off                   Deactivate the active team and restore prior model/mode/thinking/agent-driven state
                              (aliases: /team deactivate, /team none, /team:off). Clears local teams.active.
  /team status [name]         Rich report (also /team:status): session vs configured teams.active, members
                              (name, role, provider, model, thinking, mode, pool role), review policy/gates,
                              delegation, defaults, workflow stages, drift, and active workflow run.
  /team run <name> <task>     Run the team's ordered member workflow on <task> (inline task text is preserved,
                              including colons/URLs). Also /team run:<name>, /team:run:<name>, /team:run:<name>:<task>.
                              Omitting <task> prompts for it interactively; non-interactive calls require <task>.
                              /team:run activates the team for the session only (teams.active on disk unchanged)
                              and tracks the run: press Esc to cancel it; concurrent runs are refused.
  /team list                  List defined teams (/team:list)
  /team show <name>           Show a team definition (/team:show:<name>)
  /team sync                  Re-apply active team definition and clear drift (/team:sync)
  /team add                   Open the add-team wizard (/team:add); optional workflow stages after save
  /team remove <name>         Remove a team after confirmation (/team:remove:<name>)
  /team help                  Show this help

How to use an active team:
  - Normal prompts go to the main agent's model. Activating a team starts no turn on its own.
  - Delegate to team members with the delegate_to tool (agent: "<member-name>") or ask in natural language.
  - Review policies: agent enables agent-driven review/delegation tools (request_review, delegate_to);
    framework runs companion minor review after main turns; gated uses review_gates triggers (see /team:status);
    off disables review. Session agent-driven/review toggles are never persisted over your user preference.

Workflows: an ordered list of stages (member, optional prompt template using {{.UserInput}}, optional
loop_back_to naming an EARLIER member plus max_iterations). Stages with an empty prompt get a role-aware default
prompt rendered by RunPipeline with the task and previous stage output. Create/edit workflows in
/config → Teams → <team> → Workflow (N stages), or via /team add.

Teams are defined under teams.definitions (see /config → Teams). teams.active is stored in the project local
layer (.goa/config.local.yaml), while /team:run session activation never writes teams.active.`
}

func (c *TeamCommand) CompleteArgs(ctx core.Context, prefix string) []core.ArgCompletion {
	var comps []core.ArgCompletion
	add := func(val, desc string) {
		if strings.HasPrefix(val, prefix) {
			comps = append(comps, core.ArgCompletion{Value: val, Description: desc})
		}
	}
	for _, sc := range teamCompletionSubcommands {
		add(sc.value, sc.desc)
	}
	if ctx.Config != nil {
		for _, name := range ctx.Config.TeamNames() {
			add(name, "activate team (quick)")
			add("activate:"+name, "activate team")
			add("show:"+name, "show team definition")
			add("status:"+name, "show team status")
			add("use:"+name, "activate team (alias)")
			add("remove:"+name, "remove team")
			if def, ok := ctx.Config.Teams.Definitions[name]; ok && def.HasWorkflow() {
				add("run:"+name, "run team workflow (ordered members + loops)")
			}
		}
	}
	return comps
}

var teamCompletionSubcommands = []struct{ value, desc string }{
	{"activate", "activate a team for this session"},
	{"run", "run a team workflow: run <name> <task>"},
	{"status", "show team status and bindings"},
	{"off", "deactivate the active team (restore prior state)"},
	{"deactivate", "deactivate the active team (alias of off)"},
	{"none", "deactivate the active team (alias of off)"},
	{"list", "list defined teams"},
	{"sync", "re-apply the active team (clear drift)"},
	{"add", "create a team (wizard)"},
	{"help", "show /team help"},
}

// teamManager extracts the *team.Manager from the context (declared as any
// to avoid the core→team import cycle).
func teamManager(ctx core.Context) *team.Manager {
	if m, ok := ctx.TeamManager.(*team.Manager); ok {
		return m
	}
	return nil
}

func (c *TeamCommand) Run(ctx core.Context, args []string) error {
	body := teamCommandBody(ctx, args)
	sub, rest := splitTeamArg(body)

	// Manager-free subcommands (like /model add): listing, adding, and
	// removing definitions only need the config, not an active team manager.
	switch sub {
	case "help":
		writeStr(ctx, c.LongHelp()+"\n")
		return nil
	case "add":
		return teamAdd(ctx)
	case "list":
		return teamList(ctx)
	case "remove":
		return teamRemove(ctx, teamManager(ctx), strings.TrimSpace(rest), false)
	}

	m := teamManager(ctx)
	if m == nil {
		writeStr(ctx, "Teams: unavailable (no team manager)\n")
		return nil
	}
	if body == "" {
		return showTeamSelector(c, ctx, m)
	}
	return teamManagedDispatch(c, ctx, m, sub, strings.TrimSpace(rest))
}

// teamCommandBody recovers the raw argument tail after "/team" when invoked
// through CommandRouter (so colons and spaces inside free-text tasks survive
// router.Parse's colon split), falling back to joining direct Run args.
func teamCommandBody(ctx core.Context, args []string) string {
	if raw, ok := rawTeamTail(ctx.CommandLine); ok {
		return raw
	}
	return strings.TrimSpace(strings.Join(args, " "))
}

func rawTeamTail(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "/") {
		return "", false
	}
	rest := line[1:]
	i := strings.IndexAny(rest, ": \t")
	if i < 0 {
		return "", rest == "team"
	}
	if rest[:i] != "team" {
		return "", false
	}
	tail := strings.TrimLeft(rest[i:], " \t")
	tail = strings.TrimPrefix(tail, ":")
	return strings.TrimSpace(tail), true
}

// splitTeamArg splits a /team argument body into a leading sub-command keyword
// and the remaining text (team name or name + task). Both "sub:rest" and
// "sub rest" separators are recognized; unrecognized bodies stay whole as a
// team name (so multi-word names like "My Team" activate directly).
func splitTeamArg(arg string) (sub, rest string) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "", ""
	}
	i := strings.IndexAny(arg, ": \t")
	if i < 0 {
		if isTeamSubCommand(arg) {
			return arg, ""
		}
		return "", arg
	}
	kw := arg[:i]
	if !isTeamSubCommand(kw) {
		return "", arg
	}
	return kw, trimLeadingSeparator(arg[i:])
}

// trimLeadingSeparator strips leading spaces and at most one ':' separator
// (plus spaces after it) without touching colons inside the remainder.
func trimLeadingSeparator(s string) string {
	s = strings.TrimLeft(s, " \t")
	if strings.HasPrefix(s, ":") {
		s = strings.TrimLeft(s[1:], " \t")
	}
	return strings.TrimRight(s, " \t\n")
}

var teamSubCommands = map[string]bool{
	"add": true, "list": true, "remove": true, "off": true,
	"deactivate": true, "none": true, "status": true, "sync": true,
	"show": true, "use": true, "activate": true, "run": true, "help": true,
}

// isTeamSubCommand reports whether s is a /team sub-command keyword.
func isTeamSubCommand(s string) bool { return teamSubCommands[s] }

// teamSessionAction handles a manager-scoped subcommand with its remaining text.
type teamSessionAction func(*TeamCommand, core.Context, *team.Manager, string) error

var teamSessionActions = map[string]teamSessionAction{
	"off":        sessionOffAction,
	"deactivate": sessionOffAction,
	"none":       sessionOffAction,
	"status":     sessionStatusAction,
	"sync":       sessionSyncAction,
	"show":       sessionShowAction,
	"use":        sessionActivateAction,
	"activate":   sessionActivateAction,
	"run":        sessionRunAction,
}

func sessionOffAction(_ *TeamCommand, ctx core.Context, m *team.Manager, _ string) error {
	return teamOffTo(ctx, m, false)
}

func sessionStatusAction(_ *TeamCommand, ctx core.Context, m *team.Manager, name string) error {
	return teamStatusTo(ctx, m, name, false)
}

func sessionSyncAction(_ *TeamCommand, ctx core.Context, m *team.Manager, _ string) error {
	return teamSync(ctx, m)
}

func sessionShowAction(_ *TeamCommand, ctx core.Context, _ *team.Manager, name string) error {
	return teamShow(ctx, strings.TrimSpace(name))
}

func sessionActivateAction(_ *TeamCommand, ctx core.Context, m *team.Manager, name string) error {
	return teamActivateTo(ctx, m, strings.TrimSpace(name), false)
}

func sessionRunAction(c *TeamCommand, ctx core.Context, m *team.Manager, rest string) error {
	return c.teamRunTo(ctx, m, rest, false)
}

// teamManagedDispatch runs the subcommands that operate on the active session
// team (they require a team manager). Unrecognized sub-words are team names
// for quick activation (/team:<name> or /team <name>).
func teamManagedDispatch(c *TeamCommand, ctx core.Context, m *team.Manager, sub, rest string) error {
	if fn, ok := teamSessionActions[sub]; ok {
		return fn(c, ctx, m, rest)
	}
	return teamActivateTo(ctx, m, rest, false)
}

// writeTeamText writes command output synchronously (into OutputBuffer for
// echoCommandResult) or asynchronously from a selector/prompt/goroutine
// callback (live chat via InterAgent; falls back to OutputBuffer in headless
// tests without an EventBus so async results are never silently dropped).
func writeTeamText(ctx core.Context, text string, async bool) {
	if text == "" {
		return
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if !async {
		writeStr(ctx, text)
		return
	}
	if ctx.EventBus != nil {
		ctx.InterAgent("system", "user", strings.TrimRight(text, "\n"))
		return
	}
	if ctx.OutputBuffer != nil {
		writeStr(ctx, text)
	}
}

// teamAdd opens the add-team wizard (the same flow as /config → Teams →
// definitions → — add team —), so a team can be created without leaving the
// /team command (mirrors /model add).
func teamAdd(ctx core.Context) error {
	menu := newConfigMenu(ctx)
	menu.open(menu.addTeamWizard)
	return nil
}

// teamRemove deletes a team definition after confirmation (mirrors /model
// remove). Removing the active team is refused — deactivate it first.
func teamRemove(ctx core.Context, m *team.Manager, name string, fromSelector bool) error {
	if name == "" {
		writeStr(ctx, "Usage: /team:remove:<name>\n")
		return nil
	}
	cfg := ctx.Config
	if _, ok := cfg.Teams.Definitions[name]; !ok {
		writeFmt(ctx, "Team %q not defined (defined: %s)\n", name, strings.Join(cfg.TeamNames(), ", "))
		return nil
	}
	active := cfg.Teams.Active
	if active == name && !fromSelector {
		writeFmt(ctx, "Cannot remove the active team %q — deactivate it first (/team:off).\n", name)
		return nil
	}
	// Interactive deletion still requires confirmation for the active team;
	// clear the active selection after confirmation rather than silently
	// refusing the selector action.
	items := []tui.SelectorItem{
		{Value: "yes", Label: "Remove " + name},
		{Value: "no", Label: "Cancel"},
	}
	ctx.SelectOption("Remove team "+name+"?", items, "no", func(v string, ok bool) {
		if !ok || v != "yes" {
			return
		}
		delete(cfg.Teams.Definitions, name)
		if active == name {
			if m != nil && m.Active() == name {
				_ = m.Deactivate()
			}
			// Persist the cleared selection to the project local layer —
			// without this the stale teams.active resurfaces on next start
			// and fails validation (teams.active must name a defined team).
			persistActiveTeam(ctx, "")
		}
		persistTeamsDefinitions(ctx)
		// Selector callback runs after Run returned and per-command OutputBuffer
		// was echoed/discarded — always deliver confirmation to live chat.
		writeTeamText(ctx, fmt.Sprintf("Team removed: %s", name), true)
	})
	return nil
}

// persistTeamsDefinitions writes teams.definitions back to the home config.
func persistTeamsDefinitions(ctx core.Context) {
	if ctx.ConfigSaver == nil {
		return
	}
	if err := ctx.ConfigSaver.SaveHomeFieldValue([]string{"teams", "definitions"}, ctx.Config.Teams.Definitions); err != nil {
		ctx.Flash("Failed to persist teams.definitions: " + err.Error())
	}
}

// showTeamSelector opens the interactive picker. Level 1 lists teams with
// informative descriptions plus — add team — and — deactivate —; picking a
// team opens a level-2 explicit action menu (never silent activation).
// Non-interactive contexts get a text summary + usage help instead.
func showTeamSelector(c *TeamCommand, ctx core.Context, m *team.Manager) error {
	if ctx.SelectOptionFunc == nil || ctx.NonInteractive {
		writeStr(ctx, teamBareSummary(ctx, m))
		return nil
	}
	names := []string{}
	if ctx.Config != nil {
		names = ctx.Config.TeamNames()
	}
	if len(names) == 0 {
		showEmptyTeamPicker(ctx)
		return nil
	}
	items := teamPickerItems(m, names)
	if ctx.OutputBuffer != nil {
		writeStr(ctx, "Select a team to choose an action (Activate team, Activate & run workflow…, Show team details). Activating a team does not start a turn.\n")
	}
	ctx.SelectOption("Select team:", items, m.Active(), func(selected string, ok bool) {
		onTeamPickerSelect(c, ctx, m, selected, ok)
	})
	return nil
}

func showEmptyTeamPicker(ctx core.Context) {
	items := []tui.SelectorItem{{Value: "__add__", Label: "— add team —", Description: "create your first team (wizard)", PreserveOrder: true}}
	ctx.SelectOption("No teams defined:", items, "", func(selected string, ok bool) {
		if ok && selected == "__add__" {
			_ = teamAdd(ctx)
		}
	})
}

func teamPickerItems(m *team.Manager, names []string) []tui.SelectorItem {
	items := make([]tui.SelectorItem, 0, len(names)+2)
	for _, name := range names {
		def, _ := m.Resolve(name)
		items = append(items, tui.SelectorItem{
			Value:         name,
			Label:         name,
			Description:   teamOneLiner(def),
			PreserveOrder: true,
		})
	}
	items = append(items, tui.SelectorItem{Value: "__add__", Label: "— add team —", Description: "create a new team (wizard)", PreserveOrder: true})
	items = append(items, tui.SelectorItem{Value: "__none__", Label: "— deactivate —", Description: "deactivate the active team and restore prior model/mode (or close when none active)", PreserveOrder: true})
	return items
}

func onTeamPickerSelect(c *TeamCommand, ctx core.Context, m *team.Manager, selected string, ok bool) {
	if !ok {
		return
	}
	switch {
	case selected == "__none__":
		_ = teamOffTo(ctx, m, true)
	case selected == "__add__":
		_ = teamAdd(ctx)
	case strings.HasPrefix(selected, "__delete__"):
		_ = teamRemove(ctx, m, strings.TrimPrefix(selected, "__delete__"), true)
	default:
		showTeamActionSelector(c, ctx, m, selected)
	}
}

// showTeamActionSelector opens the level-2 explicit action menu for one team.
// ctx.SelectOption auto-closes the level-1 selector before onSelected runs, so
// overlay depth never exceeds 1.
func showTeamActionSelector(c *TeamCommand, ctx core.Context, m *team.Manager, name string) {
	def, ok := m.Resolve(name)
	if !ok {
		writeTeamText(ctx, fmt.Sprintf("Team %q not defined.", name), true)
		return
	}
	items := []tui.SelectorItem{
		{Value: "activate", Label: "Activate team", Description: "switch session model/mode/review to this team (starts no turn)", PreserveOrder: true},
	}
	if def.HasWorkflow() {
		items = append(items, tui.SelectorItem{
			Value: "run", Label: "Activate & run workflow…", Description: "activate team and run an ordered workflow task (Esc cancels run)", PreserveOrder: true,
		})
	}
	items = append(items, tui.SelectorItem{
		Value: "details", Label: "Show team details", Description: "print full member/policy/workflow status in chat", PreserveOrder: true,
	})
	ctx.SelectOption("Team "+name+":", items, "activate", func(selected string, ok bool) {
		if !ok {
			return
		}
		switch selected {
		case "activate":
			_ = teamActivateTo(ctx, m, name, true)
		case "run":
			_ = c.teamRunTo(ctx, m, name, true)
		case "details":
			_ = teamStatusTo(ctx, m, name, true)
		}
	})
}

// teamActivateTo applies a team to the session and persists teams.active
// locally (explicit activation path).
func teamActivateTo(ctx core.Context, m *team.Manager, name string, async bool) error {
	name = strings.TrimSpace(name)
	if name == "" {
		writeTeamText(ctx, "Usage: /team activate <name> — provide a team name (defined: "+definedTeamNames(ctx)+").", async)
		return nil
	}
	if err := m.Activate(name); err != nil {
		writeTeamText(ctx, fmt.Sprintf("Cannot switch to team %s: %v\n", name, err), async)
		return nil
	}
	persistActiveTeam(ctx, name)
	ctx.FooterRefresh()
	def, _ := m.Resolve(name)
	writeTeamText(ctx, teamActivationReport(ctx, name, def), async)
	return nil
}

func teamOffTo(ctx core.Context, m *team.Manager, async bool) error {
	if m.Active() == "" && m.OverlayTeam() == "" {
		writeTeamText(ctx, "No team active.\n", async)
		return nil
	}
	if err := m.Deactivate(); err != nil {
		writeTeamText(ctx, fmt.Sprintf("Cannot deactivate team: %v\n", err), async)
		return nil
	}
	persistActiveTeam(ctx, "")
	ctx.FooterRefresh()
	writeTeamText(ctx, "Team deactivated (prior model/mode/thinking/companion restored; local teams.active cleared).\n", async)
	return nil
}

// teamRunTo handles /team run forms. rest is "<name> <task...>" or
// "<name>:<task...>" (or bare "<name>" / empty when a team is already active).
// Activation is session-only (never writes teams.active), and execution runs
// under a tracked cancellable context so Esc / parent cancel stops the pipeline.
func (c *TeamCommand) teamRunTo(ctx core.Context, m *team.Manager, rest string, async bool) error {
	name, task, ok := c.resolveTeamRunTask(ctx, m, rest, async)
	if !ok {
		return nil
	}
	if strings.TrimSpace(task) != "" {
		return c.startTrackedTeamWorkflow(ctx, m, name, task, async)
	}
	if ctx.ShowInputFunc == nil || ctx.NonInteractive {
		msg := fmt.Sprintf("Usage: /team run %s <task> — task required in non-interactive mode.", name)
		writeTeamText(ctx, msg, async)
		return errors.New(msg)
	}
	ctx.ShowInput("Task for team "+name+" workflow (Esc to cancel):", "", func(input string, okInput bool) {
		c.onWorkflowTaskInput(ctx, m, name, input, okInput)
	})
	return nil
}

func (c *TeamCommand) resolveTeamRunTask(ctx core.Context, m *team.Manager, rest string, async bool) (name, task string, ok bool) {
	name, task = splitTeamRunTarget(rest, ctx)
	if name == "" {
		name = m.EffectiveTeam()
	}
	if name == "" {
		writeTeamText(ctx, "No team active. Usage: /team run <name> <task> (or /team:run:<name>). "+workflowCapableTeamsLine(ctx), async)
		return "", "", false
	}
	def, found := lookupTeamDef(ctx, name)
	if !found {
		writeTeamText(ctx, fmt.Sprintf("Team %q not defined (defined: %s). %s", name, definedTeamNames(ctx), workflowCapableTeamsLine(ctx)), async)
		return "", "", false
	}
	if !def.HasWorkflow() {
		writeTeamText(ctx, fmt.Sprintf("Team %q has no workflow. Add a `workflow:` list to its definition (or /config → Teams → %s → Workflow) to define stages. %s", name, name, workflowCapableTeamsLine(ctx)), async)
		return "", "", false
	}
	if _, err := c.pipelineRunner(ctx); err != nil {
		writeTeamText(ctx, "Orchestrator not available.", async)
		return "", "", false
	}
	return name, task, true
}

func (c *TeamCommand) onWorkflowTaskInput(ctx core.Context, m *team.Manager, name, input string, okInput bool) {
	if !okInput {
		writeTeamText(ctx, "Workflow cancelled: task input cancelled (Esc).", true)
		return
	}
	if strings.TrimSpace(input) == "" {
		msg := "Task is required — workflow not started."
		ctx.Flash(msg)
		writeTeamText(ctx, msg, true)
		return
	}
	_ = c.startTrackedTeamWorkflow(ctx, m, name, input, true)
}

type teamPipelineRunner func(ctx context.Context, p *multiagent.Pipeline, userInput string) error

func (c *TeamCommand) pipelineRunner(ctx core.Context) (teamPipelineRunner, error) {
	if c.runPipelineFunc != nil {
		return c.runPipelineFunc, nil
	}
	if ctx.ForegroundOrchestrator == nil {
		return nil, errors.New("orchestrator not available")
	}
	orch := ctx.ForegroundOrchestrator
	return func(runCtx context.Context, p *multiagent.Pipeline, userInput string) error {
		return orch.RunPipeline(runCtx, p, userInput)
	}, nil
}

type trackedTeamRun struct {
	m        *team.Manager
	outCtx   core.Context
	runner   teamPipelineRunner
	name     string
	pipeline *multiagent.Pipeline
	task     string
	runCtx   context.Context
	cancel   context.CancelFunc
}

func (c *TeamCommand) startTrackedTeamWorkflow(ctx core.Context, m *team.Manager, name, task string, async bool) error {
	def, _ := lookupTeamDef(ctx, name)
	pipeline, err := teamWorkflowPipeline(name, def)
	if err != nil {
		writeTeamText(ctx, fmt.Sprintf("Team %q workflow invalid: %v", name, err), async)
		return nil
	}
	runner, err := c.pipelineRunner(ctx)
	if err != nil {
		writeTeamText(ctx, "Orchestrator not available.", async)
		return nil
	}
	runCtx, cancel, err := m.StartWorkflowRun(name, ctx.GoContext())
	if err != nil {
		writeTeamText(ctx, err.Error(), async)
		return nil
	}
	if m.EffectiveTeam() != name {
		if err := m.Activate(name); err != nil {
			cancel()
			m.FinishWorkflowRun(name, err)
			writeTeamText(ctx, fmt.Sprintf("Cannot activate team %s: %v", name, err), async)
			return nil
		}
		ctx.FooterRefresh()
	}
	msg := fmt.Sprintf("Running workflow for team %s (%s) — session active team: %s; teams.active on disk unchanged. Esc cancels.", name, teamWorkflowSummary(pipeline), name)
	writeTeamText(ctx, msg, async)
	go runTrackedTeamWorkflow(trackedTeamRun{
		m: m, outCtx: ctx, runner: runner, name: name,
		pipeline: pipeline, task: task, runCtx: runCtx, cancel: cancel,
	})
	return nil
}

func runTrackedTeamWorkflow(r trackedTeamRun) {
	runErr := callTeamPipelineSafely(r.runCtx, r.runner, r.pipeline, r.task)
	ctxErr := r.runCtx.Err() // sample BEFORE cancel() so success isn't misread as cancel
	r.cancel()
	r.m.FinishWorkflowRun(r.name, runErr)
	writeTeamText(r.outCtx, teamWorkflowOutcomeText(r.name, runErr, ctxErr), true)
}

func callTeamPipelineSafely(ctx context.Context, runner teamPipelineRunner, p *multiagent.Pipeline, task string) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("pipeline panic: %v", rec)
		}
	}()
	return runner(ctx, p, task)
}

func teamWorkflowOutcomeText(name string, runErr, ctxErr error) string {
	switch {
	case ctxErr != nil || errors.Is(runErr, context.Canceled):
		return fmt.Sprintf("Team workflow %s cancelled (Esc or session stop).", name)
	case runErr != nil:
		return fmt.Sprintf("Team workflow %s failed: %v", name, runErr)
	default:
		return fmt.Sprintf("Team workflow %s complete.", name)
	}
}

// splitTeamRunTarget splits the argument tail after "run" into (teamName, task)
// using known team names (longest first, so "My Team" beats "My") and ':'/' '
// separators, preserving colons/spaces/URLs inside <task> verbatim.
func splitTeamRunTarget(rest string, ctx core.Context) (name, task string) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", ""
	}
	if name, task, ok := matchKnownTeamRunTarget(rest, ctx); ok {
		return name, task
	}
	// Unknown team name: split off first token for a precise error message.
	i := strings.IndexAny(rest, ": \t")
	if i < 0 {
		return rest, ""
	}
	return rest[:i], trimLeadingSeparator(rest[i:])
}

func matchKnownTeamRunTarget(rest string, ctx core.Context) (name, task string, ok bool) {
	if ctx.Config == nil {
		return "", "", false
	}
	if _, exists := ctx.Config.Teams.Definitions[rest]; exists {
		return rest, "", true
	}
	for _, known := range knownTeamNamesLongestFirst(ctx.Config) {
		if name, task, matched := splitAfterKnownTeam(rest, known); matched {
			return name, task, true
		}
	}
	return "", "", false
}

func splitAfterKnownTeam(rest, known string) (name, task string, ok bool) {
	if !strings.HasPrefix(rest, known) || len(rest) <= len(known) {
		return "", "", false
	}
	sep := rest[len(known)]
	if sep != ':' && sep != ' ' && sep != '\t' {
		return "", "", false
	}
	return known, trimLeadingSeparator(rest[len(known):]), true
}

func knownTeamNamesLongestFirst(cfg *config.Config) []string {
	names := cfg.TeamNames()
	sort.Slice(names, func(i, j int) bool {
		if len(names[i]) != len(names[j]) {
			return len(names[i]) > len(names[j])
		}
		return names[i] < names[j]
	})
	return names
}

func lookupTeamDef(ctx core.Context, name string) (config.TeamDefinition, bool) {
	if ctx.Config == nil {
		return config.TeamDefinition{}, false
	}
	def, ok := ctx.Config.Teams.Definitions[name]
	return def, ok
}

func definedTeamNames(ctx core.Context) string {
	if ctx.Config == nil || len(ctx.Config.TeamNames()) == 0 {
		return "none"
	}
	return strings.Join(ctx.Config.TeamNames(), ", ")
}

func workflowCapableTeamsLine(ctx core.Context) string {
	var names []string
	if ctx.Config != nil {
		for _, n := range ctx.Config.TeamNames() {
			if def := ctx.Config.Teams.Definitions[n]; def.HasWorkflow() {
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 {
		return "No teams define a workflow yet (add stages in /config → Teams → <team> → Workflow)."
	}
	return "Workflow-capable teams: " + strings.Join(names, ", ") + "."
}

// teamWorkflowPipeline builds a *multiagent.Pipeline from a team definition's
// ordered workflow. Each stage's Agent is the member name (a pool role set at
// activation); a stage with loop_back_to becomes a Loop back-edge. Stage order
// is the workflow list order — the requested member order.
func teamWorkflowPipeline(teamName string, def config.TeamDefinition) (*multiagent.Pipeline, error) {
	if err := def.ValidateWorkflow(); err != nil {
		return nil, err
	}
	members, err := def.ResolvedMembers()
	if err != nil {
		return nil, err
	}
	roleByMember := make(map[string]string, len(members))
	for _, rm := range members {
		roleByMember[rm.Name] = rm.Member.Role
	}
	p := &multiagent.Pipeline{
		ID:   "team:" + teamName,
		Name: "Team " + teamName + " workflow",
	}
	for i, s := range def.Workflow {
		prompt := s.Prompt
		if strings.TrimSpace(prompt) == "" {
			prompt = defaultWorkflowStagePrompt(roleByMember[s.Member], i == 0)
		}
		p.Stages = append(p.Stages, multiagent.PipelineStage{
			ID:     s.Member,
			Name:   s.Member,
			Agent:  s.Member,
			Prompt: prompt,
			Loop: multiagent.LoopConfig{
				LoopBackTo:    s.LoopBackTo,
				MaxIterations: s.MaxIterations,
			},
		})
	}
	return p, nil
}

// defaultWorkflowStagePrompt returns a role- and position-aware default prompt
// using ONLY {{.UserInput}} — the sole template variable RunPipeline supplies
// (stage 0 receives the raw task; later stages receive "Previous stage output:\n…"
// followed by the task), so rendered prompts never emit <no value>.
func defaultWorkflowStagePrompt(role string, first bool) string {
	if role == config.TeamRoleReviewer {
		if first {
			return "Assess the task below from a reviewer's perspective: requirements, risks, edge cases, and a concrete checklist to verify the solution.\n\nTask:\n{{.UserInput}}"
		}
		return "Review the prior stage output against the user's task. Identify correctness issues, missing requirements, and concrete fixes, and state clearly whether the result is acceptable.\n\nContext and task:\n{{.UserInput}}"
	}
	if first {
		if role == config.TeamRoleMain {
			return "Lead this team workflow. Complete the user's task below directly and thoroughly, reporting concrete results for the next stage.\n\nTask:\n{{.UserInput}}"
		}
		return "Execute the task below as your stage of the team workflow. Produce complete, concrete work and findings for the next stage.\n\nTask:\n{{.UserInput}}"
	}
	return "Build on the prior stage output to complete the user's task. Address any review findings, improve the result, and deliver the complete response.\n\nContext and task:\n{{.UserInput}}"
}

// teamWorkflowSummary renders the ordered member chain for the chat header,
// marking loop-backs (e.g. "architect → coder → reviewer⇄coder").
func teamWorkflowSummary(p *multiagent.Pipeline) string {
	var b strings.Builder
	for i, s := range p.Stages {
		if i > 0 {
			b.WriteString(" → ")
		}
		b.WriteString(s.Agent)
		if s.Loop.LoopBackTo != "" {
			b.WriteString("⇄" + s.Loop.LoopBackTo)
		}
	}
	return b.String()
}

// teamSync re-applies the active team definition, clearing drift.
func teamSync(ctx core.Context, m *team.Manager) error {
	if err := m.Sync(); err != nil {
		writeFmt(ctx, "Team sync: %v\n", err)
		return nil
	}
	ctx.FooterRefresh()
	writeFmt(ctx, "Team re-applied: %s (drift cleared)\n", m.EffectiveTeam())
	return nil
}

func teamStatusTo(ctx core.Context, m *team.Manager, name string, async bool) error {
	active := m.Active()
	overlay := m.OverlayTeam()
	var b strings.Builder
	writeSessionTeamBindings(&b, m, active, overlay)
	writeWorkflowRunStatus(&b, m)
	target := strings.TrimSpace(name)
	if target == "" {
		target = active
		if target == "" {
			target = overlay
		}
	}
	if target == "" {
		b.WriteString("No team active. Defined teams: " + definedTeamNames(ctx) + "\n")
		writeTeamText(ctx, b.String(), async)
		return nil
	}
	def, ok := m.Resolve(target)
	if !ok {
		b.WriteString(fmt.Sprintf("Team %q not defined (defined: %s)\n", target, definedTeamNames(ctx)))
		writeTeamText(ctx, b.String(), async)
		return nil
	}
	writeTeamStatusDetail(&b, ctx, m, target, def, active)
	writeTeamText(ctx, b.String(), async)
	return nil
}

func writeWorkflowRunStatus(b *strings.Builder, m *team.Manager) {
	info, running := m.ActiveWorkflowRun()
	if !running {
		b.WriteString("Active run: idle (no team workflow active)\n")
		return
	}
	fmt.Fprintf(b, "Active run: running workflow for team %s (started %s ago; Esc to cancel)\n", info.TeamName, time.Since(info.StartedAt).Round(time.Millisecond))
}

func writeSessionTeamBindings(b *strings.Builder, m *team.Manager, active, overlay string) {
	fmt.Fprintf(b, "Session active team: %s\n", noneLabel(active))
	fmt.Fprintf(b, "Configured teams.active: %s\n", noneLabel(m.ConfiguredActive()))
	if overlay != "" {
		fmt.Fprintf(b, "Goal overlay: %s (governs until the bound goal ends)\n", overlay)
	}
}

func writeTeamStatusDetail(b *strings.Builder, ctx core.Context, m *team.Manager, name string, def config.TeamDefinition, active string) {
	b.WriteString("\n")
	b.WriteString(fmt.Sprintf("Team: %s (%s)", name, teamOneLiner(def)))
	if m.Drifted() && (name == active || name == m.OverlayTeam()) {
		b.WriteString(" *drifted — /team:sync to re-apply")
	}
	b.WriteString("\n")
	if def.Description != "" {
		b.WriteString("Description: " + def.Description + "\n")
	}
	writeTeamStatusMembers(b, ctx.Config, def)
	writeTeamStatusPolicies(b, def)
	writeTeamStatusWorkflow(b, name, def)
}

func writeTeamStatusMembers(b *strings.Builder, cfg *config.Config, def config.TeamDefinition) {
	b.WriteString("Members:\n")
	members, err := def.ResolvedMembers()
	if err != nil {
		b.WriteString("  <invalid definition: " + err.Error() + ">\n")
		return
	}
	for _, rm := range members {
		prov := effectiveMemberProvider(cfg, rm.Member)
		think := effectiveMemberThinking(cfg, def, rm)
		mode := rm.Member.Mode
		if mode == "" {
			mode = "inherit"
		}
		pool := memberPoolLabel(def, rm)
		fmt.Fprintf(b, "  - %s (%s): provider=%s model=%s thinking=%s mode=%s pool=%s\n",
			rm.Name, rm.Member.Role, prov, rm.Member.Model, think, mode, pool)
	}
}

func writeTeamStatusPolicies(b *strings.Builder, def config.TeamDefinition) {
	review := def.EffectiveReview()
	if review == "" {
		review = "off"
	}
	triggers := "none"
	if len(def.ReviewGates.Triggers) > 0 {
		triggers = strings.Join(def.ReviewGates.Triggers, ",")
	}
	fmt.Fprintf(b, "Review: %s (quorum: %s, triggers: %s) — %s\n", review, def.EffectiveQuorum(), triggers, reviewMechanismNote(review))
	fmt.Fprintf(b, "Delegation: %s — %s\n", def.EffectiveDelegation(), delegationNote(def.EffectiveDelegation()))
	autonomy := def.Defaults.Autonomy
	if autonomy == "" {
		autonomy = "inherit"
	}
	fmt.Fprintf(b, "Defaults: autonomy=%s turn_budget=%d\n", autonomy, def.Defaults.TurnBudget)
}

func writeTeamStatusWorkflow(b *strings.Builder, name string, def config.TeamDefinition) {
	if !def.HasWorkflow() {
		b.WriteString(fmt.Sprintf("Workflow: no workflow defined — add stages in /config → Teams → %s → Workflow\n", name))
		return
	}
	fmt.Fprintf(b, "Workflow: %d stages (run with /team run %s <task> or /team:run:%s):\n", len(def.Workflow), name, name)
	for i, s := range def.Workflow {
		prompt := teamStagePromptSummary(s.Prompt)
		fmt.Fprintf(b, "  %d. %s — %s", i+1, s.Member, prompt)
		if s.LoopBackTo != "" {
			fmt.Fprintf(b, " (loop_back_to=%s max_iterations=%d)", s.LoopBackTo, s.MaxIterations)
		}
		b.WriteString("\n")
	}
}

// teamList renders all defined teams (non-interactive).
func teamList(ctx core.Context) error {
	names := ctx.Config.TeamNames()
	if len(names) == 0 {
		writeStr(ctx, "No teams defined.\n")
		return nil
	}
	var b strings.Builder
	b.WriteString("Defined teams:\n")
	for _, name := range names {
		def := ctx.Config.Teams.Definitions[name]
		b.WriteString(fmt.Sprintf("  %s — %s\n", name, teamOneLiner(def)))
	}
	writeStr(ctx, b.String())
	return nil
}

// teamShow renders one team definition with resolved members.
func teamShow(ctx core.Context, name string) error {
	def, ok := ctx.Config.Teams.Definitions[name]
	if !ok {
		writeFmt(ctx, "Team %q not defined (defined: %s)\n", name, strings.Join(ctx.Config.TeamNames(), ", "))
		return nil
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Team %s", name))
	if def.Description != "" {
		b.WriteString(fmt.Sprintf(" — %s", def.Description))
	}
	b.WriteString(fmt.Sprintf("\n  review: %s", def.EffectiveReview()))
	if def.EffectiveReview() == config.TeamReviewGated {
		b.WriteString(fmt.Sprintf(" (triggers: %s, quorum: %s)", strings.Join(def.ReviewGates.Triggers, ","), def.EffectiveQuorum()))
	}
	b.WriteString("\n")
	writeTeamMembers(&b, def)
	writeTeamWorkflow(&b, name, def)
	writeStr(ctx, b.String())
	return nil
}

// writeTeamMembers renders the resolved member list for /team:show.
func writeTeamMembers(b *strings.Builder, def config.TeamDefinition) {
	members, err := def.ResolvedMembers()
	if err != nil {
		b.WriteString("  <invalid definition: " + err.Error() + ">\n")
		return
	}
	for _, rm := range members {
		b.WriteString(fmt.Sprintf("  %s (%s): model=%s", rm.Name, rm.Member.Role, rm.Member.Model))
		if rm.Member.Provider != "" {
			b.WriteString(" provider=" + rm.Member.Provider)
		}
		if rm.Member.Mode != "" {
			b.WriteString(" mode=" + rm.Member.Mode)
		}
		if rm.Member.ThinkingLevel != "" {
			b.WriteString(" thinking=" + rm.Member.ThinkingLevel)
		}
		b.WriteString("\n")
	}
}

// writeTeamWorkflow renders the ordered member workflow (with loop-backs) for
// /team:show, plus the /team:run hint.
func writeTeamWorkflow(b *strings.Builder, name string, def config.TeamDefinition) {
	if !def.HasWorkflow() {
		return
	}
	b.WriteString("  workflow (run with /team:run:" + name + "):\n")
	for i, s := range def.Workflow {
		b.WriteString(fmt.Sprintf("    %d. %s", i+1, s.Member))
		if s.LoopBackTo != "" {
			b.WriteString(fmt.Sprintf(" ⇄ %s (max %d)", s.LoopBackTo, s.MaxIterations))
		}
		if s.Prompt != "" {
			b.WriteString(" — " + s.Prompt)
		}
		b.WriteString("\n")
	}
}

// teamOneLiner renders the compact description used in selectors and the
// footer: main model/thinking, reviewer & worker counts/names, review policy.
func teamOneLiner(def config.TeamDefinition) string {
	members, err := def.ResolvedMembers()
	if err != nil {
		return "invalid members · review:" + reviewLabel(def)
	}
	var b strings.Builder
	if main, ok := def.MainMember(); ok {
		b.WriteString("main:")
		b.WriteString(main.Name)
		b.WriteString("(")
		b.WriteString(main.Member.Model)
		b.WriteString(thinkSuffix(main.Member.ThinkingLevel))
		b.WriteString(")")
	}
	var revs, workers []string
	for _, rm := range members {
		if rm.Member.Role == config.TeamRoleReviewer {
			revs = append(revs, rm.Name)
		} else if rm.Member.Role == config.TeamRoleWorker {
			workers = append(workers, rm.Name)
		}
	}
	if len(revs) > 0 {
		b.WriteString(" · " + roleCountLabel(len(revs), "reviewer") + " [" + strings.Join(revs, ",") + "]")
	}
	if len(workers) > 0 {
		b.WriteString(" · " + roleCountLabel(len(workers), "worker") + " [" + strings.Join(workers, ",") + "]")
	}
	b.WriteString(" · review:" + reviewLabel(def))
	return b.String()
}

func thinkSuffix(t string) string {
	if t == "" {
		return ""
	}
	return "/" + t
}

func roleCountLabel(n int, singular string) string {
	if n == 1 {
		return "1 " + singular
	}
	return fmt.Sprintf("%d %ss", n, singular)
}

func reviewLabel(def config.TeamDefinition) string {
	r := def.EffectiveReview()
	if r == "" {
		return "none"
	}
	return r
}

// teamActivationReport renders the post-activation summary and how-to-use
// guidance (explicitly noting activation starts no model turn).
func teamActivationReport(ctx core.Context, name string, def config.TeamDefinition) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Team active: %s (%s)\n", name, teamOneLiner(def))
	if def.Description != "" {
		b.WriteString("Description: " + def.Description + "\n")
	}
	writeTeamStatusMembers(&b, ctx.Config, def)
	writeTeamStatusPolicies(&b, def)
	b.WriteString("Available review/delegation tools: " + teamAvailableToolsText(ctx, def) + "\n")
	b.WriteString("How to use this team:\n")
	b.WriteString(teamUsageLines(ctx, name, def))
	return b.String()
}

func teamUsageLines(ctx core.Context, name string, def config.TeamDefinition) string {
	mainModel := "session model"
	if main, ok := def.MainMember(); ok {
		mainModel = main.Member.Model
	}
	memberNames := teamDelegateTargetNames(def)
	lines := []string{
		fmt.Sprintf("  - Normal prompts go to the main agent (%s). Activating a team does NOT start a turn and appends no user message.", mainModel),
	}
	if def.EffectiveDelegation() == config.TeamDelegationOff {
		lines = append(lines, "  - Delegation is set to off for this team (delegation: off).")
	} else {
		lines = append(lines, fmt.Sprintf("  - Delegate work with the delegate_to tool using agent: \"<member-name>\" (targets: %s), or ask in natural language (\"have <member> review ...\").", memberNames))
	}
	lines = append(lines, "  - Inspect bindings/state anytime with /team:status (or /team status).")
	if def.HasWorkflow() {
		lines = append(lines, fmt.Sprintf("  - Run ordered workflow pipeline: /team run %s <task> (or /team:run:%s for a task prompt; Esc cancels).", name, name))
	}
	lines = append(lines, "  - Restore your previous model/mode/thinking and clear saved default: /team off.")
	return strings.Join(lines, "\n") + "\n"
}

func teamDelegateTargetNames(def config.TeamDefinition) string {
	members, err := def.ResolvedMembers()
	if err != nil {
		return ""
	}
	var names []string
	for _, rm := range members {
		if rm.Member.Role != config.TeamRoleMain {
			names = append(names, rm.Name)
		}
	}
	if len(names) == 0 {
		return "none (main-only team)"
	}
	return strings.Join(names, ", ")
}

func teamAvailableToolsText(ctx core.Context, def config.TeamDefinition) string {
	review := def.EffectiveReview()
	var tools []string
	if review == config.TeamReviewAgent || (review != "" && review != "off") {
		if review == config.TeamReviewAgent && teamToolRegistered(ctx, "request_review") {
			tools = append(tools, "request_review (agent-driven review)")
		}
	}
	if def.EffectiveDelegation() != config.TeamDelegationOff && teamToolRegistered(ctx, "delegate_to") {
		tools = append(tools, "delegate_to (member delegation)")
	}
	if len(tools) == 0 {
		return "none model-visible required — main session model handles normal prompts; pool members run via workflows."
	}
	return strings.Join(tools, ", ")
}

func teamToolRegistered(ctx core.Context, name string) bool {
	if ctx.ToolRegistry == nil {
		// No registry introspection available (headless/tests): report tool
		// availability factually only where configured policy enables it.
		return true
	}
	_, ok := ctx.ToolRegistry.Get(name)
	return ok
}

func reviewMechanismNote(review string) string {
	switch review {
	case config.TeamReviewAgent:
		return "agent-driven review tools in system prompt (session-only gate, history untouched)"
	case config.TeamReviewFramework:
		return "framework companion minor review runs after main turns via pool companion role"
	case config.TeamReviewGated:
		return "trigger-gated review policy"
	default:
		return "review disabled"
	}
}

func delegationNote(d string) string {
	if d == config.TeamDelegationOff {
		return "delegation disabled for team members"
	}
	return "worker delegation allowed via delegate_to"
}

func effectiveMemberProvider(cfg *config.Config, m config.TeamMember) string {
	if m.Provider != "" {
		return m.Provider
	}
	if cfg != nil {
		for _, mc := range cfg.Models {
			if mc.ID == m.Model && mc.ProviderID != "" {
				return mc.ProviderID
			}
		}
	}
	return "session-default"
}

func effectiveMemberThinking(cfg *config.Config, def config.TeamDefinition, rm config.ResolvedMember) string {
	if cfg != nil {
		if t := cfg.TeamMemberEffectiveThinking(def, rm); t != "" {
			return t
		}
	}
	if rm.Member.ThinkingLevel != "" {
		return rm.Member.ThinkingLevel
	}
	return "inherit"
}

func memberPoolLabel(def config.TeamDefinition, rm config.ResolvedMember) string {
	if rm.Member.Role == config.TeamRoleMain {
		return "session-main (not pool-registered; workflow stage inherits session model)"
	}
	s := rm.Name
	if isFirstReviewerMember(def, rm.Name) {
		s += " (+companion alias)"
	}
	return s
}

func isFirstReviewerMember(def config.TeamDefinition, name string) bool {
	revs := def.Reviewers()
	return len(revs) > 0 && revs[0].Name == name
}

func teamStagePromptSummary(p string) string {
	p = strings.Join(strings.Fields(p), " ")
	if p == "" {
		return "(default role-aware prompt)"
	}
	if len(p) > 100 {
		return p[:97] + "..."
	}
	return p
}

func noneLabel(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

func teamBareSummary(ctx core.Context, m *team.Manager) string {
	var b strings.Builder
	b.WriteString("Teams: management & inspection (activating a team does not start a turn).\n\n")
	b.WriteString((&TeamCommand{}).LongHelp())
	b.WriteString("\n\n")
	b.WriteString(fmt.Sprintf("Session active team: %s | Configured teams.active: %s\n", noneLabel(m.Active()), noneLabel(m.ConfiguredActive())))
	if ctx.Config != nil && len(ctx.Config.TeamNames()) > 0 {
		b.WriteString("Defined teams:\n")
		for _, name := range ctx.Config.TeamNames() {
			b.WriteString(fmt.Sprintf("  %s — %s\n", name, teamOneLiner(ctx.Config.Teams.Definitions[name])))
		}
	} else {
		b.WriteString("No teams defined yet — create one with /team add or /config → Teams.\n")
	}
	return b.String()
}

// persistActiveTeam records teams.active in the project local layer
// (.goa/config.local.yaml — gitignored, per-developer) so the selection
// survives restarts without leaking across projects (home layer) or dirtying
// the committed project config. Unlike /model's active_model (a global
// default persisted to home by design), a team is a project-scoped working
// set. The startup cascade (home → project → local) resolves the value with
// no resolution-order change: the most specific layer wins.
func persistActiveTeam(ctx core.Context, name string) {
	if ctx.Config == nil || ctx.ConfigSaver == nil {
		return
	}
	if ctx.PublishLiveConfigFunc != nil {
		// Live snapshots are immutable: publish a private copy with the new
		// teams.active rather than mutating ctx.Config in place, which both
		// corrupted liveConfig() and hid the change from diffSyncTeams.
		work := ctx.Config.DeepCopy()
		work.Teams.Active = name
		if err := ctx.ConfigSaver.SaveLocalFieldValue([]string{"teams", "active"}, name); err != nil {
			ctx.Flash("Failed to persist teams.active: " + err.Error())
			return
		}
		ctx.PublishLiveConfigFunc(work)
		ctx.Config = work
		return
	}
	ctx.Config.Teams.Active = name
	if err := ctx.ConfigSaver.SaveLocalFieldValue([]string{"teams", "active"}, name); err != nil {
		ctx.Flash("Failed to persist teams.active: " + err.Error())
	}
}
