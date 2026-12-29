package chat

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"time"

	"github.com/gorilla/websocket"
)

const (
	wsInboundBurst     = 120.0
	wsInboundRefill    = 60.0
	wsActionWorkersMax = 64
	wsActionSemCap     = 32
	maxBadFrames       = 10
	badFrameWindow     = 10 * time.Second
)

type wsTransportWriter struct {
	conn         *websocket.Conn
	writeTimeout time.Duration
}

func (w *wsTransportWriter) writeText(raw []byte) error {
	if w.conn == nil {
		return errWriterClosed
	}
	_ = w.conn.SetWriteDeadline(time.Now().Add(w.writeTimeout))
	return w.conn.WriteMessage(websocket.TextMessage, raw)
}

func (w *wsTransportWriter) writeItem(it queueItem) error { return w.writeText(it.raw) }

func (w *wsTransportWriter) writeControl(kind int, data []byte) error {
	if w.conn == nil {
		return errWriterClosed
	}
	_ = w.conn.SetWriteDeadline(time.Now().Add(w.writeTimeout))
	return w.conn.WriteControl(kind, data, time.Now().Add(w.writeTimeout))
}

func (w *wsTransportWriter) writeKeepalive() error { return nil }
func (w *wsTransportWriter) flush() error          { return nil }

func (s *Server) newChatConn(transport string) *chatConn {
	now := s.clock.Now()
	c := &chatConn{
		srv:              s,
		transport:        transport,
		connID:           newHexRandom(4),
		token:            newHexRandom(32),
		wake:             make(chan struct{}, 1),
		closed:           make(chan struct{}),
		writerDone:       make(chan struct{}),
		pingReq:          make(chan []byte, 4),
		actionSem:        make(chan struct{}, wsActionSemCap),
		resyncTokens:     resyncBucketBurst,
		resyncLastRefill: now,
		maxQBytes:        s.maxQueueBytes,
		maxQItems:        s.maxQueueItems,
	}
	c.readOnly.Store(s.opts.ServerReadOnly)
	c.lastReadAt.Store(now.UnixMilli())
	c.onCtrlOverflow = func() { s.detachConn(c, "slow_client") }
	return c
}

func normalizeClientID(id string) string {
	if validClientID(id) {
		return id
	}
	return newClientID()
}

// chatHandshakeGate runs pre-upgrade/pre-header checks shared by WS and SSE:
// StrictOrigin -> RequireAuth inner presence -> ?s= KnownSession -> closing ->
// retryable ensureProjectorReady (2s budget). Returns true when ready.
func (s *Server) chatHandshakeGate(w http.ResponseWriter, r *http.Request) bool {
	if !s.strictOrigin(r) {
		writeJSONError(w, http.StatusForbidden, "origin_rejected", "cross-origin request refused")
		return false
	}
	if s.opts.RequireAuth && r.Header.Get("Authorization") == "" && !hasAuthCookie(r) {
		writeJSONError(w, http.StatusUnauthorized, "auth_required", "authentication required")
		return false
	}
	sid := r.URL.Query().Get("s")
	if sid != "" && !s.knownSession(sid) {
		writeJSONError(w, http.StatusNotFound, "not_found", "unknown session")
		return false
	}
	if s.isClosing() {
		writeJSONError(w, http.StatusServiceUnavailable, "session_ended", "server is shutting down")
		return false
	}
	actCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	err := s.ensureProjectorReady(actCtx)
	cancel()
	if err != nil {
		w.Header().Set("Retry-After", "1")
		writeJSONError(w, http.StatusServiceUnavailable, "command_loop_busy", "chat session seeding not ready")
		return false
	}
	return true
}

// attachHubConn attaches c via HubBridge outside projector.mu. Returns false
// after writing 503 when refused (releasing via returned detach once).
func (s *Server) attachHubConn(w http.ResponseWriter, c *chatConn) bool {
	detach, mode, refused := s.hubBridge.AttachChat(c)
	if refused {
		if detach != nil {
			detach()
		}
		s.metrics.IncConnection("refused")
		w.Header().Set("Retry-After", "5")
		writeJSONError(w, http.StatusServiceUnavailable, "viewer_limit_reached", "viewer limit reached")
		return false
	}
	c.mode = mode
	c.hubDetach = detach
	return true
}

// ServeWS implements GET /ws?plane=chat (spec §9.8 steps 1-10).
func (s *Server) ServeWS(w http.ResponseWriter, r *http.Request) {
	if !s.chatHandshakeGate(w, r) {
		return
	}
	c := s.newChatConn("ws")
	if !s.attachHubConn(w, c) {
		return
	}
	defer func() {
		if rec := recover(); rec != nil {
			s.logPanic("ServeWS", rec)
		}
		s.detachConn(c, "transport_closed")
	}()

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.detachConn(c, "transport_closed")
		return
	}
	c.conn = conn
	c.tw = &wsTransportWriter{conn: conn, writeTimeout: s.writeTimeout}
	conn.SetReadLimit(MaxFrameBytes)
	installWSHandlers(c, conn)

	hd, ok := s.readWSHello(c, conn)
	if !ok {
		return
	}
	c.clientID = normalizeClientID(hd.ClientID)
	s.performCatchUp(c, catchUpParams{
		Since:         hd.Since,
		Epoch:         hd.Epoch,
		ForceSnapshot: hd.ForceSnapshot,
		SendHelloAck:  true,
	})
	_ = conn.SetReadDeadline(time.Time{})
	s.readLoopWS(c, conn)
}

func installWSHandlers(c *chatConn, conn *websocket.Conn) {
	clock := c.clockOrReal()
	conn.SetPingHandler(func(appData string) error {
		c.lastReadAt.Store(clock.Now().UnixMilli())
		b := append([]byte(nil), appData...)
		select {
		case c.pingReq <- b:
		default:
		}
		return nil
	})
	conn.SetPongHandler(func(_ string) error {
		c.pingsOutstanding.Store(0)
		c.lastReadAt.Store(clock.Now().UnixMilli())
		return nil
	})
	conn.SetCloseHandler(func(code int, _ string) error {
		c.lastReadAt.Store(clock.Now().UnixMilli())
		c.peerCloseCode.Store(int32(code))
		return nil
	})
}

// readWSHello reads the first frame before writeLoop starts. Failures write
// fatal chat.error + Close directly on the handler goroutine (single writer).
func (s *Server) readWSHello(c *chatConn, conn *websocket.Conn) (HelloData, bool) {
	_ = conn.SetReadDeadline(time.Now().Add(s.helloTimeout))
	mt, raw, err := conn.ReadMessage()
	if err != nil {
		s.handlePreHelloReadError(c, conn, err)
		return HelloData{}, false
	}
	if mt != websocket.TextMessage {
		s.rejectPreHello(c, conn, "expected_hello", "chat.hello required", 1002, "expected_hello")
		return HelloData{}, false
	}
	trim := bytes.TrimSpace(raw)
	var env Envelope
	if len(trim) == 0 || trim[0] != '{' || jsonUnmarshal(trim, &env) != nil || env.T != TypeChatHello {
		s.rejectPreHello(c, conn, "expected_hello", "chat.hello required", 1002, "expected_hello")
		return HelloData{}, false
	}
	if env.V != 0 && env.V != ProtocolVersion {
		s.rejectPreHello(c, conn, "unsupported_version", "unsupported protocol version", 1008, "unsupported_version")
		return HelloData{}, false
	}
	var hd HelloData
	if len(bytes.TrimSpace(env.Data)) == 0 || jsonUnmarshal(env.Data, &hd) != nil {
		s.rejectPreHello(c, conn, "expected_hello", "chat.hello required", 1002, "expected_hello")
		return HelloData{}, false
	}
	return hd, true
}

func (s *Server) rejectPreHello(c *chatConn, conn *websocket.Conn, code, msg string, closeCode int, closeText string) {
	bye := fatalErrorRaw(code, msg)
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_ = conn.WriteMessage(websocket.TextMessage, bye)
	_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(closeCode, closeText), time.Now().Add(2*time.Second))
	s.detachConn(c, code)
}

func (s *Server) handlePreHelloReadError(c *chatConn, conn *websocket.Conn, err error) {
	if errors.Is(err, websocket.ErrReadLimit) {
		s.detachConn(c, "payload_too_large")
		return
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		bye := fatalErrorRaw("expected_hello", "chat.hello required within 5s")
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_ = conn.WriteMessage(websocket.TextMessage, bye)
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1008, "expected_hello"), time.Now().Add(2*time.Second))
		s.detachConn(c, "expected_hello")
		return
	}
	s.detachConn(c, "transport_closed")
}

type wsReadState struct {
	tokens         float64
	lastRefill     time.Time
	lastRateErrAt  time.Time
	badFrames      int
	badWindowStart time.Time
}

func (s *Server) readLoopWS(c *chatConn, conn *websocket.Conn) {
	defer func() {
		if r := recover(); r != nil {
			s.logPanic("readLoopWS", r)
			c.initiateClose(1001, "transport_closed", nil)
			s.detachConn(c, c.closeReasonOr("transport_closed"))
		}
	}()

	now := s.clock.Now()
	st := &wsReadState{
		tokens:         wsInboundBurst,
		lastRefill:     now,
		badWindowStart: now,
	}
	idleLimit := readIdleLimit
	if s.opts.PingInterval > 0 {
		idleLimit = maxDuration(3*s.opts.PingInterval, 5*time.Second)
	}

	for s.readLoopWSStep(c, conn, st, idleLimit) {
	}
}

func (s *Server) readLoopWSStep(c *chatConn, conn *websocket.Conn, st *wsReadState, idleLimit time.Duration) bool {
	_ = conn.SetReadDeadline(time.Now().Add(idleLimit))
	mt, raw, err := conn.ReadMessage()
	if err != nil {
		s.handleWSReadError(c, err)
		return false
	}
	c.lastReadAt.Store(s.clock.Now().UnixMilli())
	if mt != websocket.TextMessage {
		s.closeWSWithFlush(c, 1003, "binary_not_supported", fatalErrorRaw("binary_not_supported", "binary frames are not supported"))
		return false
	}
	allowed, notify := s.takeWSGlobalBucket(st)
	if !allowed {
		if notify && !c.enqueueCtrl(rateLimitedErrRaw()) {
			s.detachConn(c, "slow_client")
			return false
		}
		return true
	}
	return s.handleWSTextFrame(c, raw, st)
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

// takeWSGlobalBucket returns (allowed, notifyError): throttled frames always
// return allowed=false (dropped, never badFrames), with notifyError=true at
// most once per 5s per connection.
func (s *Server) takeWSGlobalBucket(st *wsReadState) (bool, bool) {
	now := s.clock.Now()
	elapsed := now.Sub(st.lastRefill).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	st.tokens = math.Min(wsInboundBurst, st.tokens+elapsed*wsInboundRefill)
	st.lastRefill = now
	if st.tokens >= 1 {
		st.tokens--
		return true, false
	}
	s.metrics.IncInboundRateLimited("ws")
	if now.Sub(st.lastRateErrAt) >= 5*time.Second {
		st.lastRateErrAt = now
		return false, true
	}
	return false, false
}

func rateLimitedErrRaw() []byte {
	return marshalErrorRaw("rate_limited", "rate limit exceeded", false)
}

func (s *Server) handleWSReadError(c *chatConn, err error) {
	if closedReason := c.closeReasonOr(""); closedReason != "" {
		// A close was already initiated locally; keep its reason for metrics.
		c.initiateClose(closeCodeForReason(closedReason), closedReason, nil)
		s.detachConn(c, closedReason)
		return
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		c.initiateClose(1001, "read_timeout", nil)
		s.detachConn(c, "read_timeout")
		return
	}
	if errors.Is(err, websocket.ErrReadLimit) {
		// Never call ReadMessage again after ErrReadLimit; let writer flush.
		c.initiateClose(1009, "payload_too_large", fatalErrorRaw("payload_too_large", "frame exceeds maximum size"))
		s.waitWriterDone(c, time.Second)
		s.detachConn(c, "payload_too_large")
		return
	}
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		if closeErr.Code == websocket.CloseMessageTooBig {
			c.initiateClose(1009, "payload_too_large", fatalErrorRaw("payload_too_large", "frame exceeds maximum size"))
			s.waitWriterDone(c, time.Second)
			s.detachConn(c, "payload_too_large")
			return
		}
		peerCode := int(c.peerCloseCode.Load())
		if peerCode == 0 {
			peerCode = closeErr.Code
		}
		replyCode := 1001
		if peerCode == 1000 {
			replyCode = 1000
		}
		c.initiateClose(replyCode, "transport_closed", nil)
		s.waitWriterDone(c, 200*time.Millisecond)
		s.detachConn(c, "transport_closed")
		return
	}
	if isSocketEOFOrNetError(err) {
		c.initiateClose(1001, "transport_closed", nil)
		s.detachConn(c, "transport_closed")
		return
	}
	// Other non-timeout, non-CloseError read error (protocol error from gorilla).
	c.initiateClose(1008, "protocol_violation", fatalErrorRaw("protocol_violation", "protocol violation"))
	s.waitWriterDone(c, time.Second)
	s.detachConn(c, "protocol_violation")
}

func isSocketEOFOrNetError(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var opErr *net.OpError
	return errors.As(err, &opErr)
}

func (s *Server) waitWriterDone(c *chatConn, maxWait time.Duration) {
	if c.writerDone == nil {
		return
	}
	select {
	case <-c.writerDone:
	case <-time.After(maxWait):
	}
}

func (s *Server) closeWSWithFlush(c *chatConn, code int, reason string, byeRaw []byte) {
	c.initiateClose(code, reason, byeRaw)
	s.waitWriterDone(c, time.Second)
	s.detachConn(c, reason)
}

func (s *Server) handleWSTextFrame(c *chatConn, raw []byte, st *wsReadState) bool {
	trim := bytes.TrimSpace(raw)
	if len(trim) == 0 || trim[0] != '{' {
		return s.noteBadFrame(c, st, "bad_message", "malformed frame")
	}
	var env Envelope
	if jsonUnmarshal(trim, &env) != nil {
		return s.noteBadFrame(c, st, "bad_message", "malformed envelope")
	}
	if env.V != ProtocolVersion {
		s.closeWSWithFlush(c, 1008, "unsupported_version", fatalErrorRaw("unsupported_version", "unsupported protocol version"))
		return false
	}
	switch env.T {
	case TypeChatAction:
		return s.handleWSActionFrame(c, env, st)
	case TypeChatResync:
		var rd ResyncData
		_ = jsonUnmarshal(env.Data, &rd)
		s.handleWSResync(c, rd)
		return true
	case TypeChatHello:
		var hd HelloData
		_ = jsonUnmarshal(env.Data, &hd)
		s.handleWSResync(c, ResyncData{Since: hd.Since, Epoch: hd.Epoch, ForceSnapshot: hd.ForceSnapshot})
		return true
	default:
		return s.noteBadFrame(c, st, "bad_message", "unsupported message type")
	}
}

func checkWSActionEnvelope(env Envelope) (ActionBody, string, string) {
	if !actionIDRe.MatchString(env.ID) {
		return ActionBody{}, "invalid_action_id", "invalid or missing action id"
	}
	dtrim := bytes.TrimSpace(env.Data)
	var body ActionBody
	if len(dtrim) == 0 || dtrim[0] != '{' || jsonUnmarshal(env.Data, &body) != nil {
		return ActionBody{}, "bad_message", "invalid action body"
	}
	btrim := bytes.TrimSpace(body.Body)
	if body.Kind == "" || len(btrim) == 0 || btrim[0] != '{' {
		return ActionBody{}, "bad_message", "action body must be an object"
	}
	return body, "", ""
}

func (s *Server) handleWSActionFrame(c *chatConn, env Envelope, st *wsReadState) bool {
	body, badCode, badMsg := checkWSActionEnvelope(env)
	if badCode != "" {
		return s.noteBadFrame(c, st, badCode, badMsg)
	}

	// ping is exempt from actionSem/wsWorkers and runs inline on read goroutine.
	if body.Kind == "ping" {
		ack, send := s.processor.Execute(context.Background(), env, wsActionCaller(c))
		if send && !c.enqueueCtrl(marshalAckRaw(env.ID, ack)) {
			s.detachConn(c, "slow_client")
			return false
		}
		return true
	}
	if !s.acquireWSActionSem(c) {
		return s.rejectWSActionOverflow(c, body.Kind, env.ID)
	}

	go func(env Envelope) {
		defer func() {
			if r := recover(); r != nil {
				s.logPanic("wsActionWorker", r)
			}
			<-c.actionSem
			<-s.wsWorkers
		}()
		s.processor.ExecuteWS(c, env)
	}(env)
	return true
}

func (s *Server) acquireWSActionSem(c *chatConn) bool {
	select {
	case c.actionSem <- struct{}{}:
	default:
		return false
	}
	select {
	case s.wsWorkers <- struct{}{}:
		return true
	default:
		<-c.actionSem
		return false
	}
}

func (s *Server) rejectWSActionOverflow(c *chatConn, kind, id string) bool {
	s.processor.ObserveRejected(kind)
	if !c.enqueueCtrl(rateLimitedAckRaw(id, "too many in-flight actions", 250)) {
		s.detachConn(c, "slow_client")
		return false
	}
	return true
}

func wsActionCaller(c *chatConn) ActionCaller {
	return ActionCaller{
		ClientID: c.clientID,
		IsDriver: c.modeName() == "driver",
		ReadOnly: c.effectiveReadOnly(),
		IsHTTP:   false,
		Live:     func() bool { return c.srv.isLiveConn(c) },
	}
}

// ExecuteWS runs one admitted WS chat.action through Processor and enqueues
// the resulting chat.ack on ctrlQ (never on q; recovers panics to internal_error).
func (p *Processor) ExecuteWS(c *chatConn, env Envelope) {
	ack := AckData{}
	send := true
	defer func() {
		if r := recover(); r != nil {
			if c.srv != nil {
				c.srv.logPanic("ExecuteWS", r)
			}
			ack = MapError(errors.New("action panic"))
			send = true
		}
		if send {
			if !c.enqueueCtrl(marshalAckRaw(env.ID, ack)) && c.srv != nil {
				c.srv.detachConn(c, "slow_client")
			}
		}
	}()
	caller := wsActionCaller(c)
	ack, send = p.Execute(context.Background(), env, caller)
}

func (s *Server) handleWSResync(c *chatConn, rd ResyncData) {
	c.helloMu.Lock()
	now := s.clock.Now()
	elapsed := now.Sub(c.resyncLastRefill).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	c.resyncTokens = math.Min(resyncBucketBurst, c.resyncTokens+elapsed*resyncBucketRate)
	c.resyncLastRefill = now
	allowed := c.resyncTokens >= 1
	if allowed {
		c.resyncTokens--
	}
	c.helloMu.Unlock()

	if !allowed {
		s.metrics.IncResync("throttled")
		return
	}
	select {
	case s.resyncWorkers <- struct{}{}:
	default:
		s.metrics.IncResync("throttled")
		return
	}
	s.metrics.IncResync("accepted")
	go func() {
		defer func() {
			<-s.resyncWorkers
			if r := recover(); r != nil {
				s.logPanic("wsResync", r)
			}
		}()
		s.performCatchUp(c, catchUpParams{
			Since:         rd.Since,
			Epoch:         rd.Epoch,
			ForceSnapshot: rd.ForceSnapshot,
			SendHelloAck:  false,
		})
	}()
}

func (s *Server) noteBadFrame(c *chatConn, st *wsReadState, code, msg string) bool {
	now := s.clock.Now()
	if st.badWindowStart.IsZero() || now.Sub(st.badWindowStart) >= badFrameWindow {
		st.badFrames = 0
		st.badWindowStart = now
	}
	st.badFrames++
	s.metrics.IncBadFrame()
	if st.badFrames >= maxBadFrames {
		s.closeWSWithFlush(c, 1008, "protocol_violation", fatalErrorRaw("protocol_violation", "too many malformed frames"))
		return false
	}
	if !c.enqueueCtrl(marshalErrorRaw(code, msg, false)) {
		s.detachConn(c, "slow_client")
		return false
	}
	return true
}
