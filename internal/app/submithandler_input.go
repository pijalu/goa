// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/skills"
	"github.com/pijalu/goa/tui"
)

// splitUserInput separates validated image attachments from the message text.
//
// A candidate is only an attachment when it names an existing regular file
// whose bytes sniff as an image. That single rule is what keeps prose intact: a
// sentence that merely mentions "logo.png", and any URL that happens to end in
// an image suffix, stay in the message instead of being stripped out and then
// silently dropped because the file does not exist (the pre-fix behaviour).
//
// Explicit paths (including @-prefixed paths) may contain whitespace. Their
// candidate span ends at the image suffix, while ordinary prose is still read
// one field at a time. Candidates that look like an image but cannot be read are
// returned in unreadable and kept in the text, so the user is told about it
// rather than losing both the words and the image.
func splitUserInput(text string) (messageText string, images []string, unreadable []string) {
	seen := make(map[string]bool)
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		fields := inputFieldSpans(line)
		kept := make([]string, 0, len(fields))
		for field := 0; field < len(fields); {
			raw, path, next, ok := imageCandidateAt(line, fields, field)
			if !ok {
				kept = append(kept, line[fields[field].start:fields[field].end])
				field++
				continue
			}
			resolvedPath, isImage := existingImagePath(path)
			if isImage {
				if !seen[resolvedPath] {
					seen[resolvedPath] = true
					images = append(images, resolvedPath)
				}
			} else {
				unreadable = append(unreadable, path)
				kept = append(kept, strings.Fields(raw)...)
			}
			field = next
		}
		lines[i] = strings.Join(kept, " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n")), images, unreadable
}

type inputFieldSpan struct {
	start int
	end   int
}

// inputFieldSpans is strings.Fields with source offsets, allowing a multi-field
// path to retain the exact whitespace present in its on-disk name.
func inputFieldSpans(line string) []inputFieldSpan {
	fields := strings.Fields(line)
	spans := make([]inputFieldSpan, 0, len(fields))
	searchFrom := 0
	for _, field := range fields {
		start := searchFrom + strings.Index(line[searchFrom:], field)
		spans = append(spans, inputFieldSpan{start: start, end: start + len(field)})
		searchFrom = start + len(field)
	}
	return spans
}

// imageCandidateAt returns the image candidate beginning at field and the next
// unconsumed field. Only explicit paths can span fields; this prevents ordinary
// prose before a bare image filename from becoming part of that filename.
func imageCandidateAt(line string, fields []inputFieldSpan, start int) (raw, path string, next int, ok bool) {
	first := line[fields[start].start:fields[start].end]
	if !canStartImagePath(first) && !strings.Contains(first, `\`) {
		if looksLikeImageName(first) {
			return first, first, start + 1, true
		}
		return "", "", start + 1, false
	}

	for end := start; end < len(fields); end++ {
		if end > start && canStartImagePath(line[fields[end].start:fields[end].end]) {
			break
		}
		raw = line[fields[start].start:fields[end].end]
		if looksLikeImageName(raw) {
			return raw, strings.TrimPrefix(raw, "@"), end + 1, true
		}
	}
	return "", "", start + 1, false
}

// existingImagePath validates the literal path first, then its shell-unescaped
// form. Trying the literal bytes first preserves valid Unix filenames containing
// backslashes; the fallback supports paths pasted from a shell prompt (\ , \\,
// and the other ordinary backslash escapes) without trusting the extension.
func existingImagePath(path string) (string, bool) {
	if internal.IsImageFile(path) {
		return path, true
	}
	unescaped := unescapeShellPath(path)
	if unescaped != path && internal.IsImageFile(unescaped) {
		return unescaped, true
	}
	return path, false
}

// unescapeShellPath removes ordinary shell backslash quoting from one path.
// A trailing backslash is preserved: it is not escaping a following byte.
func unescapeShellPath(path string) string {
	if !strings.Contains(path, `\`) {
		return path
	}
	var out strings.Builder
	out.Grow(len(path))
	for i := 0; i < len(path); i++ {
		if path[i] == '\\' && i+1 < len(path) {
			i++
		}
		out.WriteByte(path[i])
	}
	return out.String()
}

// hasLeadingImagePath distinguishes an absolute image path from a slash
// command. Commands remain commands even when one of their arguments is an
// image; only a valid image reference at byte zero takes the attachment route.
func hasLeadingImagePath(text string) bool {
	line, _, _ := strings.Cut(text, "\n")
	fields := inputFieldSpans(line)
	if len(fields) == 0 || fields[0].start != 0 {
		return false
	}
	_, path, _, ok := imageCandidateAt(line, fields, 0)
	if !ok {
		return false
	}
	_, valid := existingImagePath(path)
	return valid
}

func canStartImagePath(field string) bool {
	return strings.HasPrefix(field, "@") || strings.HasPrefix(field, "/") ||
		strings.HasPrefix(field, "./") || strings.HasPrefix(field, "../") ||
		strings.HasPrefix(field, "~/")
}

// looksLikeImageName is the cheap pre-filter for an attachment candidate: an
// image suffix, and nothing that identifies a URL. It is deliberately only a
// pre-filter — the decision is made by actually reading the file.
func looksLikeImageName(field string) bool {
	lower := strings.ToLower(field)
	if strings.Contains(lower, "://") || strings.ContainsAny(field, "?&=") {
		return false
	}
	switch {
	case strings.HasSuffix(lower, ".png"), strings.HasSuffix(lower, ".jpg"),
		strings.HasSuffix(lower, ".jpeg"), strings.HasSuffix(lower, ".webp"),
		strings.HasSuffix(lower, ".gif"):
		return true
	}
	return false
}

func (a *App) displayUserMessage(chat *tui.ChatViewport, text string, images []string) {
	if text != "" {
		chat.AddUserMessage(text)
	}
	for _, img := range images {
		chat.AddSystemMessage(fmt.Sprintf("[attached image: %s]", img))
	}
}

// displayUnattachedImages reports attachment candidates that could not be read.
// They stay in the message text, so the user can fix the path and resend
// instead of silently losing the image from the turn.
func (a *App) displayUnattachedImages(chat *tui.ChatViewport, unreadable []string) {
	for _, path := range unreadable {
		chat.AddSystemMessage(fmt.Sprintf("[image not attached — could not read: %s]", path))
	}
}

// maybeSteerOrchestrator routes non-slash input to a live orchestration run via
// the typed commands.SteerRuntime API (never re-parsing commas or key=value
// segments inside user text). Steering is gated on a genuinely running runtime
// (orchActive.Get() with open Done()) and an attached, unfinished agent view;
// once a run finishes (or its runtime is gone) it returns false and resets the
// input prompt so normal user prompts flow to the main agent unswallowed.
func (a *App) maybeSteerOrchestrator(engine *tui.TUI, chat *tui.ChatViewport, text string) bool {
	subs := a.subs
	if subs == nil {
		return false
	}
	rt := liveOrchRuntime(subs)
	agentView := subs.agentView
	if !orchRuntimeRunning(rt) || agentView == nil || !agentView.Active() || agentView.Finished() {
		a.updateOrchInputPrompt()
		requestSteerRender(engine, subs)
		return false
	}
	target := "all"
	if id := agentView.ActiveAgentID(); id != "" {
		target = id
	}
	// Trim outer whitespace so the queued message and chrome bubble match the
	// trimmed text drainSteeringIntoHistory appends on mid-turn consumption;
	// interior commas, spaces, '=' and 'message='/'id=' tokens stay byte-exact.
	msg := strings.TrimSpace(text)
	if _, err := commands.SteerRuntime(rt, commands.OrchestrateInput{ID: target, Message: msg}); err != nil {
		a.restoreFailedOrchSteer(engine, chat, text, err)
		return true
	}
	if subs.steeringChrome != nil {
		subs.steeringChrome.Add(msg)
	}
	requestSteerRender(engine, subs)
	return true
}

// restoreFailedOrchSteer puts rejected steering text back into the input editor
// and surfaces the honest error flash without showing a pending bubble.
func (a *App) restoreFailedOrchSteer(engine *tui.TUI, chat *tui.ChatViewport, text string, err error) {
	subs := a.subs
	if inp := subs.getInput(); inp != nil {
		inp.SetText(text)
		if engine != nil {
			engine.SetFocus(inp)
		} else if subs.tuiEngine != nil {
			subs.tuiEngine.SetFocus(inp)
		}
	}
	flashTarget := chat
	if flashTarget == nil {
		flashTarget = subs.chat
	}
	if flashTarget != nil {
		flashTarget.AddFlashMessage("⚡ " + err.Error())
	}
	requestSteerRender(engine, subs)
}

func requestSteerRender(engine *tui.TUI, subs *subsystems) {
	if engine != nil {
		engine.RequestRender()
		return
	}
	if subs != nil && subs.tuiEngine != nil {
		subs.tuiEngine.RequestRender()
	}
}

// maybeSteerAgent buffers user input as steering while the main agent is
// busy — a manager-owned user turn OR an externally driven turn such as a
// goal continuation (the goal driver runs agent.Run directly, so IsRunning
// alone misses it and the text would bypass the steering queue: no bubble, no
// mid-turn weaving, and possible loss if the in-flight turn errored). The
// queued input is woven into the current turn by the agent's between-round
// drain, or dispatched as a follow-up user message when the turn completes.
// Returns true if the input was consumed as steering.
func (a *App) maybeSteerAgent(engine *tui.TUI, chat *tui.ChatViewport, text string) bool {
	subs := a.subs
	if subs.agentMgr == nil || !subs.agentMgr.IsBusy() {
		return false
	}
	if sq := subs.agentMgr.SteeringQueue(); sq != nil {
		sq.Append(text)
	}
	if subs.steeringChrome != nil {
		subs.steeringChrome.Add(text)
	}
	engine.RequestRender()
	return true
}

// restoreSteeringToInput restores pending steering text into the input editor
// (never auto-sent) and ALWAYS clears steeringChrome, even when the main
// steering queue is empty. Final implementation — later waves must not rewrite it.
//
// Two explicit contracts share the unconditional chrome clear:
//   - altE == true (Alt+E "edit steering", handleEditSteering): moves ALL pending
//     steering texts (main steering queue + orchestrator bubble texts from
//     steeringChrome.Messages() not already in the main queue, deduplicated in
//     order) into the editor for editing.
//   - altE == false (Esc "hard stop", handleEscape): restores main-agent queued
//     steering into the editor (user does not lose typed main text) and discards
//     orchestrator-only bubbles (orchestrator is stopped and rt.ClearSteering()
//     drops its runtime queues).
//
// Restored texts are appended to a non-empty editor draft (newline-separated,
// matching existing "\n\n" restore formatting); an empty restore never touches
// an existing draft.
func (a *App) restoreSteeringToInput(chat *tui.ChatViewport, altE bool) {
	subs := a.subs
	if subs == nil {
		return
	}
	defer func() {
		if subs.steeringChrome != nil {
			subs.steeringChrome.Clear()
		}
	}()

	var mainTexts []string
	if subs.agentMgr != nil {
		if sq := subs.agentMgr.SteeringQueue(); sq != nil {
			mainTexts = sq.Flush()
		}
	}
	texts := mainTexts
	if altE && subs.steeringChrome != nil {
		texts = mergeSteeringTexts(mainTexts, subs.steeringChrome.Messages())
	}
	if len(texts) == 0 {
		return
	}
	if inp := subs.getInput(); inp != nil {
		joined := strings.Join(texts, "\n\n")
		if cur := inp.Text(); strings.TrimSpace(cur) != "" {
			joined = cur + "\n\n" + joined
		}
		inp.SetText(joined)
	}
}

// mergeSteeringTexts combines flushed main-queue texts with chrome bubble texts
// without duplicating messages that appear in both (main queue items are also
// mirrored into SteeringChrome by maybeSteerAgent). Order is preserved: main
// queue order first, then chrome-only messages in FIFO order.
func mergeSteeringTexts(main, chrome []string) []string {
	out := make([]string, 0, len(main)+len(chrome))
	out = append(out, main...)
	counts := make(map[string]int, len(main))
	for _, m := range main {
		counts[m]++
	}
	for _, c := range chrome {
		if counts[c] > 0 {
			counts[c]--
			continue
		}
		out = append(out, c)
	}
	return out
}

// handleEditSteering moves pending steering text back into the input line
// for editing (Alt+E). The steering queue is emptied until the user
// resubmits; the pending bubble and footer indicator are cleared.
func (a *App) handleEditSteering(engine *tui.TUI, chat *tui.ChatViewport) {
	a.restoreSteeringToInput(chat, true)
	engine.RequestRender()
}

func (a *App) maybeSteerWorkflow(engine *tui.TUI, chat *tui.ChatViewport, text string) bool {
	subs := a.subs
	if subs.foregroundOrch == nil {
		return false
	}
	progress := subs.foregroundOrch.Progress()
	if progress.Status != "running" && progress.Status != "gate" {
		return false
	}
	if subs.steeringChrome != nil {
		subs.steeringChrome.Add(text)
	}
	subs.foregroundOrch.InjectSteering(text)
	engine.RequestRender()
	return true
}

func (a *App) handlePastedImage(engine *tui.TUI, chat *tui.ChatViewport, path string) {
	subs := a.subs
	if inp := subs.getInput(); inp != nil {
		inp.InsertTextAtCursor(" " + path)
		engine.RequestRender()
	}
}

func (a *App) handleBangCommand(engine *tui.TUI, chat *tui.ChatViewport, text string) {
	subs := a.subs
	isNote := strings.HasPrefix(text, "!!")
	cmdStr := strings.TrimSpace(text[1:])
	if strings.HasPrefix(cmdStr, "!") {
		cmdStr = strings.TrimSpace(cmdStr[1:])
	}
	if cmdStr == "" {
		return
	}
	chat.AddSystemMessage("$ " + cmdStr)
	engine.RequestRender()
	go func() {
		cmd := exec.Command("bash", "-c", cmdStr)
		output, err := cmd.Output()
		outStr := strings.TrimSpace(string(output))
		if err != nil {
			outStr = fmt.Sprintf("Error: %v\n%s", err, outStr)
		}
		// The shell runs off the commandLoop, so every UI mutation it causes
		// goes back through engine.Apply: the loop stays the sole owner of
		// component state (SetFocus and the focus flag on the editor are
		// deliberately lock-free, exactly like every other Editor field).
		engine.Apply(func() {
			if isNote {
				chat.AddSystemMessage("```\n" + outStr + "\n```")
			} else if inp := subs.getInput(); inp != nil {
				inp.SetText("```\n" + outStr + "\n```")
				engine.SetFocus(inp)
			}
			engine.RequestRender()
		})
	}()
}

func (a *App) sendToAgent(input string) {
	a.sendToAgentWithImages(input, nil)
}

func (a *App) sendToAgentWithImages(input string, images []string) {
	subs := a.subs
	if subs.agentMgr == nil {
		return
	}
	a.markSessionActive()

	if len(images) > 0 {
		a.warnIfImagesUnsupported(images)
	}

	input = a.expandSkillInput(input)
	// Expand @file references to absolute paths so the model can read them.
	input = a.expandAtRefs(input)
	// Expand @[label](goa-session:<id>) cross-session references (P24 / CX7)
	// into a bounded, read-only, untrusted snapshot prepended to the model
	// message. Invalid references reject the send (dsh: any invalid
	// reference, failed read, or budget failure rejects before the host
	// calls followup).
	var err error
	input, err = expandSessionReferences(subs, input)
	if err != nil {
		a.handleSendError(err)
		return
	}

	if err := subs.agentMgr.SendUserInputWithImages(input, images); err != nil {
		a.handleSendError(err)
	}
}

// warnIfImagesUnsupported tells the user when the active model cannot see the
// attached images. Without it the attachments are silently replaced by a
// placeholder at request time (provider.Transform's non-vision downgrade) while
// the chat still shows "attached image", so the user believes the model saw
// the picture and reads the answer as a vision answer.
func (a *App) warnIfImagesUnsupported(images []string) {
	subs := a.subs
	if subs.providerMgr == nil || subs.chat == nil {
		return
	}
	mdl, err := subs.providerMgr.ResolveActiveModel()
	if err != nil {
		return
	}
	if provider.IsVisionModel(mdl) {
		return
	}
	subs.chat.AddSystemMessage(fmt.Sprintf(
		"[warning: model %q does not support images — %d attachment(s) will be omitted; switch to a vision model]",
		mdl.ID, len(images)))
}

// expandSessionReferences parses @[label](goa-session:<id>) mentions in the
// input, resolves each referenced session to a bounded read-only snapshot,
// and prepends the untrusted <referenced-sessions> warning frame to the
// model-facing message. The TUI bubble keeps showing the raw user text; the
// snapshot is model-facing only (dsh model-hidden display content). Returns
// the input unchanged when the session store is unavailable or no references
// are present.
func expandSessionReferences(subs *subsystems, input string) (string, error) {
	currentSessionID := ""
	if subs != nil && subs.agentMgr != nil {
		currentSessionID = subs.agentMgr.SessionID()
	}
	if subs == nil {
		return input, nil
	}
	return expandSessionReferencesWithStore(subs.sessionStore, currentSessionID, input)
}

func expandSessionReferencesWithStore(store *core.SessionStore, currentSessionID, input string) (string, error) {
	if store == nil {
		return input, nil
	}
	rewritten, frame, err := store.ResolveSessionReferenceMentions(input, currentSessionID)
	if err != nil {
		return "", err
	}
	if frame == "" {
		return rewritten, nil
	}
	return frame + "\n\n" + rewritten, nil
}

// recordInputHistory records a user input in the current session's input
// history file, enabling cross-session history reconstruction.
func (a *App) recordInputHistory(text string) {
	subs := a.subs
	if subs.agentMgr == nil || subs.sessionStore == nil {
		return
	}
	sessionID := subs.agentMgr.SessionID()
	if sessionID == "" {
		return
	}
	if err := subs.sessionStore.RecordInput(sessionID, text); err != nil && subs.logger != nil {
		subs.logger.Log(agentic.Error, "failed to record input history: %v", err)
	}
}

// expandAtRefs replaces @-prefixed file references with the full absolute path
// so the model can read the file content. The @<path> pattern is resolved
// relative to the current working directory.
func (a *App) expandAtRefs(input string) string {
	if a.subs == nil || a.subs.projectDir == "" {
		return input
	}
	expanded := expandFileRefs(input, a.subs.projectDir)
	return expanded
}

// isWordChar reports whether a byte is a word character (letter, digit, or underscore).
func isWordChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') || b == '_'
}

// isWhitespace reports whether a byte is a space, tab, newline, or carriage return.
func isWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// extractAtPath extracts the path after an @ character. Returns the path and
// the end index in the input string.
func extractAtPath(input string, startIdx int) (path string, endIdx int) {
	pathEnd := startIdx
	for pathEnd < len(input) && !isWhitespace(input[pathEnd]) {
		pathEnd++
	}
	return input[startIdx:pathEnd], pathEnd
}

// resolveAtPath resolves a path from @<path> notation. If the path exists on
// disk, returns the absolute path; otherwise returns "" to signal no expansion.
func resolveAtPath(path, workdir string) string {
	resolved := path
	if !filepath.IsAbs(path) {
		resolved = filepath.Join(workdir, path)
	}
	if _, err := os.Stat(resolved); err == nil {
		return resolved
	}
	return ""
}

// expandFileRefs replaces @-prefixed file references in a string with the
// absolute path of the file. It only replaces references that look like
// @<path> where <path> is a valid filesystem path.
func expandFileRefs(input, workdir string) string {
	var result strings.Builder
	result.Grow(len(input))
	i := 0
	for i < len(input) {
		atIdx := strings.Index(input[i:], "@")
		if atIdx < 0 {
			result.WriteString(input[i:])
			break
		}
		absIdx := i + atIdx
		result.WriteString(input[i : i+atIdx])

		// Keep @ as-is when it's mid-word
		if absIdx > 0 && isWordChar(input[absIdx-1]) {
			result.WriteByte('@')
			i = absIdx + 1
			continue
		}

		if strings.HasPrefix(input[absIdx:], "@\"") {
			repl, next := expandQuotedAtRef(input, absIdx, workdir)
			result.WriteString(repl)
			i = next
			continue
		}

		path, pathEnd := extractAtPath(input, absIdx+1)
		if path == "" {
			result.WriteByte('@')
			i = absIdx + 1
			continue
		}

		if resolved := resolveAtPath(path, workdir); resolved != "" {
			result.WriteString(resolved)
		} else {
			result.WriteByte('@')
			result.WriteString(path)
		}
		i = pathEnd
	}
	return result.String()
}

// expandQuotedAtRef expands a quoted file-ref token starting at input[absIdx]
// (`@"...`), returning the replacement text and next scan offset. Unresolvable
// or unterminated tokens fall back to their exact original slice.
func quotedAtRefSpan(input string, absIdx int) (inner string, tokenEnd int) {
	rest := input[absIdx+2:]
	nlIdx := strings.IndexByte(rest, '\n')
	qIdx := strings.IndexByte(rest, '"')
	switch {
	case qIdx >= 0 && (nlIdx < 0 || qIdx < nlIdx):
		return rest[:qIdx], absIdx + 2 + qIdx + 1
	case nlIdx >= 0:
		lineEnd := absIdx + 2 + nlIdx
		return input[absIdx+2 : lineEnd], lineEnd
	default:
		return rest, len(input)
	}
}

func expandQuotedAtRef(input string, absIdx int, workdir string) (string, int) {
	inner, tokenEnd := quotedAtRefSpan(input, absIdx)
	if inner != "" {
		if resolved := resolveAtPath(inner, workdir); resolved != "" {
			return resolved, tokenEnd
		}
	}
	return input[absIdx:tokenEnd], tokenEnd
}

func (a *App) markSessionActive() {
	a.statsMu.Lock()
	defer a.statsMu.Unlock()
	a.sessionActive = true
}

func (a *App) expandSkillInput(input string) string {
	subs := a.subs
	if !strings.HasPrefix(input, "/skill:") || subs.skillRegistry == nil {
		return input
	}
	name, _, _ := skills.ParseSkillCommand(input)
	if name != "" {
		if _, ok := subs.skillRegistry.Get(name); ok {
			subs.chat.AddSystemMessage(fmt.Sprintf("Loading [Skill: %s]", name))
		}
	}
	expanded := skills.ExpandSkillCommand(subs.promptReg, subs.skillRegistry, input)
	if expanded != input {
		return expanded
	}
	return input
}

func (a *App) handleSendError(err error) {
	subs := a.subs
	errMsg := fmt.Sprintf("send error: %v", err)
	subs.chat.AddSystemMessage(errMsg)
	a.flashError(errMsg)
	subs.statusMsg.Show(subs.cfg.ActiveModel + " | idle")
	subs.footer.SetData(tui.FooterData{
		Workdir:                subs.projectDir,
		Model:                  activeModelDisplay(subs),
		Profile:                string(subs.effectiveModeState().Major),
		Mode:                   string(subs.effectiveModeState().Autonomy),
		CompanionModel:         companionModelDisplay(subs),
		Provider:               sessionProviderID(subs),
		ThinkingLevel:          mainThinkingLevel(subs),
		CompanionThinkingLevel: companionThinkingLevel(subs),
	})
	subs.footer.SetModelBusy(false)
	subs.tuiEngine.RequestRender()
}
