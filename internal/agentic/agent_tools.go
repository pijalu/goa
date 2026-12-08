// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
	"github.com/pijalu/goa/internal/hooks"
	"github.com/pijalu/goa/internal/perms"
	"github.com/pijalu/goa/internal/toolaccess"
)

// SpillPolicy bounds oversized plain-text tool results by saving them
// verbatim to a session-scoped spill dir and substituting a budgeted
// head/tail preview plus a locator notice (gap CX2, dsh spill-policy parity).
// The implementation lives in the tools package; the agent only sees this
// seam. Nil disables the policy.
type SpillPolicy interface {
	// ApplySpill returns the model-facing content for a successful plain-text
	// tool result: the original when the policy does not apply (under cap,
	// read tool, storage failure), or the bounded replacement when spilled.
	ApplySpill(toolName, result string) string
}

func countToolCallBlocks(blocks []provider.ContentBlock) int {
	count := 0
	for _, b := range blocks {
		if b.Type == provider.ContentBlockToolCall {
			count++
		}
	}
	return count
}

func extractToolResultIdentity(blocks []provider.ContentBlock) (id, name string) {
	for _, b := range blocks {
		if b.Type == provider.ContentBlockToolResult {
			return b.ToolCallID, b.ToolName
		}
	}
	return "", ""
}

func extractTextFromBlocks(blocks []provider.ContentBlock) string {
	var text string
	for _, b := range blocks {
		if b.Type == provider.ContentBlockText {
			text += b.Text
		}
	}
	return text
}

// undoLastAssistantMessage removes the most recent assistant message that
// was added during the current turn. Used after a stream error to retry
// without the partial/corrupted assistant turn polluting the context.
//
// turnStartHistoryLen records the history length at the start of the user
// turn, so this only removes assistant messages appended in the current
// turn and preserves assistant messages from earlier turns (e.g. tool-call
// rounds that completed successfully before the failing re-stream).

func (a *Agent) appendAssistantToolCallMessage(tcs []provider.ContentBlock) {
	assistantMsg := a.synthesizeAssistantBuffer()
	assistantMsg.ToolCalls = make([]ToolCallInfo, len(tcs))
	for i, tc := range tcs {
		assistantMsg.ToolCalls[i] = ToolCallInfo{
			ID: tc.ToolCallID, Type: "function",
			Name: tc.ToolName, Arguments: tc.ToolArguments,
		}
	}
	a.mu.Lock()
	// Open the tool round: from here until closeToolRound, history ends with
	// this assistant tool_calls message awaiting its results, so host
	// injections must be parked (injectHostMessage).
	a.toolRoundOpen = true
	a.history = append(a.history, assistantMsg)
	a.mu.Unlock()
}

func (a *Agent) scheduleAndRunToolCalls(ctx context.Context, tcs []provider.ContentBlock) []ToolCallResult {
	sched := NewToolScheduler(ctx)
	defer sched.Shutdown()
	// Surface true execution starts to the UI: a queued task (conflict or
	// MaxParallel) shows "waiting" until the scheduler actually starts it
	// (Bug W). Emitted from scheduler goroutines like tool progress.
	names := make(map[string]string, len(tcs))
	for i := range tcs {
		names[tcs[i].ToolCallID] = tcs[i].ToolName
	}
	sched.OnStart = func(callID string) {
		a.emitEvent(OutputEvent{
			Type:       EventToolStart,
			State:      StateToolCall,
			ToolName:   names[callID],
			ToolCallID: callID,
		})
	}
	for i := range tcs {
		tc := tcs[i]
		if a.isSyntheticToolCall(tc.ToolCallID) {
			continue
		}
		sched.Add(a.newToolCallTask(tc))
	}
	return sched.Collect()
}

func (a *Agent) newToolCallTask(tc provider.ContentBlock) *ToolCallTask {
	return &ToolCallTask{
		Name:   tc.ToolName,
		Input:  tc.ToolArguments,
		CallID: tc.ToolCallID,
		Access: a.resolveToolAccess(tc.ToolName, tc.ToolArguments),
		Execute: func(ctx context.Context) (ToolResult, error) {
			return a.executeToolWithResult(ctx, tc.ToolName, tc.ToolArguments, tc.ToolCallID)
		},
	}
}

func (a *Agent) isSyntheticToolCall(id string) bool {
	if a.budgetToolCalls[id] != "" {
		return true
	}
	_, rejected := a.toolProtocolRejections[id]
	return rejected
}

func indexResultsByID(results []ToolCallResult) map[string]ToolCallResult {
	byID := make(map[string]ToolCallResult, len(results))
	for _, r := range results {
		byID[r.CallID] = r
	}
	return byID
}

func (a *Agent) appendToolResults(tcs []provider.ContentBlock, realResults []ToolCallResult) {
	byID := indexResultsByID(realResults)
	visionCapable := provider.IsVisionModel(a.Model())
	for _, tc := range tcs {
		content := a.resolveToolResultContent(tc, byID)
		result := byID[tc.ToolCallID]
		images := result.Images
		if result.Err != nil || a.isSyntheticToolCall(tc.ToolCallID) {
			images = nil
		}
		if len(images) > 0 && !visionCapable {
			images = nil
			content = appendToolImageOmission(content)
		}
		toolResult := Message{
			Type: Content, Role: ToolRole, Content: content,
			ToolName: tc.ToolName, ToolCallID: tc.ToolCallID, Images: images,
		}
		// Mark execution outcome authoritatively (metaToolError): the
		// runaway-loop guardrail counts successful tool results as progress
		// and must not misclassify outputs that merely start with "Error:".
		// The key is always present on live results so classification never
		// needs text sniffing; persisted sessions drop Metadata and fall
		// back to the conventional "Error:" prefix instead.
		mark := "false"
		_, protocolRejected := a.toolProtocolRejections[tc.ToolCallID]
		if r := byID[tc.ToolCallID]; r.Err != nil || protocolRejected {
			mark = "true"
		}
		toolResult.Metadata = map[string]string{metaToolError: mark}
		a.mu.Lock()
		a.history = append(a.history, toolResult)
		a.mu.Unlock()

		if !a.isSyntheticToolCall(tc.ToolCallID) {
			a.emitEvent(OutputEvent{
				Type: EventToolResult, State: StateToolResult,
				ToolName: tc.ToolName, ToolResult: content, Text: content,
				ToolCallID: tc.ToolCallID, Images: images,
			})
		}
	}
}

func appendToolImageOmission(content string) string {
	if content == "" {
		return schema.ToolImageOmittedPlaceholder
	}
	return content + "\n\n" + schema.ToolImageOmittedPlaceholder
}

// fileToolNames are the tools whose successful results are treated as
// workspace-instruction touches (gap CX5). Goa's fuzzy edit is part of the
// "edit" tool (AllowFuzz), so the dsh fuzzyedit surface maps to "edit" here.
var fileToolNames = map[string]bool{
	"read":  true,
	"write": true,
	"edit":  true,
}

// injectInstructionLifecycle surfaces workspace-instruction lifecycle changes
// (gap CX5, dsh agent-instructions parity). After every successful
// read/write/edit call in the batch, it asks the tracker to reconcile the
// touched path and appends one durable user-role message per detected change
// (Additional instructions from…, Updated instructions from…, Instructions
// removed:…). The messages are appended to history after the tool results, so
// the next stream round sends them to the model.
func (a *Agent) injectInstructionLifecycle(tcs []provider.ContentBlock, realResults []ToolCallResult) {
	tracker := a.cfg.InstructionTracker
	if tracker == nil || a.cfg.ProjectDir == "" {
		return
	}
	byID := indexResultsByID(realResults)
	var msgs []Message
	for _, tc := range tcs {
		if !fileToolNames[tc.ToolName] {
			continue
		}
		r, ok := byID[tc.ToolCallID]
		if !ok || r.Err != nil {
			continue
		}
		path := fileToolPath(tc.ToolArguments)
		if path == "" {
			continue
		}
		for _, change := range tracker.Reconcile(path) {
			msgs = append(msgs, Message{
				Type:    Content,
				Role:    User,
				Content: internal.RenderInstructionMessage(change),
			})
		}
	}
	if len(msgs) == 0 {
		return
	}
	a.mu.Lock()
	a.history = append(a.history, msgs...)
	a.mu.Unlock()
	for i := range msgs {
		a.emitMessage(msgs[i])
	}
}

// fileToolPath extracts the "path" field from a file-tool JSON input. The
// tracker only needs the directory the touch happened in to compute newly
// reachable scopes, so a best-effort parse is sufficient.
func fileToolPath(input string) string {
	var p struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(input), &p); err != nil {
		return ""
	}
	return p.Path
}

// toolResultError rendering/classification constants. Failed executions are
// rendered into the result content sent to the model with a stable "Error: "
// prefix; live results additionally carry metaToolError so the runaway-loop
// guardrail can classify results without sniffing text.
const (
	toolResultErrorFormat = "Error: %v"
	toolResultErrorPrefix = "Error:"

	// metaToolError marks a tool-result message whose underlying execution
	// returned an error. It lives in Message.Metadata (never sent to the
	// model, not persisted), so history rebuilt from a saved session loses
	// it — classification falls back to toolResultErrorPrefix there.
	metaToolError = "tool_error"
)

func (a *Agent) resolveToolResultContent(tc provider.ContentBlock, byID map[string]ToolCallResult) string {
	if rejection, ok := a.toolProtocolRejections[tc.ToolCallID]; ok {
		return rejection.message
	}
	if msg := a.budgetToolCalls[tc.ToolCallID]; msg != "" {
		return msg
	}
	r := byID[tc.ToolCallID]
	if r.StopTurn {
		a.stopBatchAfterThis = true
	}
	if r.Err != nil {
		return fmt.Sprintf(toolResultErrorFormat, r.Err)
	}
	output := r.Output
	// Near-duplicate bash re-run (same upstream, only the filter changed, no
	// intervening mutation): append a non-blocking hint teaching the cheaper
	// save-once-refilter pattern. The result itself is untouched.
	if tc.ToolName == "bash" && a.popBashNearDup(tc.ToolCallID) {
		output += nearDuplicateHint
	}
	// Tool-result spill policy (gap CX2): an oversized plain-text result is
	// saved verbatim to the session spill dir and replaced by a budgeted
	// head/tail preview + locator notice. Error results never reach this
	// point (early return above); the policy itself skips read and keeps the
	// original on any storage failure.
	if a.cfg.SpillPolicy != nil {
		if spilled := a.cfg.SpillPolicy.ApplySpill(tc.ToolName, output); spilled != output {
			return spilled
		}
	}
	if limit := a.toolResultSizeLimit(); limit > 0 && len(output) > limit {
		return truncateToolResult(tc.ToolName, output, limit)
	}
	return output
}

// popBashNearDup reports (and clears) whether the given call was flagged as a
// near-duplicate bash re-run. Lock-safe: the flag map is written under a.mu in
// shouldBufferToolCall while results are resolved without it.
func (a *Agent) popBashNearDup(callID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.bashNearDup[callID] {
		delete(a.bashNearDup, callID)
		return true
	}
	return false
}

// toolResultSizeLimit returns a heuristic byte limit for a single tool result.
// If a result exceeds this, it is truncated with a clear notice so the LLM can
// adapt and the turn can continue without blowing the context window.
func (a *Agent) toolResultSizeLimit() int {
	maxTokens := a.cfg.ContextCompression.MaxTokens
	if maxTokens <= 0 {
		// No context window configured: use default tool-output cap.
		return 50000
	}
	// Reserve 1/4 of the configured context window for one tool result.
	return maxTokens / 4
}

// resolveToolAccess resolves the resource access for a tool call.
func (a *Agent) resolveToolAccess(name, input string) toolaccess.Access {
	t, ok := a.reg.Get(name)
	if !ok {
		return toolaccess.Access{}
	}
	if acc, ok := t.(toolaccess.Accessor); ok {
		return acc.Access(input)
	}
	return toolaccess.Access{}
}

func (a *Agent) enforceSoloPolicy(name, input string) error {
	if a.cfg.GetAutonomy == nil || a.cfg.ProjectDir == "" {
		return nil
	}
	if a.cfg.GetAutonomy() != internal.AutonomySolo {
		return nil
	}
	guard := perms.NewSoloGuard(a.cfg.ProjectDir)
	return guard.Validate(name, input)
}

func (a *Agent) enforceGuardPolicy(name, input string) error {
	if a.cfg.GetGuardConfig == nil {
		return nil
	}
	cfg := a.cfg.GetGuardConfig()
	if len(cfg.Rules) == 0 {
		return nil
	}
	guard := perms.NewAccessGuard(cfg)
	return guard.Validate(name, input)
}

// confirmToolIfNeeded asks for user approval when the current autonomy level
// and the tool's target paths require it. It returns an error when the call
// should be rejected (denied or confirmation failed).
func (a *Agent) confirmToolIfNeeded(ctx context.Context, name, input string) error {
	if a.cfg.ConfirmTool == nil {
		return nil
	}
	autonomy := internal.AutonomyYolo
	if a.cfg.GetAutonomy != nil {
		autonomy = a.cfg.GetAutonomy()
	}
	// SOLO and YOLO do not use the confirmation callback; SOLO is handled by
	// enforceSoloPolicy and YOLO allows everything.
	if autonomy == internal.AutonomySolo || autonomy == internal.AutonomyYolo {
		return nil
	}

	policy := perms.PathPolicy{ProjectDir: a.cfg.ProjectDir, Autonomy: string(autonomy)}
	if policy.Decide(name, input) != perms.PathAsk {
		return nil
	}

	allowed, err := a.cfg.ConfirmTool(ctx, name, input)
	if err != nil {
		return err
	}
	if !allowed {
		return fmt.Errorf("tool %q was not approved", name)
	}
	return nil
}

// toolHop is one hop of a tool call through the guarded pipeline.
//
// transparent marks a proxy hop: the call addressed the proxy (`tool`), which
// executes a DIFFERENT tool named in its own arguments (agentic.ToolProxy). The
// per-executed-tool gate layers (plugin seams, shell hooks, guard/solo/
// confirmation) therefore belong to the INNER call, which runs its own hop with
// its own name and arguments — running them here too would fire each of them
// twice and prompt the operator for a tool they never called. Registry lookup,
// execution and result handling still happen on this hop.
type toolHop struct {
	name        string
	input       string
	transparent bool
}

func (a *Agent) executeToolWithResult(ctx context.Context, name, input, callID string) (ToolResult, error) {
	// A proxy dispatch is transparent at this boundary: the outer hop skips the
	// layers that fire per executed tool and the inner hop (same entry point,
	// inner name) fires them exactly once.
	innerName, _, isProxy := a.proxyTarget(name, input)
	hop := toolHop{name: name, input: input, transparent: isProxy}
	// Plugin seam (M1): tool-call:pre runs BEFORE fireBeforeToolHook so shell
	// hooks see (and veto against) the possibly-mutated final input. A denial
	// returns the veto text as both output and error, matching the existing
	// shell-veto style so the model sees the reason.
	if !hop.transparent {
		if veto, denied := a.interceptToolCallPre(ctx, name, &hop.input, callID); denied {
			return ToolResult{Output: veto}, fmt.Errorf("%s", veto)
		}
		if err := a.fireBeforeToolHook(ctx, hop.name, hop.input, callID); err != nil {
			return ToolResult{}, err
		}
	}
	// Inject an execution-progress emitter so streaming-capable tools (those
	// that call agentic.ProgressFromContext) can report partial output while
	// still running. The emitted EventToolProgress events are transient UI
	// updates; the final EventToolResult is still emitted on completion. A proxy
	// hop reports under the INNER tool's name: that is the work in progress.
	execCtx := ctx
	if callID != "" {
		progressName := hop.name
		if isProxy {
			progressName = innerName
		}
		emit := ProgressFunc(func(partial string) {
			a.emitEvent(OutputEvent{
				Type:       EventToolProgress,
				State:      StateToolCall,
				ToolName:   progressName,
				ToolCallID: callID,
				Text:       partial,
			})
		})
		execCtx = WithProgress(ctx, emit)
	}
	result, err := a.runTool(execCtx, hop)
	if hop.transparent {
		return result, err
	}
	// Plugin seam (M1): tool-call:post runs AFTER execution and BEFORE the
	// caller appends the result to history, so rewrites reach history and
	// observers exactly like a real execution outcome. fireAfterToolHook then
	// audits what actually took effect (chain semantics).
	result, err = a.interceptToolCallPost(ctx, hop.name, hop.input, callID, result, err)
	a.fireAfterToolHook(ctx, hop.name, hop.input, callID, result, err)
	return result, err
}

func (a *Agent) fireBeforeToolHook(ctx context.Context, name, input, callID string) error {
	if a.cfg.HookEngine == nil {
		return nil
	}
	return a.cfg.HookEngine.FireBeforeTool(ctx, hooks.ToolPayload{
		Event:     string(hooks.EventBeforeTool),
		ToolName:  name,
		ToolInput: input,
		CallID:    callID,
		SessionID: a.cfg.SessionID,
		CWD:       a.cfg.ProjectDir,
	})
}

func (a *Agent) fireAfterToolHook(ctx context.Context, name, input, callID string, result ToolResult, runErr error) {
	if a.cfg.HookEngine == nil {
		return
	}
	payload := hooks.ToolPayload{
		Event:     string(hooks.EventAfterTool),
		ToolName:  name,
		ToolInput: input,
		CallID:    callID,
		Output:    result.Output,
		SessionID: a.cfg.SessionID,
		CWD:       a.cfg.ProjectDir,
	}
	if runErr != nil {
		payload.Error = runErr.Error()
	}
	_ = a.cfg.HookEngine.FireAfterTool(ctx, payload)
}

// runTool executes the tool and preserves control signals such as StopTurn.
// The turn ctx is forwarded to tools that implement ContextTool so
// long-running/hung tools can be cancelled. Tools implementing ResultTool are
// called directly; otherwise the string output of Execute is wrapped into a
// ToolResult.
func (a *Agent) runTool(ctx context.Context, hop toolHop) (ToolResult, error) {
	name, input := hop.name, hop.input
	// A transparent (proxy) hop runs no gate of its own: the inner call named in
	// its arguments re-enters this function with its own name and input, where
	// guard policy, solo policy and confirmation are evaluated once, for the tool
	// that actually executes.
	if !hop.transparent {
		if err := a.enforceGuardPolicy(name, input); err != nil {
			return ToolResult{}, err
		}
		if err := a.enforceSoloPolicy(name, input); err != nil {
			return ToolResult{}, err
		}
		if err := a.confirmToolIfNeeded(ctx, name, input); err != nil {
			return ToolResult{}, err
		}
	}
	// Deferred-tool gate (P1): a deferred tool that has not yet been loaded
	// via tool_search is unreachable — unless the call arrived through a
	// sanctioned channel: a nested proxy dispatch (the `tool` primitive names
	// the tool in its arguments, which IS discovery) or a session with
	// fix-tool-calls enabled, where a call the model spelled out in text is
	// taken at its word. Reject with a clear redirect instead of a generic
	// "unknown tool" so the model learns to load it first.
	if loader, unloaded := a.reg.DeferredStatus(name); unloaded && !a.directDeferredCallAllowed(ctx) {
		return ToolResult{}, fmt.Errorf("tool %q is deferred and not yet loaded: call %s with query %q to load it first", name, loader, "select:"+name)
	}
	tool, ok := a.reg.Get(name)
	if !ok {
		return ToolResult{}, fmt.Errorf("unknown tool: %s", name)
	}
	// Nested sub-call dispatch (gap TL7): a nested-capable tool (run_code)
	// reads the ToolDispatcher from its execution context and re-enters this
	// same guarded pipeline for every sub-call. The injected dispatcher
	// refuses to re-enter this tool's own name, so a program cannot recurse
	// into itself; every other sub-call traverses the complete permission and
	// jail path (guard policy, solo policy, confirmation, registry lookup,
	// execution) exactly like a direct call.
	execCtx := WithToolDispatcher(ctx, a.dispatchSubCalls(name))
	// ContextResultTool takes priority: ctx AND control signals (StopTurn).
	if crt, ok := tool.(ContextResultTool); ok {
		return crt.ExecuteContextWithResult(execCtx, input)
	}
	// ContextTool next: it lets the tool observe cancellation (but its plain
	// string result carries no StopTurn).
	if ct, ok := tool.(ContextTool); ok {
		out, err := ct.ExecuteContext(execCtx, input)
		return ToolResult{Output: out, Error: err}, err
	}
	if rt, ok := tool.(ResultTool); ok {
		return rt.ExecuteWithResult(input)
	}
	out, err := tool.Execute(input)
	return ToolResult{Output: out, Error: err}, err
}

// directDeferredCallAllowed reports whether an unloaded deferred tool may run
// anyway. Two sanctioned channels exist, both meaning "the model already named
// the tool explicitly":
//
//   - a nested proxy dispatch (chain depth > 0): `tool{operation:"exec",
//     name:...}` is discovery by construction, so the loader round-trip would
//     only add a hop;
//   - fix-tool-calls (auto-heal) enabled: a model that writes the call in text
//     is taken at its word instead of being redirected to the loader.
func (a *Agent) directDeferredCallAllowed(ctx context.Context) bool {
	return ToolDepthFrom(ctx) > 0 || a.AutoHealEnabled()
}

// dispatchSubCalls returns a ToolDispatcher bound to this agent that re-enters
// the guarded tool pipeline (executeToolWithResult) for nested sub-calls while
// refusing to re-enter the tool currently being executed (selfName). The
// refusal is generic — any nested-capable tool cannot recursively invoke
// itself — and is enforced at the agent boundary, never by the tool.
func (a *Agent) dispatchSubCalls(selfName string) ToolDispatcher {
	return func(ctx context.Context, name, input, callID string) (ToolResult, error) {
		if name == selfName {
			return ToolResult{}, fmt.Errorf("tool %q cannot be invoked as a run_code sub-call", selfName)
		}
		return a.executeToolWithResult(ctx, name, input, callID)
	}
}
