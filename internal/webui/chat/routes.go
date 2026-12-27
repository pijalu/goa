package chat

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	httpGlobalBurst = 240.0
	httpGlobalRate  = 120.0
	ipBucketIdleTTL = 10 * time.Minute
)

type chatRoute struct {
	method   string
	segments []string
	handler  func(http.ResponseWriter, *http.Request)
}

func buildRouteTable(s *Server) []chatRoute {
	pat := func(method, pattern string, h func(http.ResponseWriter, *http.Request)) chatRoute {
		return chatRoute{method: method, segments: strings.Split(pattern, "/"), handler: h}
	}
	return []chatRoute{
		pat(http.MethodPost, "/chat/actions", s.handleActions),
		pat(http.MethodPost, "/chat/attachments", s.handleUploadAttachment),
		pat(http.MethodGet, "/chat/attachments/*", s.handleGetAttachment),
		pat(http.MethodPost, "/chat/complete", s.handleComplete),
		pat(http.MethodPost, "/chat/history", s.handleHistory),
		pat(http.MethodGet, "/chat/items/*/output", s.handleItemOutput),
		pat(http.MethodGet, "/chat/file-preview", s.handleFilePreview),
		pat(http.MethodPost, "/chat/session-preview", s.handleSessionPreview),
		pat(http.MethodGet, "/chat/pager/*", s.handlePager),
		pat(http.MethodGet, "/chat/metrics", s.handleMetrics),
	}
}

// validChatRequestPath rejects non-/chat/ prefixes, "//", and "." / ".." segments
// outright. Never cleans or redirects — r.URL.Path is matched verbatim.
func validChatRequestPath(p string) bool {
	if !strings.HasPrefix(p, "/chat/") || strings.Contains(p, "//") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func matchRouteSegments(pattern, parts []string) bool {
	if len(pattern) != len(parts) {
		return false
	}
	for i, want := range pattern {
		if want == "*" {
			if parts[i] == "" || strings.Contains(parts[i], "/") {
				return false
			}
			continue
		}
		if parts[i] != want {
			return false
		}
	}
	return true
}

// matchChatRoute resolves method + verbatim path against s.table (never ServeMux).
func (s *Server) matchChatRoute(r *http.Request) (chatRoute, bool) {
	if r == nil || r.URL == nil || !validChatRequestPath(r.URL.Path) {
		return chatRoute{}, false
	}
	parts := strings.Split(r.URL.Path, "/")
	for _, rt := range s.table {
		if rt.method == r.Method && matchRouteSegments(rt.segments, parts) {
			return rt, true
		}
	}
	return chatRoute{}, false
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.strictOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_rejected", "cross-origin request refused")
		return
	}
	if s.opts.RequireAuth && r.Header.Get("Authorization") == "" && !hasAuthCookie(r) {
		writeJSONError(w, http.StatusUnauthorized, "auth_required", "authentication required")
		return
	}
	if retryMS, ok := s.takeGlobalHTTPBucket(); !ok {
		s.metrics.IncInboundRateLimited("http")
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited", DefaultErrorMessage("rate_limited"), retryMS)
		return
	}
	rt, ok := s.matchChatRoute(r)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "not_found", DefaultErrorMessage("not_found"))
		return
	}
	rt.handler(w, r)
}

func takeTokenBucket(tb *tokenBucket, burst, rate float64, now time.Time) (int, bool) {
	elapsed := now.Sub(tb.last).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	tb.tokens = math.Min(burst, tb.tokens+elapsed*rate)
	tb.last = now
	if tb.tokens >= 1 {
		tb.tokens--
		return 0, true
	}
	ms := int(math.Ceil((1.0 - tb.tokens) / rate * 1000))
	if ms < 1 {
		ms = 1
	}
	return ms, false
}

func (s *Server) takeGlobalHTTPBucket() (int, bool) {
	s.ipRateMu.Lock()
	defer s.ipRateMu.Unlock()
	now := s.clock.Now()
	if s.httpLastRefill.IsZero() {
		s.httpTokens = httpGlobalBurst
		s.httpLastRefill = now
	}
	tb := tokenBucket{tokens: s.httpTokens, last: s.httpLastRefill}
	retryMS, ok := takeTokenBucket(&tb, httpGlobalBurst, httpGlobalRate, now)
	s.httpTokens, s.httpLastRefill = tb.tokens, tb.last
	return retryMS, ok
}

func (s *Server) takeIPBucket(name string, r *http.Request, burst, rate float64) (int, bool) {
	s.ipRateMu.Lock()
	defer s.ipRateMu.Unlock()
	now := s.clock.Now()
	if len(s.ipRates) > 1024 {
		for k, b := range s.ipRates {
			if now.Sub(b.last) > ipBucketIdleTTL {
				delete(s.ipRates, k)
			}
		}
	}
	key := name + "\x00" + s.rateKey(r)
	tb := s.ipRates[key]
	if tb == nil {
		tb = &tokenBucket{tokens: burst, last: now}
		s.ipRates[key] = tb
	}
	return takeTokenBucket(tb, burst, rate, now)
}

func (s *Server) rateLimitREST(w http.ResponseWriter, name string, r *http.Request, burst, rate float64) bool {
	if retryMS, ok := s.takeIPBucket(name, r, burst, rate); !ok {
		writeJSONError(w, http.StatusTooManyRequests, "rate_limited", DefaultErrorMessage("rate_limited"), retryMS)
		return false
	}
	return true
}

func requireJSONContentType(w http.ResponseWriter, r *http.Request) bool {
	ct, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || ct != "application/json" {
		writeJSONError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
		return false
	}
	return true
}

func writeDecodeBodyError(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "payload_too_large", DefaultErrorMessage("payload_too_large"))
		return
	}
	writeJSONError(w, http.StatusBadRequest, "bad_message", DefaultErrorMessage("bad_message"))
}

// decodeJSONBody reads one JSON value capped at maxBytes; a second decode must
// return io.EOF (trailing JSON or garbage rejected as 400 bad_message).
func decodeJSONBody(w http.ResponseWriter, r *http.Request, v any, maxBytes int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		writeDecodeBodyError(w, err)
		return false
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		writeDecodeBodyError(w, err)
		return false
	}
	return true
}

func (s *Server) checkLiveSessionEpochQuery(w http.ResponseWriter, r *http.Request) bool {
	liveSID := s.liveSessionID()
	if sid := r.URL.Query().Get("s"); sid != "" && sid != liveSID {
		writeJSONError(w, http.StatusConflict, "stale_session", DefaultErrorMessage("stale_session"))
		return false
	}
	if ep := r.URL.Query().Get("epoch"); ep != "" && ep != s.proj.CurrentEpoch() {
		writeJSONError(w, http.StatusConflict, "stale_session", DefaultErrorMessage("stale_session"))
		return false
	}
	return true
}

func writeRouteError(w http.ResponseWriter, err error, fallbackMsg string) {
	var ae *ActionError
	if errors.As(err, &ae) && ae != nil {
		writeJSONError(w, ae.HTTPStatus(), ae.Code, ae.Message, ae.RetryAfterMS)
		return
	}
	if fallbackMsg == "" {
		fallbackMsg = "internal server error"
	}
	writeJSONError(w, http.StatusInternalServerError, "internal_error", fallbackMsg)
}

// writeAckJSON writes a chat.ack envelope JSON response on /chat/actions only.
func (s *Server) writeAckJSON(w http.ResponseWriter, id string, ack AckData, okStatus int, retrySecOverride ...int) {
	status := http.StatusOK
	if !ack.OK {
		status = HTTPStatusForCode(ack.Code)
	} else if okStatus > 0 {
		status = okStatus
	}
	if status == http.StatusTooManyRequests || len(retrySecOverride) > 0 {
		sec := retryAfterSecondsFromAck(ack, retrySecOverride...)
		if sec > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(sec))
		}
	}
	env := Envelope{T: TypeChatAck, ID: id, Data: mustMarshalJSON(ack)}
	raw := mustMarshalEnvelopeClock(env, s.clock)
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

func retryAfterSecondsFromAck(ack AckData, override ...int) int {
	if len(override) > 0 && override[0] > 0 {
		return override[0]
	}
	var m struct {
		RetryAfterMS int `json:"retry_after_ms"`
	}
	if len(ack.Result) > 0 && json.Unmarshal(ack.Result, &m) == nil && m.RetryAfterMS > 0 {
		return max(1, (m.RetryAfterMS+999)/1000)
	}
	return 0
}

func (s *Server) handleActions(w http.ResponseWriter, r *http.Request) {
	if !requireJSONContentType(w, r) {
		return
	}
	var env Envelope
	if !decodeJSONBody(w, r, &env, MaxChatActionBytes) {
		return
	}
	if env.T != TypeChatAction && env.T != TypeChatResync {
		writeJSONError(w, http.StatusBadRequest, "bad_message", "envelope type must be chat.action or chat.resync")
		return
	}
	if env.V != ProtocolVersion {
		writeJSONError(w, http.StatusBadRequest, "unsupported_version", DefaultErrorMessage("unsupported_version"))
		return
	}
	if env.T == TypeChatResync {
		s.handleHTTPChatResync(w, r, env)
		return
	}
	if !actionIDRe.MatchString(env.ID) {
		writeJSONError(w, http.StatusBadRequest, "invalid_action_id", DefaultErrorMessage("invalid_action_id"))
		return
	}
	s.handleHTTPChatAction(w, r, env)
}

func (s *Server) handleHTTPChatAction(w http.ResponseWriter, r *http.Request, env Envelope) {
	var ab ActionBody
	_ = json.Unmarshal(env.Data, &ab)
	if ab.Kind == "ping" {
		caller := ActionCaller{IsHTTP: true, SessionID: r.URL.Query().Get("s"), Live: func() bool { return true }}
		ack, send := s.processor.Execute(r.Context(), env, caller)
		if !send {
			ack = failureAck("command_loop_busy", DefaultErrorMessage("command_loop_busy"), 0, nil)
		}
		s.writeAckJSON(w, env.ID, ack, http.StatusOK)
		return
	}

	c, aerr := s.connFromToken(r)
	if aerr != nil {
		s.writeAckJSON(w, env.ID, MapError(aerr), http.StatusOK)
		return
	}
	caller := ActionCaller{
		ClientID:  c.clientID,
		IsDriver:  c.modeName() == "driver",
		ReadOnly:  c.effectiveReadOnly(),
		IsHTTP:    true,
		SessionID: r.URL.Query().Get("s"),
		Live:      func() bool { return s.isLiveConn(c) },
	}
	ack, send := s.processor.Execute(r.Context(), env, caller)
	if !send {
		ack = failureAck("command_loop_busy", DefaultErrorMessage("command_loop_busy"), 0, nil)
	}
	s.writeAckJSON(w, env.ID, ack, http.StatusOK)
}

func takeConnResyncBucket(c *chatConn, clock Clock) (int, bool) {
	c.helloMu.Lock()
	defer c.helloMu.Unlock()
	now := clock.Now()
	tb := tokenBucket{tokens: c.resyncTokens, last: c.resyncLastRefill}
	retryMS, ok := takeTokenBucket(&tb, resyncBucketBurst, resyncBucketRate, now)
	c.resyncTokens, c.resyncLastRefill = tb.tokens, tb.last
	return retryMS, ok
}

func (s *Server) handleHTTPChatResync(w http.ResponseWriter, r *http.Request, env Envelope) {
	c, aerr := s.connFromToken(r)
	if aerr != nil {
		s.writeAckJSON(w, "", MapError(aerr), http.StatusOK)
		return
	}
	if c.transport != "sse" {
		ack := failureAck("invalid_action", "resync token does not identify an SSE connection", 0, nil)
		s.writeAckJSON(w, "", ack, http.StatusOK)
		return
	}
	retryMS, ok := takeConnResyncBucket(c, s.clock)
	if !ok {
		s.metrics.IncResync("throttled")
		ack := failureAck("rate_limited", "resync throttled", retryMS, nil)
		s.writeAckJSON(w, "", ack, http.StatusOK, 1)
		return
	}
	s.metrics.IncResync("accepted")
	var rd ResyncData
	_ = json.Unmarshal(env.Data, &rd)
	s.performCatchUp(c, catchUpParams{
		Since:         rd.Since,
		Epoch:         rd.Epoch,
		ForceSnapshot: rd.ForceSnapshot,
		SendHelloAck:  false,
	})
	ack := AckData{OK: true, Result: mustMarshalJSON(map[string]bool{"accepted": true})}
	s.writeAckJSON(w, "", ack, http.StatusAccepted)
}
