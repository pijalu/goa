// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal"
	agentprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
	"github.com/stretchr/testify/require"
)

// chatSyncRunner runs command-loop closures inline. Use ONLY in tests that do
// not start background tickers (chatTap ticker posts via runner.Apply).
type chatSyncRunner struct{}

func (chatSyncRunner) Apply(fn func())     { fn() }
func (chatSyncRunner) ApplySync(fn func()) { fn() }

type chatFixedClock struct {
	mu  sync.Mutex
	now time.Time
}

func newChatFixedClock() *chatFixedClock {
	return &chatFixedClock{now: time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)}
}

func (c *chatFixedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *chatFixedClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *chatFixedClock) After(d time.Duration) <-chan time.Time {
	return time.After(d)
}

// chatOpRecorder is a mutex-guarded chat.OpPublisher recording exact ops.
type chatOpRecorder struct {
	mu  sync.Mutex
	ops []chat.Op
}

func (r *chatOpRecorder) Emit(ops []chat.Op) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, op := range ops {
		cp := op
		if op.Data != nil {
			cp.Data = append([]byte(nil), op.Data...)
		}
		r.ops = append(r.ops, cp)
	}
}

func (r *chatOpRecorder) all() []chat.Op {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]chat.Op, len(r.ops))
	copy(out, r.ops)
	return out
}

func validChatTestCID(n int) string {
	return fmt.Sprintf("ci_%032x", n)
}

func newChatTestLoopEngine(t *testing.T) *tui.TUI {
	t.Helper()
	engine := tui.NewTUI(webui.NewVirtualTerminal(100, 30))
	engine.RunCommandLoop()
	t.Cleanup(engine.Stop)
	return engine
}

func newChatTestAgentManager(t *testing.T, dir string) (*core.AgentManager, *core.SessionStore, *config.Config) {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	cfg := &config.Config{}
	store := core.NewSessionStore(dir)
	state := core.NewSessionState(internal.ModeState{Major: internal.MajorCoder, Autonomy: internal.AutonomyConfirm})
	bus := event.MakeBus(64, 64, 64, 64)
	am := core.NewAgentManager(cfg, store, nil, state, bus, dir)
	t.Cleanup(func() { _ = am.StopSession() })
	return am, store, cfg
}

var chatBlockingAPICounter atomic.Uint64

type chatBlockingProvider struct {
	api       agentprovider.Api
	started   chan struct{}
	release   chan struct{}
	startOnce sync.Once
	endOnce   sync.Once
}

func (p *chatBlockingProvider) API() agentprovider.Api { return p.api }

func (p *chatBlockingProvider) Stream(_ agentprovider.Model, _ agentprovider.Context, _ agentprovider.StreamOptions) (*agentprovider.AssistantMessageEventStream, error) {
	out := agentprovider.NewAssistantMessageEventStream(64)
	p.startOnce.Do(func() { close(p.started) })
	go func() {
		<-p.release
		out.Push(agentprovider.AssistantMessageEvent{Type: agentprovider.EventTextStart, ContentIndex: 0})
		out.Push(agentprovider.AssistantMessageEvent{Type: agentprovider.EventTextDelta, ContentIndex: 0, Delta: "ok"})
		out.Push(agentprovider.AssistantMessageEvent{Type: agentprovider.EventTextEnd, ContentIndex: 0})
		out.End(&agentprovider.AssistantMessage{
			Content:    []agentprovider.ContentBlock{{Type: agentprovider.ContentBlockText, Text: "ok"}},
			StopReason: agentprovider.StopReasonEndTurn,
		})
	}()
	return out, nil
}

func (p *chatBlockingProvider) StreamSimple(m agentprovider.Model, ctx agentprovider.Context, opts agentprovider.SimpleStreamOptions) (*agentprovider.AssistantMessageEventStream, error) {
	return p.Stream(m, ctx, agentprovider.BuildSimpleOptions(m, opts))
}

func (p *chatBlockingProvider) unblock() {
	p.endOnce.Do(func() { close(p.release) })
}

// startChatBlockingTurn starts a session on am with a channel-blocked provider
// and blocks until the model stream is in flight (am.IsBusy() == true).
func startChatBlockingTurn(t *testing.T, am *core.AgentManager, cfg *config.Config) *chatBlockingProvider {
	t.Helper()
	bp := &chatBlockingProvider{
		api:     agentprovider.Api(fmt.Sprintf("chat-p5-block-%d", chatBlockingAPICounter.Add(1))),
		started: make(chan struct{}),
		release: make(chan struct{}),
	}
	agentprovider.RegisterApiProvider(bp)
	t.Cleanup(func() {
		bp.unblock()
		_ = am.StopSession()
		require.Eventually(t, func() bool { return !am.IsBusy() }, 3*time.Second, 5*time.Millisecond, "turn still busy after release")
	})
	mdl := agentprovider.Model{ID: "chat-test-model", Name: "chat-test-model", Api: bp.api, Provider: agentprovider.ProviderCustom}
	_, err := am.StartSession(mdl, agentprovider.StreamOptions{}, "sys", nil, cfg)
	require.NoError(t, err, "StartSession")
	require.NoError(t, am.SendUserInput("start blocking turn"), "SendUserInput")
	select {
	case <-bp.started:
	case <-time.After(3 * time.Second):
		t.Fatal("blocking provider stream never started")
	}
	require.True(t, am.IsBusy(), "expected agentMgr.IsBusy() after provider stream started")
	return bp
}

func ctxWithResultSink() context.Context {
	return chat.WithActionResultSink(context.Background())
}

func actionResultMap(t *testing.T, ctx context.Context) map[string]any {
	t.Helper()
	v, ok := chat.ActionResultFromContext(ctx)
	require.True(t, ok, "expected SetActionResult to populate result sink")
	m, ok := v.(map[string]any)
	require.True(t, ok, "expected map result, got %T", v)
	return m
}

func assertActionErr(t *testing.T, err error, wantCode string, wantStatus int) {
	t.Helper()
	require.Error(t, err)
	ack := chat.MapError(err)
	require.False(t, ack.OK)
	require.Equal(t, wantCode, ack.Code, "error code for %v", err)
	require.Equal(t, wantStatus, chat.HTTPStatusForCode(ack.Code), "HTTP status for code %s", ack.Code)
}

// newChatRTTestApp builds a real commandLoop + chat.Server runtime bound to a.
// Always pass a fresh subs (e.g. testSubsystems()) with projectDir set.
func newChatRTTestApp(t *testing.T, subs *subsystems) (*App, *chatAppRuntime) {
	t.Helper()
	if subs.projectDir == "" {
		subs.projectDir = t.TempDir()
	}
	if subs.terminal == nil {
		subs.terminal = webui.NewVirtualTerminal(100, 30)
	}
	engine := tui.NewTUI(subs.terminal)
	subs.tuiEngine = engine
	engine.RunCommandLoop()
	t.Cleanup(engine.Stop)

	subs.opts.Server = true
	rt, err := buildChatRuntime(subs, subs.opts, "127.0.0.1:0", webui.AuthConfig{Mode: webui.AuthNone}, nil)
	require.NoError(t, err, "buildChatRuntime")
	subs.chatRT = rt
	t.Cleanup(func() { rt.close("test done") })

	app := &App{subs: subs}
	rt.rebindApp(app)
	return app, rt
}

type chatSSEStream struct {
	cid    string
	events chan chat.Envelope
	done   chan struct{}
}

func newChatSSEServer(t *testing.T, srv *chat.Server) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.ServeSSE(w, r)
	}))
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
	})
	return ts
}

func openChatSSEStream(t *testing.T, ts *httptest.Server, cid string) *chatSSEStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/events?ci="+cid, nil)
	require.NoError(t, err)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err, "SSE connect")
	require.Equal(t, http.StatusOK, resp.StatusCode, "SSE status")

	st := &chatSSEStream{
		cid:    cid,
		events: make(chan chat.Envelope, 512),
		done:   make(chan struct{}),
	}
	t.Cleanup(func() {
		cancel()
		_ = resp.Body.Close()
		select {
		case <-st.done:
		case <-time.After(3 * time.Second):
			t.Errorf("SSE reader goroutine did not exit for %s", cid)
		}
	})
	go func() {
		defer close(st.done)
		defer close(st.events)
		readSSELoop(ctx, resp.Body, st.events)
	}()
	// Consume hello_ack + initial snapshot so callers start from a settled baseline.
	nextSSEEnvelope(t, st, func(e chat.Envelope) bool { return e.T == "chat.snapshot" }, 3*time.Second)
	return st
}

func flushSSEDataLines(ctx context.Context, dataLines *[]string, out chan<- chat.Envelope) {
	if len(*dataLines) == 0 {
		return
	}
	raw := strings.Join(*dataLines, "\n")
	*dataLines = nil
	var env chat.Envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return
	}
	select {
	case out <- env:
	case <-ctx.Done():
	}
}

func readSSELoop(ctx context.Context, body io.Reader, out chan<- chat.Envelope) {
	br := bufio.NewReaderSize(body, 64*1024)
	var dataLines []string
	for {
		line, err := br.ReadString('\n')
		trimmed := strings.TrimRight(line, "\r\n")
		if strings.TrimSpace(trimmed) == "" {
			flushSSEDataLines(ctx, &dataLines, out)
			if err != nil {
				return
			}
			continue
		}
		if strings.HasPrefix(trimmed, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(trimmed, "data:")))
		}
		if err != nil {
			return
		}
	}
}

func nextSSEEnvelope(t *testing.T, st *chatSSEStream, pred func(chat.Envelope) bool, timeout time.Duration) chat.Envelope {
	t.Helper()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case e, ok := <-st.events:
			if !ok {
				t.Fatalf("SSE stream %s closed unexpectedly", st.cid)
			}
			if pred(e) {
				return e
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for SSE envelope on %s", st.cid)
		}
	}
}

// emitSSEBarrier emits a unique notice op so that once every SSE client has
// observed it, all wire ops emitted before it are guaranteed to have arrived.
func emitSSEBarrier(t *testing.T, proj *chat.Projector, marker string) {
	t.Helper()
	proj.Emit([]chat.Op{{
		Op:   chat.OpNotice,
		Data: mustRawJSON(map[string]any{"level": "info", "text": marker}),
	}})
}

func sseOpsUntilNotice(t *testing.T, st *chatSSEStream, marker string) []chat.Op {
	t.Helper()
	var ops []chat.Op
	nextSSEEnvelope(t, st, func(e chat.Envelope) bool {
		if e.T != chat.TypeChatEvents {
			return false
		}
		matched := false
		for _, op := range e.Ops {
			ops = append(ops, op)
			if op.Op == chat.OpNotice && opTextEquals(op.Data, marker) {
				matched = true
			}
		}
		return matched
	}, 3*time.Second)
	// Strip the trailing barrier notice itself (and any ops after it in the envelope).
	out := make([]chat.Op, 0, len(ops))
	for _, op := range ops {
		if op.Op == chat.OpNotice && opTextEquals(op.Data, marker) {
			break
		}
		out = append(out, op)
	}
	return out
}

func opTextEquals(raw json.RawMessage, want string) bool {
	var d struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return false
	}
	return d.Text == want
}
