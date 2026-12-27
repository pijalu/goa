package chat

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// strictOrigin implements RFC 6454 strict origin validation plus Sec-Fetch-Site
// cross-site rejection and trusted-proxy X-Forwarded-Host/Proto handling.
func (s *Server) strictOrigin(r *http.Request) bool {
	if r == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if len(r.Header.Values("Origin")) > 1 || !validOriginURL(origin) {
		return false
	}
	u, _ := url.Parse(origin)
	return s.matchOriginRequest(r, u)
}

func (s *Server) strictOriginCheck(r *http.Request) bool { return s.strictOrigin(r) }

func validOriginURL(origin string) bool {
	if strings.EqualFold(origin, "null") || strings.Contains(origin, ",") || strings.TrimSpace(origin) != origin {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return validOriginComponents(u)
}

func validOriginComponents(u *url.URL) bool {
	if u.Host == "" || u.Hostname() == "" || u.Opaque != "" || u.User != nil {
		return false
	}
	return u.RawQuery == "" && u.Fragment == "" && (u.Path == "" || u.Path == "/")
}

func (s *Server) matchOriginRequest(r *http.Request, u *url.URL) bool {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	host := r.Host
	if s.trustedProxyRequest(r) {
		xfh := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
		if xfh == "" || strings.Contains(xfh, ",") {
			return false
		}
		host = xfh
		if xp, ok := forwardedScheme(r.Header.Get("X-Forwarded-Proto")); ok {
			scheme = xp
		}
	}
	return u.Scheme == scheme &&
		strings.EqualFold(u.Hostname(), hostnameOf(host)) &&
		originPort(u) == effectivePort(host, scheme)
}

func forwardedScheme(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "http":
		return "http", true
	case "https":
		return "https", true
	default:
		return "", false
	}
}

func (s *Server) trustedProxyRequest(r *http.Request) bool {
	return s.trustedProxyHost != "" && strings.EqualFold(r.Host, s.trustedProxyHost)
}

// hostnameOf extracts a lowercase-comparable hostname from a Host authority,
// handling IPv6 brackets and optional ports safely.
func hostnameOf(host string) string {
	host = strings.TrimSpace(host)
	if h, _, err := net.SplitHostPort(host); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(host, "[]")
}

func defaultSchemePort(scheme string) string {
	switch scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	default:
		return ""
	}
}

func originPort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	return defaultSchemePort(strings.ToLower(u.Scheme))
}

func effectivePort(host, scheme string) string {
	if _, p, err := net.SplitHostPort(strings.TrimSpace(host)); err == nil && p != "" {
		return p
	}
	return defaultSchemePort(strings.ToLower(scheme))
}

// rateKey derives the rate-limit bucket key: last valid X-Forwarded-For IP only
// on a trusted proxy hop, otherwise SplitHostPort(RemoteAddr) without spoofable
// headers.
func (s *Server) rateKey(r *http.Request) string {
	if r == nil {
		return "local"
	}
	if s.trustedProxyRequest(r) {
		xff := r.Header.Get("X-Forwarded-For")
		if xff != "" {
			parts := strings.Split(xff, ",")
			last := strings.TrimSpace(parts[len(parts)-1])
			if ip := net.ParseIP(last); ip != nil {
				return "ip:" + ip.String()
			}
		}
	}
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil && h != "" {
		return "ip:" + h
	}
	if r.RemoteAddr != "" {
		return "addr:" + r.RemoteAddr
	}
	return "local"
}

// hasAuthCookie is the defense-in-depth goa_auth presence pre-filter; outer
// Guard.authGate performs real credential verification in production.
func hasAuthCookie(r *http.Request) bool {
	if r == nil {
		return false
	}
	_, err := r.Cookie("goa_auth")
	return err == nil
}
