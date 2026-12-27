// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
	"github.com/stretchr/testify/require"
)

type prompterFanout struct {
	pubs []chat.OpPublisher
}

func (f *prompterFanout) Emit(ops []chat.Op) {
	for _, p := range f.pubs {
		if p != nil {
			p.Emit(ops)
		}
	}
}

type prompterTestRig struct {
	app    *App
	subs   *subsystems
	ed     *tui.Editor
	eng    *tui.TUI
	broker *chat.InteractionBroker
	proj   *chat.Projector
	runner *appCommandRunner
	ops    *chatOpRecorder
	coord  *InteractionCoordinator
}

func newPrompterTestRig(t *testing.T) *prompterTestRig {
	t.Helper()
	subs := testSubsystems()
	ed := tui.NewEditor()
	subs.inputEditor = ed
	eng := newChatTestLoopEngine(t)
	subs.tuiEngine = eng
	app := &App{subs: subs}
	runner := &appCommandRunner{engineFn: func() *tui.TUI { return eng }}
	ops := &chatOpRecorder{}
	proj := chat.NewProjector(nil)
	fan := &prompterFanout{pubs: []chat.OpPublisher{proj, ops}}
	broker := chat.NewBroker(chat.BrokerConfig{Outputs: fan, Runner: runner})
	t.Cleanup(func() { broker.Close("shutdown") })
	coord := newInteractionCoordinator(app, broker, proj, runner, nil)
	return &prompterTestRig{
		app: app, subs: subs, ed: ed, eng: eng, broker: broker,
		proj: proj, runner: runner, ops: ops, coord: coord,
	}
}

func (r *prompterTestRig) prompter() coordinatedPrompter {
	return coordinatedPrompter{coord: r.coord}
}

func (r *prompterTestRig) setRenderActive(v bool) {
	r.app.renderActiveFlag.Store(v)
}

func (r *prompterTestRig) loopBarrier() {
	r.eng.ApplySync(func() {})
}

func (r *prompterTestRig) pendingByKind(kind string) []chat.InteractionView {
	var out []chat.InteractionView
	for _, v := range r.broker.Pending() {
		if v.Kind == kind {
			out = append(out, v)
		}
	}
	return out
}

func (r *prompterTestRig) waitOnePending(t *testing.T, kind string) chat.InteractionView {
	t.Helper()
	var view chat.InteractionView
	require.Eventually(t, func() bool {
		vs := r.pendingByKind(kind)
		if len(vs) != 1 {
			return false
		}
		view = vs[0]
		return true
	}, 2*time.Second, 5*time.Millisecond, "expected one pending %s interaction", kind)
	return view
}

func (r *prompterTestRig) pendingEmptyOnLoop(t *testing.T) {
	t.Helper()
	require.Empty(t, r.broker.Pending(), "broker pending must be empty")
}

func (r *prompterTestRig) activeSelector() *tui.Selector {
	var sel *tui.Selector
	r.eng.ApplySync(func() { sel = r.eng.ActiveSelector() })
	return sel
}

func (r *prompterTestRig) pendingInputReq() *inputRequest {
	var req *inputRequest
	r.eng.ApplySync(func() { req = r.app.pendingInput })
	return req
}

func (r *prompterTestRig) selectorEmitKey(sel *tui.Selector, key string) {
	r.eng.ApplySync(func() { sel.HandleInput(key) })
}

type strBool struct {
	s  string
	ok bool
}

func recvStrBool(t *testing.T, ch <-chan strBool) strBool {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for (string, bool) callback")
		return strBool{}
	}
}

func recvStr(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for string callback")
		return ""
	}
}

func recvMulti(t *testing.T, ch <-chan tui.MultiConfirmResult) tui.MultiConfirmResult {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for MultiConfirmResult callback")
		return tui.MultiConfirmResult{}
	}
}

func assertChanEmpty[T any](t *testing.T, ch <-chan T, msg string) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("unexpected extra callback (%s): %+v", msg, v)
	default:
	}
}

func assertNoCallbackSoon[T any](t *testing.T, ch <-chan T, msg string) {
	t.Helper()
	select {
	case v := <-ch:
		t.Fatalf("unexpected callback (%s): %+v", msg, v)
	case <-time.After(40 * time.Millisecond):
	}
}

func (r *prompterTestRig) respondOK(t *testing.T, resp chat.Response) {
	t.Helper()
	_, err := r.broker.Respond(resp)
	require.NoError(t, err)
}

func TestCoordinatedPrompterBrokerOnlyShutdownFailClosed(t *testing.T) {
	t.Run("select", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		ch := make(chan strBool, 4)
		p.Select(SelectOptions{Title: "Pick", Items: []tui.SelectorItem{{Value: "a", Label: "A"}}, AllowCancel: true}, func(s string, ok bool) {
			ch <- strBool{s, ok}
		})
		r.waitOnePending(t, "selector")
		r.broker.Close("shutdown")
		require.Equal(t, strBool{"", false}, recvStrBool(t, ch))
		r.loopBarrier()
		assertChanEmpty(t, ch, "select must deliver fail-closed once")
	})

	t.Run("confirm", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		ch := make(chan string, 4)
		p.Confirm(ConfirmOptions{Title: "Sure?", Options: []tui.ConfirmOption{{ID: "yes", Label: "Yes"}}, AllowCancel: true}, func(s string) {
			ch <- s
		})
		r.waitOnePending(t, "confirm")
		r.broker.Close("shutdown")
		require.Equal(t, "", recvStr(t, ch))
		r.loopBarrier()
		assertChanEmpty(t, ch, "confirm must deliver once")
	})

	t.Run("confirm multi", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		ch := make(chan tui.MultiConfirmResult, 4)
		p.ConfirmMulti(ConfirmMultiOptions{Title: "Multi", Options: []tui.ConfirmOption{{ID: "t1", Toggle: true}, {ID: "ok", Label: "OK"}}, AllowCancel: true}, func(res tui.MultiConfirmResult) {
			ch <- res
		})
		r.waitOnePending(t, "confirm_multi")
		r.broker.Close("shutdown")
		require.Equal(t, tui.MultiConfirmResult{Cancelled: true}, recvMulti(t, ch))
		r.loopBarrier()
		assertChanEmpty(t, ch, "confirm multi must deliver once")
	})

	t.Run("prompt", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		ch := make(chan strBool, 4)
		p.Prompt(PromptOptions{Title: "Name", AllowCancel: true}, func(s string, ok bool) {
			ch <- strBool{s, ok}
		})
		r.waitOnePending(t, "prompt")
		r.broker.Close("shutdown")
		require.Equal(t, strBool{"", false}, recvStrBool(t, ch))
		r.loopBarrier()
		assertChanEmpty(t, ch, "prompt must deliver once")
	})

	t.Run("main input", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		subCh := make(chan string, 4)
		canCh := make(chan struct{}, 4)
		p.MainInput(MainInputOptions{Prompt: "Cmd?"}, func(s string) { subCh <- s }, func() { canCh <- struct{}{} })
		r.waitOnePending(t, "composer_prompt")
		r.broker.Close("shutdown")
		select {
		case <-canCh:
		case <-time.After(2 * time.Second):
			t.Fatal("expected MainInput onCancel on broker shutdown")
		}
		r.loopBarrier()
		assertChanEmpty(t, canCh, "onCancel at most once")
		assertChanEmpty(t, subCh, "onSubmit not called")
	})
}

func TestCoordinatedPrompterBrokerOnlyUserAnswersAndCancel(t *testing.T) {
	r := newPrompterTestRig(t)
	p := r.prompter()

	t.Run("select answer on commandLoop", func(t *testing.T) {
		ch := make(chan strBool, 2)
		onLoop := atomic.Bool{}
		p.Select(SelectOptions{Title: "Pick", Items: []tui.SelectorItem{{Value: "opt1", Label: "1"}, {Value: "opt2", Label: "2"}}, AllowCancel: true}, func(s string, ok bool) {
			onLoop.Store(r.eng.OnCommandLoop())
			ch <- strBool{s, ok}
		})
		v := r.waitOnePending(t, "selector")
		r.respondOK(t, chat.Response{RequestID: v.RequestID, Action: "select", Value: "opt2"})
		require.Equal(t, strBool{"opt2", true}, recvStrBool(t, ch))
		require.True(t, onLoop.Load(), "presenter callback must run on commandLoop")
	})

	t.Run("select user cancel", func(t *testing.T) {
		ch := make(chan strBool, 2)
		p.Select(SelectOptions{Title: "Pick", Items: []tui.SelectorItem{{Value: "opt1", Label: "1"}}, AllowCancel: true}, func(s string, ok bool) {
			ch <- strBool{s, ok}
		})
		v := r.waitOnePending(t, "selector")
		r.respondOK(t, chat.Response{RequestID: v.RequestID, Action: "cancel"})
		require.Equal(t, strBool{"", false}, recvStrBool(t, ch))
		r.pendingEmptyOnLoop(t)
	})

	t.Run("confirm and confirm_multi answers", func(t *testing.T) {
		ch := make(chan string, 2)
		p.Confirm(ConfirmOptions{Title: "C", Options: []tui.ConfirmOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}}, AllowCancel: true}, func(s string) { ch <- s })
		v := r.waitOnePending(t, "confirm")
		r.respondOK(t, chat.Response{RequestID: v.RequestID, Action: "confirm", Value: "no"})
		require.Equal(t, "no", recvStr(t, ch))

		mch := make(chan tui.MultiConfirmResult, 2)
		p.ConfirmMulti(ConfirmMultiOptions{
			Title:       "M",
			Options:     []tui.ConfirmOption{{ID: "t1", Label: "T1", Toggle: true}, {ID: "ok", Label: "OK"}},
			AllowCancel: true,
		}, func(res tui.MultiConfirmResult) { mch <- res })
		mv := r.waitOnePending(t, "confirm_multi")
		r.respondOK(t, chat.Response{RequestID: mv.RequestID, Action: "confirm_multi", ActionID: "ok", SelectedIDs: []string{"t1"}})
		got := recvMulti(t, mch)
		require.False(t, got.Cancelled)
		require.Equal(t, "ok", got.ActionID)
		require.Equal(t, []string{"t1"}, got.Selected)
	})

	t.Run("prompt answer and cancel", func(t *testing.T) {
		ch := make(chan strBool, 4)
		p.Prompt(PromptOptions{Title: "P", Current: "seed", AllowCancel: true}, func(s string, ok bool) { ch <- strBool{s, ok} })
		v := r.waitOnePending(t, "prompt")
		require.Equal(t, "seed", v.InitialText)
		r.respondOK(t, chat.Response{RequestID: v.RequestID, Action: "submit_text", Text: "answer"})
		require.Equal(t, strBool{"answer", true}, recvStrBool(t, ch))

		p.Prompt(PromptOptions{Title: "P2", AllowCancel: true}, func(s string, ok bool) { ch <- strBool{s, ok} })
		v2 := r.waitOnePending(t, "prompt")
		r.respondOK(t, chat.Response{RequestID: v2.RequestID, Action: "cancel"})
		require.Equal(t, strBool{"", false}, recvStrBool(t, ch))
	})

	t.Run("main input submit once", func(t *testing.T) {
		subCh := make(chan string, 2)
		canCh := make(chan struct{}, 2)
		p.MainInput(MainInputOptions{Prompt: "Main"}, func(s string) { subCh <- s }, func() { canCh <- struct{}{} })
		v := r.waitOnePending(t, "composer_prompt")
		r.respondOK(t, chat.Response{RequestID: v.RequestID, Action: "submit_text", Text: "typed main"})
		require.Equal(t, "typed main", recvStr(t, subCh))
		r.loopBarrier()
		assertChanEmpty(t, canCh, "onCancel not called on submit")
		assertChanEmpty(t, subCh, "onSubmit once")
	})
}

func TestChatPresenterOriginClientTargeting(t *testing.T) {
	r := newPrompterTestRig(t)
	origin := validChatTestCID(41)
	other := validChatTestCID(42)
	p := coordinatedPrompter{coord: r.coord, originClientID: origin}

	ch := make(chan string, 2)
	p.Confirm(ConfirmOptions{Title: "Only you", Options: []tui.ConfirmOption{{ID: "yes", Label: "Yes"}}, AllowCancel: true}, func(s string) { ch <- s })
	v := r.waitOnePending(t, "confirm")
	require.Equal(t, chat.ScopeNameClient, v.Scope)
	require.Equal(t, origin, v.OriginClientID)

	_, err := r.broker.RespondFor(chat.BrokerCaller{ClientID: other, IsDriver: true}, chat.Response{
		RequestID: v.RequestID, Action: "confirm", Value: "yes",
	})
	require.ErrorIs(t, err, chat.ErrForbiddenInteraction)
	assertNoCallbackSoon(t, ch, "other client cannot answer client-scoped prompt")

	_, err = r.broker.RespondFor(chat.BrokerCaller{ClientID: origin, IsDriver: true}, chat.Response{
		RequestID: v.RequestID, Action: "confirm", Value: "yes",
	})
	require.NoError(t, err)
	require.Equal(t, "yes", recvStr(t, ch))
}

func TestPrompterSilentDismissAndSupersede(t *testing.T) {
	t.Run("prompt CloseSilently never calls callback even on later shutdown", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		ch := make(chan strBool, 4)
		h := p.Prompt(PromptOptions{Title: "P1", AllowCancel: true}, func(s string, ok bool) { ch <- strBool{s, ok} })
		r.waitOnePending(t, "prompt")
		h.CloseSilently()
		require.Empty(t, r.broker.Pending())

		// Second prompt shares scopeKey prompt|session; supersede it too, then close.
		ch2 := make(chan strBool, 4)
		h2 := p.Prompt(PromptOptions{Title: "P2", AllowCancel: true}, func(s string, ok bool) { ch2 <- strBool{s, ok} })
		r.waitOnePending(t, "prompt")
		h2.CloseSilently()
		r.broker.Close("shutdown")
		r.loopBarrier()
		assertChanEmpty(t, ch, "first silent prompt callback")
		assertChanEmpty(t, ch2, "second silent prompt callback")
	})

	t.Run("prompt superseded by newer prompt in same scope is silent", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		ch1 := make(chan strBool, 4)
		ch2 := make(chan strBool, 4)
		p.Prompt(PromptOptions{Title: "First", AllowCancel: true}, func(s string, ok bool) { ch1 <- strBool{s, ok} })
		v1 := r.waitOnePending(t, "prompt")

		p.Prompt(PromptOptions{Title: "Second", AllowCancel: true}, func(s string, ok bool) { ch2 <- strBool{s, ok} })
		require.Eventually(t, func() bool {
			vs := r.pendingByKind("prompt")
			return len(vs) == 1 && vs[0].RequestID != v1.RequestID
		}, 2*time.Second, 5*time.Millisecond)
		v2 := r.pendingByKind("prompt")[0]

		r.respondOK(t, chat.Response{RequestID: v2.RequestID, Action: "submit_text", Text: "second-answer"})
		require.Equal(t, strBool{"second-answer", true}, recvStrBool(t, ch2))
		r.broker.Close("shutdown")
		r.loopBarrier()
		assertChanEmpty(t, ch1, "superseded Prompt must never invoke callback (spec 7.4)")

		// Wire resolved reason for superseded entry is "superseded".
		require.True(t, hasInteractionResolvedReason(r.ops.all(), v1.RequestID, "superseded"), "expected superseded resolved op for v1")
	})

	t.Run("select supersede silent, closeSilently silent", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		ch1 := make(chan strBool, 4)
		ch2 := make(chan strBool, 4)
		p.Select(SelectOptions{Title: "S1", Items: []tui.SelectorItem{{Value: "a", Label: "A"}}, AllowCancel: true}, func(s string, ok bool) { ch1 <- strBool{s, ok} })
		v1 := r.waitOnePending(t, "selector")
		h2 := p.Select(SelectOptions{Title: "S2", Items: []tui.SelectorItem{{Value: "b", Label: "B"}}, AllowCancel: true}, func(s string, ok bool) { ch2 <- strBool{s, ok} })
		require.Eventually(t, func() bool {
			vs := r.pendingByKind("selector")
			return len(vs) == 1 && vs[0].RequestID != v1.RequestID
		}, 2*time.Second, 5*time.Millisecond)
		h2.CloseSilently()
		r.broker.Close("shutdown")
		r.loopBarrier()
		assertChanEmpty(t, ch1, "superseded Select callback")
		assertChanEmpty(t, ch2, "CloseSilently Select callback")
	})

	t.Run("main input CloseSilently silent then new main input does not cancel dismissed one", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		sub1 := make(chan string, 2)
		can1 := make(chan struct{}, 4)
		h1 := p.MainInput(MainInputOptions{Prompt: "M1"}, func(s string) { sub1 <- s }, func() { can1 <- struct{}{} })
		r.waitOnePending(t, "composer_prompt")
		h1.CloseSilently()
		require.Empty(t, r.broker.Pending())

		sub2 := make(chan string, 2)
		can2 := make(chan struct{}, 2)
		p.MainInput(MainInputOptions{Prompt: "M2"}, func(s string) { sub2 <- s }, func() { can2 <- struct{}{} })
		v2 := r.waitOnePending(t, "composer_prompt")
		r.respondOK(t, chat.Response{RequestID: v2.RequestID, Action: "submit_text", Text: "ok"})
		require.Equal(t, "ok", recvStr(t, sub2))
		r.loopBarrier()
		assertChanEmpty(t, can1, "dismissed MainInput must not later fire onCancel")
		assertChanEmpty(t, sub1, "dismissed MainInput must not fire onSubmit")
		assertChanEmpty(t, can2, "M2 answered must not fire onCancel")
	})
}

func hasInteractionResolvedReason(ops []chat.Op, reqID, reason string) bool {
	for _, op := range ops {
		if op.Op != chat.OpInteractionResolved {
			continue
		}
		var d struct {
			RequestID string `json:"request_id"`
			Reason    string `json:"reason"`
		}
		if json.Unmarshal(op.Data, &d) == nil && d.RequestID == reqID && d.Reason == reason {
			return true
		}
	}
	return false
}

func TestMainInputReplacementCancelsPriorOnceAndEmitsSupersededDraftRestore(t *testing.T) {
	t.Run("broker-only MainInput replacement", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		sub1 := make(chan string, 2)
		can1 := make(chan struct{}, 4)
		p.MainInput(MainInputOptions{Prompt: "M1"}, func(s string) { sub1 <- s }, func() { can1 <- struct{}{} })
		v1 := r.waitOnePending(t, "composer_prompt")

		sub2 := make(chan string, 2)
		can2 := make(chan struct{}, 2)
		p.MainInput(MainInputOptions{Prompt: "M2"}, func(s string) { sub2 <- s }, func() { can2 <- struct{}{} })

		select {
		case <-can1:
		case <-time.After(2 * time.Second):
			t.Fatal("prior MainInput onCancel not called on replacement")
		}
		r.loopBarrier()
		assertChanEmpty(t, can1, "prior onCancel must run once")
		require.True(t, hasComposerPromptSupersededResolved(r.ops.all(), v1.RequestID),
			"spec 7.4: MainInput replacement emits interaction.resolved reason=superseded restore_draft=true")

		v2 := r.waitOnePending(t, "composer_prompt")
		r.respondOK(t, chat.Response{RequestID: v2.RequestID, Action: "submit_text", Text: "next"})
		require.Equal(t, "next", recvStr(t, sub2))
		r.loopBarrier()
		assertChanEmpty(t, can1, "prior onCancel still once after M2 answered")
		assertChanEmpty(t, can2, "M2 onCancel not called")
	})

	t.Run("dual MainInput replacement cancels prior once and submits new once", func(t *testing.T) {
		r := newPrompterTestRig(t)
		r.setRenderActive(true)
		p := r.prompter()
		sub1 := make(chan string, 4)
		can1 := make(chan struct{}, 4)
		p.MainInput(MainInputOptions{Prompt: "D1"}, func(s string) { sub1 <- s }, func() { can1 <- struct{}{} })
		v1 := r.waitOnePending(t, "composer_prompt")
		require.NotNil(t, r.pendingInputReq(), "dual MainInput opens TUI prompt too")

		sub2 := make(chan string, 4)
		can2 := make(chan struct{}, 4)
		p.MainInput(MainInputOptions{Prompt: "D2"}, func(s string) { sub2 <- s }, func() { can2 <- struct{}{} })
		select {
		case <-can1:
		case <-time.After(2 * time.Second):
			t.Fatal("prior dual MainInput onCancel missing")
		}
		v2 := r.waitOnePending(t, "composer_prompt")
		require.NotEqual(t, v1.RequestID, v2.RequestID)
		r.respondOK(t, chat.Response{RequestID: v2.RequestID, Action: "submit_text", Text: "dual-next"})
		require.Equal(t, "dual-next", recvStr(t, sub2))

		// Drain loop + allow watcher goroutines to settle deterministically via broker close.
		r.broker.Close("shutdown")
		r.loopBarrier()
		assertChanEmpty(t, can1, "prior dual MainInput onCancel must be called at most once")
		assertChanEmpty(t, can2, "answered dual MainInput onCancel not called")
		assertChanEmpty(t, sub1, "prior dual MainInput onSubmit not called")
		require.True(t, hasComposerPromptSupersededResolved(r.ops.all(), v1.RequestID))
	})

	t.Run("dual MainInput handle CloseSilently is silent", func(t *testing.T) {
		r := newPrompterTestRig(t)
		r.setRenderActive(true)
		p := r.prompter()
		sub := make(chan string, 2)
		can := make(chan struct{}, 2)
		h := p.MainInput(MainInputOptions{Prompt: "DS"}, func(s string) { sub <- s }, func() { can <- struct{}{} })
		r.waitOnePending(t, "composer_prompt")
		h.CloseSilently()
		require.Empty(t, r.broker.Pending(), "CloseSilently immediately resolves broker entry")
		r.loopBarrier()
		r.broker.Close("shutdown")
		r.loopBarrier()
		assertChanEmpty(t, can, "dual MainInput CloseSilently must not fire onCancel")
		assertChanEmpty(t, sub, "dual MainInput CloseSilently must not fire onSubmit")
		require.Nil(t, r.pendingInputReq(), "dual MainInput CloseSilently clears TUI pendingInput")
	})
}

func hasComposerPromptSupersededResolved(ops []chat.Op, reqID string) bool {
	for _, op := range ops {
		if op.Op != chat.OpInteractionResolved {
			continue
		}
		var d struct {
			RequestID    string `json:"request_id"`
			Reason       string `json:"reason"`
			RestoreDraft bool   `json:"restore_draft"`
		}
		if json.Unmarshal(op.Data, &d) == nil && d.RequestID == reqID && d.Reason == "superseded" && d.RestoreDraft {
			return true
		}
	}
	return false
}

func TestDualPromptAndSelectCrossSurfaceFirstAnswerWins(t *testing.T) {
	t.Run("dualPrompt broker answer delivers typed text once and closes TUI prompt", func(t *testing.T) {
		r := newPrompterTestRig(t)
		r.setRenderActive(true)
		p := r.prompter()
		ch := make(chan strBool, 4)
		p.Prompt(PromptOptions{Title: "Dual", AllowCancel: true}, func(s string, ok bool) { ch <- strBool{s, ok} })
		v := r.waitOnePending(t, "prompt")
		require.NotNil(t, r.pendingInputReq())

		r.respondOK(t, chat.Response{RequestID: v.RequestID, Action: "submit_text", Text: "from-chat"})
		require.Equal(t, strBool{"from-chat", true}, recvStrBool(t, ch))
		require.Eventually(t, func() bool {
			return r.pendingInputReq() == nil
		}, 2*time.Second, 5*time.Millisecond, "TUI losing prompt must be dismissed")
		require.Empty(t, r.broker.Pending())
		r.loopBarrier()
		assertChanEmpty(t, ch, "onSubmit at most once")
	})

	t.Run("dualPrompt TUI answer delivers once and resolves broker silently", func(t *testing.T) {
		r := newPrompterTestRig(t)
		r.setRenderActive(true)
		p := r.prompter()
		ch := make(chan strBool, 4)
		p.Prompt(PromptOptions{Title: "Dual", AllowCancel: true}, func(s string, ok bool) { ch <- strBool{s, ok} })
		r.waitOnePending(t, "prompt")
		require.Eventually(t, func() bool { return r.pendingInputReq() != nil }, 2*time.Second, 5*time.Millisecond)

		require.True(t, r.app.handlePendingMainInput("from-tui"))
		require.Equal(t, strBool{"from-tui", true}, recvStrBool(t, ch))
		require.Empty(t, r.broker.Pending(), "broker loser dismissed before TUI winner callback")
		r.loopBarrier()
		assertChanEmpty(t, ch, "TUI winner delivers once")
	})

	t.Run("dualPrompt handle CloseSilently silent", func(t *testing.T) {
		r := newPrompterTestRig(t)
		r.setRenderActive(true)
		p := r.prompter()
		ch := make(chan strBool, 4)
		h := p.Prompt(PromptOptions{Title: "Dual", AllowCancel: true}, func(s string, ok bool) { ch <- strBool{s, ok} })
		r.waitOnePending(t, "prompt")
		h.CloseSilently()
		require.Empty(t, r.broker.Pending())
		r.loopBarrier()
		assertChanEmpty(t, ch, "dualPrompt CloseSilently silent")
	})

	t.Run("dualSelect broker answer wins and closes TUI selector", func(t *testing.T) {
		r := newPrompterTestRig(t)
		r.setRenderActive(true)
		p := r.prompter()
		ch := make(chan strBool, 4)
		p.Select(SelectOptions{
			Title: "DS", AllowCancel: true,
			Items: []tui.SelectorItem{{Value: "opt1", Label: "One"}, {Value: "opt2", Label: "Two"}},
		}, func(s string, ok bool) { ch <- strBool{s, ok} })
		v := r.waitOnePending(t, "selector")
		require.NotNil(t, r.activeSelector())

		r.respondOK(t, chat.Response{RequestID: v.RequestID, Action: "select", Value: "opt2"})
		require.Equal(t, strBool{"opt2", true}, recvStrBool(t, ch))
		require.Eventually(t, func() bool { return r.activeSelector() == nil }, 2*time.Second, 5*time.Millisecond)
		r.loopBarrier()
		assertChanEmpty(t, ch, "dualSelect onSelected once")
	})

	t.Run("dualSelect TUI Enter answers once and resolves broker", func(t *testing.T) {
		r := newPrompterTestRig(t)
		r.setRenderActive(true)
		p := r.prompter()
		ch := make(chan strBool, 4)
		p.Select(SelectOptions{
			Title: "DS", AllowCancel: true,
			Items: []tui.SelectorItem{{Value: "opt1", Label: "One"}, {Value: "opt2", Label: "Two"}},
		}, func(s string, ok bool) { ch <- strBool{s, ok} })
		r.waitOnePending(t, "selector")
		sel := r.activeSelector()
		require.NotNil(t, sel)
		r.selectorEmitKey(sel, tui.KeyDown)
		r.selectorEmitKey(sel, tui.KeyEnter)
		require.Equal(t, strBool{"opt2", true}, recvStrBool(t, ch))
		require.Empty(t, r.broker.Pending(), "broker loser closed before winner callback")
		r.loopBarrier()
		assertChanEmpty(t, ch, "TUI select callback once")
	})

	t.Run("dualSelect TUI Esc cancels with empty false once", func(t *testing.T) {
		r := newPrompterTestRig(t)
		r.setRenderActive(true)
		p := r.prompter()
		ch := make(chan strBool, 4)
		p.Select(SelectOptions{Title: "DS", AllowCancel: true, Items: []tui.SelectorItem{{Value: "opt1", Label: "One"}}}, func(s string, ok bool) { ch <- strBool{s, ok} })
		r.waitOnePending(t, "selector")
		sel := r.activeSelector()
		require.NotNil(t, sel)
		r.selectorEmitKey(sel, tui.KeyEscape)
		require.Equal(t, strBool{"", false}, recvStrBool(t, ch))
		require.Empty(t, r.broker.Pending())
	})
}

func TestDualConfirmCrossSurfaceValues(t *testing.T) {
	t.Run("broker confirm value delivered (not clobbered by bDone race)", func(t *testing.T) {
		r := newPrompterTestRig(t)
		r.setRenderActive(true)
		p := r.prompter()
		for i, want := range []string{"yes", "no", ""} {
			ch := make(chan string, 4)
			p.Confirm(ConfirmOptions{
				Title: "C", DefaultID: "yes", AllowCancel: true,
				Options: []tui.ConfirmOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}},
			}, func(s string) { ch <- s })
			v := r.waitOnePending(t, "confirm")
			resp := chat.Response{RequestID: v.RequestID, Action: "confirm", Value: want}
			if i == 2 {
				resp = chat.Response{RequestID: v.RequestID, Action: "cancel"}
			}
			r.respondOK(t, resp)
			require.Equal(t, want, recvStr(t, ch))
			r.loopBarrier()
			assertChanEmpty(t, ch, "dualConfirm callback once")
		}
	})

	t.Run("confirm with selector Items answered on TUI resolves broker", func(t *testing.T) {
		r := newPrompterTestRig(t)
		r.setRenderActive(true)
		p := r.prompter()
		ch := make(chan string, 4)
		p.Confirm(ConfirmOptions{
			Title: "C items", DefaultID: "optB",
			Items: []tui.SelectorItem{{Value: "optA", Label: "A"}, {Value: "optB", Label: "B"}},
		}, func(s string) { ch <- s })
		r.waitOnePending(t, "confirm")
		sel := r.activeSelector()
		require.NotNil(t, sel)
		r.selectorEmitKey(sel, tui.KeyEnter)
		require.Equal(t, "optB", recvStr(t, ch), "selector starts on DefaultID optB")
		require.Empty(t, r.broker.Pending())
	})
}

func TestDualPrompterEngineStoppedFailClosedOnce(t *testing.T) {
	cases := []struct {
		name string
		open func(p Prompter, sink func(string))
		want string
	}{
		{
			name: "select",
			open: func(p Prompter, sink func(string)) {
				p.Select(SelectOptions{Title: "S", Items: []tui.SelectorItem{{Value: "a", Label: "A"}}, AllowCancel: true},
					func(s string, ok bool) { sink(s) })
			},
			want: "",
		},
		{
			name: "confirm",
			open: func(p Prompter, sink func(string)) {
				p.Confirm(ConfirmOptions{Title: "C", Options: []tui.ConfirmOption{{ID: "yes", Label: "Y"}}, AllowCancel: true}, sink)
			},
			want: "",
		},
		{
			name: "prompt",
			open: func(p Prompter, sink func(string)) {
				p.Prompt(PromptOptions{Title: "P", AllowCancel: true}, func(s string, ok bool) { sink(s) })
			},
			want: "",
		},
		{
			name: "confirm_multi",
			open: func(p Prompter, sink func(string)) {
				p.ConfirmMulti(ConfirmMultiOptions{Title: "M", Options: []tui.ConfirmOption{{ID: "ok", Label: "OK"}}, AllowCancel: true},
					func(res tui.MultiConfirmResult) {
						if res.Cancelled {
							sink("cancelled")
						} else {
							sink("answered")
						}
					})
			},
			want: "cancelled",
		},
		{
			name: "main_input",
			open: func(p Prompter, sink func(string)) {
				p.MainInput(MainInputOptions{Prompt: "M"}, func(s string) { sink("sub:" + s) }, func() { sink("cancel") })
			},
			want: "cancel",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newPrompterTestRig(t)
			r.setRenderActive(true)
			p := r.prompter()
			ch := make(chan string, 8)
			tc.open(p, func(s string) { ch <- s })
			require.NotEmpty(t, r.broker.Pending(), "broker interaction opened before engine stop")

			r.eng.Stop()
			select {
			case got := <-ch:
				require.Equal(t, tc.want, got)
			case <-time.After(2 * time.Second):
				t.Fatal("engine.Stop must deliver fail-closed callback once, not drop via dead loop Apply")
			}
			r.broker.Close("shutdown")
			assertNoCallbackSoon(t, ch, "callback at most once across engine stop and broker close")
		})
	}
}

func TestClarifyCoordinatedBrokerOnly(t *testing.T) {
	t.Run("returns false immediately when called on commandLoop", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		card := tui.NewClarifyCard("Q", "", "Pick?", []string{"a"})
		type res struct {
			s  string
			ok bool
		}
		done := make(chan res, 1)
		go func() {
			var out res
			r.eng.ApplySync(func() { out.s, out.ok = p.Clarify(context.Background(), card) })
			done <- out
		}()
		select {
		case got := <-done:
			require.Equal(t, res{"", false}, got)
		case <-time.After(2 * time.Second):
			t.Fatal("Clarify on commandLoop must not block/deadlock")
		}
		require.Empty(t, r.broker.Pending())
	})

	t.Run("option answer and free-text answer", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		card := tui.NewClarifyCard("Q", "", "Pick?", []string{"opt1", "opt2"})
		type res struct {
			s  string
			ok bool
		}
		runClarify := func(ctx context.Context) <-chan res {
			ch := make(chan res, 1)
			go func() {
				s, ok := p.Clarify(ctx, card)
				ch <- res{s, ok}
			}()
			return ch
		}
		getCh := runClarify(context.Background())
		v := r.waitOnePending(t, "clarify")
		require.True(t, v.AllowFreeText)
		r.respondOK(t, chat.Response{RequestID: v.RequestID, Action: "submit_text", Text: "opt2"})
		select {
		case got := <-getCh:
			require.Equal(t, res{"opt2", true}, got)
		case <-time.After(2 * time.Second):
			t.Fatal("Clarify option answer timeout")
		}

		freeCh := runClarify(context.Background())
		fv := r.waitOnePending(t, "clarify")
		r.respondOK(t, chat.Response{RequestID: fv.RequestID, Action: "submit_text", Text: "my custom answer"})
		select {
		case got := <-freeCh:
			require.Equal(t, res{"my custom answer", true}, got)
		case <-time.After(2 * time.Second):
			t.Fatal("Clarify free-text answer timeout")
		}
	})

	t.Run("skip, ctx cancel, and shutdown fail closed without lingering pending", func(t *testing.T) {
		r := newPrompterTestRig(t)
		p := r.prompter()
		card := tui.NewClarifyCard("Q", "", "Pick?", []string{"opt1"})
		type res struct {
			s  string
			ok bool
		}
		runClarify := func(ctx context.Context) <-chan res {
			ch := make(chan res, 1)
			go func() {
				s, ok := p.Clarify(ctx, card)
				ch <- res{s, ok}
			}()
			return ch
		}
		waitRes := func(ch <-chan res) res {
			select {
			case got := <-ch:
				return got
			case <-time.After(2 * time.Second):
				t.Fatal("Clarify timed out")
				return res{}
			}
		}

		skipCh := runClarify(context.Background())
		v := r.waitOnePending(t, "clarify")
		r.respondOK(t, chat.Response{RequestID: v.RequestID, Action: "cancel"})
		require.Equal(t, res{"", false}, waitRes(skipCh))
		require.Empty(t, r.broker.Pending())

		ctx, cancel := context.WithCancel(context.Background())
		ctxCh := runClarify(ctx)
		r.waitOnePending(t, "clarify")
		cancel()
		require.Equal(t, res{"", false}, waitRes(ctxCh))
		require.Empty(t, r.broker.Pending(), "ctx cancel resolves broker entry silently without leak")

		sdCh := runClarify(context.Background())
		r.waitOnePending(t, "clarify")
		r.broker.Close("shutdown")
		require.Equal(t, res{"", false}, waitRes(sdCh))
	})
}

func TestTUIPrompterClarifyLifecycleAndCancel(t *testing.T) {
	t.Run("option card answered via selector", func(t *testing.T) {
		r := newPrompterTestRig(t)
		tp := newTUIPrompter(r.app)
		type res struct {
			s  string
			ok bool
		}
		out := make(chan res, 1)
		go func() {
			s, ok := tp.Clarify(context.Background(), tui.NewClarifyCard("T", "", "Pick?", []string{"alpha", "beta"}))
			out <- res{s, ok}
		}()
		var sel *tui.Selector
		require.Eventually(t, func() bool {
			sel = r.activeSelector()
			return sel != nil
		}, 2*time.Second, 5*time.Millisecond)
		r.selectorEmitKey(sel, tui.KeyDown)
		r.selectorEmitKey(sel, tui.KeyEnter)
		select {
		case got := <-out:
			require.Equal(t, res{"beta", true}, got)
		case <-time.After(2 * time.Second):
			t.Fatal("Clarify option answer timeout")
		}
		require.Nil(t, r.activeSelector(), "selector closed after answer")
	})

	t.Run("free-text card answered via main input", func(t *testing.T) {
		r := newPrompterTestRig(t)
		tp := newTUIPrompter(r.app)
		type res struct {
			s  string
			ok bool
		}
		out := make(chan res, 1)
		go func() {
			s, ok := tp.Clarify(context.Background(), tui.NewClarifyCard("T", "", "Type?", nil))
			out <- res{s, ok}
		}()
		require.Eventually(t, func() bool { return r.pendingInputReq() != nil }, 2*time.Second, 5*time.Millisecond)
		require.True(t, r.app.handlePendingMainInput("typed-answer"))
		select {
		case got := <-out:
			require.Equal(t, res{"typed-answer", true}, got)
		case <-time.After(2 * time.Second):
			t.Fatal("Clarify free-text answer timeout")
		}
	})

	t.Run("ctx cancel cleans up TUI selector with no leak", func(t *testing.T) {
		r := newPrompterTestRig(t)
		tp := newTUIPrompter(r.app)
		ctx, cancel := context.WithCancel(context.Background())
		out := make(chan strBool, 1)
		go func() {
			s, ok := tp.Clarify(ctx, tui.NewClarifyCard("T", "", "Pick?", []string{"alpha", "beta"}))
			out <- strBool{s, ok}
		}()
		require.Eventually(t, func() bool { return r.activeSelector() != nil }, 2*time.Second, 5*time.Millisecond)
		cancel()
		require.Equal(t, strBool{"", false}, recvStrBool(t, out))
		require.Nil(t, r.activeSelector(), "selector closed on ctx cancel")
	})

	t.Run("ctx cancel cleans up TUI pending main input", func(t *testing.T) {
		r := newPrompterTestRig(t)
		tp := newTUIPrompter(r.app)
		ctx, cancel := context.WithCancel(context.Background())
		out := make(chan strBool, 1)
		go func() {
			s, ok := tp.Clarify(ctx, tui.NewClarifyCard("T", "", "Type?", nil))
			out <- strBool{s, ok}
		}()
		require.Eventually(t, func() bool { return r.pendingInputReq() != nil }, 2*time.Second, 5*time.Millisecond)
		cancel()
		require.Equal(t, strBool{"", false}, recvStrBool(t, out))
		require.Nil(t, r.pendingInputReq(), "pendingInput cleared on ctx cancel")
	})

	t.Run("engine stop unblocks Clarify without hanging", func(t *testing.T) {
		r := newPrompterTestRig(t)
		tp := newTUIPrompter(r.app)
		out := make(chan strBool, 1)
		go func() {
			s, ok := tp.Clarify(context.Background(), tui.NewClarifyCard("T", "", "Type?", nil))
			out <- strBool{s, ok}
		}()
		require.Eventually(t, func() bool { return r.pendingInputReq() != nil }, 2*time.Second, 5*time.Millisecond)
		r.eng.Stop()
		require.Equal(t, strBool{"", false}, recvStrBool(t, out))
	})
}

func TestTUIInputHandleCloseSilentlyIsSilentAndRestoresEditor(t *testing.T) {
	r := newPrompterTestRig(t)
	tp := newTUIPrompter(r.app)

	r.ed.SetTitle("orig-title")
	r.ed.SetText("orig-draft")
	sub := make(chan strBool, 4)
	h := tp.Prompt(PromptOptions{Prompt: "Enter name", Current: "prefill"}, func(s string, ok bool) {
		sub <- strBool{s, ok}
	})
	require.NotNil(t, r.pendingInputReq())
	h.CloseSilently()
	require.Nil(t, r.pendingInputReq(), "CloseSilently clears pendingInput")
	require.Equal(t, "orig-draft", r.ed.Text(), "pre-prompt draft restored")
	require.Equal(t, "orig-title", r.ed.Title(), "pre-prompt title restored")
	r.loopBarrier()
	r.app.cancelPendingMainInput()
	r.loopBarrier()
	assertChanEmpty(t, sub, "CloseSilently never invokes Prompt onSubmit")

	mCan := make(chan struct{}, 4)
	mSub := make(chan string, 4)
	mh := tp.MainInput(MainInputOptions{Prompt: "MI"}, func(s string) { mSub <- s }, func() { mCan <- struct{}{} })
	require.NotNil(t, r.pendingInputReq())
	mh.CloseSilently()
	require.Nil(t, r.pendingInputReq())
	r.loopBarrier()
	assertChanEmpty(t, mCan, "MainInput CloseSilently never invokes onCancel")
	assertChanEmpty(t, mSub, "MainInput CloseSilently never invokes onSubmit")
}

func TestCoordinatedPrompterSetEditorTextAndScopedOrigin(t *testing.T) {
	subs := testSubsystems()
	ed := tui.NewEditor()
	subs.inputEditor = ed
	app, rt := newChatRTTestApp(t, subs)
	require.NotNil(t, app.prompter)

	cid := validChatTestCID(55)
	ts := newChatSSEServer(t, rt.chatServer())
	st := openChatSSEStream(t, ts, cid)
	emitSSEBarrier(t, rt.proj, "pre-prefill")
	_ = sseOpsUntilNotice(t, st, "pre-prefill")

	p := coordinatedPrompter{coord: rt.coord, originClientID: cid}
	p.SetEditorText("draft from fork")
	require.Equal(t, "draft from fork", ed.Text())
	emitSSEBarrier(t, rt.proj, "post-prefill")
	ops := sseOpsUntilNotice(t, st, "post-prefill")

	found := false
	for _, op := range ops {
		if op.Op != "composer.prefill" {
			continue
		}
		found = true
		require.Equal(t, cid, op.TargetClientID)
		var d struct {
			Text string `json:"text"`
			Mode string `json:"mode"`
		}
		require.NoError(t, json.Unmarshal(op.Data, &d))
		require.Equal(t, "draft from fork", d.Text)
		require.Equal(t, "replace", d.Mode)
	}
	require.True(t, found, "composer.prefill emitted on wire")

	// scopedPrompter binds origin to prompt options.
	sp := scopedPrompter{inner: coordinatedPrompter{coord: rt.coord}, originClientID: cid}
	ch := make(chan string, 1)
	sp.Confirm(ConfirmOptions{Title: "Scoped", Options: []tui.ConfirmOption{{ID: "ok", Label: "OK"}}}, func(s string) { ch <- s })
	var v chat.InteractionView
	require.Eventually(t, func() bool {
		for _, pv := range rt.broker.Pending() {
			if pv.Kind == "confirm" {
				v = pv
				return true
			}
		}
		return false
	}, 2*time.Second, 5*time.Millisecond)
	require.Equal(t, chat.ScopeNameClient, v.Scope)
	require.Equal(t, cid, v.OriginClientID)
	_, err := rt.broker.Respond(chat.Response{RequestID: v.RequestID, Action: "confirm", Value: "ok"})
	require.NoError(t, err)
	require.Equal(t, "ok", recvStr(t, ch))
}
