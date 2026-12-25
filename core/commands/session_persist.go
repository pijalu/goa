// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands/help"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tui"
)

// SessionCommand manages saved sessions and session lifecycle.
// Subcommands: list, save, restore, delete, new, import.
// Consolidates the former /save, /restore, /sessions, and /new commands into a
// single resource-oriented command with subcommands, reducing the number of
// top-level completions.
type SessionCommand struct{}

func (c *SessionCommand) Name() string      { return "session" }
func (c *SessionCommand) Aliases() []string { return []string{} }
func (c *SessionCommand) ShortHelp() string {
	return "List, save, restore, delete, import sessions, or start a new session"
}
func (c *SessionCommand) LongHelp() string {
	return help.LongHelp(c.Name())
}

func (c *SessionCommand) CompleteArgs(_ core.Context, prefix string) []core.ArgCompletion {
	subs := []struct{ val, desc string }{
		{"list", "list all saved sessions"},
		{"save", "save the current session"},
		{"restore", "restore a saved session"},
		{"delete", "delete a saved session"},
		{"new", "start a fresh session"},
		{"import", "import a session from an export ZIP"},
	}
	var comps []core.ArgCompletion
	for _, s := range subs {
		if prefix == "" || strings.HasPrefix(s.val, prefix) {
			comps = append(comps, core.ArgCompletion{Value: s.val, Description: s.desc})
		}
	}
	return comps
}

func (c *SessionCommand) Run(ctx core.Context, args []string) error {
	sub := "restore"
	if len(args) > 0 {
		sub = args[0]
	}

	// Determine history limit from config
	maxHistory := 0
	if ctx.Config != nil && ctx.Config.TUI.History.MaxLoaded != nil {
		maxHistory = *ctx.Config.TUI.History.MaxLoaded
	}

	switch sub {
	case "list":
		return listSessions(ctx, ctx.SessionStore)
	case "save":
		return saveCurrentSession(ctx, ctx.SessionStore, restArgs(args))
	case "new":
		return runNew(ctx)
	case "restore":
		if name, ok := namedArg(args); ok {
			return restoreSession(ctx, ctx, ctx.SessionStore, ctx.AgentManager, name, maxHistory)
		}
		return showSessionPicker(ctx, ctx, ctx, ctx.SessionStore, ctx.AgentManager, false, maxHistory)
	case "delete":
		if name, ok := namedArg(args); ok {
			return deleteSessionByName(ctx, ctx.SessionStore, name)
		}
		return showSessionPicker(ctx, ctx, ctx, ctx.SessionStore, ctx.AgentManager, true, 0)
	case "import":
		return importSessionFromZip(ctx, ctx, ctx.SessionStore, restArgs(args))
	default:
		return fmt.Errorf("unknown session subcommand: %s (use 'list', 'save', 'restore', 'delete', 'new', or 'import')", sub)
	}
}

// restArgs returns args[1:], or nil when there are no further args.
func restArgs(args []string) []string {
	if len(args) > 1 {
		return args[1:]
	}
	return nil
}

// namedArg returns the first operand after a subcommand and whether it exists.
func namedArg(args []string) (string, bool) {
	if len(args) > 1 && args[1] != "" {
		return args[1], true
	}
	return "", false
}

// AsyncHint marks only named restores as async so LoadSession, EventsToHistory,
// and input-history rebuild run off commandLoop. Bare picker restore and all
// other subcommands stay synchronous.
func (c *SessionCommand) AsyncHint(args []string) string {
	if !namedRestoreRequested(args) {
		return ""
	}
	return "Restoring session..."
}

func namedRestoreRequested(args []string) bool {
	if len(args) == 0 || args[0] != "restore" {
		return false
	}
	_, ok := namedArg(args)
	return ok
}

// saveCurrentSession saves the current session under the given (or timestamp)
// name. Depends on OutputWriter + SessionStoreAPI.
func saveCurrentSession(w core.OutputWriter, store core.SessionStoreAPI, args []string) error {
	name := fmt.Sprintf("session_%s", time.Now().Format("20060102_150405"))
	if len(args) > 0 {
		name = args[0]
	}
	if store == nil {
		writeFmt(w, "Session '%s' saved (auto-save active)\n", name)
		return nil
	}
	if err := store.SaveCurrent(name); err != nil {
		if errors.Is(err, core.ErrEmptySession) {
			writeFmt(w, "Session '%s' is empty — not saved.\n", name)
			return nil
		}
		writeFmt(w, "Error saving session: %v\n", err)
		return nil
	}
	writeFmt(w, "Session saved: %s.jsonl\n", name)
	return nil
}

// deleteSessionByName deletes a saved session by name.
// Depends on OutputWriter + SessionStoreAPI.
func deleteSessionByName(w core.OutputWriter, store core.SessionStoreAPI, name string) error {
	if store == nil {
		writeStr(w, "Session store not available.\n")
		return nil
	}
	if err := store.DeleteSession(name); err != nil {
		writeFmt(w, "Error deleting session: %v\n", err)
		return nil
	}
	writeFmt(w, "Deleted session: %s\n", name)
	return nil
}

// restoreSession loads events from a saved session, restores the session ID,
// rebuilds the agent's conversation history from the saved events, clears the
// chat viewport, and replays events for visual display.
//
// After restore the agent operates with the restored conversation context and
// the original session ID, so subsequent user input continues the conversation
// and prompt cache keys remain stable.
func restoreSession(
	w core.OutputWriter,
	es core.EventSink,
	store core.SessionStoreAPI,
	agentMgr *core.AgentManager,
	name string,
	maxHistory int,
) error {
	if store == nil {
		writeStr(w, "Session store not available.\n")
		return nil
	}
	events, err := store.LoadSession(name)
	if err != nil {
		writeFmt(w, "Error loading session: %v\n", err)
		return nil
	}
	writeFmt(w, "Restored session '%s' — %d events\n", name, len(events))

	if !supportsTranscriptReplay(es) {
		// Environments without replay support (tests, headless) fall back to
		// a summary flash for each event.
		for _, ev := range events {
			es.Flash(fmt.Sprintf("%s event", ev.Type))
		}
		return nil
	}

	// Heavy reconstruction runs off commandLoop (caller is typically a
	// background async-command goroutine); the state mutations themselves run
	// atomically on commandLoop via runOnCommandLoopIfAvailable.
	history := restoreAgentHistory(events, agentMgr)
	combined := restoreCombinedHistory(store, name, maxHistory)
	var adoptedModel string
	runOnCommandLoopIfAvailable(es, func() {
		resetSessionTodosForReplay(es)
		applyRestoredAgentState(store, agentMgr, history, combined, name)
		adoptedModel = adoptRestoredSessionModel(es, events)
	})

	restoredMsg := fmt.Sprintf("Restored session '%s' — %d events", name, len(events))
	if adoptedModel != "" {
		restoredMsg += " · model " + adoptedModel
	}
	replayTranscriptToSink(es, events, restoredMsg, fmt.Sprintf("Loaded session: %s (%d events)", name, len(events)))
	return nil
}

// supportsTranscriptReplay reports whether es can replay events either as one
// coalesced transcript batch or as individual replayed agent events.
func supportsTranscriptReplay(es core.EventSink) bool {
	if _, ok := es.(core.SessionTranscriptReplayer); ok {
		return true
	}
	_, ok := es.(core.AgentEventReplayer)
	return ok
}

// replayTranscriptToSink applies a restored transcript via the host's atomic
// batch replayer when accepted, falling back to legacy ClearChat + per-event
// ReplayAgentEvent delivery (off the command goroutine) otherwise. doneMsg is
// flashed strictly after the transcript has been applied in both paths.
func replayTranscriptToSink(es core.EventSink, events []agentic.OutputEvent, beforeMsg, doneMsg string) {
	if batchReplayAccepted(es, events, doneMsg) {
		return
	}
	es.ClearChat()
	if beforeMsg != "" {
		es.Flash(beforeMsg)
	}
	replayer, ok := es.(core.AgentEventReplayer)
	if !ok {
		return
	}
	go func() {
		for _, ev := range events {
			replayer.ReplayAgentEvent(ev)
		}
		es.Flash(doneMsg)
	}()
}

func batchReplayAccepted(es core.EventSink, events []agentic.OutputEvent, doneMsg string) bool {
	br, ok := es.(core.SessionTranscriptReplayer)
	if !ok {
		return false
	}
	return br.ReplaySessionTranscript(events, func() { es.Flash(doneMsg) })
}

func runOnCommandLoopIfAvailable(es core.EventSink, fn func()) {
	runner, ok := es.(interface{ RunOnCommandLoop(func() error) error })
	if !ok {
		fn()
		return
	}
	_ = runner.RunOnCommandLoop(func() error {
		fn()
		return nil
	})
}

func restoreAgentHistory(events []agentic.OutputEvent, agentMgr *core.AgentManager) []agentic.Message {
	if agentMgr == nil || agentMgr.CurrentAgent() == nil {
		return nil
	}
	return agentic.EventsToHistory(events)
}

func restoreCombinedHistory(store core.SessionStoreAPI, name string, maxHistory int) []string {
	ss, ok := store.(*core.SessionStore)
	if !ok || maxHistory <= 0 {
		return nil
	}
	return buildCombinedInputHistory(ss, name, maxHistory)
}

func applyRestoredAgentState(store core.SessionStoreAPI, agentMgr *core.AgentManager, history []agentic.Message, combined []string, sessionID string) {
	if agentMgr == nil {
		return
	}
	if agent := agentMgr.CurrentAgent(); agent != nil {
		if history != nil {
			agent.SetHistory(history)
		}
		opts := agent.StreamOptions()
		opts.SessionID = sessionID
		agent.SetStreamOptions(opts)
		store.StartSessionWithID(sessionID)
	}
	if combined != nil {
		agentMgr.SetPendingInputHistory(combined)
	}
}

// resetSessionTodosForReplay uses the optional host lifecycle hook without
// requiring headless command environments to provide one.
func resetSessionTodosForReplay(es core.EventSink) {
	if resetter, ok := es.(interface{ ResetSessionTodos() }); ok {
		resetter.ResetSessionTodos()
	}
}

// adoptRestoredSessionModel re-binds the restored session's recorded
// provider/model onto every live surface (provider-manager session selection,
// in-memory config, agent + stream options + thinking level, footer/status
// bar). The shared config cascade is NOT persisted to: browsing an old
// session must never rewrite the user's ~/.goa default (bugs.md 2026-08-26).
// Returns the adopted "model @ provider" display string, or "" when nothing
// was adopted — legacy sessions without markers keep today's behavior.
func adoptRestoredSessionModel(es core.EventSink, events []agentic.OutputEvent) string {
	providerID, modelID, found := core.SessionModelFromEvents(events)
	if !found {
		return ""
	}
	ctx, ok := es.(core.Context)
	if !ok || ctx.Config == nil || ctx.ProviderManager == nil || ctx.AgentManager == nil {
		return ""
	}
	cfg := restoreSwitchConfig(ctx)
	// persist=false: switch PM selection + live config copy + agent + footer
	// as ONE unit, skipping the home/project config write (RC-5 machinery).
	// saver nil is safe because persist=false never touches it.
	if err := applyCoupledSwitchPersisting(ctx, cfg, nil, providerID, modelID, false); err != nil {
		ctx.Flash(fmt.Sprintf("Recorded model %q (%s) could not be restored: %v — keeping the current selection", modelID, providerID, err))
		return ""
	}
	if providerID == "" {
		providerID = cfg.ActiveProvider
	}
	return fmt.Sprintf("%s @ %s", modelID, providerID)
}

// restoreSwitchConfig returns a mutable config copy for the session switch so
// an immutable published cfgStore snapshot is never mutated in place.
func restoreSwitchConfig(ctx core.Context) *config.Config {
	if ctx.LiveConfigSnapshotFunc != nil {
		if snap := ctx.LiveConfigSnapshotFunc(); snap != nil {
			return snap.DeepCopy()
		}
	}
	return ctx.Config
}

// buildCombinedInputHistory combines session-specific input history with
// global history: session entries appear as newest (last in array), and
// global entries fill remaining older slots, capped at max.
func buildCombinedInputHistory(ss *core.SessionStore, sessionName string, max int) []string {
	// Load this session's input history
	sessionEntries := ss.LoadSessionInputHistory(sessionName)

	// Convert session entries to strings in oldest-first order
	sessionTexts := make([]string, 0, len(sessionEntries))
	for _, e := range sessionEntries {
		if e.Text != "" {
			sessionTexts = append(sessionTexts, e.Text)
		}
	}

	// If session has more than max, just use its own most recent entries
	if len(sessionTexts) >= max {
		return sessionTexts[len(sessionTexts)-max:]
	}

	// Load global history (excluding this session) for remaining slots
	remaining := max - len(sessionTexts)
	globalHistory := ss.LoadAllInputHistory(remaining*2, sessionName) // load extra for dedup

	// globalHistory is oldest-first. We take the oldest 'remaining' entries
	// (they're at the start of oldest-first), and append session entries.
	if len(globalHistory) > remaining {
		globalHistory = globalHistory[len(globalHistory)-remaining:]
	}

	result := make([]string, 0, max)
	result = append(result, globalHistory...)
	result = append(result, sessionTexts...)
	return result
}

// showSessionPicker shows an interactive selector for sessions.
// Depends on OutputWriter + EventSink + Selector + SessionStoreAPI.
func showSessionPicker(
	w core.OutputWriter,
	es core.EventSink,
	sel core.Selector,
	store core.SessionStoreAPI,
	agentMgr *core.AgentManager,
	deleteMode bool,
	maxHistory int,
) error {
	if store == nil {
		writeStr(w, "Session store not available.\n")
		return nil
	}
	sessions, err := store.ListSessions()
	if err != nil {
		writeFmt(w, "Error listing sessions: %v\n", err)
		return nil
	}
	sessions = filterSessionsWithModelTurn(sessions)
	if len(sessions) == 0 {
		writeStr(w, "No saved sessions found.\n")
		return nil
	}

	items := buildSessionItems(sessions)
	sel.SelectOption("Select session:", items, "", func(selected string, ok bool) {
		if !ok || selected == "" {
			return
		}
		if deleteMode {
			if err := store.DeleteSession(selected); err != nil {
				es.Flash(fmt.Sprintf("Error deleting %q: %v", selected, err))
				return
			}
			es.Flash("Deleted session: " + selected)
			return
		}
		restoreSession(w, es, store, agentMgr, selected, maxHistory)
	})
	return nil
}

// filterSessionsWithModelTurn keeps only sessions holding an actual model
// turn ("Session command: must not list sessions without an actual
// model turn"). Command-only sessions (e.g. /orchestrate) still appear in
// /session:list and export; restoring one would show a one-sided transcript
// with no model work.
func filterSessionsWithModelTurn(sessions []core.SessionInfo) []core.SessionInfo {
	kept := sessions[:0]
	for _, s := range sessions {
		if s.HasModelTurn {
			kept = append(kept, s)
		}
	}
	return kept
}

// buildSessionItems converts session records into selector items.
// Pure data transformation — no Context dependency.
//
// The picker keeps the store's newest-first order (PreserveOrder) so the
// most recent session is on top and preselected (the selector defaults its
// cursor to item 0 when currentValue matches nothing). Each label is
// prefixed with a timestamp ("Session command: list ordering,
// filtering, timestamps"):
//   - today          → "15:04"      (time only)
//   - other days     → "2006-01-02" (date only)
//   - duplicate hh:mm within the list → "15:04:05" (seconds disambiguate)
func buildSessionItems(sessions []core.SessionInfo) []tui.SelectorItem {
	items := make([]tui.SelectorItem, 0, len(sessions))
	needSeconds := duplicateMinuteLabels(sessions)
	for _, s := range sessions {
		desc := fmt.Sprintf("%d events", s.EventCount)
		if s.TokenTotal > 0 {
			desc += fmt.Sprintf(", %d tokens", s.TokenTotal)
		}
		if s.FirstMessage != "" {
			msg := truncateFirstMessage(s.FirstMessage)
			if desc != "" {
				desc = msg + " — " + desc
			} else {
				desc = msg
			}
		}
		items = append(items, tui.SelectorItem{
			Value:         s.Name,
			Label:         sessionTimestampLabel(s.Date, needSeconds) + "  " + s.Name,
			Description:   desc,
			PreserveOrder: true,
		})
	}
	return items
}

// duplicateMinuteLabels reports whether any two sessions share the same
// hh:mm wall-clock minute, in which case labels need :ss to disambiguate.
func duplicateMinuteLabels(sessions []core.SessionInfo) bool {
	seen := make(map[string]struct{}, len(sessions))
	for _, s := range sessions {
		key := s.Date.Local().Format("2006-01-02 15:04")
		if _, dup := seen[key]; dup {
			return true
		}
		seen[key] = struct{}{}
	}
	return false
}

// sessionTimestampLabel formats a session date for the picker: time only for
// today's sessions, date only otherwise; seconds are appended when the list
// contains two sessions in the same minute.
func sessionTimestampLabel(d time.Time, needSeconds bool) string {
	local := d.Local()
	now := time.Now().Local()
	if local.Year() == now.Year() && local.YearDay() == now.YearDay() {
		if needSeconds {
			return local.Format("15:04:05")
		}
		return local.Format("15:04")
	}
	return local.Format("2006-01-02")
}

// truncateFirstMessage shortens a user message for display in the session picker.
func truncateFirstMessage(msg string) string {
	// Take the first line only.
	if idx := strings.IndexAny(msg, "\n\r"); idx >= 0 {
		msg = msg[:idx]
	}
	// Trim trailing whitespace/punctuation.
	msg = strings.TrimRight(msg, " \t\n\r.,;:!?")
	// Truncate if too long.
	runes := []rune(msg)
	if len(runes) > 60 {
		msg = string(runes[:57]) + "..."
	}
	return msg
}

// importSessionFromZip extracts session/events.jsonl from an export ZIP and
// imports it into the session store under the ZIP filename (without .zip).
func readEventsFromZip(zipPath string) ([]byte, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()

	for _, f := range zr.File {
		if f.Name != "session/events.jsonl" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(rc)
	}
	return nil, fmt.Errorf("no session/events.jsonl found in the ZIP")
}

// importSessionFromZip extracts session/events.jsonl from an export ZIP and
// imports it into the session store under the ZIP filename (without .zip).
func importSessionFromZip(
	w core.OutputWriter,
	es core.EventSink,
	store core.SessionStoreAPI,
	args []string,
) error {
	if store == nil {
		writeStr(w, "Session store not available.\n")
		return nil
	}
	if len(args) == 0 || args[0] == "" {
		writeStr(w, "Usage: /session:import:<path-to-zip>\n")
		return nil
	}

	eventsData, err := readEventsFromZip(args[0])
	if err != nil {
		writeFmt(w, "Error opening ZIP: %v\n", err)
		return nil
	}

	// Write to a temp file and import through the store.
	tmpFile, err := os.CreateTemp("", "goa-import-*.jsonl")
	if err != nil {
		writeFmt(w, "Error creating temp file: %v\n", err)
		return nil
	}
	tmpPath := tmpFile.Name()

	if _, err := tmpFile.Write(eventsData); err != nil {
		tmpFile.Close()
		os.Remove(tmpPath)
		writeFmt(w, "Error writing temp file: %v\n", err)
		return nil
	}
	tmpFile.Close()
	defer os.Remove(tmpPath)

	sessionName := strings.TrimSuffix(filepath.Base(args[0]), ".zip")
	if err := store.ImportSession(sessionName, tmpPath); err != nil {
		writeFmt(w, "Error importing session: %v\n", err)
		return nil
	}

	writeFmt(w, "Imported session '%s' from %s\n", sessionName, filepath.Base(args[0]))
	es.Flash(fmt.Sprintf("Imported session: %s", sessionName))
	return nil
}
func listSessions(w core.OutputWriter, store core.SessionStoreAPI) error {
	if store == nil {
		writeStr(w, "Session store not available.\n")
		return nil
	}
	sessions, err := store.ListSessions()
	if err != nil {
		writeFmt(w, "Error listing sessions: %v\n", err)
		return nil
	}
	if len(sessions) == 0 {
		writeStr(w, "No saved sessions found.\n")
		return nil
	}
	writeStr(w, "Available sessions:\n")
	for _, s := range sessions {
		dateStr := s.Date.Format("2006-01-02 15:04")
		if s.FirstMessage != "" {
			msg := truncateFirstMessage(s.FirstMessage)
			writeFmt(w, "  %s  %-30s  %s\n", dateStr, s.Name, msg)
		} else {
			writeFmt(w, "  %s  %-30s  (%d events, %d tokens)\n", dateStr, s.Name, s.EventCount, s.TokenTotal)
		}
	}
	return nil
}
