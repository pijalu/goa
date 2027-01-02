// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tui"
)

// compactionEndWhileTurnActive reproduces the tool-wait auto-summarize shape:
// the foreground turn is mid-flight (a tool call such as ask_user_question is
// executing), the summarize progress spinner owned the status line, and the
// compaction transaction just closed. The spinner must be handed back to the
// live turn instead of staying dark.
func TestCompactionEnd_MidTurnRestoresSpinner(t *testing.T) {
	app := New(testSubsystems())
	app.subs.chat = tui.NewChatViewport()
	app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())
	app.markSessionActive()

	app.handleAgentOutputEvent(summarizeProgressEventWith("Snapshot", 30, 15, 1000))
	if !app.subs.statusMsg.IsVisible() {
		t.Fatal("precondition: summarize spinner must be visible before compaction end")
	}

	app.handleAgentOutputEvent(&agentic.OutputEvent{
		Type:         agentic.EventCompactionEnd,
		CompactionTx: &agentic.CompactionTx{ID: "cx-midturn"},
	})

	if !app.subs.statusMsg.IsVisible() {
		t.Fatalf("spinner stayed dark after mid-turn compaction end (text=%q)", app.subs.statusMsg.Text())
	}
	if got := app.subs.statusMsg.Text(); got != "Answering..." {
		t.Errorf("restored status = %q, want \"Answering...\" (no buffered tool calls)", got)
	}
}

// A mid-turn compaction end during an open tool batch restores the tool
// progress label, not the generic answering label.
func TestCompactionEnd_MidTurnRestoresToolCallingLabel(t *testing.T) {
	app := New(testSubsystems())
	app.subs.chat = tui.NewChatViewport()
	app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())
	app.markSessionActive()

	agent := agentic.NewAgent(agentic.Config{})
	agent.SetBufferedToolCallCountForTest(2)
	app.subs.agentMgr = core.NewAgentManager(&config.Config{}, nil, nil, nil, nil, "")
	app.subs.agentMgr.SetActiveAgentForTest(agent)

	app.handleAgentOutputEvent(summarizeProgressEventWith("Snapshot", 30, 15, 1000))
	app.handleAgentOutputEvent(&agentic.OutputEvent{
		Type:         agentic.EventCompactionEnd,
		CompactionTx: &agentic.CompactionTx{ID: "cx-batch"},
	})

	if got := app.subs.statusMsg.Text(); got != "Tool calling (1/2)" {
		t.Errorf("restored status = %q, want \"Tool calling (1/2)\" for the open batch", got)
	}
}

// A label claimed between the summarize and the compaction end (e.g. a newer
// tool call event) wins; the restore must not stomp it.
func TestCompactionEnd_DoesNotStompNewerStatusLabel(t *testing.T) {
	app := New(testSubsystems())
	app.subs.chat = tui.NewChatViewport()
	app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())
	app.markSessionActive()

	app.handleAgentOutputEvent(summarizeProgressEventWith("Snapshot", 30, 15, 1000))
	app.subs.statusMsg.Show("Calling bash...")
	app.handleAgentOutputEvent(&agentic.OutputEvent{
		Type:         agentic.EventCompactionEnd,
		CompactionTx: &agentic.CompactionTx{ID: "cx-stomp"},
	})

	if got := app.subs.statusMsg.Text(); got != "Calling bash..." {
		t.Errorf("status = %q after compaction end, want newer label preserved", got)
	}
}

// Idle compaction end (the turn already ended) keeps the spinner off — the
// reported post-stop summarize case must not regress into a phantom spinner.
func TestCompactionEnd_IdleKeepsSpinnerOff(t *testing.T) {
	app := New(testSubsystems())
	app.subs.chat = tui.NewChatViewport()
	app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())

	app.handleAgentOutputEvent(summarizeProgressEventWith("Snapshot", 30, 15, 1000))
	if !app.summarizeStatusActive {
		t.Fatal("precondition: summarize ownership must be set by progress")
	}
	app.handleAgentOutputEvent(&agentic.OutputEvent{
		Type:         agentic.EventCompactionEnd,
		CompactionTx: &agentic.CompactionTx{ID: "cx-idle"},
	})

	if app.subs.statusMsg.IsVisible() {
		t.Errorf("idle compaction end resurrected the spinner: %q", app.subs.statusMsg.Text())
	}
}

// EventClear during a mid-turn summarize ends the session: the spinner stays
// cleared (clearStats disarms sessionActive; no phantom "Answering...").
func TestEventClear_MidTurnSummarizeKeepsSpinnerCleared(t *testing.T) {
	app := New(testSubsystems())
	app.subs.chat = tui.NewChatViewport()
	app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())
	app.markSessionActive()

	app.handleAgentOutputEvent(summarizeProgressEventWith("Snapshot", 30, 15, 1000))
	app.handleAgentOutputEvent(&agentic.OutputEvent{Type: agentic.EventClear})

	if app.subs.statusMsg.IsVisible() {
		t.Errorf("EventClear after mid-turn summarize left a phantom spinner: %q", app.subs.statusMsg.Text())
	}
}
