// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/perms"
	"github.com/pijalu/goa/internal/sandbox"
	"github.com/pijalu/goa/tui"
)

// wireToolConfirmation installs the tool-approval callback on the agent manager
// when running in an interactive TUI. The callback evaluates the path policy
// and, when required, shows a modal selector with once/always options.
func (a *App) wireToolConfirmation(engine *tui.TUI) {
	if a.subs == nil || a.subs.agentMgr == nil {
		return
	}
	a.subs.agentMgr.SetConfirmTool(func(ctx context.Context, toolName, input string) (bool, error) {
		return a.confirmTool(ctx, engine, toolName, input)
	})
}

// confirmTool asks the user to approve a tool call. It supports both
// session-scoped (once) and persisted (always) approvals/denials.
func (a *App) confirmTool(ctx context.Context, engine *tui.TUI, toolName, input string) (bool, error) {
	autonomy := a.subs.agentMgr.CurrentMode().Autonomy
	policy := perms.PathPolicy{ProjectDir: a.subs.projectDir, Autonomy: string(autonomy)}
	if policy.Decide(toolName, input) != perms.PathAsk {
		return true, nil
	}

	key := approvalKey(toolName, input, a.subs.projectDir)

	// Check persisted/session approvals.
	if a.isPathApproved(key) {
		return true, nil
	}
	if a.isPathDenied(key) {
		return false, fmt.Errorf("tool %q rejected by policy", toolName)
	}

	// Ask the user.
	choice, err := a.showToolApprovalDialog(ctx, engine, toolName, input)
	if err != nil {
		return false, err
	}
	switch choice {
	case "authorize-once":
		a.recordPathApproval(key, false)
		return true, nil
	case "authorize-always":
		a.recordPathApproval(key, true)
		return true, nil
	case "reject-once":
		return false, fmt.Errorf("tool %q was rejected", toolName)
	case "reject-always":
		a.recordPathDenial(key, true)
		return false, fmt.Errorf("tool %q was rejected permanently", toolName)
	default:
		return false, fmt.Errorf("tool %q was rejected", toolName)
	}
}

// approvalKey returns a stable key for a tool/path combination. The project
// directory is used to normalize relative paths so approvals survive across
// sessions when saved.
func approvalKey(toolName, input, projectDir string) string {
	paths := extractApprovalPaths(toolName, input)
	if len(paths) == 0 {
		return toolName + ":*"
	}
	parts := make([]string, 0, len(paths))
	for _, p := range paths {
		if !filepath.IsAbs(p) && projectDir != "" {
			p = filepath.Join(projectDir, p)
		}
		parts = append(parts, filepath.Clean(p))
	}
	return toolName + ":" + strings.Join(parts, ",")
}

func extractApprovalPaths(toolName, input string) []string {
	switch toolName {
	case "read", "write", "edit", "read_media_file":
		return permsExtractJSONPaths(input, "path", "file_path", "target_path")
	case "generate_image":
		// "Authorize always" then covers this output path, which is what a user
		// asking for the same image again expects.
		return permsExtractJSONPaths(input, "path")
	case "bash":
		return permsExtractBashPaths(input)
	}
	return nil
}

func permsExtractJSONPaths(input string, keys ...string) []string {
	var payload map[string]any
	if err := json.Unmarshal([]byte(input), &payload); err != nil {
		return nil
	}
	keySet := make(map[string]bool, len(keys))
	for _, k := range keys {
		keySet[k] = true
	}
	var paths []string
	for k, v := range payload {
		if !keySet[k] {
			continue
		}
		if s, ok := v.(string); ok && s != "" {
			paths = append(paths, s)
		}
	}
	return paths
}

func permsExtractBashPaths(input string) []string {
	var payload struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal([]byte(input), &payload); err != nil {
		return nil
	}
	cmd := strings.TrimSpace(payload.Command)
	if cmd == "" {
		return nil
	}
	var paths []string
	for _, tok := range strings.Fields(cmd) {
		if looksLikeApprovalPath(tok) {
			paths = append(paths, tok)
		}
	}
	return paths
}

func looksLikeApprovalPath(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") {
		return true
	}
	return false
}

func (a *App) isPathApproved(key string) bool {
	a.statsMu.Lock()
	defer a.statsMu.Unlock()
	return a.pathApprovals[key]
}

func (a *App) isPathDenied(key string) bool {
	a.statsMu.Lock()
	defer a.statsMu.Unlock()
	return a.pathDenials[key]
}

func (a *App) recordPathApproval(key string, persist bool) {
	a.statsMu.Lock()
	if a.pathApprovals == nil {
		a.pathApprovals = make(map[string]bool)
	}
	a.pathApprovals[key] = true
	a.statsMu.Unlock()
	if persist {
		a.persistPathApproval(key, true)
	}
}

func (a *App) recordPathDenial(key string, persist bool) {
	a.statsMu.Lock()
	if a.pathDenials == nil {
		a.pathDenials = make(map[string]bool)
	}
	a.pathDenials[key] = true
	a.statsMu.Unlock()
	if persist {
		a.persistPathApproval(key, false)
	}
}

func (a *App) persistPathApproval(key string, approved bool) {
	if a.subs == nil || a.subs.stateStore == nil {
		return
	}
	snap, err := a.subs.stateStore.Load()
	if err != nil {
		return
	}
	if approved {
		snap.ApprovedPaths = appendUnique(snap.ApprovedPaths, key)
		snap.DeniedPaths = removeString(snap.DeniedPaths, key)
	} else {
		snap.DeniedPaths = appendUnique(snap.DeniedPaths, key)
		snap.ApprovedPaths = removeString(snap.ApprovedPaths, key)
	}
	_ = a.subs.stateStore.Save(snap)
}

func (a *App) loadPersistedPathApprovals() {
	if a.subs == nil || a.subs.stateStore == nil {
		return
	}
	snap, err := a.subs.stateStore.Load()
	if err != nil {
		return
	}
	a.statsMu.Lock()
	defer a.statsMu.Unlock()
	if a.pathApprovals == nil {
		a.pathApprovals = make(map[string]bool)
	}
	if a.pathDenials == nil {
		a.pathDenials = make(map[string]bool)
	}
	for _, k := range snap.ApprovedPaths {
		a.pathApprovals[k] = true
	}
	for _, k := range snap.DeniedPaths {
		a.pathDenials[k] = true
	}
}

func (a *App) showToolApprovalDialog(ctx context.Context, engine *tui.TUI, toolName, input string) (string, error) {
	items := []tui.SelectorItem{
		{Value: "authorize-once", Label: "Authorize once", Description: formatApprovalMessage(toolName, input)},
		{Value: "authorize-always", Label: "Authorize always", Description: "Save approval for this path"},
		{Value: "reject-once", Label: "Reject", Description: "Deny this call only"},
		{Value: "reject-always", Label: "Reject always", Description: "Save rejection for this path"},
	}
	title := fmt.Sprintf("Approve %s?", toolName)
	if a != nil && a.prompter != nil {
		opts := ConfirmOptions{
			Title:       title,
			Body:        prettyJSONOrStripped(input),
			BodyFormat:  "pre",
			Items:       items,
			AllowCancel: true,
			Variant:     "tool_approval",
		}
		return askPrompterChoice(ctx, a.prompterForOrigin(a.originClientID), opts)
	}
	if engine == nil {
		return "", fmt.Errorf("no TUI available for tool confirmation")
	}
	ch := engine.ShowSelector(title, items, "")
	select {
	case choice := <-ch:
		return choice, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func askPrompterChoice(ctx context.Context, p Prompter, opts ConfirmOptions) (string, error) {
	if p == nil {
		return "", fmt.Errorf("no interactive prompter available")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ch := make(chan string, 1)
	confirmWithContext(ctx, p, opts, func(val string) {
		select {
		case ch <- val:
		default:
		}
	})
	select {
	case choice := <-ch:
		return choice, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func formatApprovalMessage(toolName, input string) string {
	var payload map[string]any
	if err := json.Unmarshal([]byte(input), &payload); err == nil {
		oneLine := strings.Join(strings.Fields(string(mustJSON(payload))), " ")
		if len(oneLine) > 80 {
			oneLine = oneLine[:77] + "..."
		}
		return oneLine
	}
	oneLine := strings.Join(strings.Fields(input), " ")
	if len(oneLine) > 80 {
		oneLine = oneLine[:77] + "..."
	}
	return oneLine
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func appendUnique(slice []string, s string) []string {
	for _, v := range slice {
		if v == s {
			return slice
		}
	}
	return append(slice, s)
}

func removeString(slice []string, s string) []string {
	out := slice[:0]
	for _, v := range slice {
		if v != s {
			out = append(out, v)
		}
	}
	return out
}

// approvalStateFields are added to App to track session-scoped approvals.
type approvalStateFields struct {
	pathApprovals map[string]bool
	pathDenials   map[string]bool
}

// approveSandboxEscalation approves or rejects a sandbox escalation request.
// It is the approval path for the bash sandbox escalation surface: the
// decision is driven by the same perms.PathPolicy that gates ordinary tool
// confirmation, so autonomy rules decide whether a dialog is needed at all:
//
//   - SOLO: the strictest autonomy — sandbox denials are final, never escalate.
//   - YOLO: standing consent → PathAllow → escalation is pre-approved.
//   - Ask/confirm modes: PathAsk → interactive dialog with the justification.
func (a *App) approveSandboxEscalation(ctx context.Context, engine *tui.TUI, req sandbox.EscalationRequest) (bool, error) {
	if a.subs == nil || a.subs.agentMgr == nil || a.subs.projectDir == "" {
		return false, fmt.Errorf("sandbox escalation unavailable: no agent session")
	}
	autonomy := a.subs.agentMgr.CurrentMode().Autonomy
	// SOLO is the strictest mode: a sandbox denial is final and never
	// escalatable, regardless of how well the path policy can see the
	// offending path (the jail's detection is intentionally stricter than
	// the approval path's token extraction).
	if autonomy == internal.AutonomySolo {
		return false, nil
	}
	policy := perms.PathPolicy{ProjectDir: a.subs.projectDir, Autonomy: string(autonomy)}
	// Evaluate the underlying command (escalation fields stripped) so the
	// existing autonomy rules decide whether a dialog is even needed.
	input := escalationCommandInput(req)
	switch policy.Decide("bash", input) {
	case perms.PathDeny:
		// Denial is final — no dialog.
		return false, nil
	case perms.PathAllow:
		// Pre-approved by standing policy (YOLO or an in-project path).
		return true, nil
	}
	// PathAsk: interactive dialog with the justification.
	return a.showEscalationApprovalDialog(ctx, engine, req)
}

// escalationCommandInput reconstructs the bash tool input (without the
// escalation fields) for path-policy evaluation.
func escalationCommandInput(req sandbox.EscalationRequest) string {
	parts := []string{fmt.Sprintf("{\"command\":%q", req.Command)}
	if req.Workdir != "" {
		parts = append(parts, fmt.Sprintf("\"workdir\":%q", req.Workdir))
	}
	return strings.Join(parts, ",") + "}"
}

// showEscalationApprovalDialog asks the user to approve or reject a sandbox
// escalation, showing the command and the model's justification.
func (a *App) showEscalationApprovalDialog(ctx context.Context, engine *tui.TUI, req sandbox.EscalationRequest) (bool, error) {
	title := fmt.Sprintf("Approve bash sandbox escalation to %s?", req.RequestedMode)
	items := []tui.SelectorItem{
		{Value: "approve-once", Label: "Approve once", Description: formatEscalationMessage(req)},
		{Value: "reject", Label: "Reject", Description: "Deny this escalation; the command stays blocked"},
	}
	if a != nil && a.prompter != nil {
		body := escalationCommandInput(req)
		if req.Justification != "" {
			body += "\n\n" + req.Justification
		}
		opts := ConfirmOptions{
			Title:       title,
			Body:        body,
			BodyFormat:  "pre",
			Items:       items,
			AllowCancel: true,
			Variant:     "sandbox_escalation",
		}
		choice, err := askPrompterChoice(ctx, a.prompterForOrigin(a.originClientID), opts)
		if err != nil {
			return false, err
		}
		return choice == "approve-once", nil
	}
	if engine == nil {
		return false, fmt.Errorf("no TUI available for sandbox escalation approval")
	}
	ch := engine.ShowSelector(title, items, "")
	select {
	case choice := <-ch:
		return choice == "approve-once", nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// formatEscalationMessage renders a one-line human summary of an escalation
// request for the approval dialog.
func formatEscalationMessage(req sandbox.EscalationRequest) string {
	cmd := strings.Join(strings.Fields(req.Command), " ")
	if len(cmd) > 80 {
		cmd = cmd[:77] + "..."
	}
	msg := fmt.Sprintf("Command: %s | Mode: %s → %s", cmd, req.CurrentMode, req.RequestedMode)
	if req.Justification != "" {
		msg += " | Why: " + req.Justification
	}
	if len(msg) > 200 {
		msg = msg[:197] + "..."
	}
	return msg
}
