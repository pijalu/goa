// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tui"
	"github.com/pijalu/goa/tui/agentctx"
	bgpanel "github.com/pijalu/goa/tui/background"
	goaltui "github.com/pijalu/goa/tui/goal"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

func summarizeProgressEvent() *agentic.OutputEvent {
	return &agentic.OutputEvent{
		Type: agentic.EventCompactionProgress,
		Text: "Summarizing…",
		Timings: &agentic.TokenTimings{
			PredictedN:         42,
			PredictedPerSecond: 25.5,
			PredictedMs:        1600,
		},
		Metadata: map[string]string{"category": "summarize-progress"},
	}
}

func TestHandleAgentOutputEvent_SummarizeProgressShowsGlobalSpinner(t *testing.T) {
	app := New(testSubsystems())
	app.subs.chat = tui.NewChatViewport()
	app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())
	app.subs.footer.SetData(tui.FooterData{
		Activity:     "working",
		MainActivity: "Existing activity",
	})
	app.tokenPredictedTotal = 7

	app.handleAgentOutputEvent(summarizeProgressEvent())

	want := "Summarizing context… ~42 tokens · 25.5 tok/s · 1.6s"
	if got := app.subs.statusMsg.Text(); got != want {
		t.Errorf("status text = %q, want global summarize spinner %q", got, want)
	}
	if !app.subs.statusMsg.IsVisible() {
		t.Error("summarize progress must make the global spinner visible")
	}
	if got := app.subs.footer.Data().MainActivity; got != "Existing activity" {
		t.Errorf("footer activity = %q, want existing activity unchanged", got)
	}
	if app.subs.footer.Data().ModelBusy {
		t.Error("summarize progress must not change footer model-busy state")
	}
	if got := app.tokenPredictedTotal; got != 7 {
		t.Errorf("session generated-token total = %d, want unchanged 7", got)
	}
	if containsRendered(app.subs.chat, "~42 tokens") {
		t.Error("summarize telemetry belongs in the global spinner, not chat")
	}
}

func TestCompactionEnd_ClearsSummarizeSpinner(t *testing.T) {
	app := New(testSubsystems())
	app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())
	app.handleAgentOutputEvent(summarizeProgressEvent())
	if !app.subs.statusMsg.IsVisible() {
		t.Fatal("summarize progress did not show the spinner to be cleared")
	}

	app.handleAgentStatsEvent(&agentic.OutputEvent{
		Type:         agentic.EventCompactionEnd,
		CompactionTx: &agentic.CompactionTx{ID: "cx-test"},
	})

	if app.subs.statusMsg.IsVisible() {
		t.Errorf("summarize spinner remained visible after compaction end: %q", app.subs.statusMsg.Text())
	}
}

func TestCompactionEnd_DoesNotClearExistingSummarizeStatus(t *testing.T) {
	app := New(testSubsystems())
	app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())
	app.subs.statusMsg.Show("Existing status")
	app.subs.footer.SetData(tui.FooterData{
		Activity:     "summarizing",
		MainActivity: "Existing activity",
		ModelBusy:    true,
	})

	app.handleAgentStatsEvent(&agentic.OutputEvent{
		Type:         agentic.EventCompactionEnd,
		CompactionTx: &agentic.CompactionTx{ID: "cx-test"},
	})

	if got := app.subs.statusMsg.Text(); got != "Existing status" {
		t.Errorf("status text = %q after compaction end, want unchanged", got)
	}
	if got := app.subs.footer.Data().MainActivity; got != "Existing activity" {
		t.Errorf("footer activity = %q after compaction end, want unchanged", got)
	}
	if !app.subs.footer.Data().ModelBusy {
		t.Error("compaction end must not change unrelated footer model-busy state")
	}
}

func summarizeProgressEventWith(text string, predictedN int, tps, ms float64) *agentic.OutputEvent {
	return &agentic.OutputEvent{
		Type: agentic.EventCompactionProgress,
		Text: text,
		Timings: &agentic.TokenTimings{
			PredictedN:         predictedN,
			PredictedPerSecond: tps,
			PredictedMs:        ms,
		},
		Metadata: map[string]string{"category": "summarize-progress"},
	}
}

func renderedContainsLine(lines []string, substr string) int {
	for i, l := range lines {
		if strings.Contains(l, substr) {
			return i
		}
	}
	return -1
}

func TestSummarizeProgress_StreamsSnapshotToPanelNotChat(t *testing.T) {
	app := New(testSubsystems())
	app.subs.chat = tui.NewChatViewport()
	app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())
	app.subs.summarizePanel.SetShowStatsLine(false) // "chat" spinner location

	app.handleAgentOutputEvent(summarizeProgressEventWith("Alpha decision\nBeta tradeoff", 42, 25.5, 1600))

	panel := app.subs.summarizePanel
	if !panel.IsActive() {
		t.Fatal("summarize progress did not activate the bottom panel")
	}
	rows := strings.Join(panel.Render(100), "\n")
	if !strings.Contains(rows, "Alpha decision") || !strings.Contains(rows, "Beta tradeoff") {
		t.Errorf("panel rows missing summary snapshot:\n%s", rows)
	}
	if strings.Contains(rows, "Summarizing context…") {
		t.Errorf("panel stats line must stay hidden when spinner is in chat:\n%s", rows)
	}
	wantStatus := "Summarizing context… ~42 tokens · 25.5 tok/s · 1.6s"
	if got := app.subs.statusMsg.Text(); got != wantStatus {
		t.Errorf("statusMsg = %q, want speed/size line %q", got, wantStatus)
	}
	if containsRendered(app.subs.chat, "Alpha decision") || containsRendered(app.subs.chat, "Beta tradeoff") {
		t.Errorf("streaming summary leaked into chat:\n%s", strings.Join(app.subs.chat.Render(100), "\n"))
	}
	if containsRendered(app.subs.chat, "Summarizing context") {
		t.Error("summarize speed/size telemetry leaked into chat")
	}

	// Snapshots replace rather than append.
	app.handleAgentOutputEvent(summarizeProgressEventWith("Alpha decision\nBeta tradeoff\nGamma next step", 84, 28.0, 3000))
	rows2 := strings.Join(panel.Render(100), "\n")
	if strings.Count(rows2, "Alpha decision") != 1 || !strings.Contains(rows2, "Gamma next step") {
		t.Errorf("panel did not replace snapshot cleanly:\n%s", rows2)
	}
	if got := app.subs.statusMsg.Text(); got != "Summarizing context… ~84 tokens · 28.0 tok/s · 3.0s" {
		t.Errorf("statusMsg after update = %q", got)
	}
}

func TestSummarizeProgress_NilStatusMsgStillUpdatesPanel(t *testing.T) {
	app := New(testSubsystems())
	app.subs.chat = tui.NewChatViewport()
	app.subs.statusMsg = nil

	app.handleAgentOutputEvent(summarizeProgressEventWith("Panel still works without statusMsg", 10, 20, 500))
	if !app.subs.summarizePanel.IsActive() {
		t.Fatal("panel must activate even when statusMsg is nil")
	}
	if !strings.Contains(strings.Join(app.subs.summarizePanel.Render(80), "\n"), "Panel still works without statusMsg") {
		t.Error("panel text missing when statusMsg is nil")
	}

	// Clear must also be nil-safe on statusMsg and clear the panel.
	app.clearSummarizeProgress()
	if app.subs.summarizePanel.IsActive() {
		t.Error("panel remained active after clearSummarizeProgress with nil statusMsg")
	}
}

func TestSummarizeProgress_ClearsPanelOnCompactionEndAndError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  string
	}{
		{name: "success", err: ""},
		{name: "error", err: "provider 500: upstream exploded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := New(testSubsystems())
			app.subs.chat = tui.NewChatViewport()
			app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())

			app.handleAgentOutputEvent(summarizeProgressEventWith("Partial summary text", 30, 15, 1000))
			if !app.subs.summarizePanel.IsActive() || !app.subs.statusMsg.IsVisible() {
				t.Fatal("precondition: panel and statusMsg must be active before compaction end")
			}

			app.handleAgentOutputEvent(&agentic.OutputEvent{
				Type:         agentic.EventCompactionEnd,
				CompactionTx: &agentic.CompactionTx{ID: "cx-end", Error: tc.err},
			})

			if app.subs.summarizePanel.IsActive() {
				t.Errorf("panel still active after compaction end (err=%q): %v", tc.err, app.subs.summarizePanel.Render(80))
			}
			if app.subs.statusMsg.IsVisible() {
				t.Errorf("statusMsg still visible after compaction end: %q", app.subs.statusMsg.Text())
			}
			if app.summarizeStatusActive {
				t.Error("summarizeStatusActive still true after compaction end")
			}
		})
	}
}

func TestSummarizeProgress_EventClearOnlyWhenSummarizeOwned(t *testing.T) {
	t.Run("active summarize cleared on EventClear", func(t *testing.T) {
		app := New(testSubsystems())
		app.subs.chat = tui.NewChatViewport()
		app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())
		app.handleAgentOutputEvent(summarizeProgressEventWith("About to be cleared", 12, 10, 500))

		app.handleAgentOutputEvent(&agentic.OutputEvent{Type: agentic.EventClear})

		if app.subs.summarizePanel.IsActive() {
			t.Error("panel remained active after EventClear during summarize")
		}
		if app.subs.statusMsg.IsVisible() {
			t.Errorf("statusMsg remained visible after EventClear during summarize: %q", app.subs.statusMsg.Text())
		}
	})

	t.Run("pre-existing non-summarize status preserved on EventClear", func(t *testing.T) {
		app := New(testSubsystems())
		app.subs.chat = tui.NewChatViewport()
		app.subs.tuiEngine = tui.NewTUI(tui.NewProcessTerminal())
		app.subs.statusMsg.Show("Pre-existing tool status")

		app.handleAgentOutputEvent(&agentic.OutputEvent{Type: agentic.EventClear})

		if got := app.subs.statusMsg.Text(); got != "Pre-existing tool status" {
			t.Errorf("EventClear clobbered non-summarize statusMsg: %q", got)
		}
		if app.subs.summarizePanel.IsActive() {
			t.Error("EventClear activated summarize panel")
		}
	})

	t.Run("compaction end preserves pre-existing non-summarize status and panel state", func(t *testing.T) {
		app := New(testSubsystems())
		app.subs.statusMsg.Show("Other spinner")
		app.subs.summarizePanel.SetText("Unrelated panel text")

		app.handleAgentOutputEvent(&agentic.OutputEvent{
			Type:         agentic.EventCompactionEnd,
			CompactionTx: &agentic.CompactionTx{ID: "cx-unrelated"},
		})

		if got := app.subs.statusMsg.Text(); got != "Other spinner" {
			t.Errorf("statusMsg = %q, want preserved", got)
		}
		if !app.subs.summarizePanel.IsActive() {
			t.Error("clearSummarizeProgress must not touch panel when summarize does not own progress")
		}
	})
}

func TestSummarizeProgress_ReplaySuppressed(t *testing.T) {
	t.Run("replay metadata event", func(t *testing.T) {
		app := New(testSubsystems())
		app.subs.chat = tui.NewChatViewport()
		app.subs.statusMsg.Show("Existing status")
		ev := summarizeProgressEventWith("Restored summary text", 99, 50, 100)
		ev.Metadata["replay"] = "true"

		app.handleAgentOutputEvent(ev)

		if app.subs.summarizePanel.IsActive() {
			t.Error("replay-marked progress event activated summarize panel")
		}
		if got := app.subs.statusMsg.Text(); got != "Existing status" {
			t.Errorf("replay-marked progress clobbered statusMsg: %q", got)
		}
		if app.summarizeStatusActive {
			t.Error("replay-marked progress set summarizeStatusActive")
		}
	})

	t.Run("replayBatch flag", func(t *testing.T) {
		app := New(testSubsystems())
		app.subs.chat = tui.NewChatViewport()
		app.replayBatch = true

		app.handleAgentOutputEvent(summarizeProgressEventWith("Batch replay summary", 99, 50, 100))

		if app.subs.summarizePanel.IsActive() || app.subs.statusMsg.IsVisible() || app.summarizeStatusActive {
			t.Error("replayBatch progress must be fully suppressed")
		}
	})
}

func TestSummarizeProgress_NilGuards(t *testing.T) {
	// Nil subs and nil engine must never panic on mount, handle, or clear.
	bare := &App{}
	if p := bare.mountSummarizeStreamPanel(nil); p == nil {
		t.Fatal("mountSummarizeStreamPanel should build a panel even with nil subs/engine")
	}
	bare.handleSummarizeProgress(summarizeProgressEvent())
	bare.clearSummarizeProgress()

	app := New(testSubsystems())
	app.subs.summarizePanel = nil // nil panel tolerated alongside live statusMsg
	app.subs.tuiEngine = nil
	app.handleSummarizeProgress(nil)
	if app.summarizeStatusActive {
		t.Error("nil progress event must not mark summarize active")
	}
	app.handleSummarizeProgress(summarizeProgressEvent())
	if !app.subs.statusMsg.IsVisible() || !app.summarizeStatusActive {
		t.Error("statusMsg must still update when summarizePanel is nil")
	}
	app.clearSummarizeProgress()
	if app.subs.statusMsg.IsVisible() {
		t.Error("statusMsg must clear when summarizePanel is nil")
	}

	// summarizeStatusActive set with nil subs is still a safe no-op.
	bare.summarizeStatusActive = true
	bare.clearSummarizeProgress()
	if bare.summarizeStatusActive {
		t.Error("clearSummarizeProgress must reset ownership even with nil subs")
	}
}

func TestSummarizeProgress_ToolOutputANSISanitizedInPanel(t *testing.T) {
	app := New(testSubsystems())
	app.subs.chat = tui.NewChatViewport()
	app.subs.summarizePanel.SetShowStatsLine(false)

	payload := "Tool output: \x1b[2J\x1b[H\x1b[31mRED\x1b[0m ok\rOVERWRITE " +
		"\x1b]0;evil-title\x07\x1b]52;c;cGF5bG9hZA==\x07\x07BEL\x00NUL\ttabbed\nSecond clean line"
	app.handleAgentOutputEvent(summarizeProgressEventWith(payload, 40, 20, 800))

	raw := strings.Join(app.subs.summarizePanel.Render(90), "\n")
	for _, forbidden := range []string{"\x1b[2J", "\x1b[H", "\x1b[31m", "[2J", "]0;", "evil-title", "52;c", "cGF5bG9hZA", "\x07", "\x00", "\r", "\t"} {
		if strings.Contains(raw, forbidden) {
			t.Errorf("unsanitized sequence %q leaked into panel render:\n%q", forbidden, raw)
		}
	}
	for _, want := range []string{"Tool output:", "RED", "ok", "Second clean line"} {
		if !strings.Contains(raw, want) {
			t.Errorf("clean content %q missing from sanitized panel:\n%s", want, raw)
		}
	}
}

// assembleEngineForSummarizeTest mounts the real production component tree via
// assembleEngine on a fake terminal so child order is exercised directly.
func assembleEngineForSummarizeTest(t *testing.T, cfg *config.Config) (*App, *tui.TUI) {
	t.Helper()
	term := &testTerminal{w: 110, h: 34}
	engine := tui.NewTUI(term)
	if err := engine.Start(); err != nil {
		t.Fatalf("engine Start: %v", err)
	}
	t.Cleanup(func() { engine.Stop() })

	subs := testSubsystems()
	subs.cfg = cfg
	app := New(subs)
	app.subs.tuiEngine = engine

	reg := agentctx.NewAgentViewRegistry()
	statusBar := tui.NewStatusMsg()
	chat := tui.NewChatViewport()
	inp := tui.NewEditor()
	app.assembleEngine(engine, tui.NewHeader("goa", "test"), chat,
		orchpanel.NewAgentContent(), orchpanel.NewAgentTabBar(), agentctx.NewAgentTabBar(reg),
		statusBar, goaltui.NewBubble(), tui.NewSteeringChrome(), bgpanel.NewPanel(nil), inp, tui.NewFooter())
	subs.chat = chat
	subs.statusMsg = statusBar
	return app, engine
}

func TestAssembleEngine_MountsSummarizePanelAboveStatusLine(t *testing.T) {
	t.Run("chat spinner location: stats on statusMsg below panel", func(t *testing.T) {
		app, engine := assembleEngineForSummarizeTest(t, testSubsystems().cfg)
		app.subs.summarizePanel.SetViewportHeight(34)

		app.handleAgentOutputEvent(summarizeProgressEventWith("Pinned summary body line", 42, 25.5, 1600))
		engine.RenderNow()

		visible := engine.AgentFrame().Visible
		titleIdx := renderedContainsLine(visible, "Summary stream")
		bodyIdx := renderedContainsLine(visible, "Pinned summary body line")
		statusIdx := renderedContainsLine(visible, "Summarizing context… ~42 tokens · 25.5 tok/s · 1.6s")
		if titleIdx < 0 || bodyIdx < 0 || statusIdx < 0 {
			t.Fatalf("missing panel or status row (title=%d body=%d status=%d):\n%s", titleIdx, bodyIdx, statusIdx, strings.Join(visible, "\n"))
		}
		if !(titleIdx < bodyIdx && bodyIdx < statusIdx) {
			t.Errorf("expected panel body above status line (title=%d body=%d status=%d):\n%s", titleIdx, bodyIdx, statusIdx, strings.Join(visible, "\n"))
		}
		// In chat mode stats render once (statusMsg only), never inside the panel.
		if strings.Count(strings.Join(visible, "\n"), "Summarizing context…") != 1 {
			t.Errorf("expected stats line once in chat spinner mode:\n%s", strings.Join(visible, "\n"))
		}
		if renderedContainsLine(app.subs.chat.Render(110), "Pinned summary body line") >= 0 {
			t.Error("summary body rendered inside chat viewport")
		}
	})

	t.Run("statusbar spinner location: stats inside panel", func(t *testing.T) {
		cfg := testSubsystems().cfg
		cfg.TUI.SpinnerLocation = "statusbar"
		app, engine := assembleEngineForSummarizeTest(t, cfg)
		app.subs.summarizePanel.SetViewportHeight(34)

		app.handleAgentOutputEvent(summarizeProgressEventWith("Body in statusbar mode", 42, 25.5, 1600))
		engine.RenderNow()

		visible := engine.AgentFrame().Visible
		bodyIdx := renderedContainsLine(visible, "Body in statusbar mode")
		statsIdx := renderedContainsLine(visible, "Summarizing context… ~42 tokens · 25.5 tok/s · 1.6s")
		if bodyIdx < 0 || statsIdx < 0 || bodyIdx >= statsIdx {
			t.Fatalf("expected body above internal stats line (body=%d stats=%d):\n%s", bodyIdx, statsIdx, strings.Join(visible, "\n"))
		}
	})
}
