// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
)

// appCommandRunner adapts *tui.TUI.Apply / ApplySync to chat.CommandLoopRunner.
type appCommandRunner struct {
	engineFn func() *tui.TUI
}

func (r *appCommandRunner) engine() *tui.TUI {
	if r == nil || r.engineFn == nil {
		return nil
	}
	return r.engineFn()
}

func (r *appCommandRunner) Apply(fn func()) {
	if e := r.engine(); e != nil {
		e.Apply(fn)
		return
	}
	fn()
}

func (r *appCommandRunner) ApplySync(fn func()) {
	if e := r.engine(); e != nil {
		e.ApplySync(fn)
		return
	}
	fn()
}

// chatAppRuntime bundles the native chat backend objects shared between the
// webui HTTP server and the App host session.
type chatAppRuntime struct {
	mu        sync.Mutex
	app       *App
	subs      *subsystems
	hub       *webui.Hub
	runner    *appCommandRunner
	broker    *chat.InteractionBroker
	proj      *chat.Projector
	coord     *InteractionCoordinator
	presenter *chatPresenter
	actions   *chatActions
	tap       *chatTap

	srvMu     sync.RWMutex
	srv       *chat.Server
	stopCh    chan struct{}
	closeOnce sync.Once
	closed    atomic.Bool
}

func (rt *chatAppRuntime) chatServer() *chat.Server {
	if rt == nil {
		return nil
	}
	rt.srvMu.RLock()
	defer rt.srvMu.RUnlock()
	return rt.srv
}

func (rt *chatAppRuntime) setServer(s *chat.Server) {
	if rt == nil {
		return
	}
	rt.srvMu.Lock()
	rt.srv = s
	rt.srvMu.Unlock()
	if s != nil && rt.tap != nil {
		s.SetChatTapHooks(func() chat.RotationSeed { return rt.tap.rotationSeedOnLoop() })
	}
}

// close shuts down tap ticker, sessions worker and chat server/broker once.
func (rt *chatAppRuntime) close(reason string) {
	if rt == nil {
		return
	}
	rt.closeOnce.Do(func() {
		rt.closed.Store(true)
		close(rt.stopCh)
		if rt.tap != nil {
			rt.tap.close()
		}
		if rt.actions != nil {
			rt.actions.shutdown()
		}
		if s := rt.chatServer(); s != nil {
			s.Close(reason)
		} else if rt.broker != nil {
			rt.broker.Close(reason)
		}
	})
}

func (rt *chatAppRuntime) seedTapOnLoop() error {
	if rt == nil || rt.tap == nil || rt.closed.Load() {
		return nil
	}
	if rt.tap.active {
		return nil
	}
	return rt.tap.seedFullOnLoop()
}

// rebindApp points every component that holds an *App at the real session App.
func (rt *chatAppRuntime) rebindApp(a *App) {
	if rt == nil || a == nil {
		return
	}
	rt.mu.Lock()
	rt.app = a
	rt.mu.Unlock()
	if rt.actions != nil {
		rt.actions.app = a
		rt.actions.tap = rt.tap
	}
	if rt.tap != nil {
		rt.tap.app = a
	}
	if rt.coord != nil {
		rt.coord.app = a
		if rt.coord.presenter != nil {
			rt.coord.presenter.app = a
		}
	}
	a.chatActions = rt.actions
	a.chatTap = rt.tap
	a.prompter = coordinatedPrompter{coord: rt.coord}
}

func sessionIDForSubs(subs *subsystems) string {
	if subs == nil {
		return ""
	}
	if subs.sessionStore != nil {
		if sid := subs.sessionStore.SessionID(); sid != "" {
			return sid
		}
	}
	if subs.agentMgr != nil {
		return subs.agentMgr.SessionID()
	}
	return ""
}

type appSessionCatalog struct {
	subs *subsystems
}

func (c appSessionCatalog) PreviewSession(ctx context.Context, name string, limit int) (chat.SessionPreviewResult, error) {
	var store *core.SessionStore
	if c.subs != nil {
		store = c.subs.sessionStore
	}
	sc := sessionCatalog{store: store}
	return sc.PreviewSession(ctx, name, limit)
}

func chatProjectRootForSubs(subs *subsystems) string {
	root := ""
	if subs != nil {
		root = subs.projectDir
	}
	wd, _ := os.Getwd()
	for _, cand := range []string{root, wd} {
		if cand == "" {
			continue
		}
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return cand
		}
	}
	return "."
}

func resolveServerDefaultUI(opts RuntimeOptions, subs *subsystems) string {
	if ui, ok := webui.ParseUI(opts.ServerUI); ok {
		return ui
	}
	if opts.ServerCells {
		return "cells"
	}
	if subs != nil && subs.cfg != nil {
		if ui, ok := webui.ParseUI(subs.cfg.Server.UI); ok {
			return ui
		}
	}
	return "blocks"
}

// buildChatRuntime constructs the chat broker, projector, coordinator, actions,
// tap and chat.Server bound to the shared webui Hub. App binding happens later
// in attachChatRuntimeToApp / rebindApp once the real App exists.
func buildChatRuntime(subs *subsystems, opts RuntimeOptions, addr string, authCfg webui.AuthConfig, hub *webui.Hub) (*chatAppRuntime, error) {
	if hub == nil {
		hub = webui.NewHub(opts.ServerMaxClients)
	}
	projectRoot := chatProjectRootForSubs(subs)
	runner := &appCommandRunner{engineFn: func() *tui.TUI {
		if subs == nil {
			return nil
		}
		return subs.tuiEngine
	}}
	placeholderApp := &App{subs: subs}
	proj := chat.NewProjector(nil)
	rt := &chatAppRuntime{
		app:     placeholderApp,
		subs:    subs,
		hub:     hub,
		runner:  runner,
		proj:    proj,
		stopCh:  make(chan struct{}),
		actions: nil,
	}

	broker := chat.NewBroker(chat.BrokerConfig{
		Outputs:       proj,
		Runner:        runner,
		PolicyFactory: tuiSelectorPolicyFactory,
		HasLiveClient: func(cid string) bool {
			s := rt.chatServer()
			return s != nil && s.HasLiveClient(cid)
		},
		OnOpenOverflow: func(msg string) {
			if s := rt.chatServer(); s != nil {
				s.NotifyTooManyInteractions(msg)
			}
		},
	})
	rt.broker = broker
	rt.coord = newInteractionCoordinator(placeholderApp, broker, proj, runner, nil)
	rt.presenter = rt.coord.presenter
	rt.actions = newChatActions(placeholderApp, runner, broker, proj, nil, projectRoot)
	rt.actions.srvRef = rt.chatServer
	rt.tap = newChatTap(placeholderApp, runner, proj, nil)
	rt.actions.tap = rt.tap
	placeholderApp.chatActions = rt.actions
	placeholderApp.chatTap = rt.tap
	placeholderApp.prompter = coordinatedPrompter{coord: rt.coord}

	trustedProxyHost := ""
	if webui.IsUnixAddr(addr) {
		trustedProxyHost = webui.ChildProxyHost
	}
	srv, err := chat.NewServer(chat.Options{
		Hub:              webui.NewChatHubBridge(hub),
		Actions:          rt.actions,
		Projector:        proj,
		Broker:           broker,
		SessionID:        func() string { return sessionIDForSubs(subs) },
		KnownSession:     func(sid string) bool { return sid == "" || sid == sessionIDForSubs(subs) },
		ProjectRoot:      projectRoot,
		ServerReadOnly:   opts.ServerReadOnly,
		ImageStore:       webui.NewChatImageStore(),
		Catalog:          appSessionCatalog{subs: subs},
		SnapshotBranches: func(ctx context.Context) []chat.BranchNode { return branchNodesForApp(subs) },
		Runner:           runner,
		OnFirstClient:    rt.seedTapOnLoop,
		RequireAuth:      authCfg.Mode != webui.AuthNone,
		TrustedProxyHost: trustedProxyHost,
		Theme:            func() chat.ThemePayload { return webui.ChatThemePayload(tui.TheTheme) },
	})
	if err != nil {
		rt.close("startup failed")
		return nil, err
	}
	rt.setServer(srv)
	return rt, nil
}

// currentOriginOnLoop reads App.originClientID on commandLoop (race-free).
func (rt *chatAppRuntime) currentOriginOnLoop() string {
	if rt == nil || rt.runner == nil {
		return ""
	}
	origin := ""
	rt.runner.ApplySync(func() {
		if rt.app != nil {
			origin = rt.app.originClientID
		}
	})
	return origin
}

// shouldRouteViewToChat reports whether a view-only event (pager, plan card,
// output modal) should go to native chat surfaces rather than a TUI overlay.
func (rt *chatAppRuntime) shouldRouteViewToChat() bool {
	if rt == nil || rt.broker == nil || rt.closed.Load() {
		return false
	}
	origin := rt.currentOriginOnLoop()
	renderActive := false
	rt.runner.ApplySync(func() {
		if rt.app != nil {
			renderActive = rt.app.renderActiveFlag.Load()
		}
	})
	return !renderActive || origin != ""
}

// openPagerView opens a read-only pager interaction on the broker and caches
// its full plain-text snapshot for /chat/pager/{id} paging. onClose (optional)
// runs once when the view closes or the runtime shuts down.
func (rt *chatAppRuntime) openPagerView(title, banner, plain string, onClose func()) bool {
	if rt == nil || rt.broker == nil || rt.closed.Load() {
		return false
	}
	origin := rt.currentOriginOnLoop()
	body := banner + firstNLinesString(plain, 200)
	view := chat.InteractionView{
		Kind:        "pager",
		Title:       ansi.Strip(title),
		Body:        body,
		BodyFormat:  "pre",
		AllowCancel: true,
	}
	h, err := rt.broker.Open(context.Background(), view, chatTargetFor(origin))
	if err != nil || h == nil {
		return false
	}
	if s := rt.chatServer(); s != nil {
		_, _ = s.PutPagerSnapshot(h.RequestID(), plain)
	}
	rt.watchReadOnlyHandle(h, onClose)
	return true
}

func (rt *chatAppRuntime) watchReadOnlyHandle(h chat.Handle, onClose func()) {
	go func() {
		var once sync.Once
		finish := func() {
			once.Do(func() {
				if s := rt.chatServer(); s != nil {
					s.DeletePagerSnapshot(h.RequestID())
				}
				if onClose != nil {
					onClose()
				}
			})
		}
		select {
		case <-h.Done():
			finish()
		case <-rt.stopCh:
			rt.broker.ResolveSilently(h.RequestID(), "shutdown")
			select {
			case <-h.Done():
			case <-time.After(time.Second):
			}
			finish()
		}
	}()
}

func firstNLinesString(text string, n int) string {
	if n <= 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	if len(lines) <= n {
		return text
	}
	return strings.Join(lines[:n], "\n")
}

// showPTYOverlay opens a read-only broker PTY tail modal refreshed every 1s.
// Returns true when the chat view was opened (caller skips TUI overlay).
func (rt *chatAppRuntime) showPTYOverlay(sessionID string) bool {
	if rt == nil || rt.broker == nil || rt.closed.Load() || rt.subs == nil || rt.subs.ptyMgr == nil {
		return false
	}
	pv := tui.NewPTYView(rt.subs.ptyMgr, sessionID)
	// SnapshotText reads ptyMgr.Read directly; stop pv's internal 200ms poller.
	pv.Stop()

	origin := rt.currentOriginOnLoop()
	view := chat.InteractionView{
		Kind:        "pty",
		Title:       "Terminal " + sessionID + " (read-only — open ?ui=cells for interactive input)",
		Body:        pv.SnapshotText(200),
		BodyFormat:  "pre",
		AllowCancel: true,
	}
	h, err := rt.broker.Open(context.Background(), view, chatTargetFor(origin))
	if err != nil || h == nil {
		return false
	}
	go rt.refreshPTYUntilDone(pv, h)
	return true
}

func (rt *chatAppRuntime) refreshPTYUntilDone(pv *tui.PTYView, h chat.Handle) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-h.Done():
			return
		case <-rt.stopCh:
			return
		case <-ticker.C:
			text := pv.SnapshotText(200)
			_ = rt.broker.Update(h.RequestID(), func(v *chat.InteractionView) {
				v.Body = text
			})
		}
	}
}
