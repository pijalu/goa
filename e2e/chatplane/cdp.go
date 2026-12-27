//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ---------------------------------------------------------------------------
// Low-level CDP WebSocket client (browser-level connection, flatten sessions).
// ---------------------------------------------------------------------------

type cdpReply struct {
	result json.RawMessage
	err    error
}

type cdpClient struct {
	conn    *websocket.Conn
	writeMu sync.Mutex
	mu      sync.Mutex
	nextID  int
	pending map[int]chan cdpReply
	done    chan struct{}
	onEvent func(method string, params json.RawMessage, sessionID string)
}

func dialCDP(wsURL string) (*cdpClient, error) {
	d := &websocket.Dialer{Proxy: nil, HandshakeTimeout: 10 * time.Second}
	conn, _, err := d.Dial(wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("dial CDP %s: %w", wsURL, err)
	}
	c := &cdpClient{
		conn:    conn,
		pending: make(map[int]chan cdpReply),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *cdpClient) readLoop() {
	defer close(c.done)
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			c.mu.Lock()
			for id, ch := range c.pending {
				ch <- cdpReply{err: err}
				delete(c.pending, id)
			}
			c.mu.Unlock()
			return
		}
		var msg struct {
			ID        int             `json:"id"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			SessionID string          `json:"sessionId"`
			Result    json.RawMessage `json:"result"`
			Error     *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID != 0 {
			c.mu.Lock()
			ch := c.pending[msg.ID]
			delete(c.pending, msg.ID)
			c.mu.Unlock()
			if ch != nil {
				if msg.Error != nil {
					ch <- cdpReply{err: errors.New(msg.Error.Message)}
				} else {
					ch <- cdpReply{result: msg.Result}
				}
			}
			continue
		}
		if msg.Method != "" && c.onEvent != nil {
			c.onEvent(msg.Method, msg.Params, msg.SessionID)
		}
	}
}

func (c *cdpClient) call(method string, params any, sessionID string) (json.RawMessage, error) {
	return c.callTimeout(method, params, sessionID, 30*time.Second)
}

func (c *cdpClient) callTimeout(method string, params any, sessionID string, timeout time.Duration) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan cdpReply, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	if params == nil {
		params = map[string]any{}
	}
	payload := map[string]any{"id": id, "method": method, "params": params}
	if sessionID != "" {
		payload["sessionId"] = sessionID
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	c.writeMu.Lock()
	werr := c.conn.WriteMessage(websocket.TextMessage, raw)
	c.writeMu.Unlock()
	if werr != nil {
		return nil, werr
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.result, r.err
	case <-c.done:
		return nil, errors.New("CDP connection closed")
	case <-timer.C:
		return nil, fmt.Errorf("CDP timeout calling %s", method)
	}
}

func (c *cdpClient) close() {
	_ = c.conn.Close()
}

// ---------------------------------------------------------------------------
// Headless Chromium owned by a dedicated agent-browser session.
// ---------------------------------------------------------------------------

// initScript runs in every new document before page scripts. It passively
// records envelopes, fetch URLs/headers-presence, WS URLs and CSP violations
// without altering any return value or timing.
const initScript = `(function () {
  if (window.__w5) return;
  var w = window.__w5 = { fetches: [], wsURLs: [], recv: [], sent: [], snapCount: 0, helloAckCount: 0, csp: [], consoleErrors: [], errors: [] };
  function pushCap(arr, item, max) { try { arr.push(item); if (arr.length > max) arr.splice(0, arr.length - max); } catch (e) {} }
  try {
    var origConsoleError = console.error;
    console.error = function () {
      try {
        var parts = [];
        for (var i = 0; i < arguments.length; i++) parts.push(String(arguments[i]));
        pushCap(w.consoleErrors, parts.join(" ").slice(0, 500), 50);
      } catch (e) {}
      return origConsoleError.apply(console, arguments);
    };
  } catch (e) {}
  try {
    window.addEventListener("error", function (ev) {
      pushCap(w.errors, String((ev && ev.message) || ev) + " @" + String((ev && ev.filename) || ""), 50);
    });
    window.addEventListener("unhandledrejection", function (ev) {
      pushCap(w.errors, "unhandledrejection: " + String(ev && ev.reason), 50);
    });
  } catch (e) {}
  try {
    document.addEventListener("securitypolicyviolation", function (ev) {
      pushCap(w.csp, String(ev && ev.violatedDirective || "") + " " + String(ev && ev.blockedURI || ""), 50);
    });
  } catch (e) {}
  try {
    var of = window.fetch;
    if (typeof of === "function") {
      window.fetch = function (input, init) {
        try {
          var url = typeof input === "string" ? input : (input && input.url ? input.url : String(input));
          var method = (init && init.method) ? String(init.method).toUpperCase() : ((typeof input === "object" && input && input.method) ? String(input.method).toUpperCase() : "GET");
          var hasTok = false;
          if (init && init.headers) {
            if (typeof Headers !== "undefined" && init.headers instanceof Headers) hasTok = init.headers.has("X-Goa-Client-Token");
            else if (Array.isArray(init.headers)) { for (var i = 0; i < init.headers.length; i++) { if (String(init.headers[i][0]).toLowerCase() === "x-goa-client-token") hasTok = true; } }
            else { for (var k in init.headers) { if (String(k).toLowerCase() === "x-goa-client-token") hasTok = true; } }
          }
          var bodyInfo = (init && typeof init.body === "string") ? init.body.slice(0, 600) : "";
          var rec = { url: String(url), method: method, hasToken: hasTok, body: bodyInfo, t: Date.now() };
          pushCap(w.fetches, rec, 400);
        } catch (e) {}
        return of.apply(this, arguments);
      };
    }
  } catch (e) {}
  try {
    var NWS = window.WebSocket;
    if (typeof NWS === "function") {
      var WS = function (url, protocols) {
        var ws = protocols !== undefined ? new NWS(url, protocols) : new NWS(url);
        try {
          pushCap(w.wsURLs, String(url), 100);
          ws.addEventListener("message", function (ev) {
            try {
              if (typeof ev.data !== "string") return;
              var m = JSON.parse(ev.data);
              if (m && m.t === "chat.snapshot") w.snapCount++;
              if (m && m.t === "chat.hello_ack") w.helloAckCount++;
              pushCap(w.recv, m, 800);
            } catch (e) {}
          });
          var oSend = ws.send;
          ws.send = function (data) {
            try {
              if (typeof data === "string") {
                var s = JSON.parse(data);
                pushCap(w.sent, { t: s && s.t, id: s && s.id, kind: s && s.data && s.data.kind }, 400);
              }
            } catch (e) {}
            return oSend.apply(this, arguments);
          };
        } catch (e) {}
        return ws;
      };
      WS.prototype = NWS.prototype;
      WS.CONNECTING = NWS.CONNECTING; WS.OPEN = NWS.OPEN; WS.CLOSING = NWS.CLOSING; WS.CLOSED = NWS.CLOSED;
      try { Object.defineProperty(window, "WebSocket", { configurable: true, writable: true, value: WS }); }
      catch (e) { window.WebSocket = WS; }
    }
  } catch (e) {}
})();`

type browser struct {
	abBin     string
	sockDir   string
	session   string
	rootDir   string
	cdpURL    string
	cdpPort   string
	chromePID string
	chromeUDD string

	client *cdpClient

	mu     sync.Mutex
	pages  map[string]*page // by targetID
	bySess map[string]*page // by CDP sessionId
	closed bool
}

func runAB(ctx context.Context, abBin, sockDir, session string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, abBin, args...)
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "AGENT_BROWSER_") {
			continue // strip any inherited headed/proxy overrides; set ours explicitly
		}
		env = append(env, kv)
	}
	env = append(env, "AGENT_BROWSER_SOCKET_DIR="+sockDir, "AGENT_BROWSER_SESSION="+session)
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

func launchBrowser(rootDir string) (*browser, error) {
	abBin := os.Getenv("AGENT_BROWSER_BIN")
	if abBin == "" {
		p, err := exec.LookPath("agent-browser")
		if err != nil {
			return nil, errors.New("agent-browser not found on PATH (set AGENT_BROWSER_BIN)")
		}
		abBin = p
	}
	randSuffix := strconv.Itoa(os.Getpid()) + "-" + strconv.Itoa(time.Now().Nanosecond()%100000)
	sockDir := filepath.Join("/tmp", "gw5ab-"+randSuffix)
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		return nil, err
	}
	session := "gw5-" + randSuffix
	b := &browser{
		abBin:   abBin,
		sockDir: sockDir,
		session: session,
		rootDir: rootDir,
		pages:   make(map[string]*page),
		bySess:  make(map[string]*page),
	}
	out, err := runAB(context.Background(), b.abBin, b.sockDir, b.session, "open", "about:blank")
	_ = os.WriteFile(filepath.Join(rootDir, "agent-browser-open.log"), []byte(out), 0o644)
	if err != nil {
		_ = b.close()
		return nil, fmt.Errorf("agent-browser open failed: %v\n%s", err, out)
	}
	cdpOut, err := runAB(context.Background(), b.abBin, b.sockDir, b.session, "get", "cdp-url")
	if err != nil {
		_ = b.close()
		return nil, fmt.Errorf("agent-browser get cdp-url failed: %v (%s)", err, cdpOut)
	}
	b.cdpURL = parseCDPURLString(cdpOut)
	if b.cdpURL == "" {
		_ = b.close()
		return nil, fmt.Errorf("could not parse cdp-url from %q", cdpOut)
	}
	u, err := url.Parse(b.cdpURL)
	if err == nil {
		b.cdpPort = u.Port()
	}

	client, err := dialCDP(b.cdpURL)
	if err != nil {
		_ = b.close()
		return nil, err
	}
	b.client = client
	client.onEvent = b.handleEvent

	if err := b.identifyChrome(); err != nil {
		_ = b.close()
		return nil, err
	}
	// Explicit global clipboard grants plus per-origin grants in newPage.
	_, _ = b.client.call("Browser.grantPermissions", map[string]any{
		"permissions": []string{"clipboardReadWrite", "clipboardSanitizedWrite"},
	}, "")
	return b, nil
}

func parseCDPURLString(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var str string
	if json.Unmarshal([]byte(s), &str) == nil && strings.HasPrefix(str, "ws") {
		return str
	}
	var obj map[string]any
	if json.Unmarshal([]byte(s), &obj) == nil {
		for _, k := range []string{"cdpUrl", "cdpURL", "wsUrl", "wsURL", "url", "webSocketDebuggerUrl"} {
			if v, ok := obj[k].(string); ok && strings.HasPrefix(v, "ws") {
				return v
			}
		}
	}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ws://") || strings.HasPrefix(line, "wss://") {
			return strings.Fields(line)[0]
		}
	}
	return ""
}

func (b *browser) identifyChrome() error {
	if b.cdpPort == "" {
		return fmt.Errorf("no CDP port in %s", b.cdpURL)
	}
	out, _ := exec.Command("lsof", "-nP", "-iTCP:"+b.cdpPort, "-sTCP:LISTEN", "-t").CombinedOutput()
	pids := strings.Fields(string(out))
	if len(pids) == 0 {
		return fmt.Errorf("no listener PID found for CDP port %s", b.cdpPort)
	}
	b.chromePID = pids[0]
	argsOut, err := exec.Command("ps", "-p", b.chromePID, "-o", "args=").CombinedOutput()
	if err != nil {
		return fmt.Errorf("ps chrome pid %s: %v", b.chromePID, err)
	}
	argsStr := string(argsOut)
	if !strings.Contains(argsStr, "--headless") {
		return fmt.Errorf("refusing non-headless Chrome (pid %s args %s)", b.chromePID, argsStr)
	}
	re := regexp.MustCompile(`--user-data-dir=(\S+)`)
	if m := re.FindStringSubmatch(argsStr); len(m) > 1 {
		b.chromeUDD = m[1]
	}
	return nil
}

func (b *browser) handleEvent(method string, params json.RawMessage, sessionID string) {
	if method != "Network.requestWillBeSent" || sessionID == "" {
		return
	}
	var p struct {
		Request struct {
			URL string `json:"url"`
		} `json:"request"`
	}
	if json.Unmarshal(params, &p) != nil || p.Request.URL == "" {
		return
	}
	b.mu.Lock()
	pg := b.bySess[sessionID]
	b.mu.Unlock()
	if pg == nil {
		return
	}
	pg.mu.Lock()
	if len(pg.netURLs) < 2000 {
		pg.netURLs = append(pg.netURLs, p.Request.URL)
	}
	pg.mu.Unlock()
}

type page struct {
	br       *browser
	targetID string
	sessID   string

	mu      sync.Mutex
	netURLs []string
	closeMu sync.Mutex
	closed  bool
}

type rectBox struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

func originOfURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func (b *browser) newPage(rawURL string) (*page, error) {
	raw, err := b.client.call("Target.createTarget", map[string]any{
		"url": "about:blank",
	}, "")
	if err != nil {
		return nil, fmt.Errorf("Target.createTarget: %w", err)
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.TargetID == "" {
		return nil, fmt.Errorf("createTarget decode: %v %s", err, raw)
	}
	raw, err = b.client.call("Target.attachToTarget", map[string]any{
		"targetId": created.TargetID, "flatten": true,
	}, "")
	if err != nil {
		return nil, fmt.Errorf("Target.attachToTarget: %w", err)
	}
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &att); err != nil || att.SessionID == "" {
		return nil, fmt.Errorf("attach decode: %v", err)
	}
	pg := &page{br: b, targetID: created.TargetID, sessID: att.SessionID}
	b.mu.Lock()
	b.pages[pg.targetID] = pg
	b.bySess[pg.sessID] = pg
	b.mu.Unlock()

	for _, m := range []string{"Page.enable", "Runtime.enable", "DOM.enable", "Network.enable"} {
		if _, err := b.client.call(m, map[string]any{}, pg.sessID); err != nil {
			_ = pg.close()
			return nil, fmt.Errorf("%s: %w", m, err)
		}
	}
	if _, err := b.client.call("Emulation.setDeviceMetricsOverride", map[string]any{
		"width": 1280, "height": 900, "deviceScaleFactor": 1, "mobile": false,
	}, pg.sessID); err != nil {
		_ = pg.close()
		return nil, fmt.Errorf("setDeviceMetricsOverride: %w", err)
	}
	if _, err := b.client.call("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": initScript}, pg.sessID); err != nil {
		_ = pg.close()
		return nil, fmt.Errorf("addScriptToEvaluateOnNewDocument: %w", err)
	}
	if o := originOfURL(rawURL); o != "" {
		if _, err := b.client.call("Browser.grantPermissions", map[string]any{
			"origin":      o,
			"permissions": []string{"clipboardReadWrite", "clipboardSanitizedWrite"},
		}, ""); err != nil {
			_ = pg.close()
			return nil, fmt.Errorf("Browser.grantPermissions %s: %w", o, err)
		}
	}
	if _, err := b.client.call("Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}, pg.sessID); err != nil {
		_ = pg.close()
		return nil, err
	}
	if _, err := b.client.call("Page.bringToFront", map[string]any{}, pg.sessID); err != nil {
		_ = pg.close()
		return nil, err
	}
	if rawURL != "" && rawURL != "about:blank" {
		if err := pg.navigate(rawURL); err != nil {
			_ = pg.close()
			return nil, err
		}
	}
	return pg, nil
}

func (b *browser) close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	pages := make([]*page, 0, len(b.pages))
	for _, p := range b.pages {
		pages = append(pages, p)
	}
	b.mu.Unlock()

	for _, p := range pages {
		_ = p.close()
	}

	// w4 cleanup discipline, ported to Go:
	// 1. Close only our named agent-browser session.
	_, _ = runAB(context.Background(), b.abBin, b.sockDir, b.session, "close")
	time.Sleep(900 * time.Millisecond)

	// 2. Escalate owned --headless Chrome root if still alive and matching UDD.
	killOwnedChrome := func() {
		if b.chromePID == "" || b.chromeUDD == "" {
			return
		}
		argsBytes, err := exec.Command("ps", "-p", b.chromePID, "-o", "args=").CombinedOutput()
		if err != nil {
			return
		}
		argsStr := string(argsBytes)
		if strings.Contains(argsStr, b.chromeUDD) && strings.Contains(argsStr, "--headless") {
			_ = exec.Command("kill", "-9", b.chromePID).Run()
		}
	}
	// Kill any stray processes carrying our exact user-data-dir first.
	killByUDD(b.chromeUDD)
	killOwnedChrome()
	time.Sleep(300 * time.Millisecond)
	killByUDD(b.chromeUDD)

	// 3. Stop agent-browser daemons bound to our dedicated AGENT_BROWSER_SOCKET_DIR.
	out, err := exec.Command("python3", "-c", abDaemonStopPy, b.sockDir).CombinedOutput()
	if err != nil {
		return fmt.Errorf("agent-browser daemon cleanup failed: %v: %s", err, out)
	}
	if b.client != nil {
		b.client.close()
	}
	_ = os.RemoveAll(b.sockDir)

	// Verify chrome root is dead via ps.
	if b.chromePID != "" {
		if processAlive(b.chromePID) {
			return fmt.Errorf("chrome root pid %s still alive after cleanup", b.chromePID)
		}
	}
	// Verify CDP port is free.
	if b.cdpPort != "" && !portFree(b.cdpPort) {
		return fmt.Errorf("CDP port %s still bound after cleanup", b.cdpPort)
	}
	return nil
}

// abDaemonStopPy mirrors w4's env-scoped daemon killer (never touches foreign daemons).
const abDaemonStopPy = `
import os, signal, subprocess, sys, time
target = "AGENT_BROWSER_SOCKET_DIR=" + sys.argv[1]
fam = {os.getpid()}
p = os.getppid()
while p > 1:
    fam.add(p)
    try:
        p = int(subprocess.check_output(["ps", "-o", "ppid=", "-p", str(p)], text=True).strip())
    except Exception:
        break

def alive(pid):
    try:
        st = subprocess.check_output(["ps", "-o", "stat=", "-p", str(pid)], text=True).strip()
        return bool(st) and not st.startswith("Z")
    except Exception:
        return False

def victims():
    out = subprocess.check_output(["ps", "eww", "-ax", "-o", "pid=,args="], text=True, errors="replace")
    v = []
    for ln in out.splitlines():
        parts = ln.strip().split()
        if len(parts) < 2 or not parts[0].isdigit():
            continue
        pid = int(parts[0])
        if pid in fam:
            continue
        argv0 = os.path.basename(parts[1])
        arg2 = parts[2] if len(parts) > 2 and "=" not in parts[2] else ""
        if "agent-browser" not in argv0 and "/agent-browser/" not in arg2:
            continue
        if target in parts[2:] and alive(pid):
            v.append(pid)
    return sorted(set(v))

for pid in victims():
    try: os.kill(pid, signal.SIGTERM)
    except Exception: pass
time.sleep(0.8)
for pid in victims():
    try: os.kill(pid, signal.SIGKILL)
    except Exception: pass
time.sleep(0.2)
left = victims()
print("remaining_daemons=" + repr(left))
sys.exit(0 if not left else 1)
`

func killByUDD(udd string) {
	if udd == "" || len(udd) < 8 {
		return
	}
	out, err := exec.Command("ps", "-axo", "pid=,stat=,args=").CombinedOutput()
	if err != nil {
		return
	}
	for _, ln := range strings.Split(string(out), "\n") {
		fields := strings.Fields(ln)
		if len(fields) < 3 || !strings.Contains(ln, udd) {
			continue
		}
		if strings.HasPrefix(fields[1], "Z") {
			continue
		}
		pid := fields[0]
		if pid == strconv.Itoa(os.Getpid()) {
			continue
		}
		_ = exec.Command("kill", "-9", pid).Run()
	}
}

// ---------------------------------------------------------------------------
// Page helpers: eval, waitFor, real mouse/keyboard input, file upload.
// ---------------------------------------------------------------------------

func (p *page) close() error {
	p.closeMu.Lock()
	if p.closed {
		p.closeMu.Unlock()
		return nil
	}
	p.closed = true
	p.closeMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := p.br.client.callTimeout("Target.closeTarget", map[string]any{"targetId": p.targetID}, "", 5*time.Second)
	_ = ctx
	p.br.mu.Lock()
	delete(p.br.pages, p.targetID)
	delete(p.br.bySess, p.sessID)
	p.br.mu.Unlock()
	return err
}

func (p *page) networkURLs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.netURLs...)
}

func (p *page) evalRaw(expr string, awaitPromise bool) (json.RawMessage, error) {
	raw, err := p.br.client.call("Runtime.evaluate", map[string]any{
		"expression":    expr,
		"returnByValue": true,
		"awaitPromise":  awaitPromise,
	}, p.sessID)
	if err != nil {
		return nil, err
	}
	var r struct {
		Result struct {
			Type        string          `json:"type"`
			Value       json.RawMessage `json:"value"`
			Description string          `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}
	if r.ExceptionDetails != nil {
		desc := r.ExceptionDetails.Text
		if r.ExceptionDetails.Exception != nil && r.ExceptionDetails.Exception.Description != "" {
			desc = r.ExceptionDetails.Exception.Description
		}
		return nil, fmt.Errorf("JS exception: %s (expr=%.160s)", desc, expr)
	}
	if len(r.Result.Value) == 0 {
		return json.RawMessage("null"), nil
	}
	return r.Result.Value, nil
}

func (p *page) eval(expr string) (any, error) {
	raw, err := p.evalRaw(expr, true)
	if err != nil {
		return nil, err
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	return v, nil
}

func (p *page) evalInto(expr string, out any) error {
	raw, err := p.evalRaw(expr, true)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (p *page) evalBool(expr string) bool {
	v, err := p.eval("!!(" + expr + ")")
	if err != nil {
		return false
	}
	b, _ := v.(bool)
	return b
}

func (p *page) evalString(expr string) (string, error) {
	v, err := p.eval(expr)
	if err != nil {
		return "", err
	}
	if v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("expected string, got %T (%v)", v, v)
	}
	return s, nil
}

func (p *page) diag() string {
	expr := `(function(){
  try {
    var st = window.GoaChat && GoaChat.getState ? GoaChat.getState() : null;
    var modals = Array.from(document.querySelectorAll('dialog[open]')).map(function(d){ var h=d.querySelector('.gchat-modal-title'); return h?h.textContent:''; });
    return JSON.stringify({
      href: location.href,
      plane: document.body && document.body.dataset ? document.body.dataset.plane : '',
      conn: st ? st.connStatus : null,
      seq: st ? st.lastSeq : null,
      items: st && st.items ? st.items.length : null,
      pend: st && st.pendingInteractions ? st.pendingInteractions.size : null,
      ro: window.GoaChat && GoaChat.effectiveReadOnly ? GoaChat.effectiveReadOnly() : null,
      modals: modals,
      title: document.title
    });
  } catch (e) { return 'diag-err:' + String(e); }
})()`
	s, err := p.evalString(expr)
	if err != nil {
		return "diag-eval-err: " + err.Error()
	}
	return s
}

func (p *page) waitFor(what string, timeout time.Duration, condExpr string) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		ok, err := func() (bool, error) {
			v, err := p.eval("!!(" + condExpr + ")")
			if err != nil {
				return false, err
			}
			b, _ := v.(bool)
			return b, nil
		}()
		if err != nil {
			lastErr = err
		} else if ok {
			return nil
		}
		time.Sleep(60 * time.Millisecond)
	}
	return fmt.Errorf("timeout after %s waiting for %s (cond=%s, lastErr=%v)\ndiag=%s",
		timeout, what, condExpr, lastErr, p.diag())
}

func (p *page) navigate(rawURL string) error {
	_, err := p.br.client.call("Page.navigate", map[string]any{"url": rawURL}, p.sessID)
	return err
}

func (p *page) reload() error {
	_, err := p.br.client.call("Page.reload", map[string]any{"ignoreCache": true}, p.sessID)
	return err
}

func (p *page) bringToFront() {
	_, _ = p.br.client.call("Page.bringToFront", map[string]any{}, p.sessID)
	_, _ = p.br.client.call("Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true}, p.sessID)
}

func (p *page) rectOfSelector(sel string) (*rectBox, error) {
	selJSON, _ := json.Marshal(sel)
	expr := fmt.Sprintf(`(function(){
  var el = document.querySelector(%s);
  if (!el) return null;
  el.scrollIntoView({block: "center", inline: "center"});
  var r = el.getBoundingClientRect();
  return {x: r.left + r.width/2, y: r.top + r.height/2, w: r.width, h: r.height};
})()`, selJSON)
	var box *rectBox
	if err := p.evalInto(expr, &box); err != nil {
		return nil, err
	}
	return box, nil
}

func (p *page) mouseClickAt(x, y float64) error {
	c := p.br.client
	if _, err := c.call("Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved", "x": x, "y": y,
	}, p.sessID); err != nil {
		return err
	}
	if _, err := c.call("Input.dispatchMouseEvent", map[string]any{
		"type": "mousePressed", "x": x, "y": y, "button": "left", "clickCount": 1,
	}, p.sessID); err != nil {
		return err
	}
	time.Sleep(20 * time.Millisecond)
	_, err := c.call("Input.dispatchMouseEvent", map[string]any{
		"type": "mouseReleased", "x": x, "y": y, "button": "left", "clickCount": 1,
	}, p.sessID)
	return err
}

func (p *page) click(sel string) error {
	box, err := p.rectOfSelector(sel)
	if err != nil {
		return err
	}
	if box == nil {
		return fmt.Errorf("selector %s not found", sel)
	}
	return p.mouseClickAt(box.X, box.Y)
}

// clickButton clicks a button matched inside rootSel by exact aria-label or text.
func (p *page) clickButton(rootSel, label string) error {
	rootJSON := jsonString(rootSel)
	labelJSON := jsonString(label)
	_, err := p.eval(`(function(){
  var roots = document.querySelectorAll(` + rootJSON + `);
  for (var r = 0; r < roots.length; r++) {
    var bs = roots[r].querySelectorAll('button');
    for (var i = 0; i < bs.length; i++) {
      var b = bs[i];
      if (b.disabled) continue;
      var al = b.getAttribute('aria-label') || '';
      var tx = (b.textContent || '').trim();
      if (al === ` + labelJSON + ` || tx === ` + labelJSON + `) {
        document.querySelectorAll('[data-w5-ct]').forEach(function(n){ n.removeAttribute('data-w5-ct'); });
        b.setAttribute('data-w5-ct', '1');
        return true;
      }
    }
  }
  return false;
})()`)
	if err != nil {
		return err
	}
	found := p.evalBool(`!!document.querySelector('[data-w5-ct]')`)
	if !found {
		return fmt.Errorf("button %q not found inside %q", label, rootSel)
	}
	cerr := p.click(`[data-w5-ct]`)
	_, _ = p.eval(`(function(){document.querySelectorAll('[data-w5-ct]').forEach(function(n){ n.removeAttribute('data-w5-ct'); }); return true;})()`)
	return cerr
}

func (p *page) clickKey(sel string, key, code string, vk int, text string, modifiers int) error {
	if sel != "" {
		if err := p.click(sel); err != nil {
			return err
		}
	}
	return p.pressKey(key, code, vk, text, modifiers)
}

func (p *page) pressKey(key, code string, vk int, text string, modifiers int) error {
	down := map[string]any{
		"type":                  "keyDown",
		"key":                   key,
		"code":                  code,
		"windowsVirtualKeyCode": vk,
		"nativeVirtualKeyCode":  vk,
	}
	if text != "" {
		down["text"] = text
	}
	if modifiers != 0 {
		down["modifiers"] = modifiers
	}
	if _, err := p.br.client.call("Input.dispatchKeyEvent", down, p.sessID); err != nil {
		return err
	}
	up := map[string]any{
		"type":                  "keyUp",
		"key":                   key,
		"code":                  code,
		"windowsVirtualKeyCode": vk,
		"nativeVirtualKeyCode":  vk,
	}
	if modifiers != 0 {
		up["modifiers"] = modifiers
	}
	_, err := p.br.client.call("Input.dispatchKeyEvent", up, p.sessID)
	return err
}

func (p *page) pressEnter() error  { return p.pressKey("Enter", "Enter", 13, "\r", 0) }
func (p *page) pressEscape() error { return p.pressKey("Escape", "Escape", 27, "", 0) }

func (p *page) insertText(text string) error {
	_, err := p.br.client.call("Input.insertText", map[string]any{"text": text}, p.sessID)
	return err
}

func (p *page) typeInto(sel, text string) error {
	if err := p.click(sel); err != nil {
		return err
	}
	if err := p.insertText(text); err != nil {
		return err
	}
	time.Sleep(40 * time.Millisecond)
	return nil
}

// screenshot captures the visible viewport as PNG and writes it to path.
func (p *page) screenshot(path string) error {
	raw, err := p.br.client.call("Page.captureScreenshot", map[string]any{
		"format": "png", "fromSurface": true,
	}, p.sessID)
	if err != nil {
		return fmt.Errorf("Page.captureScreenshot: %w", err)
	}
	var res struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil || res.Data == "" {
		return fmt.Errorf("captureScreenshot decode: %v", err)
	}
	png, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		return fmt.Errorf("screenshot base64: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, png, 0o644)
}

// setViewport resizes the page viewport for responsive-layout assertions.
func (p *page) setViewport(width, height int, mobile bool) error {
	_, err := p.br.client.call("Emulation.setDeviceMetricsOverride", map[string]any{
		"width": width, "height": height, "deviceScaleFactor": 1, "mobile": mobile,
	}, p.sessID)
	return err
}

// emulateColorScheme overrides prefers-color-scheme for the page.
func (p *page) emulateColorScheme(scheme string) error {
	_, err := p.br.client.call("Emulation.setEmulatedMedia", map[string]any{
		"features": []map[string]any{{"name": "prefers-color-scheme", "value": scheme}},
	}, p.sessID)
	return err
}

// cdpTarget is one entry from Target.getTargets.
type cdpTarget struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	URL      string `json:"url"`
	Title    string `json:"title"`
}

func (b *browser) targets() ([]cdpTarget, error) {
	raw, err := b.client.call("Target.getTargets", map[string]any{}, "")
	if err != nil {
		return nil, err
	}
	var res struct {
		TargetInfos []cdpTarget `json:"targetInfos"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.TargetInfos, nil
}

// knownTargetIDs snapshots the currently registered page target ids.
func (b *browser) knownTargetIDs() map[string]bool {
	out := make(map[string]bool)
	b.mu.Lock()
	defer b.mu.Unlock()
	for id := range b.pages {
		out[id] = true
	}
	return out
}

// attachPage adopts an already-existing page target (for example a tab opened
// by a target=_blank link) into the shared page registry.
func (b *browser) attachPage(targetID string) (*page, error) {
	raw, err := b.client.call("Target.attachToTarget", map[string]any{
		"targetId": targetID, "flatten": true,
	}, "")
	if err != nil {
		return nil, fmt.Errorf("Target.attachToTarget(%s): %w", targetID, err)
	}
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &att); err != nil || att.SessionID == "" {
		return nil, fmt.Errorf("attach decode: %v", err)
	}
	pg := &page{br: b, targetID: targetID, sessID: att.SessionID}
	b.mu.Lock()
	b.pages[pg.targetID] = pg
	b.bySess[pg.sessID] = pg
	b.mu.Unlock()
	for _, m := range []string{"Page.enable", "Runtime.enable", "DOM.enable", "Network.enable"} {
		if _, err := b.client.call(m, map[string]any{}, pg.sessID); err != nil {
			_ = pg.close()
			return nil, fmt.Errorf("%s: %w", m, err)
		}
	}
	if _, err := b.client.call("Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": initScript}, pg.sessID); err != nil {
		_ = pg.close()
		return nil, err
	}
	// A target adopted after its document already parsed never ran the init
	// script: addScriptToEvaluateOnNewDocument only applies from the next
	// document onward. Reload once so every assertion made through this handle
	// (CSP reports, console errors, fetch/WS capture) sees a fully installed
	// probe, and so it covers the page load itself rather than only later calls.
	if !pg.evalBool(`!!window.__w5`) {
		if _, err := b.client.call("Page.reload", map[string]any{"ignoreCache": false}, pg.sessID); err != nil {
			_ = pg.close()
			return nil, fmt.Errorf("Page.reload: %w", err)
		}
		if err := pg.waitFor("init probe installed after reload", 20*time.Second, `!!window.__w5`); err != nil {
			_ = pg.close()
			return nil, err
		}
	}
	return pg, nil
}

// waitNewPage waits for a page target that did not exist in `before` and whose
// URL contains urlSubstr, then attaches to it.
func (b *browser) waitNewPage(urlSubstr string, before map[string]bool, timeout time.Duration) (*page, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		targets, err := b.targets()
		if err != nil {
			lastErr = err
		} else {
			for _, t := range targets {
				if t.Type != "page" || before[t.TargetID] || !strings.Contains(t.URL, urlSubstr) {
					continue
				}
				pg, err := b.attachPage(t.TargetID)
				if err != nil {
					lastErr = err
					continue
				}
				return pg, nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, fmt.Errorf("timeout after %s waiting for new tab containing %q (lastErr=%v)", timeout, urlSubstr, lastErr)
}

func (p *page) setFileInput(sel, filePath string) error {
	docRaw, err := p.br.client.call("DOM.getDocument", map[string]any{"depth": 0}, p.sessID)
	if err != nil {
		return err
	}
	var docRes struct {
		Root struct {
			NodeID int `json:"nodeId"`
		} `json:"root"`
	}
	if err := json.Unmarshal(docRaw, &docRes); err != nil {
		return err
	}
	qRaw, err := p.br.client.call("DOM.querySelector", map[string]any{
		"nodeId": docRes.Root.NodeID, "selector": sel,
	}, p.sessID)
	if err != nil {
		return err
	}
	var qRes struct {
		NodeID int `json:"nodeId"`
	}
	if err := json.Unmarshal(qRaw, &qRes); err != nil || qRes.NodeID == 0 {
		return fmt.Errorf("DOM.querySelector %s failed: %v", sel, err)
	}
	_, err = p.br.client.call("DOM.setFileInputFiles", map[string]any{
		"nodeId": qRes.NodeID, "files": []string{filePath},
	}, p.sessID)
	return err
}
