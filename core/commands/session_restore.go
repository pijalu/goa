// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"errors"
	"fmt"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
)

// ErrNoSessionStore is returned when a restore is requested without a session store.
var ErrNoSessionStore = errors.New("session store not available")

// RestoreOptions controls how a saved session is loaded back into the runtime.
type RestoreOptions struct {
	// MaxInputHistory caps the combined session + global input history installed
	// for editor recall (<= 0 skips input-history restoration).
	MaxInputHistory int
	// KeepCurrentModel keeps the live provider/model selection (and CLI/env model
	// overrides) instead of adopting the session's recorded model markers.
	KeepCurrentModel bool
}

// RestoreResult summarizes a completed session restore.
type RestoreResult struct {
	Name         string
	EventCount   int
	Events       []agentic.OutputEvent
	AdoptedModel string // "model @ provider" when a recorded model was adopted, else ""
}

// RestoreSessionState synchronously restores session `name` into the live agent
// and session store without replaying or clearing any UI transcript:
//   - loads all persisted events (honoring compaction replay payloads via EventsToHistory),
//   - replaces the agent's conversation history (which also rotates its cache key generation),
//   - points StreamOptions.SessionID and the store's append writer at the original
//     session ID so subsequent turns continue the same conversation and JSONL file,
//   - stages combined input history for editor recall,
//   - adopts the session's recorded provider/model unless opts.KeepCurrentModel.
//
// Safe on non-UI hosts (headless, CLI): pass a core.Context (even one with no
// ReplayTranscriptFunc) for model adoption to run as well; any other EventSink
// still gets full history and session-ID restoration. On load failure no live
// agent, history or session-store state is mutated.
func RestoreSessionState(
	es core.EventSink,
	store core.SessionStoreAPI,
	agentMgr *core.AgentManager,
	name string,
	opts RestoreOptions,
) (RestoreResult, error) {
	if store == nil {
		return RestoreResult{}, ErrNoSessionStore
	}
	events, err := store.LoadSession(name)
	if err != nil {
		return RestoreResult{}, fmt.Errorf("load session %q: %w", name, err)
	}

	// Rebuild heavy history off commandLoop; apply state atomically on commandLoop.
	history := restoreAgentHistory(events, agentMgr)
	combined := restoreCombinedHistory(store, name, opts.MaxInputHistory)
	var adoptedModel string
	runOnCommandLoopIfAvailable(es, func() {
		resetSessionTodosForReplay(es)
		applyRestoredAgentState(store, agentMgr, history, combined, name)
		if !opts.KeepCurrentModel {
			adoptedModel = adoptRestoredSessionModel(es, events)
		}
	})

	return RestoreResult{
		Name:         name,
		EventCount:   len(events),
		Events:       events,
		AdoptedModel: adoptedModel,
	}, nil
}

// RestoreSession restores session `name` state via RestoreSessionState and then
// renders the saved transcript into es (coalesced batch replay when the host
// supports it, otherwise ClearChat + ReplayAgentEvent; non-replay sinks receive
// summary flashes). Unlike the legacy slash-command wrapper it returns real load
// errors to the caller.
func RestoreSession(
	es core.EventSink,
	store core.SessionStoreAPI,
	agentMgr *core.AgentManager,
	name string,
	opts RestoreOptions,
) (RestoreResult, error) {
	res, err := RestoreSessionState(es, store, agentMgr, name, opts)
	if err != nil {
		return RestoreResult{}, err
	}
	if es == nil {
		return res, nil
	}
	if !supportsTranscriptReplay(es) {
		for _, ev := range res.Events {
			es.Flash(fmt.Sprintf("%s event", ev.Type))
		}
		return res, nil
	}

	restoredMsg := fmt.Sprintf("Restored session '%s' — %d events", name, res.EventCount)
	if res.AdoptedModel != "" {
		restoredMsg += " · model " + res.AdoptedModel
	}
	doneMsg := fmt.Sprintf("Loaded session: %s (%d events)", name, res.EventCount)
	replayTranscriptToSink(es, res.Events, restoredMsg, doneMsg)
	return res, nil
}
