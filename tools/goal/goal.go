// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/toolaccess"
)

// Compile-time assertion that GoalTool declares its resource access so the
// tool scheduler can serialize concurrent goal calls in request order
// (must-fix #4: "When multiple goal tool calls are executed, the
// request order should be kept"). Goal calls all mutate the same shared
// goal-manager state, so they share a category and never run in parallel.
var _ toolaccess.Accessor = (*GoalTool)(nil)

// Access declares that every goal tool call touches a single shared resource
// (the goal manager). Because all goal calls share the "goal" category, the
// tool scheduler serializes them — preserving the model's request order and
// preventing races on shared goal state when multiple goal calls arrive in one
// turn.
func (t *GoalTool) Access(_ string) toolaccess.Access {
	return toolaccess.Access{Category: "goal"}
}

// GoalTool is the single goal-management tool exposed to the model. It
// consolidates create / update / get / set_budget behind one `action`
// dispatcher so the tool array stays small and stable for prompt caching
// (S2): one fixed schema instead of four.
type GoalTool struct {
	Mode *goal.GoalMode
	// CreateAllowed reports whether autonomous goal creation is permitted. It
	// gates only the `create` action and only when NO goal is currently active
	// (S2: all goal actions are allowed while a goal is running).
	CreateAllowed func() bool
	// AutoUnblock reports whether a model-blocked goal (with justification)
	// should auto-spawn an unblocking investigation goal in front of it. Nil =
	// enabled (the default). When it returns false, a justified block falls
	// back to plain blocking (goal parked, turn stops).
	AutoUnblock func() bool
	// FreshContextDefault reports the configured default context mode for new
	// goals (goals.fresh_context; default true = clean context). The
	// per-create `freshContext` arg overrides it; when the arg is omitted
	// this resolver supplies the default. Nil = default true.
	FreshContextDefault func() bool
	// Queue is the durable FIFO of upcoming goals. When set, the tool manages
	// goals as a todo-like list: `create` APPENDS to the queue by default when
	// a goal is already active (rather than failing), and the list/cancel/reorder
	// actions operate over the active goal + the queue. May be nil (queue-less
	// setups) — list actions then operate on the active goal only.
	Queue GoalQueue
	// VerifyTimeout reports the configured verify-command timeout
	// (goals.verify_timeout) for the live progress display at completion.
	// Nil = default 2m (Bug A: the timeout must be clear to the user).
	VerifyTimeout func() time.Duration
	// VerifyTimeoutLimit reports the maximum Go test timeout the model may set
	// through a verifyCommand update. Nil uses one hour, matching the global
	// verifier ceiling. Hosts may inject a stricter user-authorized bound; the
	// bound itself is never accepted from model-controlled tool input.
	VerifyTimeoutLimit func() time.Duration
	// challenged tracks that the previous complete request was intercepted
	// by the done-gate, so the confirming call knows verification is about
	// to run and can announce it (command + timeout) to the user.
	challenged bool
	// Confirm gates DANGEROUS goal mutations (cancelling active or queued
	// work, replacing an active goal, disabling or re-scoping the verify
	// command) on an explicit user authorization. Nil = no interactive user
	// available (headless): those mutations are refused, never applied. See
	// MutationConfirmer.
	Confirm MutationConfirmer
	// unblockSpawns counts consecutive auto-unblock spawns with no goal
	// completion or explicit resume in between. It is the belt-and-braces
	// loop cap behind the kind guard (maxConsecutiveUnblockSpawns): once the
	// cap is hit a justified block falls back to a plain block asking for
	// user input. Reset on CompleteClosed and on resume-to-active.
	unblockSpawns int
}

// GoalQueue is the subset of the durable goal queue the tool needs. It is
// satisfied by *core.GoalQueueStore.
type GoalQueue interface {
	Read() ([]goal.UpcomingGoal, error)
	AppendGoal(input goal.UpcomingGoalInput) ([]goal.UpcomingGoal, error)
	// PrependGoal inserts a goal at the FRONT of the queue (promoted next).
	// Used by the auto-unblock flow and the model's push-in-front create.
	PrependGoal(input goal.UpcomingGoalInput) ([]goal.UpcomingGoal, error)
	Remove(id string) ([]goal.UpcomingGoal, *goal.UpcomingGoal, error)
	// Clear removes every queued goal (cancel "all"). A queue mutation emits a
	// refresh event only (no lifecycle transition), so clearing before
	// cancelling the active goal keeps the clear event's successor promotion a
	// no-op.
	Clear() ([]goal.UpcomingGoal, error)
	Move(id, direction string) ([]goal.UpcomingGoal, error)
	// PromoteToFront moves an existing entry to the head, preserving its ID,
	// name and verification state. Used instead of prepending a copy when the
	// blocked goal is already queued (no duplicate recovery goals).
	PromoteToFront(id string) ([]goal.UpcomingGoal, error)
	// SetHandover replaces a queued goal's continuity note, so an investigation's
	// findings reach the goal it unblocks without enqueueing a new goal.
	SetHandover(id string, note *string) ([]goal.UpcomingGoal, error)
	// Restore puts a removed goal back at the front of the queue. Used to
	// roll back a promote when the follow-up activation fails.
	Restore(item goal.UpcomingGoal) ([]goal.UpcomingGoal, error)
}

// goalArgs is the union of all per-action fields. `action` selects which
// subset is meaningful; the rest are validated per action in Execute.
type goalArgs struct {
	Action              string   `json:"action"`
	Objective           string   `json:"objective,omitempty"`
	Objectives          []string `json:"objectives,omitempty"`
	CompletionCriterion *string  `json:"completionCriterion,omitempty"`
	VerifyCommand       *string  `json:"verifyCommand,omitempty"`
	Replace             bool     `json:"replace,omitempty"`
	// FreshContext is a tri-state per-create override: nil = use the
	// configured default (goals.fresh_context, default true = clean context);
	// explicit true/false wins for this goal.
	FreshContext *bool `json:"freshContext,omitempty"`
	// Handover is an optional continuity note for the successor goal (free
	// text, untrusted data). On `create` it becomes the new goal's handover;
	// the next goal's reminder shows it inside an <untrusted_handover> block.
	Handover string `json:"handover,omitempty"`
	// Team binds the created goal to a named agent team (TEAMS.md §5.1): while
	// the goal is active, the team's overlay is applied. Empty = inherit the
	// session-level team. Only meaningful for `create` (and create-derived
	// queue actions).
	Team   string `json:"team,omitempty"`
	Status string `json:"status,omitempty"`
	// VerifyTimeout sets the goal's OWN outer wrapper bound for its verify
	// command, independently of any `go test -timeout` inside the command
	// (e.g. "20m"). Host policy bounds how large it may be.
	VerifyTimeout string `json:"verifyTimeout,omitempty"`
	// Terminal-answer contract (update): reason justifies the transition;
	// expectation states what unblocks a blocked goal.
	Reason      string   `json:"reason,omitempty"`
	Expectation string   `json:"expectation,omitempty"`
	Value       *float64 `json:"value,omitempty"`
	Unit        string   `json:"unit,omitempty"`
	// Goal list management (todo-like): target a goal by id/name and reorder.
	GoalID    string `json:"goalId,omitempty"`
	Direction string `json:"direction,omitempty"`
	// Priority, when "front", inserts a created goal at the FRONT of the queue
	// (promoted next) instead of appending. Used to push an execution goal
	// ahead of the goal it unblocks.
	Priority string `json:"priority,omitempty"`
	// Todo management (framework-managed todo list for the goal).
	TodoTitle  string `json:"todoTitle,omitempty"`
	TodoID     string `json:"todoId,omitempty"`
	TodoStatus string `json:"todoStatus,omitempty"`
}

// Schema returns the tool schema.
func (t *GoalTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name:        "goal",
		Description: GoalDescription(),
		Schema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"create", "update", "get", "set_budget", "add_todo", "update_todo", "list", "cancel", "reorder", "postpone", "promote"},
					"description": "Goal operation.",
				},
				"objective": map[string]any{
					"type":        "string",
					"description": "create: objective",
				},
				"objectives": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "create: batch",
				},
				"goalId": map[string]any{
					"type":        "string",
					"description": "cancel (user-only)/reorder: id|name; 'current'|'all'",
				},
				"direction": map[string]any{
					"type":        "string",
					"enum":        []string{"up", "down"},
					"description": "reorder: up|down",
				},
				"priority": map[string]any{
					"type":        "string",
					"enum":        []string{"front"},
					"description": "create: queue front",
				},
				"completionCriterion": map[string]any{
					"type":        "string",
					"description": "create: verify criterion",
				},
				"verifyCommand": map[string]any{
					"type":        "string",
					"description": "create: done-check; update: timeout-only rewrite, same scope (scope change or ''=disable needs user approval)",
				},
				"verifyTimeout": map[string]any{
					"type":        "string",
					"description": "update: wrapper bound (20m)",
				},
				"replace": map[string]any{
					"type":        "boolean",
					"description": "create: discard current goal (needs user approval)",
				},
				"freshContext": map[string]any{
					"type":        "boolean",
					"description": "create: clean ctx",
				},
				"handover": map[string]any{
					"type":        "string",
					"description": "create: untrusted note — what makes clean context sufficient",
				},
				"team": map[string]any{
					"type":        "string",
					"description": "create: team",
				},
				"status": map[string]any{
					"type":        "string",
					"enum":        []string{"active", "complete", "paused", "blocked"},
					"description": "update: status",
				},
				"reason": map[string]any{
					"type":        "string",
					"description": "update: why (required: paused/blocked)",
				},
				"expectation": map[string]any{
					"type":        "string",
					"description": "blocked: unblocking input",
				},
				"value": map[string]any{
					"type":        "number",
					"description": "set_budget: value",
				},
				"unit": map[string]any{
					"type":        "string",
					"enum":        []string{"turns", "tokens", "milliseconds", "seconds", "minutes", "hours"},
					"description": "set_budget: unit",
				},
				"todoTitle": map[string]any{
					"type":        "string",
					"description": "add_todo: title",
				},
				"todoId": map[string]any{
					"type":        "string",
					"description": "update_todo: id",
				},
				"todoStatus": map[string]any{
					"type":        "string",
					"enum":        []string{"pending", "in_progress", "done"},
					"description": "update_todo: status",
				},
			},
			"additionalProperties": false,
		},
	}
}

// Execute parses the input and dispatches to the action handler.
func (t *GoalTool) Execute(input string) (string, error) {
	res, err := t.ExecuteWithResult(input)
	if err != nil {
		return "", err
	}
	return res.Output, nil
}

// ExecuteContextWithResult implements agentic.ContextResultTool: the ctx
// carries the execution-progress emitter so a goal completion can ANNOUNCE
// the verify command it is about to run (exact command + timeout) instead of
// sitting silent for up to 2 minutes (Bug A), while the ToolResult
// keeps the StopTurn signal for terminal statuses.
func (t *GoalTool) ExecuteContextWithResult(ctx context.Context, input string) (agentic.ToolResult, error) {
	return t.executeWithResult(ctx, input)
}

// ExecuteWithResult implements agentic.ResultTool and carries the StopTurn
// signal for terminal update statuses.
func (t *GoalTool) ExecuteWithResult(input string) (agentic.ToolResult, error) {
	return t.executeWithResult(context.Background(), input)
}

// executeWithResult is the ctx-carrying dispatch shared by Execute,
// ExecuteContext and ExecuteWithResult.
func (t *GoalTool) executeWithResult(ctx context.Context, input string) (agentic.ToolResult, error) {
	var args goalArgs
	if err := json.Unmarshal([]byte(input), &args); err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input", fmt.Errorf("invalid goal input: %w", err))
	}
	action := inferAction(args)
	handler, ok := t.actionHandlers()[action]
	if !ok {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_action",
			fmt.Errorf("invalid goal action %q: must be create, update, get, set_budget, add_todo, update_todo, list, cancel, reorder, postpone, or promote", args.Action))
	}
	return handler(ctx, args)
}

// actionHandlers maps each goal action to its handler. The uniform ctx
// signature keeps the dispatcher flat; handlers that ignore ctx use `_`.
func (t *GoalTool) actionHandlers() map[string]func(context.Context, goalArgs) (agentic.ToolResult, error) {
	wrap := func(h func(goalArgs) (agentic.ToolResult, error)) func(context.Context, goalArgs) (agentic.ToolResult, error) {
		return func(_ context.Context, a goalArgs) (agentic.ToolResult, error) { return h(a) }
	}
	return map[string]func(context.Context, goalArgs) (agentic.ToolResult, error){
		"create":      t.handleCreate,
		"update":      t.handleUpdate,
		"get":         wrap(func(goalArgs) (agentic.ToolResult, error) { return t.handleGet() }),
		"set_budget":  wrap(t.handleSetBudget),
		"add_todo":    wrap(t.handleAddTodo),
		"update_todo": wrap(t.handleUpdateTodo),
		"list":        wrap(func(goalArgs) (agentic.ToolResult, error) { return t.handleList() }),
		"cancel":      t.handleCancel,
		"reorder":     wrap(t.handleReorder),
		"postpone":    wrap(t.handlePostpone),
		"promote":     wrap(t.handlePromote),
	}
}

// inferAction returns the effective action for a call. `action` always wins
// when present; when omitted (a common model slip — e.g. sending only
// {"status":"blocked",...}), the intended action is inferred from whichever
// payload fields are set, so the call does what the model obviously meant
// instead of erroring (Goal management tool issue).
func inferAction(args goalArgs) string {
	if args.Action != "" {
		return args.Action
	}
	for _, rule := range actionInferenceRules {
		if rule.match(args) {
			return rule.action
		}
	}
	return "get"
}

// actionInferenceRules maps payload-field presence to the intended action, in
// priority order (first match wins).
var actionInferenceRules = []struct {
	match  func(goalArgs) bool
	action string
}{
	{func(a goalArgs) bool { return a.Status != "" }, "update"},
	{func(a goalArgs) bool { return a.Objective != "" || len(a.Objectives) > 0 }, "create"},
	{func(a goalArgs) bool { return a.VerifyCommand != nil }, "update"},
	{func(a goalArgs) bool { return a.TodoTitle != "" }, "add_todo"},
	{func(a goalArgs) bool { return a.TodoID != "" || a.TodoStatus != "" }, "update_todo"},
	{func(a goalArgs) bool { return a.GoalID != "" && a.Direction != "" }, "reorder"},
	{func(a goalArgs) bool { return a.GoalID != "" }, "cancel"},
	{func(a goalArgs) bool { return a.Value != nil || a.Unit != "" }, "set_budget"},
}

func (t *GoalTool) handleAddTodo(args goalArgs) (agentic.ToolResult, error) {
	if args.TodoTitle == "" {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("action \"add_todo\" requires a non-empty \"todoTitle\""))
	}
	item, err := t.Mode.AddGoalTodo(args.TodoTitle, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "add_todo_failed", err)
	}
	out, _ := json.Marshal(map[string]any{"todo": item})
	return agentic.ToolResult{Output: string(out)}, nil
}

func (t *GoalTool) handleUpdateTodo(args goalArgs) (agentic.ToolResult, error) {
	if args.TodoID == "" || args.TodoStatus == "" {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("action \"update_todo\" requires \"todoId\" and \"todoStatus\" (pending|in_progress|done)"))
	}
	snapshot, err := t.Mode.UpdateGoalTodo(args.TodoID, args.TodoStatus, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "update_todo_failed", err)
	}
	out, _ := json.Marshal(map[string]any{"goal": goal.ForModel(snapshot)})
	return agentic.ToolResult{Output: string(out)}, nil
}

// handleCreate is the create dispatch. It needs the execution context because
// a replace must reach the user for confirmation before it discards a goal.
func (t *GoalTool) handleCreate(ctx context.Context, args goalArgs) (agentic.ToolResult, error) {
	// Gather the objectives: single `objective` or batch `objectives`.
	objectives := make([]string, 0, 1+len(args.Objectives))
	if args.Objective != "" {
		objectives = append(objectives, args.Objective)
	}
	objectives = append(objectives, args.Objectives...)
	if len(objectives) == 0 {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("action \"create\" requires \"objective\" or a non-empty \"objectives\" array"))
	}
	// Execution-time gate (S2): autonomous creation is blocked only
	// when the feature flag is off AND no goal is active. All actions are
	// allowed while a goal is running.
	if t.CreateAllowed != nil && !t.CreateAllowed() {
		return agentic.ToolResult{}, goalToolErr("goal", "create_disabled",
			fmt.Errorf("autonomous goal creation is disabled; the user can start one with /goal"))
	}

	// Single-objective with replace keeps the legacy replace semantics exactly.
	if len(objectives) == 1 && args.Replace {
		return t.createActive(ctx, args, objectives[0], true)
	}

	// Todo-like default: ADD to the goal list. The first objective becomes the
	// active goal only when NO goal exists at all; every objective after that
	// (and all of them when a goal exists — active, paused, or blocked) is
	// appended to the queue — never an implicit replace. Checking existence
	// (not just active status) matters: GetActiveGoal hides paused/blocked
	// goals while CreateGoal rejects any existing state, so an active-only
	// check makes create fail with "a goal already exists" behind a parked
	// goal (Goal management tool issue).
	var activated *goal.GoalSnapshot
	queued := 0
	for _, obj := range objectives {
		if activated == nil && t.Mode.GetGoal().Goal == nil {
			res, err := t.createActive(ctx, args, obj, false)
			if err != nil {
				return res, err
			}
			snap := t.Mode.GetActiveGoal()
			activated = snap
			continue
		}
		if err := t.enqueue(obj, args.CompletionCriterion, args.VerifyCommand, t.resolveFreshContext(args), args.Priority == "front", optionalText(args.Handover), strings.TrimSpace(args.Team), args.VerifyTimeout); err != nil {
			return agentic.ToolResult{}, goalToolErr("goal", "create_failed", err)
		}
		queued++
	}
	return t.createResult(activated, queued)
}

// resolveFreshContext returns the effective context mode for a create call:
// the explicit freshContext arg wins; otherwise the configured default
// (goals.fresh_context via FreshContextDefault; default true = clean context).
func (t *GoalTool) resolveFreshContext(args goalArgs) bool {
	if args.FreshContext != nil {
		return *args.FreshContext
	}
	if t.FreshContextDefault != nil {
		return t.FreshContextDefault()
	}
	return true
}

// createActive starts obj as the active goal. replace mirrors the legacy
// replace-on-create behaviour.
//
// A replace DISCARDS an existing goal, so it is gated on an explicit user
// confirmation naming that goal; with no goal to discard there is nothing to
// authorize.
func (t *GoalTool) createActive(ctx context.Context, args goalArgs, objective string, replace bool) (agentic.ToolResult, error) {
	// Creation entry point: reject an oversized objective with the
	// point-to-a-markdown-doc hint so the model restructures its request
	// instead of hitting a wall later at resume/promotion time.
	if err := goal.ValidateObjective(objective); err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "objective_too_long", err)
	}
	var confirmation *goal.MutationConfirmation
	if replace {
		if snap := t.Mode.GetGoal().Goal; snap != nil {
			c, err := t.authorize(ctx, goal.MutationRequest{
				Op: goal.MutationReplace, GoalID: snap.GoalID, Name: snap.Name,
				Detail: "discard it for: " + goal.Excerpt(objective, goal.ExcerptFieldLen),
			})
			if err != nil {
				return agentic.ToolResult{}, err
			}
			confirmation = &c
		}
	}
	boundMs, err := t.verifyTimeoutMsFromArg(args.VerifyTimeout)
	if err != nil {
		return agentic.ToolResult{}, err
	}
	snapshot, err := t.Mode.CreateGoal(goal.CreateGoalInput{
		Objective:           objective,
		CompletionCriterion: args.CompletionCriterion,
		VerifyCommand:       args.VerifyCommand,
		VerifyTimeoutMs:     boundMs,
		Replace:             replace,
		FreshContext:        t.resolveFreshContext(args),
		Team:                strings.TrimSpace(args.Team),
		Handoff:             optionalText(args.Handover),
	}, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "create_failed", err)
	}
	payload := map[string]any{"goal": goal.ForModel(snapshot)}
	if confirmation != nil {
		// The confirmation targets the DISCARDED goal; RecordConfirmation always
		// writes the audit record, so the authorization survives the clear even
		// though the goal it applied to is gone.
		t.Mode.RecordConfirmation(*confirmation)
		payload["confirmedBy"] = confirmation.ID
	}
	out, _ := json.Marshal(payload)
	return agentic.ToolResult{Output: string(out)}, nil
}

// enqueue appends a goal to the durable queue. It requires a wired queue.
// The shared criterion, verify command, and handover apply to every objective
// in the call. front=true inserts at the FRONT of the queue (promoted next).
func (t *GoalTool) enqueue(objective string, criterion *string, verifyCommand *string, freshContext bool, front bool, handover *string, team string, verifyTimeout string) error {
	if t.Queue == nil {
		return fmt.Errorf("a goal is already active and no goal queue is available; use replace to start a new one")
	}
	boundMs, err := t.verifyTimeoutMsFromArg(verifyTimeout)
	if err != nil {
		return err
	}
	input := goal.UpcomingGoalInput{
		Objective:           objective,
		CompletionCriterion: criterion,
		VerifyCommand:       verifyCommand,
		VerifyTimeoutMs:     boundMs,
		FreshContext:        freshContext,
		Team:                team,
		Handoff:             handover,
	}
	if front {
		_, err = t.Queue.PrependGoal(input)
	} else {
		_, err = t.Queue.AppendGoal(input)
	}
	return err
}

// createResult builds the create result, reporting the active goal, how many
// objectives were queued by THIS call (queued) and the TOTAL queue depth after
// the call (totalQueued) so the TUI can summarize the whole goal list.
func (t *GoalTool) createResult(activated *goal.GoalSnapshot, queued int) (agentic.ToolResult, error) {
	payload := map[string]any{"queued": queued, "totalQueued": t.queueDepth()}
	if activated != nil {
		payload["goal"] = goal.ForModel(*activated)
	}
	out, _ := json.Marshal(payload)
	return agentic.ToolResult{Output: string(out)}, nil
}

// queueDepth returns the current number of queued goals, 0 when no queue is
// wired. A read error reports the depth as unknown → 0 (the summary is
// informational; a failed queue read must not fail a successful create).
func (t *GoalTool) queueDepth() int {
	if t.Queue == nil {
		return 0
	}
	goals, err := t.Queue.Read()
	if err != nil {
		return 0
	}
	return len(goals)
}

// handleList returns a COMPACT view of the goal state: the active goal and
// every queued goal are summarized (identity, status, counters, a bounded
// objective excerpt, todo roll-up) rather than serialized as full
// GoalSnapshots. Full snapshots carry the unbounded free-text fields
// (completion criterion, verify command, handover, terminal reason) that made
// a multi-goal list result balloon — a 33-goal list reached ~50KB / ~12.5k
// tokens, which bloats the context and enlarges the divergent suffix a
// content-prefix cache (Z.AI/DeepSeek) must recompute. Full detail for one
// goal stays available via handleGet. The summary shape keeps the keys the
// TUI renderer reads (name/objective/status/counters/todos) so the display is
// unchanged.
func (t *GoalTool) handleList() (agentic.ToolResult, error) {
	payload := map[string]any{}
	if g := t.Mode.GetGoal().Goal; g != nil {
		payload["active"] = goal.SummarizeSnapshot(*g)
	} else {
		payload["active"] = nil
	}
	queued := []goal.UpcomingGoal{}
	if t.Queue != nil {
		if q, err := t.Queue.Read(); err == nil {
			queued = q
		}
	}
	summaries := make([]goal.UpcomingGoalSummary, len(queued))
	for i := range queued {
		summaries[i] = goal.SummarizeUpcoming(queued[i])
	}
	payload["queued"] = summaries
	payload["count"] = len(summaries)
	out, _ := json.Marshal(payload)
	return agentic.ToolResult{Output: string(out)}, nil
}

// handleCancel deletes goal(s). goalId empty or "current" cancels the ACTIVE
// goal (the host promotes the queued successor PAUSED — a cancel never
// auto-starts the next goal); "all" additionally wipes the queue; any other
// value removes a queued goal by ID or friendly name.
//
// Every scope DISCARDS work rather than parking it, so each one is gated on an
// explicit user confirmation naming the exact goal and operation (bugs.md:
// "Dangerous goal-state changes require explicit user confirmation").
func (t *GoalTool) handleCancel(ctx context.Context, args goalArgs) (agentic.ToolResult, error) {
	switch strings.ToLower(strings.TrimSpace(args.GoalID)) {
	case "", "current":
		return t.cancelActive(ctx, false)
	case "all":
		return t.cancelActive(ctx, true)
	default:
		return t.cancelQueued(ctx, args.GoalID)
	}
}

// cancelActive cancels the ACTIVE goal after the user authorizes it. With
// wipeQueue the queued goals are removed too: a queue mutation emits only a
// refresh event, so the clear successor promotion then finds an empty queue and
// stays a no-op (the same ordering /goal:cancel:all uses).
func (t *GoalTool) cancelActive(ctx context.Context, wipeQueue bool) (agentic.ToolResult, error) {
	snap := t.Mode.GetGoal().Goal
	if snap == nil {
		if !wipeQueue {
			return agentic.ToolResult{}, goalToolErr("goal", "cancel_failed",
				fmt.Errorf("no active goal to cancel"))
		}
		return t.cancelQueueOnly(ctx)
	}
	op := goal.MutationCancel
	if wipeQueue {
		op = goal.MutationCancelAll
	}
	confirmation, err := t.authorize(ctx, goal.MutationRequest{
		Op: op, GoalID: snap.GoalID, Name: snap.Name,
		Detail: cancelDetail(snap.Objective, t.queueDepth()),
	})
	if err != nil {
		return agentic.ToolResult{}, err
	}
	cleared := 0
	if wipeQueue && t.Queue != nil {
		goals, err := t.Queue.Clear()
		if err != nil {
			return agentic.ToolResult{}, goalToolErr("goal", "cancel_failed", err)
		}
		cleared = len(goals)
	}
	cancelled, err := t.Mode.CancelGoal(goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "cancel_failed", err)
	}
	citation := t.recordConfirmation(confirmation)
	payload := map[string]any{"cancelled": goal.ForModel(cancelled), "confirmedBy": confirmation.ID}
	if wipeQueue {
		payload["queueCleared"] = cleared
	}
	out, _ := json.Marshal(payload)
	return agentic.ToolResult{
		Output:   string(out) + "\nActive goal cancelled (" + citation + "). A queued successor is promoted PAUSED — it does NOT auto-start; the user resumes it explicitly.",
		StopTurn: true,
	}, nil
}

// cancelQueueOnly handles cancel "all" when only the queue is left: the user
// still authorizes the wipe, but there is no active goal to clear.
func (t *GoalTool) cancelQueueOnly(ctx context.Context) (agentic.ToolResult, error) {
	depth := t.queueDepth()
	if depth == 0 {
		return agentic.ToolResult{}, goalToolErr("goal", "cancel_failed",
			fmt.Errorf("no active goal to cancel"))
	}
	confirmation, err := t.authorize(ctx, goal.MutationRequest{Op: goal.MutationCancelAll})
	if err != nil {
		return agentic.ToolResult{}, err
	}
	goals, err := t.Queue.Clear()
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "cancel_failed", err)
	}
	citation := t.recordConfirmation(confirmation)
	out, _ := json.Marshal(map[string]any{"cancelled": nil, "queueCleared": len(goals), "confirmedBy": confirmation.ID})
	return agentic.ToolResult{Output: string(out) + "\nQueued goals deleted (" + citation + ")."}, nil
}

// cancelQueued removes a queued goal by ID or friendly name, after the user
// authorizes that exact removal.
func (t *GoalTool) cancelQueued(ctx context.Context, idOrName string) (agentic.ToolResult, error) {
	if t.Queue == nil {
		return agentic.ToolResult{}, goalToolErr("goal", "cancel_failed", fmt.Errorf("no goal queue available"))
	}
	id, err := t.resolveQueuedID(idOrName)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "cancel_failed", err)
	}
	item, err := t.queuedGoal(id)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "cancel_failed", err)
	}
	confirmation, err := t.authorize(ctx, t.queuedGoalRequest(item, cancelDetail(item.Objective, 0)))
	if err != nil {
		return agentic.ToolResult{}, err
	}
	_, removed, err := t.Queue.Remove(id)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "cancel_failed", err)
	}
	citation := t.recordConfirmation(confirmation)
	out, _ := json.Marshal(map[string]any{"cancelled": removed, "confirmedBy": confirmation.ID})
	return agentic.ToolResult{Output: string(out) + "\nQueued goal deleted (" + citation + ")."}, nil
}

// queuedGoal returns the queued goal with the given ID, so a confirmation
// prompt can name it exactly (name + objective) instead of just an ID.
func (t *GoalTool) queuedGoal(id string) (goal.UpcomingGoal, error) {
	goals, err := t.Queue.Read()
	if err != nil {
		return goal.UpcomingGoal{}, err
	}
	for _, g := range goals {
		if g.ID == id {
			return g, nil
		}
	}
	return goal.UpcomingGoal{}, fmt.Errorf("queued goal %q not found", id)
}

// handleReorder moves a queued goal up or down one position.
func (t *GoalTool) handleReorder(args goalArgs) (agentic.ToolResult, error) {
	if args.GoalID == "" || (args.Direction != "up" && args.Direction != "down") {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("action \"reorder\" requires \"goalId\" and \"direction\" (up|down)"))
	}
	if t.Queue == nil {
		return agentic.ToolResult{}, goalToolErr("goal", "reorder_failed", fmt.Errorf("no goal queue available"))
	}
	id, err := t.resolveQueuedID(args.GoalID)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "reorder_failed", err)
	}
	goals, err := t.Queue.Move(id, args.Direction)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "reorder_failed", err)
	}
	out, _ := json.Marshal(map[string]any{"queued": goals})
	return agentic.ToolResult{Output: string(out)}, nil
}

// handlePostpone demotes the active goal to the BACK of the queue so the next
// scheduled goal starts (Goal scheduling). It is the model's
// deprioritize primitive: the demoted goal keeps its objective, criterion,
// verify command and context mode, and the clear event drives the host's
// auto-promotion of the new queue head — exactly as after a completion.
// With an empty queue the goal simply parks in the queue until promoted.
func (t *GoalTool) handlePostpone(args goalArgs) (agentic.ToolResult, error) {
	snap := t.Mode.GetGoal().Goal
	if snap == nil {
		return agentic.ToolResult{}, goalToolErr("goal", "postpone_failed",
			fmt.Errorf("no active goal to postpone"))
	}
	if t.Queue == nil {
		return agentic.ToolResult{}, goalToolErr("goal", "postpone_failed",
			fmt.Errorf("no goal queue available"))
	}
	if _, err := t.Queue.AppendGoal(goal.UpcomingGoalInput{
		Objective:           snap.Objective,
		CompletionCriterion: snap.CompletionCriterion,
		VerifyCommand:       snap.VerifyCommand,
		VerifyTimeoutMs:     snap.VerifyTimeoutMs,
		FreshContext:        snap.FreshContext,
		Handoff:             snap.Handoff,
	}); err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "postpone_failed", err)
	}
	// Runtime actor: a postpone is a framework RESCHEDULE, not a user/model
	// cancellation — the goal survives at the back of the queue. The actor
	// matters: the host applies the successor policy from the clear event's
	// actor, and only runtime/framework clears keep the start-the-next-goal
	// behavior a postpone promises (mirrors the unblock flow below).
	if _, err := t.Mode.CancelGoal(goal.GoalActorRuntime); err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "postpone_failed", err)
	}
	out, _ := json.Marshal(map[string]any{"postponed": goal.ForModel(*snap), "position": "back"})
	return agentic.ToolResult{
		Output:   string(out) + "\nGoal moved to the back of the queue; the next queued goal starts now.",
		StopTurn: true,
	}, nil
}

// handlePromote activates a queued goal NOW (Goal scheduling): the
// model's prioritize primitive. The current goal (if any) is demoted to the
// FRONT of the queue so it resumes right after, and the chosen queued goal
// becomes active atomically (replace semantics inside GoalMode).
func (t *GoalTool) handlePromote(args goalArgs) (agentic.ToolResult, error) {
	if args.GoalID == "" {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("action \"promote\" requires \"goalId\" (queued goal ID or name)"))
	}
	if t.Queue == nil {
		return agentic.ToolResult{}, goalToolErr("goal", "promote_failed", fmt.Errorf("no goal queue available"))
	}
	id, err := t.resolveQueuedID(args.GoalID)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "promote_failed", err)
	}
	_, promoted, err := t.Queue.Remove(id)
	if err != nil || promoted == nil {
		if err == nil {
			err = fmt.Errorf("queued goal %q not found", args.GoalID)
		}
		return agentic.ToolResult{}, goalToolErr("goal", "promote_failed", err)
	}
	// Demote the current goal to the FRONT of the queue so it resumes next.
	var demoted *goal.GoalSnapshot
	if snap := t.Mode.GetGoal().Goal; snap != nil {
		demoted = snap
		if _, err := t.Queue.PrependGoal(goal.UpcomingGoalInput{
			Objective:           snap.Objective,
			CompletionCriterion: snap.CompletionCriterion,
			VerifyCommand:       snap.VerifyCommand,
			VerifyTimeoutMs:     snap.VerifyTimeoutMs,
			FreshContext:        snap.FreshContext,
			Handoff:             snap.Handoff,
		}); err != nil {
			_, _ = t.Queue.Restore(*promoted)
			return agentic.ToolResult{}, goalToolErr("goal", "promote_failed", err)
		}
	}
	snap, err := t.Mode.CreateGoal(goal.CreateGoalInput{
		Objective:           promoted.Objective,
		Name:                promoted.Name,
		CompletionCriterion: promoted.CompletionCriterion,
		VerifyCommand:       promoted.VerifyCommand,
		VerifyTimeoutMs:     promoted.VerifyTimeoutMs,
		FreshContext:        promoted.FreshContext,
		Handoff:             promoted.Handoff,
		Replace:             true, // atomically clears the demoted goal
	}, goal.GoalActorModel)
	if err != nil {
		_, _ = t.Queue.Restore(*promoted)
		return agentic.ToolResult{}, goalToolErr("goal", "promote_failed", err)
	}
	payload := map[string]any{"promoted": goal.ForModel(snap)}
	if demoted != nil {
		payload["demoted"] = goal.ForModel(*demoted)
		payload["demotedPosition"] = "front"
	}
	out, _ := json.Marshal(payload)
	return agentic.ToolResult{
		Output:   string(out) + "\nQueued goal activated; the previous goal waits at the front of the queue.",
		StopTurn: true,
	}, nil
}

// resolveQueuedID maps a goalId that may be a queue ID or a friendly name to
// the queue ID, so the model can reference goals by either.
func (t *GoalTool) resolveQueuedID(idOrName string) (string, error) {
	goals, err := t.Queue.Read()
	if err != nil {
		return "", err
	}
	for _, g := range goals {
		if g.ID == idOrName || g.Name == idOrName {
			return g.ID, nil
		}
	}
	return "", fmt.Errorf("no queued goal with ID or name %q", idOrName)
}

func (t *GoalTool) handleUpdate(ctx context.Context, args goalArgs) (agentic.ToolResult, error) {
	if strings.TrimSpace(args.VerifyTimeout) != "" {
		if args.Status != "" || args.VerifyCommand != nil {
			return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
				fmt.Errorf("verifyTimeout and status/verifyCommand updates require separate calls"))
		}
		return t.updateVerifyTimeout(args.VerifyTimeout)
	}
	if args.VerifyCommand != nil {
		if args.Status != "" {
			return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
				fmt.Errorf("verifyCommand and status updates require separate calls"))
		}
		return t.updateVerifyCommand(ctx, *args.VerifyCommand)
	}
	if args.Status == "" {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("action \"update\" requires \"status\" (active|complete|paused|blocked)"))
	}
	handlers := map[string]func(goalArgs) (agentic.ToolResult, error){
		"active":  t.updateActive,
		"paused":  t.updatePaused,
		"blocked": t.updateBlocked,
	}
	if args.Status == "complete" {
		res, err := t.updateComplete(ctx, args)
		if err != nil {
			return agentic.ToolResult{}, goalToolErr("goal", "update_failed", err)
		}
		return res, nil
	}
	handler, ok := handlers[args.Status]
	if !ok {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_status",
			fmt.Errorf("invalid goal status %q: must be active, complete, paused, or blocked", args.Status))
	}
	res, err := handler(args)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed", err)
	}
	return res, nil
}

// updateVerifyTimeout sets the goal's OWN outer wrapper bound for the verify
// command. It is a scope-preserving adjustment (it changes how long the gate may
// take, not what it proves), so it needs no user confirmation; the CEILING is
// host policy (VerifyTimeoutLimit), never model input.
func (t *GoalTool) updateVerifyTimeout(value string) (agentic.ToolResult, error) {
	d, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("verifyTimeout must be a duration (e.g. 20m): %w", err))
	}
	if d <= 0 {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("verifyTimeout must be positive (got %s)", d))
	}
	limit := t.verifyTimeoutLimit()
	if d > limit {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("verifyTimeout must be at most %s (got %s)", limit, d))
	}
	updated, err := t.Mode.SetGoalVerifyTimeout(d, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed", err)
	}
	out, _ := json.Marshal(map[string]any{"goal": goal.ForModel(updated)})
	return agentic.ToolResult{Output: string(out) + fmt.Sprintf("\nVerify command bound set to %s (outer wrapper limit).", d)}, nil
}

// updateVerifyCommand handles the model's verify-command mutation: an EMPTY
// replacement clears the recorded command (evidence-only completion), any other
// value replaces it.
//
// Both are gate changes, so both are gated by the user-authorization boundary:
// clearing verification and re-scoping it weaken the completion gate, while a
// scope-preserving timeout update does not (see verify_command_update.go).
func (t *GoalTool) updateVerifyCommand(ctx context.Context, replacement string) (agentic.ToolResult, error) {
	snapshot := t.Mode.GetGoal().Goal
	if snapshot == nil || snapshot.Status != goal.GoalActive {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed", fmt.Errorf("no active goal to update"))
	}
	if strings.TrimSpace(replacement) == "" {
		return t.disableVerifyCommand(ctx, snapshot)
	}
	if snapshot.VerifyCommand == nil || snapshot.VerifyDisabled {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed", fmt.Errorf("active goal has no verifyCommand to update"))
	}
	limit := t.verifyTimeoutLimit()
	validationErr := validateVerifyCommandUpdate(*snapshot.VerifyCommand, replacement, limit)
	if validationErr != nil && !errors.Is(validationErr, errVerifyScopeChanged) {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_verify_command", validationErr)
	}
	// A scope-preserving timeout update rides through (it cannot weaken what
	// the gate proves); any other replacement changes the gate, so the user must
	// authorize that exact goal and command.
	var confirmation *goal.MutationConfirmation
	if errors.Is(validationErr, errVerifyScopeChanged) {
		c, err := t.authorize(ctx, goal.MutationRequest{
			Op:     goal.MutationVerifyChange,
			GoalID: snapshot.GoalID,
			Name:   snapshot.Name,
			Detail: goal.Excerpt(*snapshot.VerifyCommand, goal.ExcerptFieldLen) + " → " + goal.Excerpt(replacement, goal.ExcerptFieldLen),
		})
		if err != nil {
			return agentic.ToolResult{}, err
		}
		confirmation = &c
	}
	updated, err := t.Mode.UpdateVerifyCommand(*snapshot.VerifyCommand, replacement, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed", err)
	}
	payload := map[string]any{"goal": goal.ForModel(updated)}
	citation := ""
	if confirmation != nil {
		t.Mode.RecordConfirmation(*confirmation)
		payload["confirmedBy"] = confirmation.ID
		citation = " (" + confirmation.Cite() + ")"
	}
	out, _ := json.Marshal(payload)
	return agentic.ToolResult{Output: string(out) + "\nVerify command updated" + citation + "."}, nil
}

// verifyTimeoutMsFromArg converts a create-time `verifyTimeout` argument into the
// goal's own outer bound, enforcing host policy (the ceiling is never model-chosen).
func (t *GoalTool) verifyTimeoutMsFromArg(value string) (*int64, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		return nil, goalToolErr("goal", "invalid_input", fmt.Errorf("verifyTimeout must be a duration (e.g. 20m): %w", err))
	}
	if d <= 0 {
		return nil, goalToolErr("goal", "invalid_input", fmt.Errorf("verifyTimeout must be positive (got %s)", d))
	}
	limit := t.verifyTimeoutLimit()
	if d > limit {
		return nil, goalToolErr("goal", "invalid_input", fmt.Errorf("verifyTimeout must be at most %s (got %s)", limit, d))
	}
	ms := d.Milliseconds()
	return &ms, nil
}

// verifyTimeoutLimit resolves the authorized ceiling for a model-supplied verify
// timeout. The CEILING is host policy (goals.verify_timeout bound), never model
// input.
func (t *GoalTool) verifyTimeoutLimit() time.Duration {
	if t.VerifyTimeoutLimit != nil {
		return t.VerifyTimeoutLimit()
	}
	return defaultVerifyTimeoutLimit
}

// disableVerifyCommand clears the goal's verify command after the user
// explicitly authorizes it, so completion uses the recorded evidence only and
// never silently re-runs a command the user has already accepted (bugs.md:
// "User-authorized evidence-only closure must not be silently converted into
// another test run").
func (t *GoalTool) disableVerifyCommand(ctx context.Context, snapshot *goal.GoalSnapshot) (agentic.ToolResult, error) {
	if snapshot.VerifyCommand == nil {
		return agentic.ToolResult{}, goalToolErr("goal", "update_failed",
			fmt.Errorf("active goal has no verifyCommand to disable"))
	}
	confirmation, err := t.authorize(ctx, goal.MutationRequest{
		Op:     goal.MutationVerifyDisable,
		GoalID: snapshot.GoalID,
		Name:   snapshot.Name,
		Detail: "drop: " + goal.Excerpt(*snapshot.VerifyCommand, goal.ExcerptFieldLen),
	})
	if err != nil {
		return agentic.ToolResult{}, err
	}
	updated, err := t.Mode.ClearVerifyCommand(*snapshot.VerifyCommand, confirmation, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "disable_verify_failed", err)
	}
	out, _ := json.Marshal(map[string]any{"goal": goal.ForModel(updated), "confirmedBy": confirmation.ID})
	return agentic.ToolResult{Output: string(out) + "\nVerify command disabled (" + confirmation.Cite() +
		"). Completion now uses the recorded evidence only — no command will run."}, nil
}

func (t *GoalTool) updateActive(args goalArgs) (agentic.ToolResult, error) {
	if _, err := t.Mode.ResumeGoal(goal.GoalReasonInput{Reason: optionalReason(args)}, goal.GoalActorModel); err != nil {
		return agentic.ToolResult{}, err
	}
	// An explicit resume is a fresh start: the consecutive-spawn cap for the
	// auto-unblock flow measures spawns WITHOUT user intervention in between.
	t.unblockSpawns = 0
	return agentic.ToolResult{Output: "Goal resumed."}, nil
}

// updatePaused parks the goal. A justification is mandatory: pausing stops
// all autonomous work until the user resumes, so an unexplained pause forces
// the user to say "please continue" — exactly what goal mode exists to avoid.
func (t *GoalTool) updatePaused(args goalArgs) (agentic.ToolResult, error) {
	reason := strings.TrimSpace(args.Reason)
	if reason == "" {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("status \"paused\" requires \"reason\" justifying why the goal must yield. If you can still make progress, keep working instead; if an external blocker prevents progress, use status \"blocked\" with \"reason\" and \"expectation\""))
	}
	input := goal.GoalReasonInput{Reason: &reason, Expectation: optionalExpectation(args)}
	if _, err := t.Mode.PauseGoal(input, goal.GoalActorModel); err != nil {
		return agentic.ToolResult{}, err
	}
	return agentic.ToolResult{Output: "Goal paused: " + reason, StopTurn: true}, nil
}

// updateBlocked stops the goal on an external blocker. Both the concrete
// blocker (reason) and the unblock condition (expectation) are mandatory so
// the user knows exactly what to provide, and the next turn can auto-resume
// once it arrives.
func (t *GoalTool) updateBlocked(args goalArgs) (agentic.ToolResult, error) {
	reason := strings.TrimSpace(args.Reason)
	expectation := strings.TrimSpace(args.Expectation)
	if reason == "" || expectation == "" {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("status \"blocked\" requires \"reason\" (the concrete blocker) AND \"expectation\" (exactly what input or change unblocks the goal)"))
	}
	input := goal.GoalReasonInput{Reason: &reason, Expectation: &expectation}
	blocked, err := t.Mode.MarkBlocked(input, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, err
	}
	if blocked == nil {
		return agentic.ToolResult{Output: "No active goal to block."}, nil
	}

	// An unblocking INVESTIGATION that blocks has finished its job: it either
	// found nothing autonomous or chose to escalate. Plain block. Re-running
	// the auto-unblock flow here is the ping-pong bug (review finding F1):
	// the failed investigation would be re-queued in front of the real goal,
	// re-run the same investigation, re-block, and the real goal would never
	// resume. The investigation's findings reach the user via its terminal
	// reason; the next move is the user's.
	if blocked.Kind == goal.GoalKindUnblock {
		return agentic.ToolResult{
			Output:   fmt.Sprintf("Investigation goal blocked: %s. Waiting for: %s. No successor investigation is spawned — report the findings to the user and tell them what you need; when their reply supplies it, resume with goal action \"update\", status \"active\".", reason, expectation),
			StopTurn: true,
		}, nil
	}

	// Standard goal with a justification → auto-unblock: enqueue an
	// investigation goal IN FRONT of the blocked goal, forcing the search for
	// a solution before the user is asked for guidance.
	spawned, output, spawnErr := t.enqueueUnblockGoal(*blocked, reason, expectation)
	if spawned {
		return agentic.ToolResult{Output: output}, nil
	}

	fallback := fmt.Sprintf("Goal marked blocked: %s. Waiting for: %s. Tell the user what you need; when their reply supplies it or asks to continue, resume with goal action \"update\", status \"active\".", reason, expectation)
	if spawnErr != nil {
		// A failed spawn must never be silent: the model believes an
		// investigation is running when it is not (review finding F5 — the
		// trace dead-ended on exactly this).
		fallback += fmt.Sprintf(" [auto-unblock failed (%v) — no investigation is running; this goal needs your input]", spawnErr)
	}
	return agentic.ToolResult{Output: fallback, StopTurn: true}, nil
}

// updateComplete closes the goal through the done-gate (goals.done_gate),
// machine verification (verify command), and judge. In verify mode with a
// recorded completion criterion, the first request is intercepted: the goal
// stays active and the tool returns the verification challenge WITHOUT
// stopping the turn, so the model audits the criterion and re-calls complete
// with the evidence in `reason`. A confirmed request then runs the recorded
// verify command (exit 0 required) and judge; a failure keeps the goal
// active with the failure detail and does NOT stop the turn — the model is
// made aware and keeps working. Verification failures never park the goal for
// user acceptance; only a scope change (criterion / verify command) the model
// requests needs the user's approval. Without a criterion (or gate off),
// completion is immediate.
//
// Transparency (Bug A): the confirming call ANNOUNCES the verify
// command before running it (exact command + timeout, via the execution
// progress emitter), and a successful completion returns the full evidence
// block (command, exit, elapsed, timeout, output tail) so the user can
// follow exactly what validated the goal.
func (t *GoalTool) updateComplete(ctx context.Context, args goalArgs) (agentic.ToolResult, error) {
	t.announceVerification(ctx)
	input := goal.GoalReasonInput{Reason: optionalReason(args)}
	result, err := t.Mode.RequestComplete(context.Background(), input, goal.GoalActorModel)
	if err != nil {
		return agentic.ToolResult{}, err
	}
	switch result.Outcome {
	case goal.CompleteChallenged:
		t.challenged = true
		return agentic.ToolResult{Output: goal.BuildVerificationChallenge(*result.Snapshot)}, nil
	case goal.CompleteVerifyFailed:
		t.challenged = false
		// The turn continues: a failed verification is the MODEL's to handle.
		// Stopping here would hand the failure to the user for acceptance,
		// which is exactly the wrong owner (bugs.md: "a goal failure must make
		// the model aware, not ask the user to accept it").
		return agentic.ToolResult{Output: goal.BuildVerifyFailureMessage(result)}, nil
	case goal.CompleteClosed:
		t.challenged = false
		// A completion is progress: the consecutive-spawn cap for the
		// auto-unblock flow only measures spawns with no completion between.
		t.unblockSpawns = 0
		handoffNote := t.handFindingsToSuccessor(result.Snapshot, args)
		return agentic.ToolResult{Output: "Goal marked complete." + formatVerifyEvidence(result.Verification) + formatDisabledVerifyCitation(result.Snapshot) + handoffNote + formatOpenTodosReminder(result.Snapshot), StopTurn: true}, nil
	default:
		t.challenged = false
		return agentic.ToolResult{Output: "No active goal to complete."}, nil
	}
}

// handFindingsToSuccessor passes an unblocking investigation's findings to the
// goal it unblocked — the queued goal at the FRONT of the queue — by appending
// them to that goal's handover. This is what lets recovery REUSE the existing
// goal instead of creating a duplicate implementation goal to carry the
// solution (bugs.md: "Recovery should retain and update the original goal
// identity, verification state, and queue position").
//
// No-op for standard goals, an empty queue, or a completion without evidence.
func (t *GoalTool) handFindingsToSuccessor(completed *goal.GoalSnapshot, args goalArgs) string {
	if completed == nil || completed.Kind != goal.GoalKindUnblock || t.Queue == nil {
		return ""
	}
	findings := strings.TrimSpace(args.Reason)
	if findings == "" {
		return ""
	}
	queued, err := t.Queue.Read()
	if err != nil || len(queued) == 0 {
		return ""
	}
	next := queued[0]
	note := buildFindingsHandoff(next.Handoff, findings)
	if _, err := t.Queue.SetHandover(next.ID, &note); err != nil {
		return ""
	}
	return fmt.Sprintf("\n\nThe investigation's findings were attached to the queued goal %q (%s), which resumes next — no duplicate goal was created.", next.Name, next.ID)
}

// announceVerification emits a live progress update naming the verify command
// and the configured timeout right before the confirming completion runs it.
// It fires only when the previous request was challenged AND a verify command
// is recorded — the exact situation where the tool call would otherwise sit
// silent for up to the full timeout.
func (t *GoalTool) announceVerification(ctx context.Context) {
	if !t.challenged {
		return
	}
	emit := agentic.ProgressFromContext(ctx)
	if emit == nil {
		return
	}
	snap := t.Mode.GetGoal().Goal
	if snap == nil || snap.VerifyCommand == nil {
		return
	}
	timeout := 2 * time.Minute
	if t.VerifyTimeout != nil {
		timeout = t.VerifyTimeout()
	}
	emit(fmt.Sprintf("Running goal verification (timeout %s):\n$ %s", timeout, *snap.VerifyCommand))
}

func (t *GoalTool) handleGet() (agentic.ToolResult, error) {
	result := goal.ResultForModel(t.Mode.GetGoal())
	out, _ := json.Marshal(result)
	return agentic.ToolResult{Output: string(out)}, nil
}

func (t *GoalTool) handleSetBudget(args goalArgs) (agentic.ToolResult, error) {
	if args.Value == nil || args.Unit == "" {
		return agentic.ToolResult{}, goalToolErr("goal", "invalid_input",
			fmt.Errorf("action \"set_budget\" requires \"value\" (number) and \"unit\""))
	}
	normalized := normalizeBudgetValue(*args.Value, args.Unit)
	limits, ok := budgetLimitsFromInput(normalized, args.Unit)
	if !ok {
		return agentic.ToolResult{Output: fmt.Sprintf("Goal budget not set: %s is not a reasonable goal budget.", formatBudget(normalized, args.Unit))}, nil
	}
	if _, err := t.Mode.SetBudgetLimits(limits, goal.GoalActorModel); err != nil {
		return agentic.ToolResult{}, goalToolErr("goal", "set_budget_failed", err)
	}
	return agentic.ToolResult{Output: fmt.Sprintf("Goal budget set: %s.", formatBudget(normalized, args.Unit))}, nil
}

// IsRetryable reports whether the error is transient.
func (t *GoalTool) IsRetryable(err error) bool { return false }
