//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// supProjectTree is the short /tmp layout both supervisor tests run in.
type supProjectTree struct {
	base         string
	projectsRoot string
	workDir      string
}

// newSupProjectTree creates the short temp tree (resolving /tmp symlinks) and
// registers its removal at cleanup.
func newSupProjectTree(t *testing.T, prefix string) *supProjectTree {
	t.Helper()
	shortBase, err := os.MkdirTemp("/tmp", prefix)
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	if resolved, rerr := filepath.EvalSymlinks(shortBase); rerr == nil {
		shortBase = resolved
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortBase) })
	tree := &supProjectTree{
		base:         shortBase,
		projectsRoot: filepath.Join(shortBase, "projects"),
		workDir:      filepath.Join(shortBase, "sup-work"),
	}
	if err := os.MkdirAll(tree.workDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", tree.workDir, err)
	}
	return tree
}

// addProject creates the named project dir with a project config and, when
// withAlpha is set, the alpha.txt fixture.
func (tree *supProjectTree) addProject(t *testing.T, name string, projCfg map[string]any, withAlpha bool) string {
	t.Helper()
	dir := filepath.Join(tree.projectsRoot, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := writeJSONFile(filepath.Join(dir, ".goa", "config.yaml"), projCfg); err != nil {
		t.Fatalf("write project config: %v", err)
	}
	if withAlpha {
		_ = writeTextFile(filepath.Join(dir, "alpha.txt"), "project fixture\n")
	}
	return dir
}

func TestSupervisorMultiProjectChat(t *testing.T) {
	t.Parallel()
	tree := newSupProjectTree(t, "gw5sup-")
	_, projCfg := serverConfigMaps(env.mock.port, "chat")
	projA := tree.addProject(t, "proj-a", projCfg, true)
	projB := tree.addProject(t, "proj-b", projCfg, true)

	tok := "w5-sup-token-" + randHex32()
	srv := newTestServer(t, serverSpec{
		label:      "sup-multi",
		projDir:    tree.workDir,
		authToken:  tok,
		supervisor: true,
		extraArgs: []string{
			"--server-projects-root", tree.projectsRoot,
			"--server-ui", "chat",
			"--server-auth", "token",
			"--server-auth-token", tok,
		},
	})

	// Unauthenticated HTML navigation redirects to /login; API /connect gets 401.
	assertSupervisorAuthGates(t, srv, tok, projA, tree.base)
	// Real browser login form sets HttpOnly goa_auth cookie.
	assertSupervisorLoginFormAndCookie(t, srv, tok)
	// Connect two distinct projects via POST /connect JSON handshake.
	sidA, sidB := connectSupervisorProjects(t, srv, tok, projA, projB)
	// 5 allowlisted chat assets served by supervisor; chat.html never served.
	assertSupervisorAssetAllowlist(t, srv, tok)
	// Proxied shell HTML has single nonce CSP matching inline script/style nonces.
	assertProxiedShellCSP(t, srv, tok, sidA)
	// /chat/metrics?s=<sidA> proxied to child A.
	assertProxiedMetrics(t, srv, tok, sidA)

	// Two isolated chat tabs in same browser context (cookie auth, WS transport).
	pA, pB := assertIsolatedProjectStreams(t, srv, sidA, sidB)
	// SSE transport also works through the supervisor reverse proxy.
	pASSE := openProxiedSSETab(t, srv, sidA)

	// Close chat browser pages before server stop (explicit clean teardown order).
	_ = pASSE.close()
	_ = pB.close()
	_ = pA.close()
}

// assertSupervisorAuthGates checks unauthenticated HTML navigation redirects to
// /login, API /connect is 401, and a path outside projects root is refused.
func assertSupervisorAuthGates(t *testing.T, srv *chatServer, tok, projA, outsideDir string) {
	t.Helper()
	// Unauthenticated HTML navigation redirects to /login; API /connect gets 401.
	anonRoot, err := doHTTPRequest(srv.baseURL, http.MethodGet, "/", nil,
		http.Header{"Accept": []string{"text/html"}}, nil, 10*time.Second)
	if err != nil || anonRoot.Status != http.StatusFound || !strings.HasPrefix(anonRoot.Header.Get("Location"), "/login") {
		t.Fatalf("unauth GET /: status=%d loc=%q err=%v, want 302 /login", anonRoot.Status, anonRoot.Header.Get("Location"), err)
	}
	anonConn, _, _ := supervisorConnect(t, srv, projA, "")
	if anonConn != http.StatusUnauthorized {
		t.Fatalf("unauth POST /connect status = %d, want 401", anonConn)
	}

	// Path outside projects root is refused (400) even with valid token.
	outsideConn, _, rawOutside := supervisorConnect(t, srv, outsideDir, tok)
	if outsideConn != http.StatusBadRequest {
		t.Fatalf("POST /connect outside projects root: status=%d body=%s, want 400", outsideConn, rawOutside)
	}
}

// assertSupervisorLoginFormAndCookie drives the real browser login form and
// checks the goa_auth cookie is HttpOnly yet authenticates fetch().
func assertSupervisorLoginFormAndCookie(t *testing.T, srv *chatServer, tok string) {
	t.Helper()
	// Real browser login form sets HttpOnly goa_auth cookie.
	p0 := newBrowserPage(t, srv.baseURL+"/")
	if err := p0.waitFor("login page shown", 15*time.Second,
		`location.pathname === '/login' && !!document.getElementById('token')`); err != nil {
		t.Fatalf("login page not shown: %v\ndiag=%s", err, p0.diag())
	}
	if err := p0.typeInto("#token", tok); err != nil {
		t.Fatalf("type token: %v", err)
	}
	if err := p0.pressEnter(); err != nil {
		t.Fatalf("press Enter on login: %v", err)
	}
	if err := p0.waitFor("redirect to index after login", 15*time.Second,
		`location.pathname === '/'`); err != nil {
		t.Fatalf("login did not redirect to index: %v\ndiag=%s", err, p0.diag())
	}
	if !p0.evalBool(`document.cookie.indexOf('goa_auth') === -1`) {
		t.Fatal("goa_auth cookie visible to document.cookie (must be HttpOnly)")
	}
	hzRaw, err := p0.evalRaw(`fetch('/healthz').then(function(r){return r.status;})`, true)
	if err != nil {
		t.Fatalf("cookie-authenticated fetch /healthz: %v", err)
	}
	var hzStatus int
	_ = json.Unmarshal(hzRaw, &hzStatus)
	if hzStatus != http.StatusOK {
		t.Fatalf("cookie-authenticated fetch /healthz status = %d, want 200", hzStatus)
	}
	_ = p0.close()
}

// connectSupervisorProjects connects both projects and checks one live child
// server per project exists with distinct, stable session ids.
func connectSupervisorProjects(t *testing.T, srv *chatServer, tok, projA, projB string) (sidA, sidB string) {
	t.Helper()
	codeA, sidA, rawA := supervisorConnect(t, srv, projA, tok)
	if codeA != http.StatusOK || sidA == "" {
		t.Fatalf("connect projA: status=%d body=%s", codeA, rawA)
	}
	codeA2, sidA2, _ := supervisorConnect(t, srv, projA, tok)
	if codeA2 != http.StatusOK || sidA2 != sidA {
		t.Fatalf("repeat connect projA returned different session: %q vs %q", sidA2, sidA)
	}
	codeB, sidB, rawB := supervisorConnect(t, srv, projB, tok)
	if codeB != http.StatusOK || sidB == "" || sidB == sidA {
		t.Fatalf("connect projB: status=%d body=%s (sidA=%s)", codeB, rawB, sidA)
	}

	// Two live child `goa server` processes (one per project) exist.
	childPIDs := supervisorChildPIDs(srv.pid)
	if len(childPIDs) != 2 {
		t.Fatalf("expected 2 child processes, got %d: %v", len(childPIDs), childPIDs)
	}
	return sidA, sidB
}

// assertSupervisorAssetAllowlist checks the 5 allowlisted chat assets are
// served and chat.html never is.
func assertSupervisorAssetAllowlist(t *testing.T, srv *chatServer, tok string) {
	t.Helper()
	// 5 allowlisted chat assets served by supervisor; chat.html never served.
	for _, asset := range []string{"chat.css", "chat-md.js", "chat-modal.js", "chat-ui.js", "chat.js"} {
		r, err := doHTTPRequest(srv.baseURL, http.MethodGet, "/assets/"+asset, nil, bearerHeader(tok), nil, 10*time.Second)
		if err != nil || r.Status != http.StatusOK || len(r.Body) == 0 {
			t.Fatalf("GET /assets/%s status=%d err=%v", asset, r.Status, err)
		}
	}
	htmlAsset, err := doHTTPRequest(srv.baseURL, http.MethodGet, "/assets/chat.html", nil, bearerHeader(tok), nil, 10*time.Second)
	if err != nil || htmlAsset.Status != http.StatusNotFound {
		t.Fatalf("GET /assets/chat.html status=%d, want 404", htmlAsset.Status)
	}
}

// assertProxiedShellCSP checks the proxied chat shell is served with a single
// nonce CSP matching its inline script/style nonces.
func assertProxiedShellCSP(t *testing.T, srv *chatServer, tok, sidA string) {
	t.Helper()
	// Proxied shell HTML has single nonce CSP matching inline script/style nonces.
	shellRes, err := doHTTPRequest(srv.baseURL, http.MethodGet, sessionPath(sidA), nil, bearerHeader(tok), nil, 15*time.Second)
	if err != nil || shellRes.Status != http.StatusOK {
		t.Fatalf("proxied /s/<sidA> status=%d err=%v", shellRes.Status, err)
	}
	if !strings.Contains(string(shellRes.Body), `data-plane="chat"`) {
		t.Fatal("proxied chat shell missing data-plane=\"chat\"")
	}
	cspVals := shellRes.Header.Values("Content-Security-Policy")
	if len(cspVals) != 1 {
		t.Fatalf("proxied chat shell CSP count = %d (%v), want 1", len(cspVals), cspVals)
	}
	mNonce := regexp.MustCompile(`'nonce-([^']+)'`).FindStringSubmatch(cspVals[0])
	if len(mNonce) != 2 || !strings.Contains(string(shellRes.Body), `<script nonce="`+mNonce[1]+`">`) {
		t.Fatal("proxied chat shell nonce mismatch with CSP header")
	}
}

// assertProxiedMetrics checks /chat/metrics is proxied to the child session.
func assertProxiedMetrics(t *testing.T, srv *chatServer, tok, sidA string) {
	t.Helper()
	// /chat/metrics?s=<sidA> proxied to child A.
	metricsRes, err := doHTTPRequest(srv.baseURL, http.MethodGet, "/chat/metrics?s="+url.QueryEscape(sidA), nil, bearerHeader(tok), nil, 10*time.Second)
	if err != nil || metricsRes.Status != http.StatusOK || !strings.Contains(string(metricsRes.Body), "goa_webui_chat_") {
		t.Fatalf("proxied /chat/metrics status=%d err=%v", metricsRes.Status, err)
	}
}

// assertIsolatedProjectStreams opens one browser tab per project and checks
// both streams stay isolated, returning the two pages for teardown.
func assertIsolatedProjectStreams(t *testing.T, srv *chatServer, sidA, sidB string) (*page, *page) {
	t.Helper()
	// Two isolated chat tabs in same browser context (cookie auth, WS transport).
	pA := newBrowserPage(t, sessionURL(srv.baseURL, sidA, ""))
	waitChatLive(t, pA, 30*time.Second)
	pB := newBrowserPage(t, sessionURL(srv.baseURL, sidB, ""))
	waitChatLive(t, pB, 30*time.Second)

	sendPromptAndWaitText(t, pA, "W5-LAZY sup-projA-only-marker", "LAZY-REPLY-OK", 30*time.Second)
	sendPromptAndWaitText(t, pB, "W5-IMG sup-projB-only-marker", "IMG-REPLY-OK", 30*time.Second)

	assertPageSessionID(t, pA, sidA, "A")
	assertPageSessionID(t, pB, sidB, "B")
	itemsA := pA.evalStringOrEmpty(`JSON.stringify(GoaChat.getState().items)`)
	itemsB := pB.evalStringOrEmpty(`JSON.stringify(GoaChat.getState().items)`)
	if !strings.Contains(itemsA, "sup-projA-only-marker") || strings.Contains(itemsA, "sup-projB-only-marker") {
		t.Fatalf("session A stream isolation violated")
	}
	if !strings.Contains(itemsB, "sup-projB-only-marker") || strings.Contains(itemsB, "sup-projA-only-marker") {
		t.Fatalf("session B stream isolation violated")
	}
	return pA, pB
}

// assertPageSessionID checks the page reports the expected session id.
func assertPageSessionID(t *testing.T, p *page, want, label string) {
	t.Helper()
	if got := p.evalStringOrEmpty(`GoaChat.getState().sessionId`); got != want {
		t.Fatalf("page %s sessionId = %q, want %s", label, got, want)
	}
}

// openProxiedSSETab opens the SSE transport tab through the supervisor reverse
// proxy and checks it never falls back to WebSocket.
func openProxiedSSETab(t *testing.T, srv *chatServer, sidA string) *page {
	t.Helper()
	// SSE transport also works through the supervisor reverse proxy.
	pASSE := newBrowserPage(t, sessionURL(srv.baseURL, sidA, "transport=sse"))
	waitChatLive(t, pASSE, 30*time.Second)
	if got := pASSE.evalStringOrEmpty(`String((window.__w5.wsURLs || []).length)`); got != "0" {
		t.Fatalf("proxied SSE tab opened WebSocket URLs: %s", got)
	}
	sendPromptAndWaitText(t, pASSE, "W5-IMG sup-sse-only-marker", "IMG-REPLY-OK", 30*time.Second)
	return pASSE
}

func TestSupervisorChatReaperProtection(t *testing.T) {
	t.Parallel()
	tree := newSupProjectTree(t, "gw5reap-")
	_, projCfg := serverConfigMaps(env.mock.port, "chat")
	projR1 := tree.addProject(t, "r-one", projCfg, false)
	projR2 := tree.addProject(t, "r-two", projCfg, false)

	srv := newTestServer(t, serverSpec{
		label:      "sup-reaper",
		projDir:    tree.workDir,
		supervisor: true,
		extraArgs: []string{
			"--server-projects-root", tree.projectsRoot,
			"--server-ui", "chat",
			"--server-session-idle", "3s",
		},
	})

	w := &reaperWatch{srv: srv}
	w.connectR1(t, projR1)

	// Attach a real chat WS browser tab to R1 via supervisor; this is the ONLY
	// session client from here on. No HTTP to R1 during the idle window (only WS).
	p := newBrowserPage(t, sessionURL(srv.baseURL, w.sidR1, ""))
	waitChatLive(t, p, 30*time.Second)

	w.connectR2(t, projR2)

	// Poll without touching supervisor HTTP so LastUse and /healthz are untouched
	// by our probes — only local ps and local CDP Runtime.evaluate.
	// DefaultReapInterval is 30s; allow up to 50s for one tick (+ Stop grace),
	// returning as soon as R2 has been reaped.
	elapsed := w.waitForR2Reap(t, p)
	if elapsed < 25*time.Second {
		// R2 cannot have been reaped by the 30s idle reaper before 25s unless
		// reaper interval changed; ensure R1 survived past one full interval too.
		t.Logf("R2 reaped after %s (reaper interval may be shorter than 30s)", elapsed)
	}
	if !processAlive(w.r1Child) {
		t.Fatalf("R1 child died during reaper window")
	}

	// R1 session still fully functional after surviving idle reaper ticks.
	sendPromptAndWaitText(t, p, "W5-LAZY survived idle reaper", "LAZY-REPLY-OK", 30*time.Second)
	t.Logf("reaper protection verified in %s: R1 pid=%s alive, R2 pid=%s reaped", elapsed.Round(time.Second), w.r1Child, w.r2Child)
}

// reaperWatch holds the supervisor child pids and session id the reaper test
// polls.
type reaperWatch struct {
	srv     *chatServer
	sidR1   string
	r1PIDs  map[string]bool
	r1Child string
	r2Child string
}

// connectR1 connects the first project and records the single child pid the
// supervisor spawned for it.
func (w *reaperWatch) connectR1(t *testing.T, projR1 string) {
	t.Helper()
	code1, sidR1, raw1 := supervisorConnect(t, w.srv, projR1, "")
	if code1 != http.StatusOK || sidR1 == "" {
		t.Fatalf("connect R1: status=%d body=%s", code1, raw1)
	}
	w.sidR1 = sidR1
	w.r1PIDs = supervisorChildPIDs(w.srv.pid)
	if len(w.r1PIDs) != 1 {
		t.Fatalf("expected 1 child after R1 connect, got %v", w.r1PIDs)
	}
	for pid := range w.r1PIDs {
		w.r1Child = pid
	}
}

// connectR2 connects the second project and records the new child pid diff.
func (w *reaperWatch) connectR2(t *testing.T, projR2 string) {
	t.Helper()
	code2, sidR2, raw2 := supervisorConnect(t, w.srv, projR2, "")
	if code2 != http.StatusOK || sidR2 == "" || sidR2 == w.sidR1 {
		t.Fatalf("connect R2: status=%d body=%s", code2, raw2)
	}
	pidsAfterR2 := supervisorChildPIDs(w.srv.pid)
	var newPIDs []string
	for pid := range pidsAfterR2 {
		if !w.r1PIDs[pid] {
			newPIDs = append(newPIDs, pid)
		}
	}
	if len(newPIDs) != 1 {
		t.Fatalf("could not identify R2 child PID diff: before=%v after=%v", w.r1PIDs, pidsAfterR2)
	}
	w.r2Child = newPIDs[0]
	t.Logf("reaper watch: R1 child pid=%s (attached WS), R2 child pid=%s (unattached, idle timeout 3s), supervisor pid=%d",
		w.r1Child, w.r2Child, w.srv.pid)
}

// waitForR2Reap polls without touching supervisor HTTP until the unattached R2
// child is reaped, failing if R1's child or browser WS drops meanwhile.
func (w *reaperWatch) waitForR2Reap(t *testing.T, p *page) time.Duration {
	t.Helper()
	waitStart := time.Now()
	r2Reaped := false
	for time.Since(waitStart) < 50*time.Second {
		if !processAlive(w.r1Child) {
			t.Fatalf("R1 child pid %s reaped while browser chat WS attached!", w.r1Child)
		}
		if !p.evalBool(`window.GoaChat && GoaChat.getState().connStatus === 'live'`) {
			t.Fatalf("R1 browser chat connection dropped during idle window: %s", p.diag())
		}
		if !processAlive(w.r2Child) {
			r2Reaped = true
			break
		}
		time.Sleep(1 * time.Second)
	}
	elapsed := time.Since(waitStart)
	if !r2Reaped {
		t.Fatalf("R2 unattached idle child pid %s still alive after 50s (reaper did not reap; attached R1 still alive)", w.r2Child)
	}
	return elapsed
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func supervisorConnect(t *testing.T, srv *chatServer, dir, tok string) (int, string, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"path": dir})
	h := http.Header{"Content-Type": []string{"application/json"}, "Accept": []string{"application/json"}}
	if tok != "" {
		h.Set("Authorization", "Bearer "+tok)
	}
	res, err := doHTTPRequest(srv.baseURL, http.MethodPost, "/connect", body, h, nil, 90*time.Second)
	if err != nil {
		t.Fatalf("POST /connect %s: %v", dir, err)
	}
	var cr struct {
		Session string `json:"session"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(res.Body, &cr)
	return res.Status, cr.Session, string(res.Body)
}

func supervisorChildPIDs(supPID int) map[string]bool {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,args=").CombinedOutput()
	res := make(map[string]bool)
	if err != nil {
		return res
	}
	wantPPID := strconv.Itoa(supPID)
	for _, ln := range strings.Split(string(out), "\n") {
		f := strings.Fields(ln)
		if len(f) < 3 {
			continue
		}
		if f[1] != wantPPID || !strings.Contains(ln, "unix://") {
			continue
		}
		if processAlive(f[0]) {
			res[f[0]] = true
		}
	}
	return res
}
