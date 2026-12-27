package chat

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type sseTransportWriter struct {
	w            http.ResponseWriter
	rc           *http.ResponseController
	writeTimeout time.Duration
}

func (s *sseTransportWriter) setDeadline() {
	// Ignore http.ErrNotSupported (and unsupported deadline errors); real write
	// failures are surfaced by the subsequent Write/Flush call.
	_ = s.rc.SetWriteDeadline(time.Now().Add(s.writeTimeout))
}

func (s *sseTransportWriter) writeItem(it queueItem) error {
	s.setDeadline()
	buf := make([]byte, 0, len(it.raw)+32)
	if it.seq > 0 || it.isSnapshot {
		buf = append(buf, "id: "...)
		buf = strconv.AppendUint(buf, it.seq, 10)
		buf = append(buf, '\n')
	}
	buf = append(buf, "data: "...)
	buf = append(buf, it.raw...)
	buf = append(buf, '\n', '\n')
	_, err := s.w.Write(buf)
	return err
}

func (s *sseTransportWriter) writeText(raw []byte) error {
	s.setDeadline()
	buf := make([]byte, 0, len(raw)+16)
	buf = append(buf, "data: "...)
	buf = append(buf, raw...)
	buf = append(buf, '\n', '\n')
	_, err := s.w.Write(buf)
	return err
}

func (s *sseTransportWriter) writeControl(_ int, _ []byte) error { return nil }

func (s *sseTransportWriter) writeKeepalive() error {
	s.setDeadline()
	_, err := s.w.Write([]byte(": keepalive\n\n"))
	return err
}

func (s *sseTransportWriter) flush() error { return s.rc.Flush() }

// ServeSSE implements GET /events?plane=chat (spec §9.8 SSE steps 1-6).
func (s *Server) ServeSSE(w http.ResponseWriter, r *http.Request) {
	if !s.chatHandshakeGate(w, r) {
		return
	}
	rc := http.NewResponseController(w)
	c := s.newChatConn("sse")
	_, cancel := context.WithCancel(r.Context())
	defer cancel()
	c.cancelSSE = cancel
	c.tw = &sseTransportWriter{w: w, rc: rc, writeTimeout: s.writeTimeout}

	defer func() {
		if rec := recover(); rec != nil {
			s.logPanic("ServeSSE", rec)
		}
		s.detachConn(c, "transport_closed")
	}()

	if !s.attachHubConn(w, c) {
		return
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_ = rc.SetWriteDeadline(time.Now().Add(s.writeTimeout))
	if _, err := w.Write([]byte(": connected\n\nretry: 2000\n\n")); err != nil {
		s.detachConn(c, "transport_closed")
		return
	}
	if err := rc.Flush(); err != nil {
		s.detachConn(c, "transport_closed")
		return
	}

	q := r.URL.Query()
	c.clientID = normalizeClientID(q.Get("ci"))
	params := catchUpParams{
		Since:         sseResumeSince(q.Get("since"), r.Header.Get("Last-Event-ID")),
		Epoch:         q.Get("epoch"),
		ForceSnapshot: sseForceSnapshot(q.Get("force_snapshot")),
		SendHelloAck:  true,
	}
	s.performCatchUp(c, params)

	// Deliberately block on writerDone (after writeLoop flushes chat.bye and runs
	// detachConn) or request context cancellation — never on c.closed. On ctx
	// cancellation we still wait for writerDone before returning so net/http
	// cannot recycle w's bufio.Writer while writeLoop is still writing/flushing.
	select {
	case <-r.Context().Done():
		s.detachConn(c, "transport_closed")
		<-c.writerDone
	case <-c.writerDone:
	}
}

func sseResumeSince(querySince, lastEventID string) uint64 {
	if querySince != "" {
		if v, err := strconv.ParseUint(strings.TrimSpace(querySince), 10, 64); err == nil {
			return v
		}
	}
	if strings.TrimSpace(lastEventID) != "" {
		if v, err := strconv.ParseUint(strings.TrimSpace(lastEventID), 10, 64); err == nil {
			return v
		}
	}
	return 0
}

func sseForceSnapshot(raw string) bool {
	return raw == "1" || strings.EqualFold(strings.TrimSpace(raw), "true")
}

// jsonUnmarshal is a thin indirection keeping call sites concise.
func jsonUnmarshal(data []byte, v any) error { return json.Unmarshal(data, v) }
