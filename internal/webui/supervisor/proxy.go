// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package supervisor

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/pijalu/goa/internal/webui"
)

// proxyFallbackCSP is applied only when a child's response carries no CSP of
// its own (proxied pages carry their own nonce CSP, which must win verbatim).
const proxyFallbackCSP = "default-src 'none'; script-src 'self'; style-src 'self'; " +
	"img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'self'; " +
	"frame-ancestors 'none'; object-src 'none'"

// handleProxy fronts every child-session route. The session id arrives in
// the path (/s/<id>…) or the query (/ws?s=<id>); the request is handed to
// the child's reverse proxy — the child speaks the ordinary webui protocol,
// WebSocket upgrades included.
func (s *Supervisor) handleProxy(w http.ResponseWriter, r *http.Request) {
	id := requestSessionID(r)
	if id == "" {
		http.NotFound(w, r)
		return
	}
	child := s.resolveFresh(r.Context(), id)
	if child == nil {
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	// Guard's securityHeaders middleware already installed the supervisor's
	// CSP on w.Header(). ReverseProxy appends child headers into w.Header()
	// rather than replacing keys, so leaving the supervisor CSP in place would
	// send TWO Content-Security-Policy headers (and browsers intersect them,
	// breaking the child's nonce). Drop the supervisor CSP here so the child's
	// own policy (or ModifyResponse's fallback) is the only one delivered.
	w.Header().Del("Content-Security-Policy")
	s.proxyFor(child).ServeHTTP(w, r)
}

// requestSessionID extracts the session id from the routes a child serves:
// /s/<id>, /s/<id>/text|page, and the query forms /ws?s=, /events?s=,
// /input?s=, /key?s=, /resize?s=, /upload?s=.
func requestSessionID(r *http.Request) string {
	if strings.HasPrefix(r.URL.Path, "/s/") {
		rest := strings.TrimPrefix(r.URL.Path, "/s/")
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			rest = rest[:i]
		}
		if unescaped, err := url.PathUnescape(rest); err == nil {
			return unescaped
		}
		return rest
	}
	return r.URL.Query().Get("s")
}

// proxyFor returns (and caches per child) the reverse proxy that speaks to
// one child over its Unix socket.
func (s *Supervisor) proxyFor(child Child) http.Handler {
	if p, ok := child.(interface{ Proxy() http.Handler }); ok {
		return p.Proxy()
	}
	// A Child implementation without its own proxy (test fakes) gets one
	// that reports the child is not really reachable.
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "session has no proxy", http.StatusBadGateway)
	})
}

// dialUnix dials a Unix socket with the timeout ReverseProxy expects.
func dialUnix(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", addr)
}

// newChildProxy builds the reverse proxy for one child: HTTP over its Unix
// socket, with the child's own bearer token injected — the credentials the
// client presented belong to the SUPERVISOR; the child must never trust
// them, only the token it was born with.
func newChildProxy(sockPath, token string) http.Handler {
	target := &url.URL{Scheme: "http", Host: webui.ChildProxyHost}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return dialUnix(ctx, network, sockPath)
		},
		// The child answers SSE streams and WebSocket upgrades; disable the
		// default timeouts that would murder a long-lived stream.
		ResponseHeaderTimeout: 0,
		IdleConnTimeout:       90 * time.Second,
	}
	rp := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			// SetURL clears Out.Host; restore ChildProxyHost explicitly so the
			// child sees Host: goa-child and sameOrigin applies X-Forwarded-Host.
			pr.SetURL(target)
			pr.Out.Host = webui.ChildProxyHost
			// Sets X-Forwarded-For, X-Forwarded-Host (pr.In.Host), and
			// X-Forwarded-Proto (after ReverseProxy stripped any spoofed values).
			pr.SetXForwarded()
			if pr.Out.Header.Get("X-Forwarded-Host") == "" && pr.In.Host != "" {
				pr.Out.Header.Set("X-Forwarded-Host", pr.In.Host)
			}
			// Overwrite any client-supplied Authorization (even one declared
			// hop-by-hop via Connection: Authorization, which RemoveHopByHop
			// already stripped) with the child's own bearer token.
			pr.Out.Header.Set("Authorization", "Bearer "+token)
			// Preserve protocol upgrade headers explicitly. ReverseProxy
			// restores Connection: Upgrade + Upgrade before Rewrite as well.
			if up := pr.In.Header.Get("Upgrade"); up != "" {
				pr.Out.Header.Set("Upgrade", up)
				// Always canonical "Upgrade" — never raw In.Connection, which
				// could name hop-by-hop tokens like "Authorization".
				pr.Out.Header.Set("Connection", "Upgrade")
			}
		},
		// A dead child is a 502 with a reason, not a hang.
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Security-Policy", proxyFallbackCSP)
			http.Error(w, fmt.Sprintf("session unreachable: %v", err), http.StatusBadGateway)
		},
		// Preserve the child's own nonce CSP (only add a fallback if the child
		// omitted CSP, e.g. plain JSON/text responses). Still harden sniffing.
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Set("X-Content-Type-Options", "nosniff")
			if len(resp.Header.Values("Content-Security-Policy")) == 0 {
				resp.Header.Set("Content-Security-Policy", proxyFallbackCSP)
			}
			return nil
		},
	}
	return rp
}
