//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestDefaultChatAndPlaneOverrides pins the default plane of `goa server`:
// a plain server serves the native chat shell, and ?ui=blocks / ?ui=cells
// (plus the explicit --server-ui legacy flags) still serve the console planes.
func TestDefaultChatAndPlaneOverrides(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "chat-default"})
	sid := serverSessionID(srv)
	if sid == "" {
		t.Fatal("empty session id")
	}

	t.Run("default_chat_html_and_live", func(t *testing.T) {
		res, err := doHTTPRequest(srv.baseURL, "GET", sessionPath(sid), nil, http.Header{
			"Origin": []string{srv.baseURL},
		}, nil, 5*time.Second)
		if err != nil || res.Status != 200 {
			t.Fatalf("GET /s/%s status=%d err=%v", sid, res.Status, err)
		}
		html := string(res.Body)
		if !strings.Contains(html, `data-plane="chat"`) {
			t.Fatalf("default page is not the chat plane")
		}
		if !strings.Contains(html, `data-default-ui="chat"`) {
			t.Fatalf("default page does not advertise defaultUi=chat")
		}
		if !strings.Contains(html, "chat-md.js") {
			t.Fatal("default chat page must load chat scripts")
		}

		p := openLiveChatPage(t, srv, sid, "")
		if !p.evalBool(`document.body.dataset.plane === 'chat' && document.body.dataset.defaultUi === 'chat'`) {
			t.Fatalf("default URL did not boot the chat plane; diag=%s", p.diag())
		}
		if p.evalBool(`typeof window.GoaChat === 'undefined'`) {
			t.Fatal("default page did not boot GoaChat")
		}
	})

	t.Run("ui_blocks_override_on_chat_server_and_cross_plane_live", func(t *testing.T) {
		pChat := openLiveChatPage(t, srv, sid, "")
		if !pChat.evalBool(`document.body.dataset.plane === 'chat' && document.body.dataset.defaultUi === 'chat'`) {
			t.Fatalf("expected chat shell with defaultUi=chat; diag=%s", pChat.diag())
		}
		gotSID := pChat.evalStringOrEmpty(`GoaChat.getState().sessionId`)
		if gotSID != sid {
			t.Fatalf("chat sessionId=%q want %q", gotSID, sid)
		}
		role := pChat.evalStringOrEmpty(`GoaChat.getState().role`)
		if role != "driver" {
			t.Fatalf("expected chat tab to be driver, got role=%q", role)
		}

		pBlocks := newBrowserPage(t, sessionURL(srv.baseURL, sid, "ui=blocks"))
		if err := pBlocks.waitFor("blocks live", 30*time.Second,
			"document.body.dataset.plane==='blocks' && document.getElementById('status') && document.getElementById('status').dataset.state==='live'"); err != nil {
			t.Fatal(err)
		}
		if !pBlocks.evalBool(`typeof window.GoaChat === 'undefined'`) {
			t.Fatal("blocks page unexpectedly booted GoaChat")
		}

		// Send a prompt from native chat on the default server.
		sendPromptAndWaitText(t, pChat, "hello from native chat on default server", "DEFAULT-MOCK-OK", 20*time.Second)

		// Chat plane never touches console-sim routes or non-chat planes.
		badConsole := pChat.evalBool(`(function(){
  var f = (window.__w5 && __w5.fetches) || [];
  for (var i = 0; i < f.length; i++) {
    var u = new URL(f[i].url, location.href);
    if (u.pathname === '/input' || u.pathname === '/key' || u.pathname === '/resize' || u.pathname === '/upload') return true;
    if (u.pathname === '/events' && u.searchParams.get('plane') && u.searchParams.get('plane') !== 'chat') return true;
  }
  var ws = (window.__w5 && __w5.wsURLs) || [];
  for (var j = 0; j < ws.length; j++) {
    var w = new URL(ws[j], location.href);
    if (w.searchParams.get('plane') !== 'chat') return true;
  }
  return false;
})()`)
		if badConsole {
			t.Fatalf("chat tab issued console-sim I/O or non-chat plane stream: diag=%s", pChat.diag())
		}
		wsCount, _ := pChat.eval(`(window.__w5 && window.__w5.wsURLs.length) || 0`)
		if n, _ := wsCount.(float64); n < 1 {
			t.Fatalf("expected at least one WS connection from chat tab, got %v", wsCount)
		}

		// Blocks tab stays live on blocks plane; chat activity did not corrupt it.
		if !pBlocks.evalBool(`document.body.dataset.plane==='blocks'`) {
			t.Fatal("blocks tab lost blocks plane")
		}
		if !pBlocks.evalBool(`document.getElementById('status') && document.getElementById('status').dataset.state==='live'`) {
			t.Fatalf("blocks tab status not live after chat turn: %s", pBlocks.diag())
		}

		// Default page for OTHER clients is still chat (no server-wide flip).
		res, err := doHTTPRequest(srv.baseURL, "GET", sessionPath(sid), nil, nil, nil, 5*time.Second)
		if err != nil || !strings.Contains(string(res.Body), `data-plane="chat"`) {
			t.Fatalf("server default flipped away from chat after ?ui=blocks: err=%v", err)
		}
	})

	t.Run("plain_and_text_win_over_ui_query", func(t *testing.T) {
		for _, path := range []string{
			"/s/" + urlPathEscape(sid) + "?ui=chat&mode=plain",
			"/s/" + urlPathEscape(sid) + "?mode=plain&ui=chat",
		} {
			res, err := doHTTPRequest(srv.baseURL, "GET", path, nil, nil, nil, 5*time.Second)
			if err != nil || res.Status != 200 {
				t.Fatalf("GET %s status=%d err=%v", path, res.Status, err)
			}
			if strings.Contains(string(res.Body), "chat-md.js") || strings.Contains(string(res.Body), `data-plane="chat"`) {
				t.Fatalf("mode=plain did not win over ?ui=chat for %s", path)
			}
		}
		txt, err := doHTTPRequest(srv.baseURL, "GET", "/s/"+urlPathEscape(sid)+"/text", nil, nil, nil, 5*time.Second)
		if err != nil || txt.Status != 200 {
			t.Fatalf("GET /text status=%d err=%v", txt.Status, err)
		}
		if strings.Contains(string(txt.Body), "gchat-stream") || strings.Contains(string(txt.Body), "<html") {
			t.Fatal("/text returned HTML chat shell instead of plain-text mirror")
		}
	})
}

// TestExplicitLegacyUIFlagsServeConsolePlanes proves the blocks/cells planes stay
// available through --server-ui after chat became the default.
func TestExplicitLegacyUIFlagsServeConsolePlanes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		ui      string
		label   string
		planeAt string
	}{
		{ui: "blocks", label: "flag-blocks", planeAt: `data-plane="blocks"`},
		{ui: "cells", label: "flag-cells", planeAt: `data-plane="cells"`},
	} {
		t.Run(tc.ui, func(t *testing.T) {
			t.Parallel()
			srv := newTestServer(t, serverSpec{label: tc.label, extraArgs: []string{"--server-ui", tc.ui}})
			sid := serverSessionID(srv)
			res, err := doHTTPRequest(srv.baseURL, "GET", sessionPath(sid), nil, nil, nil, 5*time.Second)
			if err != nil || res.Status != 200 {
				t.Fatalf("GET /s/%s status=%d err=%v", sid, res.Status, err)
			}
			html := string(res.Body)
			if !strings.Contains(html, tc.planeAt) {
				t.Fatalf("--server-ui %s default page is not %s", tc.ui, tc.ui)
			}
			if strings.Contains(html, "chat-md.js") {
				t.Fatalf("--server-ui %s page must not load chat scripts", tc.ui)
			}
			if !strings.Contains(html, "app.js") {
				t.Fatalf("--server-ui %s page should load console app.js", tc.ui)
			}
		})
	}
}

func TestServerUIFlagEnvYAMLAndConflictValidation(t *testing.T) {
	t.Parallel()
	sidAndHTML := func(s *chatServer, query string) string {
		res, err := doHTTPRequest(s.baseURL, "GET", sessionPath(serverSessionID(s))+querySuffix(query), nil, nil, nil, 5*time.Second)
		if err != nil || res.Status != 200 {
			t.Fatalf("GET session page (%q) status=%d err=%v", query, res.Status, err)
		}
		return string(res.Body)
	}

	t.Run("flag_chat_default_and_overrides", func(t *testing.T) {
		srv := newTestServer(t, serverSpec{label: "flag-chat", extraArgs: []string{"--server-ui", "chat"}})
		sid := serverSessionID(srv)
		html := sidAndHTML(srv, "")
		if !strings.Contains(html, `data-plane="chat"`) || !strings.Contains(html, `data-default-ui="chat"`) {
			t.Fatalf("--server-ui chat default page missing chat shell attributes")
		}
		// Load default URL without ?ui= in a real browser.
		p := newBrowserPage(t, sessionURL(srv.baseURL, sid, ""))
		waitChatLive(t, p, 25*time.Second)
		if !p.evalBool(`document.body.dataset.plane === 'chat' && document.body.dataset.defaultUi === 'chat'`) {
			t.Fatal("default chat URL did not boot chat plane")
		}
		// ?ui=bogus falls back to server default chat.
		if !strings.Contains(sidAndHTML(srv, "?ui=bogus"), `data-plane="chat"`) {
			t.Fatal("unknown ?ui value did not fall back to server default chat")
		}
		// ?ui=blocks serves console blocks page; chat scripts absent.
		htmlB := sidAndHTML(srv, "?ui=blocks")
		if !strings.Contains(htmlB, `data-plane="blocks"`) || strings.Contains(htmlB, "chat-md.js") {
			t.Fatal("?ui=blocks on chat server did not render blocks console")
		}
		pB := newBrowserPage(t, sessionURL(srv.baseURL, sid, "ui=blocks"))
		if err := pB.waitFor("blocks console on chat server live", 25*time.Second,
			"document.body.dataset.plane==='blocks' && document.getElementById('status') && document.getElementById('status').dataset.state==='live'"); err != nil {
			t.Fatal(err)
		}
		// ?ui=chat&mode=plain still plain on chat-default server.
		if strings.Contains(sidAndHTML(srv, "?ui=chat&mode=plain"), "chat-md.js") {
			t.Fatal("mode=plain failed on chat-default server")
		}
	})

	t.Run("yaml_and_env_and_server_cells_precedence", func(t *testing.T) {
		sYAML := newTestServer(t, serverSpec{label: "yaml-chat", configUI: "chat"})
		if !strings.Contains(sidAndHTML(sYAML, ""), `data-plane="chat"`) {
			t.Fatal("YAML server.ui=chat not honored")
		}
		sEnv := newTestServer(t, serverSpec{label: "env-chat", extraEnv: []string{"GOA_SERVER_UI=chat"}})
		if !strings.Contains(sidAndHTML(sEnv, ""), `data-plane="chat"`) {
			t.Fatal("GOA_SERVER_UI=chat not honored")
		}
		sCells := newTestServer(t, serverSpec{label: "cells-over-yaml", configUI: "chat", extraArgs: []string{"--server-cells"}})
		if !strings.Contains(sidAndHTML(sCells, ""), `data-plane="cells"`) {
			t.Fatal("--server-cells must win over YAML server.ui=chat")
		}
	})

	t.Run("conflicting_and_invalid_flags_refused_before_listen", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			args []string
			want string
		}{
			{name: "cells_and_chat", args: []string{"--server-ui", "chat", "--server-cells"}, want: "server-cells"},
			{name: "cells_and_blocks", args: []string{"--server-cells", "--server-ui", "blocks"}, want: "server"},
			{name: "bogus_ui", args: []string{"--server-ui", "fancy"}, want: "server-ui"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				port, _ := freeTCPPort()
				pstr := strconv.Itoa(port)
				args := append([]string{"server", "--server-addr", "127.0.0.1:" + pstr}, tc.args...)
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, env.goaBin, args...)
				tmpHome := t.TempDir()
				cmd.Env = append(os.Environ(), "HOME="+tmpHome, "GOA_HOME="+filepath.Join(tmpHome, "gh"))
				out, err := cmd.CombinedOutput()
				if err == nil {
					t.Fatalf("expected non-zero exit for %v, got success: %s", tc.args, out)
				}
				if !strings.Contains(strings.ToLower(string(out)), tc.want) {
					t.Fatalf("expected error mentioning %q, got: %s", tc.want, out)
				}
				if !portFree(pstr) {
					t.Fatalf("refused config still left port %s bound", pstr)
				}
			})
		}
	})
}

func TestLazyRenderLoopWithGoAttachOnChatServer(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "lazy-render", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)

	pChat := newBrowserPage(t, sessionURL(srv.baseURL, sid, ""))
	waitChatLive(t, pChat, 25*time.Second)

	// Chat works before any console client (renderLoop not started).
	sendPromptAndWaitText(t, pChat, "W5-LAZY before attach", "LAZY-REPLY-OK", 20*time.Second)

	// Attach a real `goa attach` PTY client, type text, verify it reaches the
	// server grid (proves lazy renderLoop painted CellGrid), detach with Ctrl+].
	typed := "w5-lazy-typed-42"
	report := runPTYAttachAndDetach(t, srv, typed)

	if !report.GotANSI || report.BytesInitial < 50 {
		t.Fatalf("goa attach rendered no ANSI TUI frames: %+v", report)
	}
	if !report.TypedInGrid {
		t.Fatalf("typed text %q did not reach server grid /text: %+v", typed, report)
	}
	if !report.DetachedClean {
		t.Fatalf("goa attach Ctrl+] did not detach cleanly: %+v", report)
	}
	t.Logf("goa attach PTY report: exit_code=%d bytes_initial=%d bytes_total=%d", report.ExitCode, report.BytesInitial, report.BytesTotal)

	// Chat transport on the same server is still live and still drives turns.
	pChat.bringToFront()
	if !pChat.evalBool(`GoaChat.getState().connStatus === 'live'`) {
		t.Fatalf("chat transport died across lazy renderLoop start: %s", pChat.diag())
	}
	if err := promptViaAction(pChat, "W5-LAZY after attach", "auto"); err != nil {
		t.Fatalf("prompt after attach: %v", err)
	}
	if err := pChat.waitFor("second lazy reply", 20*time.Second, fmt.Sprintf(`(function(){
  var st = GoaChat.getState();
  if (!st || st.status.busy) return false;
  var n = 0;
  for (var i = 0; i < st.items.length; i++) {
    var it = st.items[i];
    if (it && it.kind === 'assistant' && (it.markdown || '').indexOf('LAZY-REPLY-OK') >= 0) n++;
  }
  return n >= 2;
})()`)); err != nil {
		t.Fatalf("chat did not complete turn after goa attach detach: %v\ndiag=%s", err, pChat.diag())
	}

	// Verify no stray `goa attach` process remains.
	if strings.Contains(processListArgs(), "attach") {
		for _, ln := range strings.Split(processListArgs(), "\n") {
			if strings.Contains(ln, "attach") && strings.Contains(ln, srv.portStr) {
				t.Fatalf("goa attach process still running: %s", ln)
			}
		}
	}
}

type attachReport struct {
	GotANSI       bool   `json:"got_ansi"`
	BytesInitial  int    `json:"bytes_initial"`
	BytesTotal    int    `json:"bytes_total"`
	TypedInGrid   bool   `json:"typed_in_grid"`
	DetachedClean bool   `json:"detached_clean"`
	ExitCode      int    `json:"exit_code"`
	Note          string `json:"note"`
}

func runPTYAttachAndDetach(t *testing.T, srv *chatServer, typed string) attachReport {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", "-c", attachPTYScript, env.goaBin, "127.0.0.1:"+srv.portStr, srv.portStr, typed, serverSessionID(srv))
	cmd.Dir = srv.projDir
	cmd.Env = cleanServerEnv(srv.homeDir, srv.osHomeDir, []string{"TERM=xterm-256color"})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("attach PTY script failed: %v\n%s", err, out)
	}
	// Last line of output is JSON report (script prints nothing else to stdout).
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	var rep attachReport
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &rep); err != nil {
		t.Fatalf("parse attach JSON report %q: %v (full=%s)", lines[len(lines)-1], err, out)
	}
	return rep
}

const attachPTYScript = `
import json, os, select, signal, sys, time, urllib.request, pty

goa_bin, server_arg, port_s, typed, sid = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4], sys.argv[5]
text_url = "http://127.0.0.1:" + port_s + "/s/" + sid + "/text"
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

pid, fd = pty.fork()
if pid == 0:
    try:
        os.environ["TERM"] = "xterm-256color"
        os.execv(goa_bin, ["goa", "attach", "--server", server_arg])
    except Exception:
        os._exit(127)

buf = bytearray()
detached = False
exit_code = -1
note = ""

def drain(seconds):
    end = time.time() + seconds
    while time.time() < end:
        r, _, _ = select.select([fd], [], [], min(0.1, max(0.01, end - time.time())))
        if not r:
            continue
        try:
            data = os.read(fd, 65536)
        except OSError:
            return False
        if not data:
            return False
        buf.extend(data)
    return True

try:
    deadline = time.time() + 30
    while time.time() < deadline:
        if b"\x1b[" in buf and len(buf) > 100:
            break
        drain(0.3)
    initial_len = len(buf)
    got_ansi = b"\x1b[" in bytes(buf) and initial_len > 50
    if not got_ansi:
        note = "no initial ANSI frame"
    # Let initial TUI frame and lazy renderLoop settle before typing keys.
    drain(2.0)
    initial_len = len(buf)
    got_ansi = b"\x1b[" in bytes(buf) and initial_len > 50

    for ch in typed:
        os.write(fd, ch.encode("utf-8"))
        drain(0.02)
    typed_in_grid = False
    t_end = time.time() + 10
    while time.time() < t_end:
        drain(0.4)
        try:
            with opener.open(text_url, timeout=3) as resp:
                txt = resp.read().decode("utf-8", "replace")
            if typed in txt:
                typed_in_grid = True
                break
        except Exception:
            pass

    os.write(fd, b"\x1d")
    d_end = time.time() + 15
    while time.time() < d_end:
        drain(0.2)
        wpid, status = os.waitpid(pid, os.WNOHANG)
        if wpid == pid:
            detached = True
            exit_code = os.WEXITSTATUS(status) if os.WIFEXITED(status) else -int(status)
            break
finally:
    try:
        os.close(fd)
    except Exception:
        pass
    if not detached:
        try:
            os.kill(pid, signal.SIGKILL)
        except Exception:
            pass
        try:
            os.waitpid(pid, 0)
        except Exception:
            pass

print(json.dumps({
    "got_ansi": got_ansi,
    "bytes_initial": initial_len,
    "bytes_total": len(buf),
    "typed_in_grid": typed_in_grid,
    "detached_clean": detached,
    "exit_code": exit_code,
    "note": note,
}))
`

func processListArgs() string {
	out, _ := exec.Command("ps", "-axo", "pid=,args=").CombinedOutput()
	return string(out)
}

func sessionPath(sid string) string { return "/s/" + urlPathEscape(sid) }

func querySuffix(q string) string {
	if q == "" {
		return ""
	}
	if strings.HasPrefix(q, "?") {
		return q
	}
	return "?" + q
}

func (p *page) evalStringOrEmpty(expr string) string {
	s, _ := p.evalString(expr)
	return s
}
