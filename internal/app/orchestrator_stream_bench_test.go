// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bytes"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

// streamCountTerminal is a race-safe tui.Terminal that counts written bytes
// and CSI 3J scrollback wipes without retaining them (for benchmarks), or
// optionally retains every write chunk unbounded for TermEmulator replay.
type streamCountTerminal struct {
	w, h        int
	capture     bool
	bytes       atomic.Int64
	wipes3J     atomic.Int64
	mu          sync.Mutex
	chunks      []string
	onInput     func(string)
	onResize    func()
	stoppedFlag bool
}

func (t *streamCountTerminal) Start(onInput func(string), onResize func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.onInput = onInput
	t.onResize = onResize
}

func (t *streamCountTerminal) Stop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.stoppedFlag = true
}

func (t *streamCountTerminal) Write(p []byte) (int, error) {
	n := len(p)
	t.bytes.Add(int64(n))
	t.wipes3J.Add(int64(bytes.Count(p, []byte("\x1b[3J"))))
	if t.capture {
		t.mu.Lock()
		t.chunks = append(t.chunks, string(p))
		t.mu.Unlock()
	}
	return n, nil
}

func (t *streamCountTerminal) WriteString(s string) {
	_, _ = t.Write([]byte(s))
}

func (t *streamCountTerminal) Size() (int, int)        { return t.w, t.h }
func (t *streamCountTerminal) SetRaw() (func(), error) { return func() {}, nil }
func (t *streamCountTerminal) HideCursor()             {}
func (t *streamCountTerminal) ShowCursor()             {}
func (t *streamCountTerminal) ClearScreen()            {}
func (t *streamCountTerminal) SetTitle(string)         {}

// snapshotChunks returns a copy of all captured write chunks so far.
func (t *streamCountTerminal) snapshotChunks() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.chunks...)
}

// streamBenchFixture wires the real ChatViewport + TUI + compositor + App
// handlers with production component ordering (children added before Start so
// off-screen tool scrollback resync wiring matches production).
type streamBenchFixture struct {
	app    *App
	engine *tui.TUI
	term   *streamCountTerminal
	chat   *tui.ChatViewport
	w, h   int
}

func newStreamBenchFixture(tb testing.TB, w, h, prefillLines int, capture bool) *streamBenchFixture {
	tb.Helper()
	term := &streamCountTerminal{w: w, h: h, capture: capture}
	engine := tui.NewTUI(term)

	chat := tui.NewChatViewport()
	inp := tui.NewEditor()
	header := tui.NewHeader("goa", "test")
	footer := tui.NewFooter()
	chrome := tui.NewSteeringChrome()

	subs := testSubsystems()
	subs.chat = chat
	subs.inputEditor = inp
	subs.footer = footer
	subs.steeringChrome = chrome
	subs.statusMsg.SetOnFrameChange(func() { chat.InvalidateRunningToolWidgets() })
	subs.tuiEngine = engine
	subs.sessionStore = nil

	engine.AddChild(header)
	engine.AddChild(chat)
	engine.AddChild(tui.NewToolLiveStrip(chat))
	engine.AddChild(subs.statusMsg)
	engine.AddChild(chrome)
	engine.AddChild(inp)
	engine.AddChild(footer)
	inp.SetTUI(engine)
	engine.SetFocus(inp)

	if err := engine.Start(); err != nil {
		tb.Fatalf("engine Start: %v", err)
	}
	tb.Cleanup(func() { engine.Stop() })

	app := New(subs)
	app.attachOrchView(newFakeOrchSource())

	// Prefill realistic transcript lines (markdown, CJK, emoji) so the
	// transcript overflows the viewport and scrollback watermark is non-zero.
	for i := 0; i < prefillLines; i++ {
		chat.AddSystemMessage(fmt.Sprintf("prefill-%03d 系统状态 **ok** 测试 ✅ line content", i))
	}
	engine.RenderNow()
	engine.RenderNow()

	return &streamBenchFixture{app: app, engine: engine, term: term, chat: chat, w: w, h: h}
}

// applyViewEvent routes one neutral event through production handleOrchViewEvent
// on the TUI command loop via a.apply, matching the forwarder drain path.
func (f *streamBenchFixture) applyViewEvent(ne orchpanel.AgentViewEvent) {
	f.app.apply(func() { f.app.handleOrchViewEvent(ne) })
}

func getProcessCPUSeconds() (float64, error) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, err
	}
	u := time.Duration(ru.Utime.Sec)*time.Second + time.Duration(ru.Utime.Usec)*time.Microsecond
	s := time.Duration(ru.Stime.Sec)*time.Second + time.Duration(ru.Stime.Usec)*time.Microsecond
	return (u + s).Seconds(), nil
}

// BenchmarkOrchestratorInterleavedStream measures process CPU and terminal
// byte rate over real RunLoops() (30 fps ticker) with a prefilled 153x45
// transcript and 2/3 interleaved agent streams at production rates.
func BenchmarkOrchestratorInterleavedStream(b *testing.B) {
	cases := []struct {
		name  string
		ids   []string
		roles []string
		rate  int // total events per second
	}{
		{name: "single_80", ids: []string{"agent-a"}, roles: []string{"coder"}, rate: 80},
		{name: "agents2_80", ids: []string{"agent-a", "agent-b"}, roles: []string{"coder", "reviewer"}, rate: 80},
		{name: "agents3_180", ids: []string{"agent-a", "agent-b", "agent-c"}, roles: []string{"coder", "reviewer", "executor"}, rate: 180},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			runStreamBenchCase(b, tc.ids, tc.roles, tc.rate)
		})
	}
}

func runStreamBenchCase(b *testing.B, ids, roles []string, rate int) {
	b.Helper()
	f := newStreamBenchFixture(b, 153, 45, 300, false)
	f.engine.RunLoops()

	// Register agents before starting the timed measurement window.
	for i, id := range ids {
		ev := orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: id, Role: roles[i], Model: "bench-m",
			Payload: map[string]any{"task": "benchmark stream"}}
		ne, ok := translateOrchEvent(ev)
		if ok {
			f.applyViewEvent(ne)
		}
	}
	f.engine.ApplySync(func() {})
	// Let initial append frames flush before zeroing counters.
	time.Sleep(100 * time.Millisecond)
	f.term.bytes.Store(0)
	f.term.wipes3J.Store(0)

	window := time.Duration(b.N) * time.Second
	interval := time.Second / time.Duration(rate)
	totalEvents := rate * int(window/time.Second)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	cpuStart, err := getProcessCPUSeconds()
	if err != nil {
		b.Fatalf("getrusage start: %v", err)
	}
	wallStart := time.Now()

	for n := 0; n < totalEvents; n++ {
		agentIdx := n % len(ids)
		id := ids[agentIdx]
		role := roles[agentIdx]
		text := fmt.Sprintf("orch-%c-t%03d planning architecture and checking edge cases now ", 'a'+agentIdx, n)
		ne := orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: id, Role: role, Text: text, IsDelta: true}
		f.applyViewEvent(ne)
		if n+1 < totalEvents {
			<-ticker.C
		}
	}

	// Barrier: ensure every queued command has executed on commandLoop,
	// then allow at least one more 33ms render tick for the tail.
	f.engine.ApplySync(func() {})
	time.Sleep(100 * time.Millisecond)
	wallSec := time.Since(wallStart).Seconds()
	cpuEnd, err := getProcessCPUSeconds()
	if err != nil {
		b.Fatalf("getrusage end: %v", err)
	}

	cpuPct := (cpuEnd - cpuStart) / wallSec * 100
	termKBs := float64(f.term.bytes.Load()) / 1024.0 / wallSec
	wipes := float64(f.term.wipes3J.Load())
	b.ReportMetric(cpuPct, "cpu_pct")
	b.ReportMetric(termKBs, "term_kb_s")
	b.ReportMetric(wipes, "esc_3j_count")
}
