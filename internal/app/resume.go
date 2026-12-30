// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"errors"
	"fmt"
	"os"

	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/tui"
)

// resumeKeepModel reports whether an explicit model/provider selection was
// supplied on the command line or environment; those overrides outrank the
// resumed session's recorded provider/model markers.
func resumeKeepModel(cliFlags map[string]string) bool {
	return cliFlags["model"] != "" || cliFlags["provider"] != "" ||
		os.Getenv("GOA_MODEL") != "" || os.Getenv("GOA_PROVIDER") != ""
}

func resumeRestoreOptions(subs *subsystems, opts RuntimeOptions) commands.RestoreOptions {
	maxHistory := 100
	if subs != nil {
		if cfg := subs.liveConfig(); cfg != nil && cfg.TUI.History.MaxLoaded != nil {
			maxHistory = *cfg.TUI.History.MaxLoaded
		}
	}
	return commands.RestoreOptions{
		MaxInputHistory:  maxHistory,
		KeepCurrentModel: opts.ResumeKeepModel,
	}
}

// latestSessionName finds the newest non-empty session in this project's store.
func latestSessionName(subs *subsystems) (string, bool, error) {
	if subs == nil || subs.sessionStore == nil {
		return "", false, commands.ErrNoSessionStore
	}
	info, ok, err := subs.sessionStore.LatestSession()
	if err != nil || !ok {
		return "", false, err
	}
	return info.Name, true, nil
}

// resumeLastSessionInteractive restores the project's latest session into the
// live agent and replays its transcript into chatVP. Runs synchronously during
// startup (inside initSessionCommon, before webReady). When there is no prior
// session or loading fails, keeps the fresh session and posts a visible notice.
func (a *App) resumeLastSessionInteractive(chatVP *tui.ChatViewport) {
	subs := a.subs
	name, ok, err := latestSessionName(subs)
	if err != nil {
		addStartupInfo(chatVP, fmt.Sprintf("Could not list sessions to resume (%v) — started a new session", err))
		return
	}
	if !ok {
		addStartupInfo(chatVP, "No previous session found for this project — started a new session")
		return
	}

	res, err := commands.RestoreSession(
		coreContextForCommand(subs, a),
		subs.sessionStore,
		subs.agentMgr,
		name,
		resumeRestoreOptions(subs, subs.opts),
	)
	if err != nil {
		addStartupInfo(chatVP, fmt.Sprintf("Could not resume session %s (%v) — started a new session", name, err))
		return
	}
	addStartupInfo(chatVP, fmt.Sprintf("Resumed session %s (%d events)", res.Name, res.EventCount))
	a.applyRestoredEditorInputHistory()
	if subs.tuiEngine != nil {
		subs.tuiEngine.RequestRender()
	}
}

// applyRestoredEditorInputHistory installs the combined input history staged by
// RestoreSession into the editor, ordered after the background history scan so
// that scan can never overwrite the restored recall history.
func (a *App) applyRestoredEditorInputHistory() {
	subs := a.subs
	if subs == nil || subs.agentMgr == nil || subs.tuiEngine == nil {
		return
	}
	if a.historyLoadDone != nil {
		<-a.historyLoadDone
	}
	pending := subs.agentMgr.GetAndClearPendingInputHistory()
	if len(pending) == 0 {
		return
	}
	subs.tuiEngine.ApplySync(func() {
		if inp := subs.getInput(); inp != nil {
			inp.SetHistory(pending)
		}
	})
}

// resumeLastSessionHeadless restores session state (history, session ID, input
// history, model unless overridden) without replaying old events to stdout.
func (h *HeadlessApp) resumeLastSessionHeadless() error {
	subs := h.subs
	name, ok, err := latestSessionName(subs)
	if err != nil {
		return fmt.Errorf("--resume: %w", err)
	}
	if !ok {
		return errors.New("--resume: no previous session found for this project")
	}

	// Pass a core.Context (app nil: render-less host, ReplayTranscriptFunc unset)
	// so model adoption and RunOnCommandLoop behave identically to TUI restore.
	ctx := coreContextForCommand(subs, nil)
	res, err := commands.RestoreSessionState(
		ctx,
		subs.sessionStore,
		subs.agentMgr,
		name,
		resumeRestoreOptions(subs, h.opts),
	)
	if err != nil {
		return fmt.Errorf("--resume: %w", err)
	}

	w := h.noticeWriter
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprintf(w, "goa: resumed session %s (%d events)\n", res.Name, res.EventCount)
	return nil
}
