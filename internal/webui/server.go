// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pijalu/goa/tui"
)

// DefaultAddr is the listen address used when none is given. It is loopback
// on purpose: the no-auth web UI is only safe on this machine, so the default
// is the one address where it is.
const DefaultAddr = "127.0.0.1:8080"

// Keepalive is the WebSocket liveness policy: how often the server pings, and
// how long a socket with no traffic at all may stay open. The zero value means
// the production defaults.
//
// It is a value object rather than two constants because a test must be able to
// shrink both — the production numbers are minutes, which no unit test can wait
// for, and a policy that cannot be tested is a policy that silently rots.
type Keepalive struct {
	// PingInterval is how often an idle socket is pinged. A browser that is
	// merely *watching* sends nothing for minutes on end, so without a ping the
	// read deadline below would close every idle tab.
	PingInterval time.Duration
	// ReadTimeout is how long the socket may go without a single inbound byte
	// (client message or pong) before the server gives up on it.
	ReadTimeout time.Duration
}

// Production keepalive defaults (spec §11.1: ping every 30 s, drop after two
// missed pongs).
const (
	defaultPingInterval = 30 * time.Second
	defaultReadTimeout  = 5 * time.Minute
)

// ping returns the effective ping interval.
func (k Keepalive) ping() time.Duration {
	if k.PingInterval <= 0 {
		return defaultPingInterval
	}
	return k.PingInterval
}

// read returns the effective read deadline.
func (k Keepalive) read() time.Duration {
	if k.ReadTimeout <= 0 {
		return defaultReadTimeout
	}
	return k.ReadTimeout
}

// ServerOptions configures the HTTP surface. Phase 0 ships the loopback-safe
// subset; auth (§10) and the SSE/plain transports arrive in phase 3.
type ServerOptions struct {
	// Addr is the listen address ("127.0.0.1:8080" by default).
	Addr string
	// SessionID is the current core.SessionStore id — the /s/<id> namespace.
	SessionID func() string
	// MaxClients caps attached browsers.
	MaxClients int
	// ReadOnly makes every attached browser a viewer: keystrokes and uploads
	// are refused with an explicit notice instead of silently doing nothing,
	// so a shared screen can never be driven by a passer-by.
	ReadOnly bool
	// Auth selects the authentication scheme and its credentials (spec §10).
	// The zero value is AuthNone, which CheckExposure permits on loopback only.
	Auth AuthConfig
	// InsecureNoAuth is the operator's explicit acceptance of serving without
	// credentials on a non-loopback address (--insecure-no-auth).
	InsecureNoAuth bool
	// Keepalive tunes the WebSocket liveness policy (zero = defaults).
	Keepalive Keepalive
	// Plane selects what the server ships (specs/webui.md §22). The zero
	// value is PlaneCells — the proven v1 pipeline — so every caller that
	// does not opt in keeps today's exact behaviour. Production `goa server`
	// opts into PlaneBlocks.
	Plane Plane
	// Ready, when non-nil, holds every request until the session behind the
	// server has finished wiring itself up. The listener binds before the app
	// builds its engine, so without this an early client can attach and type
	// into a half-built session — keystrokes that are silently lost (bugs.md
	// B7). Waiting is deterministic where replaying into a partially assembled
	// engine is not: the request is answered by a session that can act on it.
	Ready <-chan struct{}
	// Logger receives lifecycle messages; nil uses the standard logger.
	Logger *log.Logger
	// DefaultUI selects the page surface served at start ("blocks" | "chat" |
	// "cells"). It is a start-time parameter: no request may switch it
	// afterwards. Empty derives from Plane. `?mode=plain`, /page and /text
	// always win over the surface.
	DefaultUI string
	// Chat is the native chat backend (nil = chat disabled: chat routes answer
	// JSON 404 and chat page requests fall back to the console shell).
	Chat ChatSurface
	// ChatHub, when non-nil, is the pre-created Hub shared with a
	// ChatHubBridge constructed before NewServer (so chat and console planes
	// share driver/viewer caps). Nil allocates a fresh Hub.
	ChatHub *Hub
	// EnsureRenderLoop, when non-nil, lazily starts the legacy terminal render
	// loop before serving PlaneCells/PlaneBlocks console traffic (chat-default
	// servers never start it for chat clients). Nil is a no-op.
	EnsureRenderLoop func()
}

// Server wires the virtual terminal, the hub and the HTTP routes together.
//
//	Browser ──/ws──► wsClient ──► Hub ◄── VirtualTerminal ◄── TUI engine
//	                                       │
//	                              CellGrid (tui.TermEmulator)
type Server struct {
	opts ServerOptions
	term *VirtualTerminal
	hub  *Hub
	page *HTMLPage
	// ui is the page surface resolved once at start (see ResolveUI). It is a
	// start-time parameter: ?ui= in a request URL is ignored, and the UI never
	// offers surface navigation.
	ui string
	// chatPage is the native chat shell renderer.
	chatPage *ChatHTMLPage
	mux      *http.ServeMux
	// guard is the shared hardening chain (security headers, body limit,
	// origin guard, auth gate) — the identical implementation every goa HTTP
	// surface composes.
	guard *Guard
	// handler is the fully wrapped chain — compression, body limit, origin
	// guard, auth, response hardening — the single entry point every caller
	// (Serve, Listen, Handler) goes through.
	handler http.Handler
	http    *http.Server
	log     *log.Logger
	upgr    websocket.Upgrader
	// keepalive is the socket liveness policy every attached transport uses.
	keepalive Keepalive

	// sessionMu guards the session-rotation bookkeeping: lastSession is the id
	// the server last saw, retired the ids a page may still be holding after a
	// rotation. Both exist so `/new` in the browser rotates the conversation
	// without stranding the tab on a URL that no longer resolves (spec §8).
	sessionMu   sync.Mutex
	lastSession string
	retired     map[string]struct{}

	// boundMu guards bound: Listen writes it on the serving goroutine while
	// Addr/URL read it from another (the CLI prints the URL as soon as the
	// socket is up).
	boundMu sync.RWMutex
	bound   string
}

// NewServer builds a server around a virtual terminal sized cols×rows.
//
// It panics on a configuration that would be unsafe to serve (unknown auth
// mode, missing credentials, unauthenticated non-loopback bind). A server that
// refuses to be constructed is better than one that starts and answers: the
// caller here is a CLI whose only remedy is to stop with a message.
func NewServer(term *VirtualTerminal, cols, rows int, opts ServerOptions) *Server {
	if opts.Addr == "" {
		opts.Addr = DefaultAddr
	}
	if opts.SessionID == nil {
		opts.SessionID = func() string { return "" }
	}
	if err := CheckExposure(opts.Addr, opts.Auth, opts.InsecureNoAuth); err != nil {
		panic(fmt.Sprintf("webui: %v", err))
	}
	guard, err := NewGuard(opts.Auth, 0)
	if err != nil {
		panic(fmt.Sprintf("webui: %v", err))
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.Default()
	}
	hub := opts.ChatHub
	if hub == nil {
		hub = NewHub(opts.MaxClients)
	}
	s := &Server{
		opts:        opts,
		term:        term,
		hub:         hub,
		page:        NewHTMLPage(),
		chatPage:    NewChatHTMLPage(),
		guard:       guard,
		log:         logger,
		keepalive:   opts.Keepalive,
		retired:     map[string]struct{}{},
		lastSession: opts.SessionID(),
		ui:          ResolveUI(opts.DefaultUI, opts.Plane),
	}
	term.Resize(cols, rows)
	term.SetSink(s.hub)
	term.SetPlane(opts.Plane)
	s.upgr = websocket.Upgrader{
		ReadBufferSize:  4096,
		WriteBufferSize: 4096,
		// Same-origin only: a browser-reachable agent must not accept a
		// cross-origin socket that can drive it (spec §10.3).
		CheckOrigin: sameOrigin,
		// permessage-deflate, negotiated per connection: each frame is deflated
		// on its own, so a screen update reaches the browser the moment it is
		// written. An HTTP-level gzip on a streaming socket would instead buffer
		// the session behind the compressor (spec §12).
		EnableCompression: true,
	}
	s.routes()
	// One wrapper chain for every entry point: Serve, Listen and Handler all
	// go through it, so a request cannot behave differently depending on which
	// door it came in. Order, outermost first:
	//
	//   securityHeaders — every response, including a 401, carries the CSP
	//   bodyLimit       — no handler can read past the cap
	//   originGuard     — no cross-origin state change reaches a handler
	//   authGate        — no unauthenticated request reaches a handler
	//   gzip            — transport only, once the answer is already decided
	s.handler = s.guard.securityHeaders(s.guard.bodyLimit(s.guard.originGuard(s.guard.authGate(gzipMiddleware(s.readyGate(s.mux))))))
	s.http = &http.Server{
		Addr:              opts.Addr,
		Handler:           s.handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s
}

// readyGate holds requests until the session behind the server is ready (see
// ServerOptions.Ready). A client that arrives during startup is answered as soon
// as the app is wired, instead of being served by a session that cannot yet act
// on its input. A request whose own context ends first (the client went away)
// is not served at all.
func (s *Server) readyGate(next http.Handler) http.Handler {
	if s.opts.Ready == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-s.opts.Ready:
			next.ServeHTTP(w, r)
		case <-r.Context().Done():
		}
	})
}

// Handler exposes the server's handler for tests and for embedding.
func (s *Server) Handler() http.Handler { return s.handler }

// Terminal returns the virtual terminal (the server's screen).
func (s *Server) Terminal() *VirtualTerminal { return s.term }

// Hub returns the fan-out (tests assert attachment counts).
func (s *Server) Hub() *Hub { return s.hub }

func (s *Server) routes() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handleRoot)
	// /s/{path...} covers /s/, /s/<id>, /s/<id>/text and the empty-id forms:
	// before the agent session exists the id is "", and the page must still be
	// reachable at the canonical URL.
	mux.HandleFunc("GET /s/{path...}", s.handleSession)
	mux.HandleFunc("GET /ws", s.handleWS)
	mux.HandleFunc("GET /events", s.handleEvents)
	mux.HandleFunc("POST /input", s.handleInput)
	mux.HandleFunc("POST /key", s.handleKey)
	mux.HandleFunc("POST /resize", s.handleResize)
	mux.HandleFunc("POST /upload", s.handleUpload)
	mux.HandleFunc("GET /assets/{name}", s.handleAsset)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.Handle("/chat/", http.HandlerFunc(s.handleChatHTTP))
	// The login form exists only when there is a token to exchange; Basic auth
	// is negotiated by the browser itself, so it has no page.
	if s.guard.LoginPath() != "" {
		mux.HandleFunc("GET "+s.guard.LoginPath(), s.guard.handleLoginGet)
		mux.HandleFunc("POST "+s.guard.LoginPath(), s.guard.handleLoginPost)
	}
	s.mux = mux
}

// UnixSocketPrefix marks a listen address as a Unix domain socket
// ("unix:///path/to/socket"). It is how a supervisor hands each child session
// a private, permission-protected endpoint: the socket lives in a 0700
// directory, so the file system is the boundary and no TCP port exists to
// collide with or scan.
const UnixSocketPrefix = "unix://"

// IsUnixAddr reports whether addr names a Unix domain socket.
func IsUnixAddr(addr string) bool { return strings.HasPrefix(addr, UnixSocketPrefix) }

// Listen binds the configured address without serving yet, so the caller can
// print the real URL (with the resolved port) before traffic starts. A
// "unix://" address binds a Unix domain socket instead of TCP; the socket
// file is chmod 0600 so the creating user's file-system permissions are the
// boundary.
func (s *Server) Listen() (net.Listener, error) {
	if IsUnixAddr(s.opts.Addr) {
		path := strings.TrimPrefix(s.opts.Addr, UnixSocketPrefix)
		ln, err := net.Listen("unix", path)
		if err != nil {
			return nil, fmt.Errorf("webui: listen %s: %w", path, err)
		}
		_ = os.Chmod(path, 0o600)
		s.setBound(path)
		return ln, nil
	}
	ln, err := net.Listen("tcp", s.opts.Addr)
	if err != nil {
		return nil, fmt.Errorf("webui: listen %s: %w", s.opts.Addr, err)
	}
	s.setBound(ln.Addr().String())
	return ln, nil
}

// setBound records the resolved listen address.
func (s *Server) setBound(addr string) {
	s.boundMu.Lock()
	s.bound = addr
	s.boundMu.Unlock()
}

// boundAddr reads the resolved listen address ("" before Listen binds).
func (s *Server) boundAddr() string {
	s.boundMu.RLock()
	defer s.boundMu.RUnlock()
	return s.bound
}

// URL is the browsable entry point of the live session. A Unix-socket bind
// has no browsable host; the address is the socket path and the scheme is a
// placeholder, because only a local supervisor dials it.
func (s *Server) URL() string {
	if IsUnixAddr(s.opts.Addr) {
		return "http://unix" + "/s/" + s.opts.SessionID()
	}
	return "http://" + s.boundAddr() + "/s/" + s.opts.SessionID()
}

// Serve serves until ctx is cancelled or the listener fails.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	go s.watchSession(ctx)
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.http.Shutdown(shutdownCtx)
	}()
	if err := s.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	s.closeChatAndHub()
	return nil
}

// ListenAndServe binds the address and serves until ctx is cancelled.
func (s *Server) ListenAndServe(ctx context.Context) error {
	ln, err := s.Listen()
	if err != nil {
		return err
	}
	s.log.Printf("goa web UI: %s", s.URL())
	return s.Serve(ctx, ln)
}

// Addr reports the bound address ("" before ListenAndServe binds).
func (s *Server) Addr() string { return s.boundAddr() }

// Close stops the server and detaches every client.
func (s *Server) Close() error {
	s.closeChatAndHub()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return s.http.Shutdown(ctx)
}

// closeChatAndHub closes a chat backend (if it exposes Close(string)) before
// Hub.Close() so chat clients receive chat.bye rather than generic Hub controls.
// chat.Server.Close is CAS-idempotent, so repeated calls are harmless.
func (s *Server) closeChatAndHub() {
	if closer, ok := s.opts.Chat.(interface{ Close(string) }); ok {
		closer.Close("session ended")
	}
	s.hub.Close()
}

// handleRoot is the required 302: the bare host always lands on the current
// session view.
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/s/"+s.opts.SessionID(), http.StatusFound)
}

// handleSession serves the session view (/s/<id>) and its plain-text mirror
// (/s/<id>/text). An unknown id 404s with a hint rather than silently
// attaching the viewer to a different conversation.
func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	id, sub := splitSessionPath(r.PathValue("path"))
	// With no live session id there is no room for "/s/<id>/text", so the
	// mirror lives at "/s/text". A real id always wins over the alias.
	if sub == "" && id == textPathAlias && id != s.opts.SessionID() {
		id, sub = "", "text"
	}
	if !s.knownSession(id) {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	if sub == "text" {
		s.handleText(w, r, id)
		return
	}
	if sub == "page" {
		s.handlePlainPage(w, r, id)
		return
	}
	// ?mode=plain is the same server-rendered fallback reached from the JS page,
	// for a browser whose scripting is off or blocked by policy (spec §11.3).
	if r.URL.Query().Get("mode") == "plain" {
		s.handlePlainPage(w, r, id)
		return
	}
	// The surface is fixed at start: a `?ui=` query cannot switch it.
	s.renderSessionUI(w, r, id, s.ui)
}

func (s *Server) renderSessionUI(w http.ResponseWriter, r *http.Request, id, ui string) {
	if ui == "chat" && s.opts.Chat != nil {
		if s.chatPage == nil {
			s.chatPage = NewChatHTMLPage()
		}
		if err := s.chatPage.Render(w, s.chatPageData(id, r)); err != nil {
			s.log.Printf("webui: render chat page: %v", err)
		}
		return
	}
	data := s.pageData(id, r)
	if ui == "blocks" || ui == "cells" {
		data.Plane = ui
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.page.Render(w, data); err != nil {
		s.log.Printf("webui: render page: %v", err)
	}
}

// chatPageData builds the native chat shell payload with server theme tokens.
func (s *Server) chatPageData(id string, r *http.Request) ChatPageData {
	th := tui.TheTheme
	defaultUI := s.opts.DefaultUI
	if defaultUI == "" {
		defaultUI = s.opts.Plane.String()
	}
	assetV := ""
	if s.chatPage != nil {
		assetV = s.chatPage.AssetV()
	}
	return ChatPageData{
		SessionID:      id,
		Theme:          ThemeName(th),
		ThemeCSS:       ChatThemeCSS(th),
		DefaultUI:      defaultUI,
		ServerReadOnly: s.opts.ReadOnly,
		ChatAssetV:     assetV,
		Nonce:          nonceOf(r),
	}
}

func (s *Server) ensureLegacyRender(plane Plane) {
	if plane != PlaneChat && s.opts.EnsureRenderLoop != nil {
		s.opts.EnsureRenderLoop()
	}
}

// pageData builds the template payload, pulling the palette straight from the
// TUI theme so the browser renders with the very colours the terminal uses. The
// nonce is the one this response's CSP names, which is what lets the page keep
// its inline theme block and bootstrap line under a policy without
// 'unsafe-inline'.
func (s *Server) pageData(id string, r *http.Request) PageData {
	th := tui.TheTheme
	// The plane is server-wide (the transcript cells the cells plane ships
	// exist only when the server was started with --server-cells), so a page
	// query cannot switch it: the rendering plane follows ServerOptions.Plane
	// and `?mode=plain` remains the no-JS fallback.
	return PageData{
		SessionID: id,
		Theme:     ThemeName(th),
		ThemeVars: ThemeVars(th),
		Nonce:     nonceOf(r),
		Plane:     s.opts.Plane.String(),
	}
}

// textPathAlias is the plain-text mirror URL for a session that has no id yet
// (before the agent session starts).
const textPathAlias = "text"

// splitSessionPath splits the /s/... remainder into (session id, subresource).
// Both may be empty: "/s/" is the page of the current session with no id yet.
func splitSessionPath(path string) (id, sub string) {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return "", ""
	}
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return parts[0], ""
}

// handleText is the plain-text mirror of the current screen (curl, screen
// readers, accessibility).
func (s *Server) handleText(w http.ResponseWriter, r *http.Request, id string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprint(w, s.term.TextMirror())
}

// handleHealth answers /healthz with a tiny JSON status document.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if s.opts.Chat == nil {
		fmt.Fprintf(w, `{"ok":true,"session":%q,"clients":%d}`+"\n",
			s.opts.SessionID(), s.hub.Clients())
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":           true,
		"session":      s.opts.SessionID(),
		"clients":      s.hub.Clients(),
		"chat_clients": s.opts.Chat.Clients(),
	})
}

// handleAsset serves the embedded client assets (immutable).
func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	data, ctype, ok := s.page.Asset(name)
	if !ok && s.chatPage != nil {
		data, ctype, ok = s.chatPage.Asset(name)
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

func (s *Server) handleChatHTTP(w http.ResponseWriter, r *http.Request) {
	if s.opts.Chat == nil {
		writeChatJSONNotFound(w, "chat not enabled")
		return
	}
	s.opts.Chat.ServeHTTP(w, r)
}

// handleWS upgrades the connection and attaches it as a viewer. The first
// thing a client receives is a full frame (the grid is authoritative, so a
// reconnect never needs a replay).
//
// The client picks its plane with the ?plane= query parameter ("cells" for a
// native terminal client, "blocks" for the HTML page); no preference is
// served the server's default plane. The hub fans every frame out per plane,
// so a cells client and a blocks client can share one session without either
// seeing the other's document.
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("s")
	if id != "" && !s.knownSession(id) {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	plane := ParsePlane(r.URL.Query().Get("plane"), s.opts.Plane)
	if plane == PlaneChat {
		if s.opts.Chat == nil {
			writeChatJSONNotFound(w, "chat plane not enabled")
			return
		}
		s.opts.Chat.ServeWS(w, r)
		return
	}
	s.ensureLegacyRender(plane)
	conn, err := s.upgr.Upgrade(w, r, nil)
	if err != nil {
		return // Upgrade already wrote the error
	}
	// --read-only, or a hub that already has its drivers, makes this a viewer:
	// it still receives every frame (the cap is on typing, not on watching) but
	// its keystrokes never reach the engine, and it is told so.
	client := NewWSClient(conn, s.opts.ReadOnly, s.keepalive)
	detach, mode := s.hub.Attach(client, plane)
	defer detach()
	if mode == AttachRefused {
		// No capacity at all: say so and close, rather than leave the browser
		// on a screen that will never move again.
		_ = client.SendControl(Control{Kind: CtrlBye, Text: "viewer limit reached"})
		return
	}
	// The client's geometry rode the handshake URL: apply it BEFORE the
	// attach frame is composed, so the first paint is already at the client's
	// true size and the caret lands where the engine meant it (issue 7).
	// Without this the frame went out at the server's stale geometry and the
	// client painted a wrong-size screen until the post-upgrade resize
	// round-trip corrected it.
	if cols, rows := sizeFromQuery(r); cols > 0 && rows > 0 {
		s.term.Resize(cols, rows)
	}
	if mode.ReadOnly() || s.opts.ReadOnly {
		client.SetReadOnly(true)
		_ = client.SendControl(Control{Kind: CtrlReadOnly, Text: s.readOnlyReason()})
	}
	// A page that loaded before the session rotated still holds the old id.
	// The socket is accepted (the screen is the same session) and the client is
	// told where it now lives, so it reconnects to the canonical URL instead of
	// retrying a 404 forever.
	s.announceRotation(client, id)
	// A joining client gets the authoritative snapshot in its own plane: in
	// the cells plane that is the whole grid plus the transcript it missed; in
	// the blocks plane it is the chrome band plus the conversation journal (the
	// grid is the truth, so there is nothing to replay either way). The frame
	// carries the grid's current revision, which is what lets the client's own
	// hello be answered with "you are current" when nothing changed while it
	// was away.
	attach := s.term.AttachFrame(plane)
	sendFrame(client, attach)
	client.ReadLoop(ClientHandlers{
		Input:  func(in string) { s.term.Input(in) },
		Key:    func(ev KeyEvent) { s.term.Input(string(EncodeKey(ev))) },
		Resize: func(cols, rows int) { s.term.Resize(cols, rows) },
		Hello:  s.resyncer(client, plane, attach.Seq),
	})
}

// sendFrame encodes one frame for a single client. Frames that go through the
// hub are encoded once there, for the whole fan-out; the direct sends (attach,
// resync) are single-client by definition, so they encode here.
func sendFrame(client Client, f *Frame) {
	if p, err := EncodePayload(f); err == nil {
		client.Send(p)
	}
}

// sizeFromQuery reads the cols/rows geometry a client announces in the
// handshake URL. Values outside the sane terminal range are ignored (the
// session keeps its current size) rather than trusted.
func sizeFromQuery(r *http.Request) (cols, rows int) {
	c, errC := strconv.Atoi(r.URL.Query().Get("cols"))
	rw, errR := strconv.Atoi(r.URL.Query().Get("rows"))
	if errC != nil || errR != nil {
		return 0, 0
	}
	if c < 2 || c > 1024 || rw < 2 || rw > 1024 {
		return 0, 0
	}
	return c, rw
}

const (
	// helloReplyInterval bounds how often one client gets a direct answer to
	// its resync hellos. Until the client applies our answer its lastSeq has
	// not moved, so every extra hello it sends during that window repeats the
	// same stale `since` and its answer is already in flight.
	helloReplyInterval = 60 * time.Millisecond
	// helloAttachGrace is how long after attach a hello announcing a revision
	// older than the attach snapshot itself is left unanswered: the snapshot
	// we just sent already covers it and is in the client's socket queue.
	// Browsers send `hello` on socket open with their pre-attach lastSeq (0 on
	// first load), which otherwise forced a second full journal per connect.
	helloAttachGrace = 300 * time.Millisecond
	// fullJournalInterval bounds how often one client is sent a full block
	// journal. A journal for a long session is multi-megabyte JSON and
	// thousands of DOM rebuilds in the browser; sending another while the
	// first is still being read evicts it from the small socket queue and
	// turns one missed frame into a self-sustaining resync storm.
	fullJournalInterval = time.Second
)

// resyncer answers a client's hello with the revision it announced: nothing when
// the client's view already is current (or an answer covering it is already in
// flight), otherwise one frame — in the plane the client watches — that brings
// it up to date. For blocks clients Resync prefers replaying just the missed
// deltas over the whole journal.
func (s *Server) resyncer(client Client, plane Plane, attachSeq uint64) func(uint64) {
	throttle := helloThrottle{attachAt: time.Now(), attachSeq: attachSeq}
	return func(since uint64) {
		now := time.Now()
		if plane == PlaneBlocks && !throttle.allow(since, now) {
			return
		}
		f, due := s.term.Resync(plane, since)
		if !due {
			return
		}
		sendFrame(client, f)
		if plane == PlaneBlocks {
			throttle.record(rebuildsAllBlocks(f), f.Seq, now)
		}
	}
}

// helloThrottle coalesces redundant resync requests from one PlaneBlocks client.
// It is driven by the connection's read goroutine and tests pass explicit times.
type helloThrottle struct {
	attachAt       time.Time
	attachSeq      uint64
	lastReplyAt    time.Time
	lastJournalAt  time.Time
	lastJournalSeq uint64
}

func (h *helloThrottle) allow(since uint64, now time.Time) bool {
	if since < h.attachSeq && now.Sub(h.attachAt) < helloAttachGrace {
		return false
	}
	if !h.lastReplyAt.IsZero() && now.Sub(h.lastReplyAt) < helloReplyInterval {
		return false
	}
	if !h.lastJournalAt.IsZero() && since < h.lastJournalSeq && now.Sub(h.lastJournalAt) < fullJournalInterval {
		return false
	}
	return true
}

func (h *helloThrottle) record(rebuild bool, seq uint64, now time.Time) {
	h.lastReplyAt = now
	if rebuild {
		h.lastJournalAt = now
		h.lastJournalSeq = seq
	}
}

// rebuildsAllBlocks reports whether a frame resets and rebuilds every block in
// the page — both a full journal and a catch-up containing a history reset.
func rebuildsAllBlocks(f *Frame) bool {
	return f != nil && len(f.Blocks) > 0 && f.Blocks[0].Op == "reset"
}

// knownSession reports whether id addresses the live session. An empty id is
// accepted (a browser that loaded before the first message), and so is an id the
// session has since rotated away from: that page is not lost — it is attached
// and immediately told where the session moved (announceRotation).
func (s *Server) knownSession(id string) bool {
	return s.KnownSession(id)
}

// KnownSession reports whether id addresses the live session or a recently
// retired session ID. A pending rotation is recorded into s.retired immediately
// (without advancing s.lastSession, so the watcher still emits its rotation
// control) so a reconnecting tab never 404s between rotation and watcher tick.
func (s *Server) KnownSession(id string) bool {
	if id == "" {
		return true
	}
	current := s.opts.SessionID()
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if current != "" && current != s.lastSession {
		s.rememberRetiredLocked(s.lastSession)
	}
	if id == current {
		return true
	}
	_, ok := s.retired[id]
	return ok
}

// retiredSessionLimit bounds the remembered rotation history. A page can only
// present the id it was rendered with, so one previous id would be enough for
// the normal case; a few more cover a tab left open across several rotations.
const retiredSessionLimit = 8

// observeSession records the current session id and reports the previous one
// when it changed. Every id the session leaves behind is remembered as retired
// so a tab holding it can still reconnect instead of 404ing forever.
func (s *Server) observeSession() (previous, current string, changed bool) {
	current = s.opts.SessionID()
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	if current == s.lastSession {
		return "", current, false
	}
	// Initial session materialization: in `goa server` NewServer runs before
	// RunChatContext starts sessionStore, so lastSession begins "". No browser
	// tab holds an empty session id, so adopting the first non-empty session is
	// initial startup, not a rotation (broadcasting here would cancel live
	// interactions and bump every chat epoch spuriously).
	if s.lastSession == "" && current != "" {
		s.lastSession = current
		return "", current, false
	}
	// Transient empty store IDs (e.g. mid-save before StartSession) are never
	// a canonical URL to redirect attached tabs to.
	if current == "" {
		return "", current, false
	}
	previous, s.lastSession = s.lastSession, current
	s.rememberRetiredLocked(previous)
	return previous, current, true
}

// rememberRetiredLocked keeps the previous id (if any) in the retired set,
// dropping the oldest entries once the bound is reached.
func (s *Server) rememberRetiredLocked(previous string) {
	if previous == "" {
		return
	}
	if s.retired == nil {
		s.retired = map[string]struct{}{}
	}
	s.retired[previous] = struct{}{}
	// The set is tiny and unbounded growth is not worth a queue: dropping the
	// whole history when it is full costs at most one stale tab its reconnect,
	// and keeps this a handful of lines instead of a data structure.
	if len(s.retired) > retiredSessionLimit {
		s.retired = map[string]struct{}{previous: {}}
	}
}

// sessionRotationControl is the message a client needs to follow the session to
// its new URL.
func sessionRotationControl(id string) Control {
	return Control{Kind: CtrlSessionRotated, Session: id}
}

// announceRotation tells a client that attached with an id the session has
// since left where it now lives.
func (s *Server) announceRotation(client Client, presented string) {
	current := s.opts.SessionID()
	if current == "" || presented == "" || presented == current {
		return
	}
	_ = client.SendControl(sessionRotationControl(current))
}

// watchSession follows the session id until ctx is done, broadcasting a
// rotation control the moment it changes. It is how `/new` typed in the browser
// reaches every other tab: without it they would keep a URL that no longer
// resolves and fall back to a permanently reconnecting page (spec §8).
func (s *Server) watchSession(ctx context.Context) {
	ticker := time.NewTicker(sessionPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.broadcastRotation()
		}
	}
}

// sessionPollInterval is how often the server checks whether the session id
// moved. The id only changes when the user starts a new conversation, so the
// cost of the check is a mutex read a second.
const sessionPollInterval = time.Second

// broadcastRotation publishes a rotation control when the session id changed
// since the last observation, and reports whether it did (tests drive this
// directly; the watcher calls it on a ticker).
func (s *Server) broadcastRotation() bool {
	_, current, changed := s.observeSession()
	if !changed {
		return false
	}
	s.hub.Broadcast(sessionRotationControl(current))
	return true
}

// readOnlyReason explains why an attachment is a viewer rather than a driver.
func (s *Server) readOnlyReason() string {
	if s.opts.ReadOnly {
		return "server is read-only"
	}
	return "viewer limit reached"
}

// ChildProxyHost is the Host header value a multi-project supervisor's
// reverse proxy sets on requests forwarded to a child session server over its
// Unix socket. Requests arriving with this Host are trusted to come from that
// supervisor's proxy (which rewrites Origin checks against X-Forwarded-Host).
const ChildProxyHost = "goa-child"

// sameOrigin accepts only requests whose Origin host matches the Host header
// (absent Origin — a native client or curl — is allowed).
//
// The port is dropped from both sides: a browser sends Host as "goa.local:8080"
// and Origin as "http://goa.local:8080", so comparing the origin host against
// the raw Host header would refuse the page's own requests — the exact request
// the check exists to allow.
//
// When proxied through a supervisor, Host is ChildProxyHost (the child socket's
// logical host); in that case Origin is compared against X-Forwarded-Host,
// which the supervisor's proxy sets to the browser-facing supervisor host.
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	uHost := hostOf(origin)
	if uHost == "" {
		return false
	}
	return strings.EqualFold(uHost, hostOnly(effectiveOriginHost(r)))
}

func effectiveOriginHost(r *http.Request) string {
	if !strings.EqualFold(hostOnly(r.Host), ChildProxyHost) {
		return r.Host
	}
	fwd := r.Header.Get("X-Forwarded-Host")
	if i := strings.IndexByte(fwd, ','); i >= 0 {
		fwd = fwd[:i]
	}
	if fwd = strings.TrimSpace(fwd); fwd != "" {
		return fwd
	}
	return r.Host
}

// hostOnly strips a trailing :port from a Host header value. It works on the
// bare authority, so it must not go through hostOf (which cuts at the first
// "/" and would empty the value).
func hostOnly(hostport string) string {
	if i := strings.LastIndex(hostport, ":"); i >= 0 {
		if _, err := strconv.Atoi(hostport[i+1:]); err == nil {
			return hostport[:i]
		}
	}
	return hostport
}

func hostOf(origin string) string {
	rest := origin
	if i := strings.Index(rest, "://"); i >= 0 {
		rest = rest[i+3:]
	}
	if i := strings.IndexAny(rest, "/?"); i >= 0 {
		rest = rest[:i]
	}
	if i := strings.LastIndex(rest, ":"); i >= 0 {
		if _, err := strconv.Atoi(rest[i+1:]); err == nil {
			rest = rest[:i]
		}
	}
	return rest
}
