// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/stretchr/testify/require"
)

type capturedResumeStream struct {
	messages  []provider.Message
	sessionID string
	baseURL   string
	modelID   string
}

type capturingResumeProvider struct {
	api provider.Api

	mu    sync.Mutex
	calls []capturedResumeStream
}

func (p *capturingResumeProvider) API() provider.Api { return p.api }

func (p *capturingResumeProvider) Stream(model provider.Model, ctx provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	msgs := append([]provider.Message(nil), ctx.Messages...)
	p.mu.Lock()
	p.calls = append(p.calls, capturedResumeStream{
		messages:  msgs,
		sessionID: opts.SessionID,
		baseURL:   model.BaseURL,
		modelID:   model.ID,
	})
	p.mu.Unlock()

	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: "mock resume reply"})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0, Content: "mock resume reply"})
		result.End(&provider.AssistantMessage{
			Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "mock resume reply"}},
			StopReason: provider.StopReasonEndTurn,
		})
	}()
	return result, nil
}

func (p *capturingResumeProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.BuildSimpleOptions(model, opts))
}

func (p *capturingResumeProvider) snapshotCalls() []capturedResumeStream {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]capturedResumeStream(nil), p.calls...)
}

func (c capturedResumeStream) text(t *testing.T) string {
	t.Helper()
	b, err := json.Marshal(c.messages)
	require.NoError(t, err)
	return string(b)
}

func seedHeadlessPriorSession(t *testing.T, projectDir string) {
	t.Helper()
	base := time.Now().Add(-time.Hour).Truncate(time.Second)
	seedResumeSessionAt(t, projectDir, "headless-prior", base, nil,
		core.ModelSelectedMarker(core.ModelMarkerSourceStart, "prov-a", "model-a"),
		agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.User, Text: "EARLIERUSERQMARK"},
		agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "EARLIERASSISTANTAMARK"},
		agentic.OutputEvent{Type: agentic.EventEnd},
	)
}

func assertPriorTurnsPrecedePrompt(t *testing.T, reqText string) {
	t.Helper()
	iQ := strings.Index(reqText, "EARLIERUSERQMARK")
	iA := strings.Index(reqText, "EARLIERASSISTANTAMARK")
	iNew := strings.Index(reqText, "NEWPROMPTMARK")
	require.NotEqual(t, -1, iQ, "prior user turn missing from request")
	require.NotEqual(t, -1, iA, "prior assistant turn missing from request")
	require.NotEqual(t, -1, iNew, "new prompt missing from request")
	require.Less(t, iQ, iNew, "prior user turn must precede new prompt")
	require.Less(t, iA, iNew, "prior assistant turn must precede new prompt")
}

func TestHeadlessApp_ResumeRestoresContextBeforePrompt(t *testing.T) {
	cases := []struct {
		name             string
		keepModel        bool
		wantHostFragment string
		wantProviderID   string
	}{
		{"adopts recorded model by default", false, "prov-a.invalid", "prov-a"},
		{"explicit model override kept", true, "prov-b.invalid", "prov-b"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			projectDir := t.TempDir()
			seedHeadlessPriorSession(t, projectDir)

			rc := newResumeTestConfig(t, projectDir)
			mp := &capturingResumeProvider{api: rc.api}
			provider.RegisterApiProvider(mp)

			opts := RuntimeOptions{Resume: true, ResumeKeepModel: tc.keepModel, PromptArg: "NEWPROMPTMARK", Plain: true}
			subs := InitSubsystems(rc.cfg, rc.loader, projectDir, opts)
			t.Cleanup(func() {
				_ = subs.agentMgr.StopSession()
				_ = subs.sessionStore.Close()
			})

			var out, notice bytes.Buffer
			app := NewHeadlessApp(subs, opts, newPlainRenderer(&out), autoConfirmStrategy{})
			app.noticeWriter = &notice
			require.Equal(t, headlessExitOK, app.Run(), "headless output: %s", out.String())

			calls := mp.snapshotCalls()
			require.NotEmpty(t, calls)
			first := calls[0]
			assertPriorTurnsPrecedePrompt(t, first.text(t))
			require.Equal(t, "headless-prior", first.sessionID)
			require.Equal(t, "headless-prior", subs.sessionStore.SessionID())
			require.Contains(t, first.baseURL, tc.wantHostFragment)
			pCfg, _ := subs.providerMgr.Active()
			require.NotNil(t, pCfg)
			require.Equal(t, tc.wantProviderID, pCfg.ID)
			require.NotContains(t, out.String(), "EARLIERASSISTANTAMARK", "must not replay old transcript to headless stdout")
			require.Contains(t, notice.String(), "headless-prior")
		})
	}
}

func TestHeadlessApp_ResumeNoPriorSessionFailsWithoutCallingModel(t *testing.T) {
	projectDir := t.TempDir()
	seedResumeSessionAt(t, projectDir, "empty-startup", time.Now(), nil,
		core.ModelSelectedMarker(core.ModelMarkerSourceStart, "prov-b", "model-b"),
	)

	rc := newResumeTestConfig(t, projectDir)
	mp := &capturingResumeProvider{api: rc.api}
	provider.RegisterApiProvider(mp)

	opts := RuntimeOptions{Resume: true, PromptArg: "prompt that must never reach model", Plain: true}
	subs := InitSubsystems(rc.cfg, rc.loader, projectDir, opts)
	t.Cleanup(func() {
		_ = subs.agentMgr.StopSession()
		_ = subs.sessionStore.Close()
	})

	var out bytes.Buffer
	app := NewHeadlessApp(subs, opts, newPlainRenderer(&out), autoConfirmStrategy{})
	require.Equal(t, headlessExitConfigError, app.Run(), "out=%s", out.String())
	require.Empty(t, mp.snapshotCalls(), "model must not be called when nothing can be resumed")
	require.Contains(t, strings.ToLower(out.String()), "no previous session")
	require.NotContains(t, out.String(), "mock resume reply")
}
