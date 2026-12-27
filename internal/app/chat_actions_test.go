// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/stretchr/testify/require"
)

func writeOtherSessionFile(t *testing.T, dir, name, text string) {
	t.Helper()
	other := core.NewSessionStore(dir)
	other.StartSessionWithID(name)
	other.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: text})
	other.WriteEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "reply to " + text})
	require.NoError(t, other.Close(), "close session writer")
}

func findOpsByType(ops []chat.Op, kind string) []chat.Op {
	var out []chat.Op
	for _, op := range ops {
		if op.Op == kind {
			out = append(out, op)
		}
	}
	return out
}

func TestSteeringRawIndexMapping(t *testing.T) {
	subs := testSubsystems()
	subs.projectDir = t.TempDir()
	am, store, _ := newChatTestAgentManager(t, subs.projectDir)
	subs.agentMgr = am
	subs.sessionStore = store
	store.StartSessionWithID("steer-live")

	_, rt := newChatRTTestApp(t, subs)
	srv := rt.chatServer()
	ts := newChatSSEServer(t, srv)
	cidA := validChatTestCID(201)
	cidB := validChatTestCID(202)
	stA := openChatSSEStream(t, ts, cidA)
	stB := openChatSSEStream(t, ts, cidB)

	sq := am.SteeringQueue()
	sq.AppendTagged("sys notice", map[string]string{"category": steeringNoticeCategory})
	sq.AppendTagged("first user", nil)
	sq.AppendTagged("second user", nil)

	visible := steeringItemsFromQueue(sq.Snapshot())
	require.Len(t, visible, 2, "notice rows must be omitted from projection")
	require.Equal(t, 1, visible[0].Index, "raw index of first user entry")
	require.Equal(t, "first user", visible[0].Text)
	require.Equal(t, 2, visible[1].Index, "raw index of second user entry")
	require.Equal(t, "second user", visible[1].Text)

	callerCtx := func(cid string) context.Context {
		ctx := chat.WithBrokerCaller(context.Background(), chat.BrokerCaller{ClientID: cid, IsDriver: true})
		return chat.WithActionResultSink(ctx)
	}
	drainBoth := func(marker string) ([]chat.Op, []chat.Op) {
		emitSSEBarrier(t, rt.proj, marker)
		return sseOpsUntilNotice(t, stA, marker), sseOpsUntilNotice(t, stB, marker)
	}
	drainBoth("steer-baseline")

	// Remove raw index 2 -> removes "second user", emits targeted prefill to caller A only.
	ctx := callerCtx(cidA)
	require.NoError(t, rt.actions.SteerAction(ctx, chat.SteerRequest{Op: "remove", Index: 2, ReturnToComposer: true}))
	res := actionResultMap(t, ctx)
	require.Equal(t, true, res["removed"])
	require.Equal(t, 2, res["index"])

	remaining := sq.Snapshot()
	require.Len(t, remaining, 2)
	require.Equal(t, "sys notice", remaining[0].Text)
	require.Equal(t, "first user", remaining[1].Text)

	itemsBeforePrefill := len(rt.proj.Snapshot().Items)
	opsA, opsB := drainBoth("steer-after-remove-2")
	prefillsA := findOpsByType(opsA, chat.OpComposerPrefill)
	prefillsB := findOpsByType(opsB, chat.OpComposerPrefill)
	require.Len(t, prefillsA, 1, "composer.prefill must be emitted once on sequenced stream")
	require.Len(t, prefillsB, 1, "targeted chat.events op travels on shared sequenced stream to all conns (spec §9.2)")
	// Caller-only targeting: TargetClientID is cidA (never untargeted broadcast,
	// never cidB), so non-target client B skips DOM effect via target_client_id.
	require.Equal(t, cidA, prefillsA[0].TargetClientID)
	require.Equal(t, cidA, prefillsB[0].TargetClientID)
	require.NotEqual(t, cidB, prefillsB[0].TargetClientID)
	require.Len(t, rt.proj.Snapshot().Items, itemsBeforePrefill, "targeted composer.prefill must not mutate shared p.state items")
	var prefillData struct {
		Text string `json:"text"`
		Mode string `json:"mode"`
	}
	require.NoError(t, json.Unmarshal(prefillsA[0].Data, &prefillData))
	require.Equal(t, "second user", prefillData.Text)
	require.Equal(t, "append", prefillData.Mode)

	scOps := findOpsByType(opsB, chat.OpSteeringChanged)
	require.NotEmpty(t, scOps, "steering.changed must be broadcast to all clients")
	var scData struct {
		Items []chat.SteeringItem `json:"items"`
	}
	lastSC := scOps[len(scOps)-1]
	require.NoError(t, json.Unmarshal(lastSC.Data, &scData))
	require.Len(t, scData.Items, 1)
	require.Equal(t, 1, scData.Items[0].Index, "steering.changed keeps raw sq index after removal at end")

	// Notice row index 0 cannot be removed via steering op.
	for _, badIdx := range []int{0, -1, 99} {
		err := rt.actions.SteerAction(callerCtx(cidA), chat.SteerRequest{Op: "remove", Index: badIdx})
		assertActionErr(t, err, "stale_index", 409)
	}
	require.Len(t, sq.Snapshot(), 2, "invalid removals must leave queue unchanged")

	// Unknown op rejected.
	assertActionErr(t, rt.actions.SteerAction(callerCtx(cidA), chat.SteerRequest{Op: "bogus", Index: 1}), "validation_error", 400)

	// Removing raw index 1 (without ReturnToComposer) removes "first user".
	ctx2 := callerCtx(cidA)
	require.NoError(t, rt.actions.SteerAction(ctx2, chat.SteerRequest{Op: "remove", Index: 1}))
	require.Equal(t, true, actionResultMap(t, ctx2)["removed"])
	rem := sq.Snapshot()
	require.Len(t, rem, 1)
	require.Equal(t, "sys notice", rem[0].Text)
	opsNoPrefill, _ := drainBoth("steer-after-remove-1")
	require.Empty(t, findOpsByType(opsNoPrefill, chat.OpComposerPrefill))

	// Followup queue + followup_remove with raw index and prefill.
	ctxQ := chat.WithActionResultSink(context.Background())
	require.NoError(t, rt.actions.SubmitPrompt(ctxQ, chat.PromptRequest{Text: "queued followup", Mode: "queue"}))
	require.Equal(t, "followup_queued", actionResultMap(t, ctxQ)["delivered_as"])

	ctxFR := callerCtx(cidA)
	require.NoError(t, rt.actions.SteerAction(ctxFR, chat.SteerRequest{Op: "followup_remove", Index: 0, ReturnToComposer: true}))
	require.Equal(t, true, actionResultMap(t, ctxFR)["removed"])
	assertActionErr(t, rt.actions.SteerAction(ctxFR, chat.SteerRequest{Op: "followup_send_now", Index: 9}), "stale_index", 409)
}

func TestSubmitPromptFailureEmitsNoOrphanBubble(t *testing.T) {
	for _, activateTap := range []bool{false, true} {
		name := "tap-inactive"
		if activateTap {
			name = "tap-active"
		}
		t.Run(name, func(t *testing.T) {
			subs := testSubsystems()
			subs.projectDir = t.TempDir()
			// Real agentMgr with NO active session: SendUserInputWithImages fails "no active session".
			am, store, _ := newChatTestAgentManager(t, subs.projectDir)
			subs.agentMgr = am
			subs.sessionStore = store
			store.StartSessionWithID("live-prompt")

			_, rt := newChatRTTestApp(t, subs)
			if activateTap {
				rt.runner.ApplySync(func() { _ = rt.tap.seedFullOnLoop() })
			}
			srv := rt.chatServer()
			ts := newChatSSEServer(t, srv)
			st := openChatSSEStream(t, ts, validChatTestCID(301))
			emitSSEBarrier(t, rt.proj, "pre-fail")
			_ = sseOpsUntilNotice(t, st, "pre-fail")

			seqBefore := rt.proj.CutSeq()
			epochBefore := rt.proj.CurrentEpoch()

			ctx := chat.WithBrokerCaller(context.Background(), chat.BrokerCaller{ClientID: validChatTestCID(301), IsDriver: true})
			ctx = chat.WithActionResultSink(ctx)
			err := rt.actions.SubmitPrompt(ctx, chat.PromptRequest{Text: "hello", ExpectedSessionID: "live-prompt"})
			assertActionErr(t, err, "session_ended", 503)

			require.Empty(t, subs.chat.EntriesSnapshot(), "failed prompt must roll back user bubble from viewport")
			require.Equal(t, seqBefore, rt.proj.CutSeq(), "failed prompt must emit zero wire ops (CutSeq unchanged)")
			require.Equal(t, epochBefore, rt.proj.CurrentEpoch(), "failed prompt must not rotate epoch")
			_, hasRes := chat.ActionResultFromContext(ctx)
			require.False(t, hasRes, "failed prompt must not publish action result")

			eng := subs.tuiEngine
			fm, att := 0, 0
			eng.ApplySync(func() {
				fm = len(rt.tap.firstSeenMS)
				att = len(rt.tap.itemIDToAttachments)
			})
			require.Equal(t, 0, fm, "firstSeenMS side map must be cleaned on bubble rollback")
			require.Equal(t, 0, att, "attachment side map must be cleaned on bubble rollback")

			emitSSEBarrier(t, rt.proj, "post-fail")
			require.Empty(t, sseOpsUntilNotice(t, st, "post-fail"), "zero wire ops on SSE between barriers")
		})
	}
}

func TestSubmitPromptValidationErrorsEmitNothing(t *testing.T) {
	subs := testSubsystems()
	subs.projectDir = t.TempDir()
	am, store, _ := newChatTestAgentManager(t, subs.projectDir)
	subs.agentMgr = am
	subs.sessionStore = store
	store.StartSessionWithID("valid-sid")

	app, rt := newChatRTTestApp(t, subs)
	_ = app

	cases := []struct {
		name       string
		req        chat.PromptRequest
		code       string
		codeStatus int
	}{
		{"bad-mode", chat.PromptRequest{Text: "hi", Mode: "bogus"}, "validation_error", 400},
		{"nul-text", chat.PromptRequest{Text: "hi\x00there"}, "validation_error", 400},
		{"empty-text", chat.PromptRequest{Text: "   "}, "validation_error", 400},
		{"too-many-atts", chat.PromptRequest{Text: "hi", AttachmentIDs: make([]string, 11)}, "invalid_attachment", 400},
		{"stale-session", chat.PromptRequest{Text: "hi", ExpectedSessionID: "other-sid"}, "stale_session", 409},
		{"nonmain-atts", chat.PromptRequest{Text: "hi", SteerTarget: "sub1", AttachmentIDs: []string{"0123456789abcdef0123456789abcdef"}}, "invalid_attachment", 400},
		{"too-large-text", chat.PromptRequest{Text: string(make([]byte, chat.MaxPromptTextBytes+1))}, "text_too_large", 413},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := ctxWithResultSink()
			seqBefore := rt.proj.CutSeq()
			err := rt.actions.SubmitPrompt(ctx, tc.req)
			assertActionErr(t, err, tc.code, tc.codeStatus)
			require.Equal(t, seqBefore, rt.proj.CutSeq(), "validation failure must emit zero wire ops")
			require.Empty(t, subs.chat.EntriesSnapshot(), "validation failure must not leave bubbles")
		})
	}
}

type chatFakeAttachmentResolver struct {
	path string
	ref  chat.AttachmentRef
}

func (r chatFakeAttachmentResolver) ResolveForPrompt(ids []string, _ string) ([]chat.ResolvedAttachment, error) {
	out := make([]chat.ResolvedAttachment, 0, len(ids))
	for range ids {
		out = append(out, chat.ResolvedAttachment{Ref: r.ref, Path: r.path})
	}
	return out, nil
}

func (r chatFakeAttachmentResolver) RefForStoredImagePath(p string) (chat.AttachmentRef, bool) {
	if p == r.path {
		return r.ref, true
	}
	return chat.AttachmentRef{}, false
}

func TestSubmitPromptBusyImageSteeringTurnBusy(t *testing.T) {
	subs := testSubsystems()
	subs.projectDir = t.TempDir()
	am, store, cfg := newChatTestAgentManager(t, subs.projectDir)
	subs.agentMgr = am
	subs.sessionStore = store

	_, rt := newChatRTTestApp(t, subs)
	// Start busy turn AFTER rt construction (tap seeds turnBusy on first client).
	_ = startChatBlockingTurn(t, am, cfg)

	pngPath := filepath.Join(t.TempDir(), "pic.png")
	require.NoError(t, os.WriteFile(pngPath, []byte("png-payload"), 0o600))
	attID := "0123456789abcdef0123456789abcdef"
	rt.actions.attachments = chatFakeAttachmentResolver{
		path: pngPath,
		ref:  chat.AttachmentRef{AttachmentID: attID, URL: "/chat/attachments/" + attID, Name: "pic.png", MIME: "image/png"},
	}

	sq := am.SteeringQueue()
	sq.AppendTagged("existing steer", map[string]string{"source": "test"})
	snapBefore := sq.Snapshot()

	ctx := ctxWithResultSink()
	err := rt.actions.SubmitPrompt(ctx, chat.PromptRequest{
		Text:          "look at this",
		AttachmentIDs: []string{attID},
	})
	assertActionErr(t, err, "turn_busy", 409)
	require.Equal(t, "Cannot steer images into a running turn. Queue after turn or wait for the turn to finish.", chat.MapError(err).Message)
	require.Equal(t, snapBefore, sq.Snapshot(), "turn_busy must not mutate steering queue")
	_, hasRes := chat.ActionResultFromContext(ctx)
	require.False(t, hasRes)

	eng := subs.tuiEngine
	fuLen, bubbleLen := -1, -1
	eng.ApplySync(func() {
		fuLen = len(rt.actions.followups)
		bubbleLen = len(subs.chat.EntriesSnapshot())
	})
	require.Equal(t, 0, fuLen, "busy image auto-steer must not append to followup queue")
	require.Equal(t, 0, bubbleLen, "busy image auto-steer must not add user bubble")

	// Explicit Mode:"queue" with images while busy IS allowed and preserves images/refs.
	ctxQ := ctxWithResultSink()
	require.NoError(t, rt.actions.SubmitPrompt(ctxQ, chat.PromptRequest{
		Text:          "queue me with image",
		AttachmentIDs: []string{attID},
		Mode:          "queue",
	}))
	require.Equal(t, "followup_queued", actionResultMap(t, ctxQ)["delivered_as"])
	eng.ApplySync(func() {
		require.Len(t, rt.actions.followups, 1)
		require.Equal(t, []string{pngPath}, rt.actions.followups[0].ImagePaths)
		require.Len(t, rt.actions.followups[0].Refs, 1)
		require.Equal(t, attID, rt.actions.followups[0].Refs[0].AttachmentID)
	})
	require.Equal(t, snapBefore, sq.Snapshot())
}

func TestSessionGuardsAndDeleteSession(t *testing.T) {
	subs := testSubsystems()
	dir := t.TempDir()
	subs.projectDir = dir
	am, store, _ := newChatTestAgentManager(t, dir)
	subs.agentMgr = am
	subs.sessionStore = store
	store.StartSessionWithID("active-sess")
	liveSID := appLiveSIDForTest(subs)

	app, rt := newChatRTTestApp(t, subs)
	ca := rt.actions

	t.Run("NewSession guards", func(t *testing.T) {
		assertActionErr(t, ca.NewSession(ctxWithResultSink(), chat.SessionNewRequest{Confirm: false, ExpectedSessionID: liveSID}), "confirm_required", 400)
		assertActionErr(t, ca.NewSession(ctxWithResultSink(), chat.SessionNewRequest{Confirm: true, ExpectedSessionID: ""}), "stale_session", 409)
		assertActionErr(t, ca.NewSession(ctxWithResultSink(), chat.SessionNewRequest{Confirm: true, ExpectedSessionID: "old-sid"}), "stale_session", 409)
	})

	t.Run("LoadSession guards", func(t *testing.T) {
		for _, badName := range []string{"", ".", "..", "../secret", "a/b", "a\\b", "a\x00b"} {
			assertActionErr(t, ca.LoadSession(ctxWithResultSink(), chat.SessionLoadRequest{Name: badName, Confirm: true, ExpectedSessionID: liveSID}), "session_not_found", 404)
		}
		assertActionErr(t, ca.LoadSession(ctxWithResultSink(), chat.SessionLoadRequest{Name: "missing-file", Confirm: false, ExpectedSessionID: liveSID}), "confirm_required", 400)
		assertActionErr(t, ca.LoadSession(ctxWithResultSink(), chat.SessionLoadRequest{Name: "missing-file", Confirm: true, ExpectedSessionID: "wrong"}), "stale_session", 409)
		assertActionErr(t, ca.LoadSession(ctxWithResultSink(), chat.SessionLoadRequest{Name: "missing-file", Confirm: true, ExpectedSessionID: liveSID}), "session_not_found", 404)

		// Existing file + commandBusy -> command_busy 409 before dispatch.
		writeOtherSessionFile(t, dir, "exists-sess", "prior turn")
		subs.tuiEngine.ApplySync(func() { app.commandBusy = true })
		assertActionErr(t, ca.LoadSession(ctxWithResultSink(), chat.SessionLoadRequest{Name: "exists-sess", Confirm: true, ExpectedSessionID: liveSID}), "command_busy", 409)
		subs.tuiEngine.ApplySync(func() { app.commandBusy = false })
	})

	t.Run("DeleteSession guards and valid delete", func(t *testing.T) {
		assertActionErr(t, ca.DeleteSession(ctxWithResultSink(), chat.SessionDeleteRequest{Name: "../x"}), "invalid_action", 400)
		assertActionErr(t, ca.DeleteSession(ctxWithResultSink(), chat.SessionDeleteRequest{Name: liveSID}), "cannot_delete_active", 409)
		assertActionErr(t, ca.DeleteSession(ctxWithResultSink(), chat.SessionDeleteRequest{Name: "never-existed"}), "session_not_found", 404)

		writeOtherSessionFile(t, dir, "deletable-sess", "bye")
		_, ok := store.SessionMeta("deletable-sess")
		require.True(t, ok, "session meta must exist before delete")
		ctx := ctxWithResultSink()
		require.NoError(t, ca.DeleteSession(ctx, chat.SessionDeleteRequest{Name: "deletable-sess"}))
		require.Equal(t, "deletable-sess", actionResultMap(t, ctx)["deleted"])
		_, ok = store.SessionMeta("deletable-sess")
		require.False(t, ok, "session meta must be gone after delete")
		// Active session file still intact on disk.
		_, statErr := os.Stat(filepath.Join(dir, "sessions", liveSID+".jsonl"))
		require.NoError(t, statErr, "active session file must not be deleted")
	})
}

func appLiveSIDForTest(subs *subsystems) string {
	return sessionIDForSubs(subs)
}

func sessionMetaListContains(list []chat.SessionEntryMeta, name string) bool {
	for _, m := range list {
		if m.Name == name {
			return true
		}
	}
	return false
}

func waitForWorkerSessionPublished(t *testing.T, published <-chan []chat.SessionEntryMeta) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	found := false
	for !found {
		select {
		case list := <-published:
			if sessionMetaListContains(list, "worker-sess") {
				found = true
			}
		case <-deadline:
			t.Fatal("sessions worker never published newly written session")
		}
	}
}

func assertWorkerSessionInProjector(t *testing.T, proj *chat.Projector) {
	t.Helper()
	require.Eventually(t, func() bool {
		return sessionMetaListContains(proj.Snapshot().Sessions, "worker-sess")
	}, 2*time.Second, 5*time.Millisecond, "sessions.changed op must land in projector snapshot")
}

func TestSessionsRefreshWorkerLifecycle(t *testing.T) {
	dir := t.TempDir()
	store := core.NewSessionStore(dir)
	subs := testSubsystems()
	subs.sessionStore = store
	subs.projectDir = dir
	app := &App{subs: subs}

	proj := chat.NewProjector(newChatFixedClock())
	ca := newChatActions(app, chatSyncRunner{}, nil, proj, newChatFixedClock(), dir)
	published := make(chan []chat.SessionEntryMeta, 32)
	ca.onSessionsPublished = func(list []chat.SessionEntryMeta) {
		select {
		case published <- list:
		default:
		}
	}

	ca.startSessionsWorker()
	ca.startSessionsWorker() // idempotent single-flight start
	for i := 0; i < 50; i++ {
		ca.requestSessionsRefresh()
		require.LessOrEqual(t, len(ca.sessionsReqCh), 1, "sessions refresh requests must coalesce into cap-1 channel")
	}

	// Initial publish arrives with non-nil (possibly empty) list.
	select {
	case got := <-published:
		require.NotNil(t, got)
	case <-time.After(3 * time.Second):
		t.Fatal("sessions worker never published initial snapshot")
	}

	// Write a session file and refresh; worker publishes updated sessions.changed.
	writeOtherSessionFile(t, dir, "worker-sess", "hello worker")
	ca.requestSessionsRefresh()
	waitForWorkerSessionPublished(t, published)
	assertWorkerSessionInProjector(t, proj)

	ca.shutdown()
	require.True(t, ca.closing.Load())
	require.True(t, isChanClosed(ca.sessionsDoneCh), "sessionsDoneCh closed after shutdown")
	ca.shutdown()               // idempotent, must not deadlock
	ca.requestSessionsRefresh() // safe no-op after shutdown
}
