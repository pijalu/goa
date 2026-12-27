//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

type testEnv struct {
	repoRoot string
	rootDir  string
	goaBin   string
	mock     *mockLLM
	br       *browser
}

var env testEnv

func repoRootPath() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("runtime.Caller failed")
	}
	// file = <repo>/e2e/chatplane/main_test.go
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// resolveRunRootDir picks (or creates) the run root directory for this process.
func resolveRunRootDir() (string, error) {
	if rootDir := os.Getenv("W5_CHATPLANE_ROOT"); rootDir != "" {
		rootDir = filepath.Join(rootDir, "chatplane")
		if err := os.MkdirAll(rootDir, 0o755); err != nil {
			return "", fmt.Errorf("MkdirAll root failed: %v", err)
		}
		return rootDir, nil
	}
	rootDir, err := os.MkdirTemp("/tmp", "gw5-e2e-*")
	if err != nil {
		return "", fmt.Errorf("Mktemp failed: %v", err)
	}
	return rootDir, nil
}

// resolveGoaBinaryPath locates GOA_BIN or builds the goa binary into rootDir.
func resolveGoaBinaryPath(repoRoot, rootDir string) (string, error) {
	if goaBin := os.Getenv("GOA_BIN"); goaBin != "" {
		if st, err := os.Stat(goaBin); err != nil || st.IsDir() {
			return "", fmt.Errorf("GOA_BIN %s invalid", goaBin)
		}
		if abs, err := filepath.Abs(goaBin); err == nil {
			goaBin = abs
		}
		return goaBin, nil
	}
	goaBin := filepath.Join(rootDir, "bin", "goa")
	_ = os.MkdirAll(filepath.Dir(goaBin), 0o755)
	fmt.Fprintf(os.Stderr, "[w5] building goa -> %s\n", goaBin)
	cmd := exec.Command("go", "build", "-o", goaBin, "./cmd/goa/")
	cmd.Dir = repoRoot
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go build failed: %v\n%s", err, out.String())
	}
	return goaBin, nil
}

// isLeakedProcessLine reports whether one ps row is a live process matching a needle.
func isLeakedProcessLine(trim, selfPID string, needles []string) bool {
	f := strings.Fields(trim)
	if len(f) < 3 || f[0] == selfPID {
		return false
	}
	if strings.HasPrefix(f[1], "Z") {
		return false
	}
	for _, n := range needles {
		if n != "" && strings.Contains(trim, n) {
			return true
		}
	}
	return false
}

// scanLeakedProcesses returns ps lines still referencing the test run root,
// built binary or agent-browser socket dir.
func scanLeakedProcesses(rootDir, goaBin, sockDir string) ([]string, error) {
	out, psErr := exec.Command("ps", "-axo", "pid=,stat=,args=").CombinedOutput()
	selfPID := strconv.Itoa(os.Getpid())
	needles := []string{rootDir, sockDir}
	if strings.HasPrefix(goaBin, rootDir) {
		needles = append(needles, goaBin)
	}
	leaked := make([]string, 0)
	for _, ln := range strings.Split(string(out), "\n") {
		trim := strings.TrimSpace(ln)
		if isLeakedProcessLine(trim, selfPID, needles) {
			leaked = append(leaked, trim)
		}
	}
	return leaked, psErr
}

// teardownAndVerify stops the browser and mock LLM, then verifies no process
// leaked. It returns the cleanup notes with teardown evidence appended.
func teardownAndVerify(notes []string, br *browser, mock *mockLLM, rootDir, goaBin string, noteFail func(string, ...any)) []string {
	leakedCount, _ := cleanupAllLeakedServers()
	if leakedCount > 0 {
		noteFail("TestMain cleaned %d leaked goa server(s) left by tests", leakedCount)
	}
	if err := br.close(); err != nil {
		noteFail("browser close: %v", err)
	} else {
		notes = append(notes, "browser_cleanup_ok=true")
	}
	if err := mock.stop(); err != nil {
		noteFail("mock stop: %v", err)
	} else {
		notes = append(notes, fmt.Sprintf("mock_stopped_ok=true port_free=%v", portFree(strconv.Itoa(mock.port))))
	}
	// Final ps sweep: no live non-zombie process may reference our run root, our
	// built binary path, or our agent-browser socket dir.
	leakedProcs, psErr := scanLeakedProcesses(rootDir, goaBin, br.sockDir)
	if psErr != nil {
		noteFail("final ps failed: %v", psErr)
	}
	if len(leakedProcs) > 0 {
		noteFail("processes still alive referencing test run root after cleanup:\n  %s", strings.Join(leakedProcs, "\n  "))
	} else {
		notes = append(notes, "final_ps_leaked_processes=0")
	}
	return notes
}

func TestMain(m *testing.M) {
	repoRoot := repoRootPath()
	rootDir, err := resolveRunRootDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	env.repoRoot = repoRoot
	env.rootDir = rootDir

	cleanupNotes := make([]string, 0, 16)
	cleanupFailed := false
	noteFail := func(format string, args ...any) {
		cleanupFailed = true
		msg := fmt.Sprintf(format, args...)
		cleanupNotes = append(cleanupNotes, "FAIL "+msg)
		fmt.Fprintln(os.Stderr, "[w5-cleanup] "+msg)
	}

	// 1. Locate or build the goa binary once for all tests in this process.
	goaBin, err := resolveGoaBinaryPath(repoRoot, rootDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	env.goaBin = goaBin

	// 2. Shared mock LLM with all script rules.
	mock, err := startMockLLM(filepath.Join(rootDir, "mock"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "start mock LLM failed: %v\n", err)
		os.Exit(2)
	}
	env.mock = mock
	cleanupNotes = append(cleanupNotes, fmt.Sprintf("mock pid=%d port=%d dir=%s", mock.cmd.Process.Pid, mock.port, mock.dir))

	// 3. Headless Chromium via agent-browser (headless verified by launchBrowser).
	br, err := launchBrowser(filepath.Join(rootDir, "browser"))
	if err != nil {
		_ = mock.stop()
		fmt.Fprintf(os.Stderr, "launch headless browser failed: %v\n", err)
		os.Exit(2)
	}
	env.br = br
	cleanupNotes = append(cleanupNotes, fmt.Sprintf("chrome pid=%s cdp_port=%s udd=%s sock_dir=%s session=%s",
		br.chromePID, br.cdpPort, br.chromeUDD, br.sockDir, br.session))

	rc := m.Run()

	// 4. Teardown and process/port verification — mandatory, never best-effort-only.
	cleanupNotes = teardownAndVerify(cleanupNotes, br, mock, rootDir, goaBin, noteFail)

	cleanupNotes = append(cleanupNotes, fmt.Sprintf("evidence_dir=%s", rootDir))
	report := strings.Join(cleanupNotes, "\n") + "\n"
	_ = os.WriteFile(filepath.Join(rootDir, "cleanup_report.txt"), []byte(report), 0o644)
	fmt.Fprintln(os.Stderr, "[w5-cleanup] report:\n"+report)

	if cleanupFailed && rc == 0 {
		os.Exit(1)
	}
	os.Exit(rc)
}

// ---------------------------------------------------------------------------
// Shared test helpers.
// ---------------------------------------------------------------------------

func newTestServer(t *testing.T, spec serverSpec) *chatServer {
	t.Helper()
	srv, err := startServer(spec)
	if err != nil {
		t.Fatalf("startServer: %v", err)
	}
	t.Cleanup(func() {
		if err := srv.stop(); err != nil {
			t.Errorf("server %s cleanup failed: %v", srv.baseURL, err)
		}
	})
	return srv
}

func newBrowserPage(t *testing.T, rawURL string) *page {
	t.Helper()
	p, err := env.br.newPage(rawURL)
	if err != nil {
		t.Fatalf("newPage(%s): %v", rawURL, err)
	}
	t.Cleanup(func() { _ = p.close() })
	return p
}

func openLiveChatPage(t *testing.T, srv *chatServer, sid string, extraQuery string) *page {
	t.Helper()
	if sid == "" {
		sid = serverSessionID(srv)
	}
	if sid == "" {
		t.Fatal("server has no live session id")
	}
	p := newBrowserPage(t, sessionURL(srv.baseURL, sid, extraQuery))
	waitChatLive(t, p, 25*time.Second)
	return p
}

func waitChatLive(t *testing.T, p *page, timeout time.Duration) {
	t.Helper()
	err := p.waitFor("chat live with snapshot", timeout,
		"window.GoaChat && GoaChat.getState && GoaChat.getState().snapshotLoaded && GoaChat.getState().connStatus === 'live'")
	if err != nil {
		t.Fatal(err)
	}
}

func openChatConn(t *testing.T, srv *chatServer, opts wsDialOpts) *chatWS {
	t.Helper()
	cw, resp, err := dialChatWS(srv.baseURL, serverSessionID(srv), opts)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dialChatWS (HTTP status %d): %v", status, err)
	}
	t.Cleanup(cw.close)
	return cw
}

func sendPromptAndWaitText(t *testing.T, p *page, text, wantSubstr string, timeout time.Duration) {
	t.Helper()
	if err := p.typeInto("#gchat-input", text); err != nil {
		t.Fatalf("typeInto composer: %v", err)
	}
	if err := p.pressEnter(); err != nil {
		t.Fatalf("press Enter: %v", err)
	}
	waitAssistantText(t, p, wantSubstr, timeout)
}

func waitAssistantText(t *testing.T, p *page, wantSubstr string, timeout time.Duration) {
	t.Helper()
	expr := fmt.Sprintf(`(function(){
  var st = GoaChat.getState();
  if (!st || !Array.isArray(st.items)) return false;
  var found = false;
  for (var i = 0; i < st.items.length; i++) {
    var it = st.items[i];
    if (it && it.kind === "assistant" && typeof it.markdown === "string" && it.markdown.indexOf(%s) >= 0) found = true;
  }
  return found && st.status && st.status.busy === false;
})()`, jsonString(wantSubstr))
	if err := p.waitFor("assistant text containing "+wantSubstr, timeout, expr); err != nil {
		t.Fatalf("%v\ndiag=%s", err, p.diag())
	}
}

func jsonString(s string) string {
	var buf strings.Builder
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			buf.WriteByte('\\')
			buf.WriteRune(r)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			buf.WriteRune(r)
		}
	}
	buf.WriteByte('"')
	return buf.String()
}

func streamTextJS() string {
	return `(function(){
  var lis = document.querySelectorAll('#gchat-stream li[data-item-id] .gchat-md');
  var parts = [];
  for (var i = 0; i < lis.length; i++) parts.push(lis[i].textContent || '');
  return parts.join('\n');
})()`
}

func hasAssistantMarkdown(p *page, needle string) bool {
	return p.evalBool(fmt.Sprintf(`(function(){
  var st = GoaChat.getState();
  if (!st || !Array.isArray(st.items)) return false;
  for (var i = 0; i < st.items.length; i++) {
    var it = st.items[i];
    if (it && it.kind === 'assistant' && (it.markdown || '').indexOf(%s) >= 0) return true;
  }
  return false;
})()`, jsonString(needle)))
}

// promptViaAction submits a prompt through the controller API (used for busy/queue modes).
func promptViaAction(p *page, text, mode string) error {
	expr := fmt.Sprintf(`(function(){
  var st = GoaChat.getState();
  return GoaChat.sendAction('prompt.submit', {
    text: %s,
    mode: %s,
    expected_session_id: st.sessionId || ''
  }) || null;
})()`, jsonString(text), jsonString(mode))
	v, err := p.eval(expr)
	if err != nil {
		return err
	}
	if s, ok := v.(string); !ok || s == "" {
		return fmt.Errorf("sendAction returned %v", v)
	}
	return nil
}

func authTokenForServer(srv *chatServer) string { return srv.spec.authToken }

// clickExpr marks the element returned by elemExpr and clicks it with real CDP mouse events.
func clickExpr(p *page, elemExpr string) error {
	expr := `(function(){ var el = ` + elemExpr + `; if (!el) return false; ` +
		`document.querySelectorAll('[data-w5-ct]').forEach(function(n){ n.removeAttribute('data-w5-ct'); }); ` +
		`el.setAttribute('data-w5-ct', '1'); return true; })()`
	ok, err := p.eval(expr)
	if err != nil {
		return err
	}
	b, _ := ok.(bool)
	if !b {
		return fmt.Errorf("clickExpr target element not found for: %.180s", elemExpr)
	}
	cerr := p.click(`[data-w5-ct]`)
	_, _ = p.eval(`(function(){document.querySelectorAll('[data-w5-ct]').forEach(function(n){ n.removeAttribute('data-w5-ct'); }); return true;})()`)
	return cerr
}

func bearerHeader(tok string) http.Header {
	h := http.Header{}
	if tok != "" {
		h.Set("Authorization", "Bearer "+tok)
	}
	return h
}
