// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
	"github.com/stretchr/testify/require"
)

func newConfigActionsRig(t *testing.T) (*App, *chatAppRuntime) {
	t.Helper()
	dir := t.TempDir()
	subs := testSubsystems()
	subs.projectDir = dir
	am, store, _ := newChatTestAgentManager(t, dir)
	subs.agentMgr = am
	subs.sessionStore = store
	store.StartSessionWithID("cfg-live-sid")
	subs.inputEditor = tui.NewEditor()

	reg := core.NewCommandRegistry()
	require.NoError(t, reg.Register(&commands.SessionCommand{}))
	require.NoError(t, reg.Register(&commands.HelpCommand{Registry: reg}))
	subs.registry = reg
	subs.cmdRouter = core.NewCommandRouter(reg, nil)

	app, rt := newChatRTTestApp(t, subs)
	subs.tuiEngine.ApplySync(func() {
		subs.tuiEngine.AddChild(subs.chat)
		subs.tuiEngine.AddChild(subs.inputEditor)
	})
	return app, rt
}

func TestRunCommandValidationAndHelp(t *testing.T) {
	app, rt := newConfigActionsRig(t)
	ca := rt.actions

	cases := []struct {
		name    string
		command string
		wantMsg string
	}{
		{"no leading slash", "help", "command must start with /"},
		{"bare slash", "/", "command must start with /"},
		{"quit", "/quit", forbiddenChatCommandMessage},
		{"exit", "/exit", forbiddenChatCommandMessage},
		{"quit colon", "/quit:now", forbiddenChatCommandMessage},
		{"exit args", "/exit now", forbiddenChatCommandMessage},
		{"uppercase QUIT", "/QUIT", forbiddenChatCommandMessage},
		{"setup slash", "/setup", setupWizardTTYMessage},
		{"setup modifier", "/setup:wizard", setupWizardTTYMessage},
		{"unknown command", "/nosuchcmdxyz", "unknown command"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ca.RunCommand(context.Background(), chat.CommandRequest{Command: tc.command})
			assertActionErr(t, err, "invalid_command", 400)
			require.Equal(t, tc.wantMsg, chat.MapError(err).Message)
		})
	}

	t.Run("command busy returns command_busy 409", func(t *testing.T) {
		rt.runner.ApplySync(func() { app.commandBusy = true })
		defer rt.runner.ApplySync(func() { app.commandBusy = false })
		err := ca.RunCommand(context.Background(), chat.CommandRequest{Command: "/help"})
		assertActionErr(t, err, "command_busy", 409)
	})

	t.Run("/help succeeds with accepted true and renders help into chat", func(t *testing.T) {
		ctx := ctxWithResultSink()
		err := ca.RunCommand(ctx, chat.CommandRequest{Command: "/help"})
		require.NoError(t, err)
		require.Equal(t, true, actionResultMap(t, ctx)["accepted"])
		found := false
		for _, m := range app.subs.chat.Snapshot() {
			if strings.Contains(m.Text, "# Goa Commands") && strings.Contains(m.Text, "**/session**") {
				found = true
			}
		}
		require.True(t, found, "expected /help system message with # Goa Commands and /session entry")
	})
}

func TestSelectModelGuardsAndSwitch(t *testing.T) {
	app, rt := newConfigActionsRig(t)
	ca := rt.actions
	cfg := app.subs.liveConfig().DeepCopy()
	cfg.Providers = []config.ProviderConfig{{ID: "p1", Name: "Provider One"}}
	cfg.Models = []config.ModelConfig{
		{ID: "m1", Model: "m1", Name: "Model One", ProviderID: "p1"},
		{ID: "m2", Model: "m2", Name: "Model Two", ProviderID: "p1"},
	}
	cfg.ActiveProvider = "p1"
	cfg.ActiveModel = "m1"
	app.subs.cfg = cfg
	app.subs.cfgStore.Store(cfg)

	t.Run("missing model invalid_option 400", func(t *testing.T) {
		err := ca.SelectModel(context.Background(), chat.ModelSelectRequest{Provider: "p1", Model: "  "})
		assertActionErr(t, err, "invalid_option", 400)
	})

	t.Run("command busy 409", func(t *testing.T) {
		rt.runner.ApplySync(func() { app.commandBusy = true })
		defer rt.runner.ApplySync(func() { app.commandBusy = false })
		err := ca.SelectModel(context.Background(), chat.ModelSelectRequest{Provider: "p1", Model: "m2"})
		assertActionErr(t, err, "command_busy", 409)
	})

	t.Run("unknown model and unknown provider invalid_option 400", func(t *testing.T) {
		err := ca.SelectModel(context.Background(), chat.ModelSelectRequest{Provider: "p1", Model: "m-missing"})
		assertActionErr(t, err, "invalid_option", 400)
		err = ca.SelectModel(context.Background(), chat.ModelSelectRequest{Provider: "no-prov", Model: "m2"})
		assertActionErr(t, err, "invalid_option", 400)
		require.Equal(t, "m1", app.subs.liveConfig().ActiveModel, "failed switch must not mutate active model")
	})

	t.Run("valid switch emits model.changed and returns model provider result", func(t *testing.T) {
		seqBefore := rt.proj.CutSeq()
		ctx := ctxWithResultSink()
		err := ca.SelectModel(ctx, chat.ModelSelectRequest{Provider: "p1", Model: "m2"})
		require.NoError(t, err)
		res := actionResultMap(t, ctx)
		require.Equal(t, "m2", res["model"])
		require.Equal(t, "p1", res["provider"])
		require.Equal(t, "m2", app.subs.liveConfig().ActiveModel)
		require.Equal(t, "p1", app.subs.liveConfig().ActiveProvider)
		require.Greater(t, rt.proj.CutSeq(), seqBefore, "model.changed emitted")
		snap := rt.proj.Snapshot()
		require.Equal(t, "m2", snap.Model.Model)
		require.Len(t, snap.AvailableModels, 2, "model.changed must carry the configured catalogue")
		require.Equal(t, "m1", snap.AvailableModels[0].Model)
		require.Equal(t, "m2", snap.AvailableModels[1].Model)
	})
}

func TestSetThinkingAndSetMode(t *testing.T) {
	app, rt := newConfigActionsRig(t)
	ca := rt.actions

	t.Run("SetThinking invalid level and valid level", func(t *testing.T) {
		err := ca.SetThinking(context.Background(), chat.ThinkingRequest{Level: "bogus-level"})
		assertActionErr(t, err, "invalid_thinking_level", 400)

		target := "low"
		if app.subs.agentMgr.GetThinkingLevel() == target {
			target = "high"
		}
		seqBefore := rt.proj.CutSeq()
		ctx := ctxWithResultSink()
		require.NoError(t, ca.SetThinking(ctx, chat.ThinkingRequest{Level: target}))
		require.Equal(t, target, app.subs.agentMgr.GetThinkingLevel())
		require.Equal(t, target, actionResultMap(t, ctx)["thinking_level"])
		require.Greater(t, rt.proj.CutSeq(), seqBefore, "status.changed emitted")
	})

	t.Run("SetThinking without agentMgr returns session_ended 503", func(t *testing.T) {
		saved := app.subs.agentMgr
		app.subs.agentMgr = nil
		defer func() { app.subs.agentMgr = saved }()
		err := ca.SetThinking(context.Background(), chat.ThinkingRequest{Level: "low"})
		assertActionErr(t, err, "session_ended", 503)
	})

	t.Run("SetMode invalid mode and invalid autonomy", func(t *testing.T) {
		assertActionErr(t, ca.SetMode(context.Background(), chat.ModeRequest{Mode: "weird"}), "invalid_mode", 400)
		assertActionErr(t, ca.SetMode(context.Background(), chat.ModeRequest{Mode: "plan", Autonomy: "bogus"}), "invalid_mode", 400)
		assertActionErr(t, ca.SetMode(context.Background(), chat.ModeRequest{Mode: "", Autonomy: "manual"}), "invalid_mode", 400)
	})

	modeCases := []struct {
		inMode    string
		inAuto    string
		wantMode  string
		wantAutoW string
		wantAutLV string
	}{
		{"normal", "manual", "normal", "manual", "confirm"},
		{"coder", "confirm", "normal", "manual", "confirm"},
		{"plan", "supervised", "plan", "supervised", "solo"},
		{"planner", "review", "plan", "supervised", "review"},
		{"reviewer", "manual", "normal", "manual", "confirm"},
		{"auto", "autonomous", "auto", "autonomous", "yolo"},
		{"orchestrator", "solo", "orchestrator", "supervised", "solo"},
	}
	for _, tc := range modeCases {
		t.Run("mode "+tc.inMode+"/"+tc.inAuto, func(t *testing.T) {
			seqBefore := rt.proj.CutSeq()
			ctx := ctxWithResultSink()
			require.NoError(t, ca.SetMode(ctx, chat.ModeRequest{Mode: tc.inMode, Autonomy: tc.inAuto}))
			res := actionResultMap(t, ctx)
			require.Equal(t, tc.wantMode, res["mode"])
			require.Equal(t, tc.wantAutoW, res["autonomy"])
			require.Equal(t, tc.wantAutLV, string(app.subs.agentMgr.CurrentMode().Autonomy))
			require.Greater(t, rt.proj.CutSeq(), seqBefore)
		})
	}

	t.Run("SetMode empty autonomy preserves current autonomy", func(t *testing.T) {
		require.NoError(t, ca.SetMode(context.Background(), chat.ModeRequest{Mode: "plan", Autonomy: "manual"}))
		ctx := ctxWithResultSink()
		require.NoError(t, ca.SetMode(ctx, chat.ModeRequest{Mode: "plan"}))
		require.Equal(t, "manual", actionResultMap(t, ctx)["autonomy"])
	})
}

func TestCancelOrchestrationAndPluginHotkey(t *testing.T) {
	app, rt := newConfigActionsRig(t)
	ca := rt.actions

	t.Run("CancelOrchestration with no active run returns not_found 404", func(t *testing.T) {
		err := ca.CancelOrchestration(context.Background(), chat.OrchestrationCancelRequest{RunID: "run-1"})
		assertActionErr(t, err, "not_found", 404)
		err = ca.CancelOrchestration(context.Background(), chat.OrchestrationCancelRequest{})
		assertActionErr(t, err, "not_found", 404)
	})

	t.Run("InvokePluginHotkey unknown and registered", func(t *testing.T) {
		err := ca.InvokePluginHotkey(context.Background(), chat.PluginHotkeyRequest{KeyName: "ctrl+shift+9"})
		assertActionErr(t, err, "unknown_hotkey", 404)

		var calls atomic.Int32
		onLoop := atomic.Bool{}
		app.subs.tuiEngine.RegisterPluginHotkey("ctrl+shift+q", func() {
			calls.Add(1)
			onLoop.Store(app.subs.tuiEngine.OnCommandLoop())
		})
		ctx := ctxWithResultSink()
		require.NoError(t, ca.InvokePluginHotkey(ctx, chat.PluginHotkeyRequest{KeyName: "ctrl+shift+q"}))
		require.Equal(t, int32(1), calls.Load(), "hotkey handler invoked once")
		require.True(t, onLoop.Load(), "hotkey handler invoked on commandLoop")
		require.Equal(t, "ctrl+shift+q", actionResultMap(t, ctx)["invoked"])
		require.Contains(t, rt.proj.Snapshot().PluginHotkeys, "ctrl+shift+q")

		err = ca.InvokePluginHotkey(context.Background(), chat.PluginHotkeyRequest{KeyName: "CTRL+SHIFT+Q"})
		assertActionErr(t, err, "unknown_hotkey", 404)
	})
}

func TestRespondInteractionGuardsAndAnswers(t *testing.T) {
	_, rt := newConfigActionsRig(t)
	ca := rt.actions
	cid := validChatTestCID(601)

	liveH, err := rt.broker.Open(context.Background(), chat.InteractionView{
		Kind: "confirm", Title: "Gate order check",
		Options: []chat.OptionItem{{Value: "yes", Label: "Yes"}}, AllowCancel: true,
	}, chat.Target{Scope: chat.ScopeSession})
	require.NoError(t, err)
	defer rt.broker.ResolveSilently(liveH.RequestID(), "cancelled")

	t.Run("missing caller on live prompt is read-only 403 and does not resolve modal", func(t *testing.T) {
		err := ca.RespondInteraction(context.Background(), chat.InteractionResponse{
			RequestID: liveH.RequestID(), Action: "cancel",
		})
		assertActionErr(t, err, "read_only", 403)
		require.NotEmpty(t, rt.broker.Pending(), "rejected read-only cancel must not resolve prompt")
	})

	t.Run("read-only caller rejected 403 on live prompt", func(t *testing.T) {
		ctx := chat.WithBrokerCaller(context.Background(), chat.BrokerCaller{ClientID: cid, IsDriver: true, ReadOnly: true})
		err := ca.RespondInteraction(ctx, chat.InteractionResponse{RequestID: liveH.RequestID(), Action: "cancel"})
		assertActionErr(t, err, "read_only", 403)
		require.NotEmpty(t, rt.broker.Pending(), "read-only rejection leaves modal pending")
	})

	t.Run("unknown request ID interaction_not_found 404", func(t *testing.T) {
		ctx := chat.WithBrokerCaller(context.Background(), chat.BrokerCaller{ClientID: cid, IsDriver: true})
		err := ca.RespondInteraction(ctx, chat.InteractionResponse{RequestID: "req_does_not_exist", Action: "cancel"})
		assertActionErr(t, err, "interaction_not_found", 404)
	})

	t.Run("driver answers confirm and result matches LastActionResult", func(t *testing.T) {
		outcomes := make(chan string, 2)
		h, err := rt.broker.Open(context.Background(), chat.InteractionView{
			Kind:        "confirm",
			Title:       "Answer me",
			Options:     []chat.OptionItem{{Value: "yes", Label: "Yes"}, {Value: "no", Label: "No"}},
			AllowCancel: true,
		}, chat.Target{Scope: chat.ScopeSession})
		// Open with outcome callback via OnOutcome so we observe outcome exactly once.
		require.NoError(t, err)
		require.True(t, rt.broker.OnOutcome(h.RequestID(), func(oc chat.Outcome) {
			outcomes <- oc.Value
		}))

		ctx := chat.WithBrokerCaller(context.Background(), chat.BrokerCaller{ClientID: cid, IsDriver: true})
		ctx = chat.WithActionResultSink(ctx)
		err = ca.RespondInteraction(ctx, chat.InteractionResponse{
			RequestID: h.RequestID(), Action: "confirm", Value: "yes",
		})
		require.NoError(t, err)

		select {
		case got := <-outcomes:
			require.Equal(t, "yes", got)
		case <-time.After(2 * time.Second):
			t.Fatal("outcome callback not invoked")
		}
		res := actionResultMap(t, ctx)
		require.Equal(t, true, res["resolved"])
		require.Equal(t, rt.broker.LastActionResult(h.RequestID()), res)
		assertChanEmpty(t, outcomes, "outcome callback once")
	})
}

func TestPageHistoryAndPaginationGuards(t *testing.T) {
	_, rt := newConfigActionsRig(t)
	ca := rt.actions

	items := make([]chat.ChatItem, 5)
	for i := range items {
		items[i] = chat.ChatItem{
			ID:       "pg-" + strconv.Itoa(i+1),
			Kind:     "user",
			Markdown: "item " + strconv.Itoa(i+1),
		}
	}
	rt.proj.ResetHistory(items, "restore")

	res, err := ca.PageHistory(context.Background(), chat.HistoryPageRequest{Limit: 2})
	require.NoError(t, err)
	require.Equal(t, rt.proj.CurrentEpoch(), res.Epoch)
	require.Len(t, res.Items, 2)
	require.Equal(t, "pg-4", res.Items[0].ID)
	require.Equal(t, "pg-5", res.Items[1].ID)
	require.True(t, res.HasMore)
	require.NotEmpty(t, res.OldestCursor)

	res2, err := ca.PageHistory(context.Background(), chat.HistoryPageRequest{Limit: 2, BeforeCursor: res.OldestCursor})
	require.NoError(t, err)
	require.Len(t, res2.Items, 2)
	require.Equal(t, "pg-2", res2.Items[0].ID)
	require.Equal(t, "pg-3", res2.Items[1].ID)

	_, err = ca.PageHistory(context.Background(), chat.HistoryPageRequest{BeforeCursor: "not-a-cursor"})
	assertActionErr(t, err, "invalid_cursor", 400)

	var nilCA *chatActions
	_, err = nilCA.PageHistory(context.Background(), chat.HistoryPageRequest{})
	assertActionErr(t, err, "internal_error", 500)
}

func TestSubmitPromptInputRequiredAndCancelTurn(t *testing.T) {
	app, rt := newConfigActionsRig(t)
	ca := rt.actions

	t.Run("pending session composer_prompt blocks SubmitPrompt with input_required 409", func(t *testing.T) {
		h, err := rt.broker.Open(context.Background(), chat.InteractionView{
			Kind:        "composer_prompt",
			Title:       "Type command",
			AllowCancel: true,
		}, chat.Target{Scope: chat.ScopeSession})
		require.NoError(t, err)
		defer rt.broker.ResolveSilently(h.RequestID(), "cancelled")

		bubblesBefore := countUserBubbles(rt.proj)
		err = ca.SubmitPrompt(ctxWithResultSink(), chat.PromptRequest{Text: "blocked while prompt open"})
		assertActionErr(t, err, "input_required", 409)
		require.Equal(t, bubblesBefore, countUserBubbles(rt.proj), "no orphan bubble on input_required")
	})

	t.Run("client-scoped composer_prompt for other client does not trigger input_required", func(t *testing.T) {
		cidOther := validChatTestCID(701)
		cidSelf := validChatTestCID(702)
		h, err := rt.broker.Open(context.Background(), chat.InteractionView{
			Kind:        "composer_prompt",
			Title:       "Other client's prompt",
			AllowCancel: true,
		}, chat.Target{Scope: chat.ScopeClient, ClientID: cidOther})
		require.NoError(t, err)
		defer rt.broker.ResolveSilently(h.RequestID(), "cancelled")

		ctx := chat.WithBrokerCaller(context.Background(), chat.BrokerCaller{ClientID: cidSelf, IsDriver: true})
		ctx = chat.WithActionResultSink(ctx)
		err = ca.SubmitPrompt(ctx, chat.PromptRequest{Text: "other tab can still type", Mode: "queue"})
		// Must NOT be input_required (it may succeed as follow-up queue or fail for another non-input_required reason).
		if err != nil {
			require.NotEqual(t, "input_required", chat.MapError(err).Code)
		}
	})

	t.Run("CancelTurn interrupts pending main input prompt once", func(t *testing.T) {
		cancelled := make(chan struct{}, 2)
		app.requestMainInputWithCancel("Need input", func(string) {}, func() { cancelled <- struct{}{} })
		require.NotNil(t, func() *inputRequest {
			var r *inputRequest
			rt.runner.ApplySync(func() { r = app.pendingInput })
			return r
		}())

		ctx := chat.WithActionID(ctxWithResultSink(), "act-cancel-1")
		err := ca.CancelTurn(ctx, chat.CancelRequest{Reason: "user_stop"})
		require.NoError(t, err)
		res := actionResultMap(t, ctx)
		require.Equal(t, "prompt", res["interrupted"])
		require.Equal(t, false, res["stopping"])
		select {
		case <-cancelled:
		case <-time.After(2 * time.Second):
			t.Fatal("pending input onCancel not called by CancelTurn")
		}
		rt.runner.ApplySync(func() { require.Nil(t, app.pendingInput) })
	})
}

func TestCoreContextForCommandNilInterfaceGuards(t *testing.T) {
	subs := &subsystems{}
	ctx := coreContextForCommand(subs, nil)
	require.Nil(t, ctx.ProviderManager, "ProviderManager must be untyped nil when providerMgr is nil")
	require.Nil(t, ctx.ModelValidator)
	require.Nil(t, ctx.MemoryStore)
	require.Nil(t, ctx.SessionStore)
	require.Nil(t, ctx.ConfigSaver)
	require.Nil(t, ctx.TeamManager)
	require.Nil(t, ctx.PTYManager)
	require.Nil(t, ctx.ToolRegistry)
	require.Nil(t, ctx.SkillRegistry)
}

func countUserBubbles(proj *chat.Projector) int {
	n := 0
	for _, it := range proj.Snapshot().Items {
		if it.Kind == "user" {
			n++
		}
	}
	return n
}
