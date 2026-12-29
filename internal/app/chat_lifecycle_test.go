// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/trust"
	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
	"github.com/stretchr/testify/require"
)

func TestRenderlessReplaySessionTranscriptRestoresChat(t *testing.T) {
	term := webui.NewVirtualTerminal(80, 24)
	term.SetPlane(webui.PlaneBlocks)
	engine := tui.NewTUI(term)
	chatVP := tui.NewChatViewport()
	inp := tui.NewEditor()
	inp.SetTUI(engine)
	engine.AddChild(chatVP)
	engine.AddChild(inp)
	engine.SetFocus(inp)
	engine.RunCommandLoop()
	t.Cleanup(engine.Stop)

	subs := testSubsystems()
	subs.tuiEngine = engine
	subs.chat = chatVP
	subs.inputEditor = inp
	app := New(subs)

	evs := []agentic.OutputEvent{
		{Type: agentic.EventContent, Role: agentic.User, Text: "RENDERLESS_USER_PROMPT_1"},
		{Type: agentic.EventStateChange, State: agentic.StateContent},
		{Type: agentic.EventContent, Role: agentic.Assistant, State: agentic.StateContent, Text: "RENDERLESS_ANSWER_1"},
	}

	ret := make(chan struct{})
	start := time.Now()
	go func() {
		app.replaySessionTranscript(evs, func() {})
		close(ret)
	}()
	select {
	case <-ret:
	case <-time.After(1 * time.Second):
		t.Fatal("render-less replaySessionTranscript did not return within 1s — stalled waiting for a renderLoop commit frame that never comes")
	}
	elapsed := time.Since(start)
	require.Less(t, elapsed, time.Second, "render-less replay must not stall after onDone (got %v)", elapsed)

	joined := strings.Join(subs.chat.Render(80), "\n")
	require.Contains(t, joined, "RENDERLESS_USER_PROMPT_1")
	require.Contains(t, joined, "RENDERLESS_ANSWER_1")
}

func TestResolveServerDefaultUIPrecedence(t *testing.T) {
	cases := []struct {
		name string
		opts RuntimeOptions
		subs *subsystems
		want string
	}{
		{"default chat", RuntimeOptions{}, nil, "chat"},
		{"default chat with empty cfg", RuntimeOptions{}, &subsystems{cfg: cfgWithServerUI("")}, "chat"},
		{"flag chat", RuntimeOptions{ServerUI: "chat"}, nil, "chat"},
		{"flag blocks", RuntimeOptions{ServerUI: "blocks"}, nil, "blocks"},
		{"flag cells", RuntimeOptions{ServerUI: "cells"}, nil, "cells"},
		{"flag canonical case", RuntimeOptions{ServerUI: " CHAT "}, nil, "chat"},
		{"ServerCells fallback", RuntimeOptions{ServerCells: true}, nil, "cells"},
		{"explicit UI beats ServerCells", RuntimeOptions{ServerUI: "chat", ServerCells: true}, nil, "chat"},
		{"cfg server.ui chat", RuntimeOptions{}, &subsystems{cfg: cfgWithServerUI("chat")}, "chat"},
		{"cfg server.ui blocks", RuntimeOptions{}, &subsystems{cfg: cfgWithServerUI("blocks")}, "blocks"},
		{"invalid cfg falls back chat", RuntimeOptions{}, &subsystems{cfg: cfgWithServerUI("bogus")}, "chat"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, resolveServerDefaultUI(tc.opts, tc.subs))
		})
	}
}

func cfgWithServerUI(ui string) *config.Config {
	c := testSubsystems().cfg.DeepCopy()
	c.Server.UI = ui
	return c
}

func TestHandleRunWizardServerRefusesAndEmitsModal(t *testing.T) {
	app, rt := newChatRTTestApp(t, testSubsystems())
	srv := rt.chatServer()
	ts := newChatSSEServer(t, srv)
	st := openChatSSEStream(t, ts, validChatTestCID(801))
	emitSSEBarrier(t, rt.proj, "before-wizard")
	_ = sseOpsUntilNotice(t, st, "before-wizard")

	require.True(t, app.handleRunWizard())
	require.False(t, app.subs.runWizard, "opts.Server must never set runWizard")
	select {
	case <-app.subs.tuiEngine.Stopped():
		t.Fatal("opts.Server handleRunWizard must never stop server engine")
	default:
	}
	// commandLoop still alive after handleRunWizard.
	app.subs.tuiEngine.ApplySync(func() {})

	emitSSEBarrier(t, rt.proj, "after-wizard")
	ops := sseOpsUntilNotice(t, st, "after-wizard")
	found := false
	for _, op := range ops {
		if op.Op != chat.OpUIModal {
			continue
		}
		var m chat.UIModalData
		require.NoError(t, json.Unmarshal(op.Data, &m))
		require.Equal(t, "output", m.Kind)
		require.Equal(t, "Setup wizard", m.Title)
		require.Equal(t, "plain", m.Format)
		require.Equal(t, setupWizardTTYMessage, m.Content)
		require.Equal(t, chatModalID("output", "Setup wizard", setupWizardTTYMessage), m.ModalID)
		found = true
	}
	require.True(t, found, "ui.modal wizard TTY notice emitted")
}

func TestBuildUIModalDataCapsAndStripsANSI(t *testing.T) {
	big := "\x1b[31m" + strings.Repeat("é", maxUIModalContentBytes) + "\x1b[0m"
	m := buildUIModalData("info", "\x1b[1mT\x1b[0m", big, "")
	require.Equal(t, "T", m.Title)
	require.Equal(t, "info", m.Kind)
	require.Equal(t, "plain", m.Format)
	require.True(t, utf8.ValidString(m.Content), "capped UTF-8 content must not cut mid-rune")
	require.LessOrEqual(t, len(m.Content), maxUIModalContentBytes)
	require.NotContains(t, m.Content, "\x1b")
	require.Len(t, m.ModalID, 16)
	require.Equal(t, chatModalID(m.Kind, m.Title, m.Content), m.ModalID)
}

func fmtLine(i int) string {
	return "content-line-number-" + strconv.Itoa(i)
}

func pagerHTTPOK(srv *chat.Server, id string) int {
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/chat/pager/"+id, nil))
	return rec.Code
}

func TestOpenPagerViewLifecycleAndSnapshotCleanup(t *testing.T) {
	_, rt := newChatRTTestApp(t, testSubsystems())
	srv := rt.chatServer()

	lines := make([]string, 0, 240)
	for i := 1; i <= 240; i++ {
		lines = append(lines, fmtLine(i))
	}
	plain := strings.Join(lines, "\n") + "\n"

	closed := make(chan struct{}, 4)
	require.True(t, rt.openPagerView("\x1b[1mDiff Pager\x1b[0m", "BANNER-HEADER\n", plain, func() { closed <- struct{}{} }))

	var pv chat.InteractionView
	require.Eventually(t, func() bool {
		for _, v := range rt.broker.Pending() {
			if v.Kind == "pager" {
				pv = v
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond)

	require.Equal(t, "Diff Pager", pv.Title, "pager title ANSI-stripped")
	require.Equal(t, "pre", pv.BodyFormat)
	require.True(t, pv.AllowCancel)
	require.True(t, strings.HasPrefix(pv.Body, "BANNER-HEADER\n"+fmtLine(1)+"\n"))
	require.Contains(t, pv.Body, fmtLine(200))
	require.NotContains(t, pv.Body, fmtLine(201), "inline pager body capped at first 200 lines")
	require.Equal(t, http.StatusOK, pagerHTTPOK(srv, pv.RequestID), "full snapshot cached on /chat/pager/{id}")

	// Close via broker cancel/resolve -> onClose once and snapshot removed.
	require.True(t, rt.broker.ResolveSilently(pv.RequestID, "cancelled"))
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("onClose not called after pager resolved")
	}
	require.Equal(t, http.StatusNotFound, pagerHTTPOK(srv, pv.RequestID), "pager snapshot deleted before onClose")
	assertChanEmpty(t, closed, "onClose at most once")

	// Second pager: rt.close also cleans up once and blocks further opens.
	closed2 := make(chan struct{}, 4)
	require.True(t, rt.openPagerView("P2", "", plain, func() { closed2 <- struct{}{} }))
	var pv2ID string
	for _, v := range rt.broker.Pending() {
		if v.Kind == "pager" {
			pv2ID = v.RequestID
		}
	}
	require.NotEmpty(t, pv2ID)
	rt.close("shutdown")
	select {
	case <-closed2:
	case <-time.After(2 * time.Second):
		t.Fatal("rt.close did not fire pager onClose")
	}
	require.Equal(t, http.StatusNotFound, pagerHTTPOK(srv, pv2ID))
	assertChanEmpty(t, closed2, "pager onClose once on shutdown")
	require.False(t, rt.openPagerView("after close", "", "body", nil), "openPagerView returns false once rt.closed")
}

func TestShowPTYOverlayGuardsAndReadOnlyView(t *testing.T) {
	t.Run("nil ptyMgr returns false", func(t *testing.T) {
		_, rt := newChatRTTestApp(t, testSubsystems())
		require.False(t, rt.showPTYOverlay("s1"))
	})

	t.Run("closed runtime returns false", func(t *testing.T) {
		subs := testSubsystems()
		subs.ptyMgr = internal.NewPTYManager()
		_, rt := newChatRTTestApp(t, subs)
		rt.close("test")
		require.False(t, rt.showPTYOverlay("s1"))
	})

	t.Run("real pty session opens read-only broker view and closes cleanly", func(t *testing.T) {
		pm := internal.NewPTYManager()
		t.Cleanup(pm.Cleanup)
		_, err := pm.Start("pty-chat-1", "printf 'PTY_VIEW_MARKER_OK\\n'; cat", 80, 24)
		require.NoError(t, err)

		subs := testSubsystems()
		subs.ptyMgr = pm
		_, rt := newChatRTTestApp(t, subs)
		require.True(t, rt.showPTYOverlay("pty-chat-1"))

		var view chat.InteractionView
		require.Eventually(t, func() bool {
			for _, v := range rt.broker.Pending() {
				if v.Kind == "pty" {
					view = v
					return strings.Contains(v.Body, "PTY_VIEW_MARKER_OK")
				}
			}
			return false
		}, 3*time.Second, 10*time.Millisecond)
		require.Equal(t, "pre", view.BodyFormat)
		require.True(t, view.AllowCancel)
		require.Contains(t, view.Title, "pty-chat-1")
		require.Contains(t, view.Title, "read-only")

		require.True(t, rt.broker.ResolveSilently(view.RequestID, "cancelled"))
		require.Empty(t, rt.broker.Pending())
	})
}

// --- Project trust broker prompt & RunChatContext lifecycle ---

type trustProjectFixture struct {
	trustPath string
	projDir   string
	mgr       *trust.Manager
}

func newTrustProjectFixture(t *testing.T) *trustProjectFixture {
	t.Helper()
	base := t.TempDir()
	trustPath := filepath.Join(base, "trust.json")
	projDir := filepath.Join(base, "proj")
	skillDir := filepath.Join(projDir, ".agents", "skills", "s1")
	require.NoError(t, os.MkdirAll(skillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"),
		[]byte("---\nname: s1\ndescription: test skill\n---\n# s1\n"), 0o644))
	mgr := trust.NewManager(trustPath)
	require.True(t, mgr.NeedProjectTrustPrompt())
	return &trustProjectFixture{trustPath: trustPath, projDir: projDir, mgr: mgr}
}

func (fx *trustProjectFixture) freshNeedsPrompt() bool {
	return trust.NewManager(fx.trustPath).NeedProjectTrustPrompt()
}

func (fx *trustProjectFixture) newServerTrustApp(t *testing.T) (*App, *chat.InteractionBroker, *tui.TUI) {
	t.Helper()
	subs := testSubsystems()
	subs.projectDir = fx.projDir
	subs.trustMgr = fx.mgr
	subs.noPlugins = true
	subs.registry = core.NewCommandRegistry()
	eng := newChatTestLoopEngine(t)
	subs.tuiEngine = eng
	proj := chat.NewProjector(nil)
	runner := &appCommandRunner{engineFn: func() *tui.TUI { return eng }}
	broker := chat.NewBroker(chat.BrokerConfig{Outputs: proj, Runner: runner})
	t.Cleanup(func() { broker.Close("shutdown") })
	app := &App{subs: subs}
	coord := newInteractionCoordinator(app, broker, proj, runner, nil)
	app.prompter = coordinatedPrompter{coord: coord}
	return app, broker, eng
}

func waitTrustConfirmPending(t *testing.T, b *chat.InteractionBroker) chat.InteractionView {
	t.Helper()
	var found chat.InteractionView
	require.Eventually(t, func() bool {
		for _, v := range b.Pending() {
			if v.Kind == "confirm" {
				found = v
				return true
			}
		}
		return false
	}, 3*time.Second, 10*time.Millisecond, "trust confirm modal must appear on broker")
	require.True(t, hasOptionValue(found.Options, "trust"), "trust option present")
	require.True(t, hasOptionValue(found.Options, "deny"), "deny option present")
	return found
}

func hasOptionValue(opts []chat.OptionItem, val string) bool {
	for _, o := range opts {
		if o.Value == val {
			return true
		}
	}
	return false
}

func runPromptTrustAsync(app *App, ctx context.Context, p Prompter, eng *tui.TUI) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.promptProjectTrustForServer(ctx, p, eng)
	}()
	return done
}

func waitChanClosed(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal(msg)
	}
}

func TestPromptProjectTrustForServerDecisionsPersist(t *testing.T) {
	t.Run("trust persists trusted default and reloads skills", func(t *testing.T) {
		fx := newTrustProjectFixture(t)
		app, b, eng := fx.newServerTrustApp(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := runPromptTrustAsync(app, ctx, app.prompter, eng)
		v := waitTrustConfirmPending(t, b)
		_, err := b.Respond(chat.Response{RequestID: v.RequestID, Action: "confirm", Value: "trust"})
		require.NoError(t, err)
		waitChanClosed(t, done, "promptProjectTrustForServer did not return on trust")
		require.False(t, fx.mgr.NeedProjectTrustPrompt())
		require.False(t, fx.freshNeedsPrompt(), "trust decision persisted to disk")
		require.Eventually(t, func() bool {
			loaded := false
			eng.ApplySync(func() { loaded = app.subs.skillRegistry != nil })
			return loaded
		}, 2*time.Second, 10*time.Millisecond, "reloadSkills scheduled on commandLoop after trust")
	})

	t.Run("deny marks prompted without trusting and persists", func(t *testing.T) {
		fx := newTrustProjectFixture(t)
		app, b, eng := fx.newServerTrustApp(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := runPromptTrustAsync(app, ctx, app.prompter, eng)
		v := waitTrustConfirmPending(t, b)
		_, err := b.Respond(chat.Response{RequestID: v.RequestID, Action: "confirm", Value: "deny"})
		require.NoError(t, err)
		waitChanClosed(t, done, "promptProjectTrustForServer did not return on deny")
		require.False(t, fx.mgr.NeedProjectTrustPrompt())
		require.False(t, fx.freshNeedsPrompt(), "deny persisted projectTrustPrompted")
	})

	t.Run("cancel and ctx cancel leave trust unprompted and untrusted", func(t *testing.T) {
		t.Run("user cancel action", func(t *testing.T) {
			fx := newTrustProjectFixture(t)
			app, b, eng := fx.newServerTrustApp(t)
			done := runPromptTrustAsync(app, context.Background(), app.prompter, eng)
			v := waitTrustConfirmPending(t, b)
			_, err := b.Respond(chat.Response{RequestID: v.RequestID, Action: "cancel"})
			require.NoError(t, err)
			waitChanClosed(t, done, "promptProjectTrustForServer did not return on cancel")
			require.True(t, fx.mgr.NeedProjectTrustPrompt(), "cancel must not mark prompted")
			require.True(t, fx.freshNeedsPrompt(), "cancel must not persist prompted flag")
		})
		t.Run("ctx cancellation", func(t *testing.T) {
			fx := newTrustProjectFixture(t)
			app, b, eng := fx.newServerTrustApp(t)
			ctx, cancel := context.WithCancel(context.Background())
			done := runPromptTrustAsync(app, ctx, app.prompter, eng)
			_ = waitTrustConfirmPending(t, b)
			cancel()
			waitChanClosed(t, done, "promptProjectTrustForServer did not return on ctx cancel")
			require.True(t, fx.freshNeedsPrompt(), "ctx cancel must not persist trust prompt state")
		})
		t.Run("broker shutdown without answer", func(t *testing.T) {
			fx := newTrustProjectFixture(t)
			app, b, eng := fx.newServerTrustApp(t)
			done := runPromptTrustAsync(app, context.Background(), app.prompter, eng)
			_ = waitTrustConfirmPending(t, b)
			b.Close("shutdown")
			waitChanClosed(t, done, "promptProjectTrustForServer did not return on broker close")
			require.True(t, fx.freshNeedsPrompt(), "shutdown cancel must not persist trust state")
		})
	})

	t.Run("no project skills or already prompted skips prompt", func(t *testing.T) {
		fx := newTrustProjectFixture(t)
		require.NoError(t, fx.mgr.SetProjectTrustPrompted(false))
		app, b, eng := fx.newServerTrustApp(t)
		fx.mgr = trust.NewManager(fx.trustPath)
		app.subs.trustMgr = fx.mgr
		done := runPromptTrustAsync(app, context.Background(), app.prompter, eng)
		waitChanClosed(t, done, "already-prompted trust prompt should return immediately")
		require.Empty(t, b.Pending())
	})
}

func TestRunChatContextServerTrustAfterWebReadyAndCleanShutdown(t *testing.T) {
	fx := newTrustProjectFixture(t)
	subs := testSubsystems()
	subs.opts.Server = true
	subs.opts.ServerUI = "chat"
	subs.projectDir = fx.projDir
	subs.trustMgr = fx.mgr
	subs.noPlugins = true
	subs.terminal = webui.NewVirtualTerminal(80, 24)
	subs.webReady = make(chan struct{})
	subs.inputEditor = nil
	// subs.inputEditor is created by buildChatTUI.

	app := New(subs)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	retCh := make(chan bool, 1)
	go func() { retCh <- app.RunChatContext(ctx) }()

	// webReady closes after commandLoop wiring.
	waitChanClosed(t, subs.webReady, "webReady must close in RunChatContext")

	// Trust broker confirm opens AFTER webReady.
	require.NotNil(t, app.subs.chatRT)
	rt := app.subs.chatRT
	v := waitTrustConfirmPending(t, rt.broker)
	select {
	case <-subs.webReady:
	default:
		t.Fatal("trust modal observed before webReady closed")
	}
	require.True(t, fx.mgr.NeedProjectTrustPrompt(), "still unprompted while modal pending")
	require.False(t, app.renderActiveFlag.Load(), "native chat RunChatContext keeps renderActive false")
	require.NotNil(t, v.Options)

	// Cancel session context without answering trust -> clean shutdown, unpersisted.
	cancel()
	select {
	case got := <-retCh:
		require.False(t, got, "RunChatContext returns false on session end")
	case <-time.After(4 * time.Second):
		t.Fatal("RunChatContext did not exit after ctx cancel")
	}
	require.True(t, fx.freshNeedsPrompt(), "cancelled session must not persist project trust prompt state")
	require.True(t, rt.closed.Load(), "chat runtime closed on RunChatContext exit")
	require.False(t, app.renderActiveFlag.Load())
	select {
	case <-subs.tuiEngine.Stopped():
	default:
		t.Fatal("engine stopped on RunChatContext exit")
	}
}

// --- serveWebUI / runWebSession UI selection ---

type dualRecordingSession struct {
	runContextCount     atomic.Int32
	runChatContextCount atomic.Int32
}

func (s *dualRecordingSession) RunContext(context.Context) bool {
	s.runContextCount.Add(1)
	return false
}

func (s *dualRecordingSession) RunChatContext(context.Context) bool {
	s.runChatContextCount.Add(1)
	return false
}

type blocksOnlySession struct{ runContextCount atomic.Int32 }

func (s *blocksOnlySession) RunContext(context.Context) bool {
	s.runContextCount.Add(1)
	return false
}

func TestRunWebSessionUIResolution(t *testing.T) {
	t.Run("chat default runs RunChatContext on capable session", func(t *testing.T) {
		s := &dualRecordingSession{}
		runWebSession(s, "chat", context.Background())
		require.Equal(t, int32(1), s.runChatContextCount.Load())
		require.Equal(t, int32(0), s.runContextCount.Load())
	})
	for _, ui := range []string{"blocks", "cells"} {
		t.Run(ui+" runs RunContext", func(t *testing.T) {
			s := &dualRecordingSession{}
			runWebSession(s, ui, context.Background())
			require.Equal(t, int32(1), s.runContextCount.Load())
			require.Equal(t, int32(0), s.runChatContextCount.Load())
		})
	}
	t.Run("chat default falls back to RunContext when unsupported", func(t *testing.T) {
		s := &blocksOnlySession{}
		runWebSession(s, "chat", context.Background())
		require.Equal(t, int32(1), s.runContextCount.Load())
	})
}

func TestServeWebUISelectsSessionMethodAndCleansRuntime(t *testing.T) {
	for _, tc := range []struct {
		name    string
		ui      string
		wantCtx bool
	}{
		{"default", "", true}, {"chat", "chat", true}, {"blocks", "blocks", false}, {"cells", "cells", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subs := testSubsystems()
			subs.projectDir = t.TempDir()
			opts := RuntimeOptions{
				Server:      true,
				ServerAddr:  "127.0.0.1:0",
				ServerUI:    tc.ui,
				ServerCells: tc.ui == "cells",
			}
			s := &dualRecordingSession{}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			require.NoError(t, serveWebUI(subs, opts, s, ctx))
			if tc.wantCtx {
				require.Equal(t, int32(1), s.runChatContextCount.Load())
				require.Equal(t, int32(0), s.runContextCount.Load())
			} else {
				require.Equal(t, int32(1), s.runContextCount.Load())
				require.Equal(t, int32(0), s.runChatContextCount.Load())
			}
			require.NotNil(t, subs.chatRT)
			require.True(t, subs.chatRT.closed.Load(), "serveWebUI closes chat runtime after session ends")
		})
	}
}
