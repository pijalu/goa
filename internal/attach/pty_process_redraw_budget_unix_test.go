//go:build unix

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package attach

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
	"github.com/pijalu/goa/internal/webui"
	"github.com/pijalu/goa/tui"
)

// Real-process redraw-budget + parity gate: a compiled `goa server` process
// AND compiled `goa attach` processes run inside real pseudo-terminals. Raw
// bytes emitted by `goa attach` on its PTY are decoded by tui.TermEmulator and
// compared (visible cells, caret, native scrollback) with the server's own
// cell plane reconstructed from a second cells WebSocket. Steady-state
// streaming and spinner phases must emit zero \x1b[2J and bounded row repaints.

var (
	procAttachBinOnce sync.Once
	procAttachBinPath string
	procAttachBinErr  error
)

func processAttachBinary(t *testing.T) string {
	t.Helper()
	procAttachBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "goa-proc-pty-bin")
		if err != nil {
			procAttachBinErr = err
			return
		}
		path := filepath.Join(dir, "goa")
		cmd := exec.Command("go", "build", "-o", path, "../../cmd/goa")
		if out, err := cmd.CombinedOutput(); err != nil {
			procAttachBinErr = fmt.Errorf("go build goa: %v\n%s", err, out)
			return
		}
		procAttachBinPath = path
	})
	if procAttachBinErr != nil {
		t.Fatalf("%v", procAttachBinErr)
	}
	return procAttachBinPath
}

// ---------------------------------------------------------------------------
// Deterministic OpenAI-compatible SSE mock LLM (pure Go, no python needed).
// ---------------------------------------------------------------------------

type mockLLMState struct {
	requests  atomic.Int32
	completed atomic.Int32
}

func (m *mockLLMState) serveHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"mock-chat","object":"model"}]}`+"\n")
		return
	}
	_, _ = io.ReadAll(r.Body)
	call := m.requests.Add(1)
	flusher, _ := w.(http.Flusher)
	lines := 46
	if call >= 2 {
		lines = 96
	}
	m.streamLines(r.Context(), w, flusher, lines)
	m.completed.Add(1)
}

func (m *mockLLMState) streamLines(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, lines int) {
	writeSSEChunk(w, flusher, map[string]any{"content": "STREAM-BEGIN\n"})
	for i := 0; i < lines; i++ {
		select {
		case <-ctx.Done():
			return
		case <-time.After(6 * time.Millisecond):
		}
		// Distinct tokens per chunk so Goa loop-detector never mistakes the
		// synthetic stream for a model repetition loop.
		txt := fmt.Sprintf("stream-%03d token-%x-%x detail-%x-%d payload-%x\n", i, i*2654435761, i*40503+11, i*1234567+9, i*i+31, i*987654321)
		writeSSEChunk(w, flusher, map[string]any{"content": txt})
	}
	writeSSEStop(w, flusher)
}

func writeSSEChunk(w http.ResponseWriter, flusher http.Flusher, delta map[string]any) {
	ev := map[string]any{
		"id": "chatcmpl-mock", "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": "mock-chat",
		"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": nil}},
	}
	b, _ := json.Marshal(ev)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	if flusher != nil {
		flusher.Flush()
	}
}

func writeSSEStop(w http.ResponseWriter, flusher http.Flusher) {
	stop := map[string]any{
		"id": "chatcmpl-mock", "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": "mock-chat",
		"choices": []map[string]any{{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"}},
	}
	usage := map[string]any{
		"id": "chatcmpl-mock", "object": "chat.completion.chunk", "created": time.Now().Unix(), "model": "mock-chat",
		"choices": []any{}, "usage": map[string]any{"prompt_tokens": 50, "completion_tokens": 120, "total_tokens": 170},
	}
	b1, _ := json.Marshal(stop)
	b2, _ := json.Marshal(usage)
	_, _ = fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", b1, b2)
	if flusher != nil {
		flusher.Flush()
	}
}

// ---------------------------------------------------------------------------
// Process management helpers (always kill process group + reap on cleanup).
// ---------------------------------------------------------------------------

type unixProc struct {
	cmd      *exec.Cmd
	master   *os.File
	done     chan struct{}
	killOnce sync.Once
	mu       sync.Mutex
	log      strings.Builder
}

func (p *unixProc) drainLog() {
	buf := make([]byte, 16384)
	for {
		n, err := p.master.Read(buf)
		if n > 0 {
			p.mu.Lock()
			p.log.Write(buf[:n])
			p.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (p *unixProc) killGroup() {
	p.killOnce.Do(func() {
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		_ = p.cmd.Process.Kill()
		_ = p.master.Close()
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
		}
	})
}

func (p *unixProc) tail() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := p.log.String()
	if len(s) > 1200 {
		s = s[len(s)-1200:]
	}
	return s
}

func cleanGoaServerEnv(homeDir, osHome string) []string {
	var out []string
	for _, kv := range os.Environ() {
		k := strings.ToUpper(strings.SplitN(kv, "=", 2)[0])
		if strings.HasPrefix(k, "GOA_") || k == "HTTP_PROXY" || k == "HTTPS_PROXY" || k == "ALL_PROXY" {
			continue
		}
		out = append(out, kv)
	}
	return append(out,
		"HOME="+osHome, "GOA_HOME="+homeDir,
		"GOA_ACTIVE_PROVIDER=mock", "GOA_ACTIVE_MODEL=mock-chat", "TERM=xterm-256color",
	)
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func writeGoaServerConfigs(t *testing.T, mockEndpoint string) (projDir, homeDir, osHome string) {
	t.Helper()
	root := t.TempDir()
	projDir = filepath.Join(root, "proj")
	homeDir = filepath.Join(root, "goa-home")
	osHome = filepath.Join(root, "os-home")
	for _, d := range []string{filepath.Join(projDir, ".goa"), filepath.Join(homeDir, ".goa"), osHome} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	providers := []map[string]any{{
		"id": "mock", "name": "Mock", "endpoint": mockEndpoint, "api_key": "mock-key", "preferred": true,
	}}
	models := []map[string]any{{
		"id": "mock-chat", "provider": "mock", "model": "mock-chat", "thinking_level": "off",
	}}
	cfg := map[string]any{
		"active_provider": "mock", "active_model": "mock-chat",
		"providers": providers, "models": models,
		"memory":          map[string]any{"enabled": false},
		"telegram":        map[string]any{"enabled": false},
		"thinking_levels": map[string]any{"default": "off", "main_agent": "off", "companion": "off", "planner": "off", "coder": "off"},
		"execution":       map[string]any{"mode": "yolo"},
		"server":          map[string]any{"ui": "cells"},
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	for _, p := range []string{filepath.Join(projDir, ".goa", "config.yaml"), filepath.Join(homeDir, ".goa", "config.yaml")} {
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatalf("write config: %v", err)
		}
	}
	return projDir, homeDir, osHome
}

func startRealGoaServer(t *testing.T, binary, mockEndpoint string) (*unixProc, string, string) {
	t.Helper()
	projDir, homeDir, osHome := writeGoaServerConfigs(t, mockEndpoint)
	addr := fmt.Sprintf("127.0.0.1:%d", freeLoopbackPort(t))
	cmd := exec.Command(binary, "server", "--server-addr", addr, "--server-cells")
	cmd.Dir = projDir
	cmd.Env = cleanGoaServerEnv(homeDir, osHome)
	// pty.StartWithSize sets Setsid+Setctty: process is session/pgrp leader
	// (PGID == PID), so kill(-pid) below still reaps its whole group.
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 100, Rows: 30})
	if err != nil {
		t.Fatalf("pty start goa server: %v", err)
	}
	p := &unixProc{cmd: cmd, master: ptmx, done: make(chan struct{})}
	t.Cleanup(p.killGroup)
	go p.drainLog()
	go func() { _ = cmd.Wait(); close(p.done) }()

	base := "http://" + addr
	session := waitHealthSession(t, base)
	return p, base, session
}

func waitHealthSession(t *testing.T, base string) string {
	t.Helper()
	client := &http.Client{Timeout: time.Second}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		if id := fetchHealthSession(client, base); id != "" {
			return id
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("goa server at %s never became healthy", base)
	return ""
}

func fetchHealthSession(client *http.Client, base string) string {
	resp, err := client.Get(base + "/healthz")
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var body struct {
		Session string `json:"session"`
	}
	if json.NewDecoder(resp.Body).Decode(&body) != nil {
		return ""
	}
	return body.Session
}

// ---------------------------------------------------------------------------
// Server cells-plane mirror: reconstructs server screen + transcript from wire.
// ---------------------------------------------------------------------------

type serverGridMirror struct {
	mu     sync.Mutex
	cols   int
	rows   int
	grid   []string
	sb     map[int]string
	sbMark int
	cur    webui.Cursor
	frames int
	codec  *webui.FrameCodec
}

func newServerGridMirror(base, session string) (*serverGridMirror, func(), error) {
	wsBase := "ws" + strings.TrimPrefix(base, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsBase+"/ws?s="+session+"&plane=cells", nil)
	if err != nil {
		return nil, nil, err
	}
	m := &serverGridMirror{
		sb: make(map[int]string), sbMark: -1, codec: webui.NewFrameCodec(),
	}
	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			m.consume(data)
		}
	}()
	return m, func() { _ = conn.Close() }, nil
}

func (m *serverGridMirror) consume(data []byte) {
	var probe struct {
		T string `json:"t"`
	}
	if json.Unmarshal(data, &probe) != nil {
		return
	}
	switch probe.T {
	case webui.MsgFrame:
		if f, err := m.codec.DecodeFrame(data); err == nil && f != nil {
			m.applyFrame(f)
		}
	case webui.MsgScrollback:
		if _, b, err := m.codec.DecodeScrollback(data); err == nil {
			m.applyBatch(b)
		}
	}
}

func (m *serverGridMirror) applyFrame(f *webui.Frame) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cols = f.Cols
	if f.Rows > 0 && f.Rows != m.rows {
		g := make([]string, f.Rows)
		copy(g, m.grid)
		m.grid = g
		m.rows = f.Rows
	}
	for _, rp := range f.Patches {
		if rp.Row >= 0 && rp.Row < len(m.grid) {
			m.grid[rp.Row] = webui.RunsText(rp.Runs)
		}
	}
	m.cur = f.Cursor
	m.frames++
}

func (m *serverGridMirror) applyBatch(b webui.TranscriptBatch) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b.Replace {
		m.sb = make(map[int]string)
		m.sbMark = -1
	}
	for _, rp := range b.Rows {
		if m.sbMark >= 0 && rp.Row < m.sbMark {
			continue
		}
		m.sb[rp.Row] = webui.RunsText(rp.Runs)
		m.sbMark = rp.Row + 1
	}
}

func (m *serverGridMirror) sizeAndFrames() (int, int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cols, m.rows, m.frames
}

func (m *serverGridMirror) sbTextsLocked() []string {
	keys := make([]int, 0, len(m.sb))
	for k := range m.sb {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = strings.TrimRight(m.sb[k], " ")
	}
	return out
}

func emuScrollTrimmed(emu *tui.TermEmulator) []string {
	sb := emu.ScrollbackCells()
	out := make([]string, len(sb))
	for i, row := range sb {
		out[i] = strings.TrimRight(emuCellText(row), " ")
	}
	return out
}

func equalTextSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (m *serverGridMirror) matches(emu *tui.TermEmulator) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	ew, eh := emu.Size()
	if ew != m.cols || eh != m.rows || eh != len(m.grid) {
		return false
	}
	for r := 0; r < eh; r++ {
		if strings.TrimRight(emuCellText(emu.Cells(r)), " ") != strings.TrimRight(m.grid[r], " ") {
			return false
		}
	}
	if !equalTextSlices(m.sbTextsLocked(), emuScrollTrimmed(emu)) {
		return false
	}
	er, ec := emu.Cursor()
	return er == m.cur.Row && ec == m.cur.Col && emu.CursorVisible() == m.cur.Visible
}

func (m *serverGridMirror) dump() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return "server grid:\n" + strings.Join(m.grid, "\n") + "\nserver sb lines: " + fmt.Sprint(len(m.sb))
}

// ---------------------------------------------------------------------------
// Real `goa attach` process inside a PTY, decoded by TermEmulator.
// ---------------------------------------------------------------------------

type procAttachClient struct {
	label  string
	proc   *unixProc
	mu     sync.Mutex
	raw    strings.Builder
	emu    *tui.TermEmulator
	exited chan error
}

func startRealGoaAttach(t *testing.T, binary, serverURL, session string, cols, rows int, label string) *procAttachClient {
	t.Helper()
	home := t.TempDir()
	cmd := exec.Command(binary, "attach", "--server", serverURL, "--session", session, "--plane", "cells")
	cmd.Env = append(os.Environ(), "GOA_HOME="+filepath.Join(home, ".goa"), "HOME="+home, "TERM=xterm-256color")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		t.Fatalf("pty start %s: %v", label, err)
	}
	emu := tui.NewTermEmulator(rows, cols)
	emu.SetScrollbackStorage(true)
	p := &unixProc{cmd: cmd, master: ptmx, done: make(chan struct{})}
	c := &procAttachClient{label: label, proc: p, emu: emu, exited: make(chan error, 1)}
	t.Cleanup(p.killGroup)
	go c.drain()
	go func() { c.exited <- cmd.Wait(); close(p.done) }()
	return c
}

func (c *procAttachClient) drain() {
	buf := make([]byte, 32768)
	for {
		n, err := c.proc.master.Read(buf)
		if n > 0 {
			c.mu.Lock()
			s := string(buf[:n])
			c.emu.Process(s)
			c.raw.WriteString(s)
			c.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (c *procAttachClient) rawLen() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.raw.Len()
}

func (c *procAttachClient) rawSince(off int) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.raw.String()
	if off > len(s) {
		return ""
	}
	return s[off:]
}

func (c *procAttachClient) matchesMirror(m *serverGridMirror) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return m.matches(c.emu)
}

func (c *procAttachClient) resizePTY(cols, rows int) {
	_ = pty.Setsize(c.proc.master, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	c.mu.Lock()
	c.emu.Resize(cols, rows)
	c.mu.Unlock()
}

func (c *procAttachClient) send(s string) error {
	_, err := io.WriteString(c.proc.master, s)
	return err
}

// ---------------------------------------------------------------------------
// Parity waiting and budget assertion helpers.
// ---------------------------------------------------------------------------

func waitConsecutive(cond func() bool, need int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	streak := 0
	for time.Now().Before(deadline) {
		if cond() {
			streak++
			if streak >= need {
				return true
			}
		} else {
			streak = 0
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func allParityCond(m *serverGridMirror, clients ...*procAttachClient) func() bool {
	return func() bool {
		for _, c := range clients {
			if !c.matchesMirror(m) {
				return false
			}
		}
		return true
	}
}

func requireParity(t *testing.T, label string, m *serverGridMirror, clients ...*procAttachClient) {
	t.Helper()
	if waitConsecutive(allParityCond(m, clients...), 5, 15*time.Second) {
		return
	}
	for _, c := range clients {
		c.mu.Lock()
		_, rows := c.emu.Size()
		var sb strings.Builder
		for r := 0; r < rows; r++ {
			fmt.Fprintf(&sb, "%2d %q\n", r, emuCellText(c.emu.Cells(r)))
		}
		c.mu.Unlock()
		m.mu.Lock()
		diffDetail := describeMirrorDiff(c.emu, m.grid, m.sbTextsLocked())
		m.mu.Unlock()
		t.Errorf("phase %q: %s never matched server mirror\n%s\nclient screen:\n%s\nmirror:\n%s\nRAW TAIL: %q",
			label, c.label, diffDetail, sb.String(), m.dump(), tailOf(c.rawSince(0), 2000))
	}
	t.Fatalf("phase %q parity failed", label)
}

func describeMirrorDiff(emu *tui.TermEmulator, grid []string, sbTexts []string) string {
	var out strings.Builder
	appendScreenDiff(&out, emu, grid)
	appendScrollDiff(&out, emu, sbTexts)
	return out.String()
}

func appendScreenDiff(out *strings.Builder, emu *tui.TermEmulator, grid []string) {
	_, eh := emu.Size()
	for r := 0; r < eh && r < len(grid); r++ {
		got := strings.TrimRight(emuCellText(emu.Cells(r)), " ")
		want := strings.TrimRight(grid[r], " ")
		if got != want {
			fmt.Fprintf(out, "screen row %d: wantLen=%d gotLen=%d want=%q got=%q\n", r, len([]rune(want)), len([]rune(got)), want, got)
			return
		}
	}
}

func appendScrollDiff(out *strings.Builder, emu *tui.TermEmulator, sbTexts []string) {
	gotSB := emuScrollTrimmed(emu)
	if equalTextSlices(sbTexts, gotSB) {
		return
	}
	n := minInt(len(sbTexts), len(gotSB))
	for i := 0; i < n; i++ {
		if sbTexts[i] != gotSB[i] {
			fmt.Fprintf(out, "sb first diff idx=%d want=%q got=%q\n", i, sbTexts[i], gotSB[i])
			break
		}
	}
	fmt.Fprintf(out, "sb len: want=%d got=%d\n", len(sbTexts), len(gotSB))
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

var colOneCUPRe = regexp.MustCompile("\x1b\\[[0-9]+;1H")

func TestAttachRealProcessesRedrawBudgetAndParity(t *testing.T) {
	if testing.Short() {
		t.Skip("real process PTY gate skipped under -short")
	}
	binary := processAttachBinary(t)
	mockState := &mockLLMState{}
	mockSrv := httptest.NewServer(http.HandlerFunc(mockState.serveHTTP))
	t.Cleanup(mockSrv.Close)

	srvProc, base, session := startRealGoaServer(t, binary, mockSrv.URL+"/v1")
	mirror, closeObs, err := newServerGridMirror(base, session)
	if err != nil {
		t.Fatalf("observer WS dial: %v", err)
	}
	defer closeObs()

	const cols, rows = 100, 30
	a := startRealGoaAttach(t, binary, base, session, cols, rows, "attach-1")
	requireParity(t, "initial attach", mirror, a)
	assertInitialAttachSingleClear(t, a)
	dumpFilmstrip(t, "01-initial-attach", a)

	// Phase 2: streaming + spinner turns (single-row/band churn, bounded repaint).
	rawMark, _, framesBefore := marks(a, mirror)
	submitPrompt(t, a, mockState, 1, "BUDGET_PROMPT_ONE")
	requireParity(t, "after first streaming turn", mirror, a)
	assertSteadyStreamBudget(t, a, rawMark, framesBefore, mirror, cols, rows)

	// Phase 3: second larger scrolling turn, zero \x1b[2J across whole steady state.
	rawMark2, _, framesBefore2 := marks(a, mirror)
	submitPrompt(t, a, mockState, 2, "BUDGET_PROMPT_TWO_SCROLL")
	requireParity(t, "after second scrolling turn", mirror, a)
	assertSteadyStreamBudget(t, a, rawMark2, framesBefore2, mirror, cols, rows)
	if allRaw := a.rawSince(rawMark); strings.Contains(allRaw, "\x1b[2J") {
		t.Fatal("steady-state streaming/spinner phase contained \\x1b[2J screen clear")
	}
	dumpFilmstrip(t, "02-after-streaming-bursts", a)

	// Phase 4: real SIGWINCH resize on the attach PTY down and back up.
	runResizeParityPhase(t, a, mirror, 84, 24)
	dumpFilmstrip(t, "03-after-resize-84x24", a)
	runResizeParityPhase(t, a, mirror, cols, rows)

	// Phase 5: second real `goa attach` process joins; client 1 must not clear or
	// lose parity, and both clients converge to the exact server grid.
	rawA := a.rawLen()
	b := startRealGoaAttach(t, binary, base, session, cols, rows, "attach-2")
	requireParity(t, "second client attach (both clients)", mirror, a, b)
	if got := a.rawSince(rawA); strings.Contains(got, "\x1b[2J") {
		t.Fatalf("client 1 emitted \\x1b[2J when a second client attached")
	}
	dumpFilmstrip(t, "04-second-client-attach-client1", a)
	dumpFilmstrip(t, "05-second-client-attach-client2", b)
	t.Logf("server log tail: %s", srvProc.tail())
}

func marks(a *procAttachClient, m *serverGridMirror) (int, int, int) {
	_, _, f := m.sizeAndFrames()
	return a.rawLen(), 0, f
}

func assertInitialAttachSingleClear(t *testing.T, a *procAttachClient) {
	t.Helper()
	raw := a.rawSince(0)
	if got := strings.Count(raw, "\x1b[2J"); got > 1 {
		t.Fatalf("initial attach emitted %d \\x1b[2J clears, want at most 1 (Start only)", got)
	}
	t.Logf("initial attach bytes=%d 2J=%d 3J=%d rowCUPs=%d",
		len(raw), strings.Count(raw, "\x1b[2J"), strings.Count(raw, eraseScrol), len(colOneCUPRe.FindAllString(raw, -1)))
}

func submitPrompt(t *testing.T, a *procAttachClient, mock *mockLLMState, wantCall int32, text string) {
	t.Helper()
	beforeDone := mock.completed.Load()
	if err := a.send(text); err != nil {
		t.Fatalf("type prompt: %v", err)
	}
	time.Sleep(60 * time.Millisecond) // let key debounce flush literal text first
	if err := a.send("\r"); err != nil {
		t.Fatalf("send Enter: %v", err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if mock.completed.Load() > beforeDone && mock.requests.Load() >= wantCall {
			// Give final token/usage frames time to land before parity settle.
			time.Sleep(150 * time.Millisecond)
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("mock LLM never completed turn %d (requests=%d completed=%d, server session busy?)", wantCall, mock.requests.Load(), mock.completed.Load())
}

func assertSteadyStreamBudget(t *testing.T, a *procAttachClient, rawMark int, framesBefore int, m *serverGridMirror, cols, rows int) {
	t.Helper()
	_, _, framesNow := m.sizeAndFrames()
	raw := a.rawSince(rawMark)
	nFrames := framesNow - framesBefore
	if nFrames <= 0 {
		nFrames = 1
	}
	rowCUPs := len(colOneCUPRe.FindAllString(raw, -1))
	clears2J := strings.Count(raw, "\x1b[2J")
	wipes3J := strings.Count(raw, eraseScrol)
	t.Logf("steady stream window: serverFrames=%d clientBytes=%d (avg %.0f/frame) rowCUPs=%d (%.2f/frame) 2J=%d 3J=%d",
		nFrames, len(raw), float64(len(raw))/float64(nFrames), rowCUPs, float64(rowCUPs)/float64(nFrames), clears2J, wipes3J)

	if clears2J != 0 {
		t.Errorf("steady stream emitted %d \\x1b[2J clears, want 0", clears2J)
	}
	if wipes3J != 0 {
		t.Errorf("steady stream emitted %d \\x1b[3J scrollback wipes, want 0", wipes3J)
	}
	// Full-screen scroll pushes k new transcript rows plus shifts the pinned
	// chrome band physically (repainting shifted chrome rows); whole-screen
	// stamp+repaint of the old code painted k stamped rows + all rows (~rows*1.5+).
	// Budget: average row CUPs < 60% of screen rows (well below full repaint)
	// and average bytes < 2/3 of one screen of raw cells per frame.
	if rowCUPs > nFrames*(rows*3/5)+30 {
		t.Errorf("row CUPs %d too high for %d frames (want <= %d)", rowCUPs, nFrames, nFrames*(rows*3/5)+30)
	}
	if len(raw) > nFrames*(cols*rows*2/3)+6000 {
		t.Errorf("steady stream bytes %d too high for %d frames (whole-screen repaint budget blown)", len(raw), nFrames)
	}
}

func runResizeParityPhase(t *testing.T, a *procAttachClient, m *serverGridMirror, cols, rows int) {
	t.Helper()
	a.resizePTY(cols, rows)
	requireParity(t, fmt.Sprintf("resize %dx%d", cols, rows), m, a)
	w, h := m.sizeAndFramesSize()
	if w != cols || h != rows {
		t.Fatalf("server mirror geometry = %dx%d, want %dx%d (SIGWINCH resize did not reach server)", w, h, cols, rows)
	}
}

// dumpFilmstrip logs observed plain screen rows + cumulative byte/escape counts
// and, when GOA_FILMSTRIP_DIR is set, saves raw bytes and plain dumps to files.
func dumpFilmstrip(t *testing.T, name string, a *procAttachClient) {
	t.Helper()
	raw, plain, sbCount := a.snapshotDumps()
	n2j := strings.Count(raw, "\x1b[2J")
	n3j := strings.Count(raw, eraseScrol)
	rowCUPs := len(colOneCUPRe.FindAllString(raw, -1))
	w, h := a.emu.Size()
	t.Logf("filmstrip %s: size=%dx%d sbRows=%d rawBytes=%d 2J=%d 3J=%d rowCUPs=%d\n%s",
		name, w, h, sbCount, len(raw), n2j, n3j, rowCUPs, plain)
	if dir := os.Getenv("GOA_FILMSTRIP_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Logf("filmstrip mkdir: %v", err)
			return
		}
		_ = os.WriteFile(filepath.Join(dir, name+".raw"), []byte(raw), 0o600)
		_ = os.WriteFile(filepath.Join(dir, name+".screen.txt"), []byte(plain), 0o600)
	}
}

func (c *procAttachClient) snapshotDumps() (string, string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, rows := c.emu.Size()
	var b strings.Builder
	for r := 0; r < rows; r++ {
		line := strings.TrimRight(emuCellText(c.emu.Cells(r)), " ")
		if line == "" {
			continue
		}
		fmt.Fprintf(&b, "%2d | %s\n", r, line)
	}
	sbCount := len(c.emu.ScrollbackCells())
	return c.raw.String(), b.String(), sbCount
}

func (m *serverGridMirror) sizeAndFramesSize() (int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cols, m.rows
}
