package chat

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/gorilla/websocket"
)

const (
	maxClientQueueBytes = 8 << 20
	maxClientQueueItems = 512
	maxCtrlQueueItems   = 64
	maxCtrlQueueBytes   = 1 << 20

	overflowCompactCooldown = 250 * time.Millisecond

	defaultHelloTimeout = 5 * time.Second
	defaultWriteTimeout = 10 * time.Second
	wsPingInterval      = 30 * time.Second
	sseKeepalive        = 20 * time.Second
	readIdleLimit       = 90 * time.Second

	resyncBucketBurst = 5.0
	resyncBucketRate  = 10.0
)

type queueItem struct {
	seq        uint64
	raw        []byte
	snapMarker bool
	isSnapshot bool
	rotated    bool
}

type writerClose struct {
	code           int
	reason         string
	byeEnvelopeRaw []byte
}

type transportWriter interface {
	writeText(raw []byte) error
	writeItem(it queueItem) error
	writeControl(kind int, data []byte) error
	writeKeepalive() error
	flush() error
}

// chatConn is one handshaked (or handshaking) WS or SSE client. Queue fields are
// owned by qmu (leaf lock); epoch/tokens/registration are owned by projector.mu;
// highWater/hasWrittenSeq are touched ONLY by the writeLoop goroutine.
type chatConn struct {
	srv       *Server
	transport string // "ws" | "sse"
	connID    string
	token     string

	// c.helloMu -> projector.mu -> c.qmu lock order (never reversed).
	helloMu          sync.Mutex
	helloAckSent     bool
	resyncTokens     float64
	resyncLastRefill time.Time

	qmu           sync.Mutex
	q             []queueItem
	queuedBytes   int
	queuedItems   int
	hasSnapMarker bool
	compacting    bool
	compactUntil  time.Time
	ctrlQ         [][]byte
	ctrlBytes     int
	wake          chan struct{}

	maxQBytes int
	maxQItems int

	closeOnce     sync.Once
	closed        chan struct{}
	closeInfo     writerClose
	writerOnce    sync.Once
	writerDone    chan struct{}
	detachOnce    sync.Once
	transportOnce sync.Once
	hubDetachOnce sync.Once

	// Set once before publish / initial performCatchUp; immutable thereafter.
	mode      string // "driver" | "viewer"
	clientID  string
	hubDetach func()
	conn      *websocket.Conn
	cancelSSE context.CancelFunc
	sseClosed atomic.Bool
	tw        transportWriter

	epoch string // projector.mu guarded (last catch-up epoch)

	readOnly         atomic.Bool
	writerInWrite    atomic.Bool
	pingsOutstanding atomic.Int32
	lastReadAt       atomic.Int64
	peerCloseCode    atomic.Int32

	pingReq   chan []byte
	actionSem chan struct{}

	onCtrlOverflow func()

	// Writer-goroutine-local fields (never accessed by other goroutines).
	highWater     uint64
	hasWrittenSeq bool
}

func (c *chatConn) modeName() string { return c.mode }

func (c *chatConn) effectiveReadOnly() bool {
	return c.modeName() != "driver" || c.readOnly.Load() || c.srv.opts.ServerReadOnly || c.srv.statusReadOnlyFlag.Load()
}

func (c *chatConn) signalWake() {
	if c.wake == nil {
		return
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *chatConn) limits() (int, int) {
	mb, mi := c.maxQBytes, c.maxQItems
	if mb <= 0 {
		mb = maxClientQueueBytes
	}
	if mi <= 0 {
		mi = maxClientQueueItems
	}
	return mb, mi
}

// tryEnqueue enqueues onto q (projector fanout path — never blocks on sockets).
func (c *chatConn) tryEnqueue(item queueItem) bool {
	c.qmu.Lock()
	ok := c.tryEnqueueQLocked(item)
	c.qmu.Unlock()
	c.signalWake()
	return ok
}

// enqueueFromSequencer is called by Server.fanoutBatch with projector.mu held.
func (c *chatConn) enqueueFromSequencer(seq uint64, raw []byte) bool {
	return c.tryEnqueue(queueItem{seq: seq, raw: raw})
}

// tryEnqueueQLocked runs with c.qmu held and never acquires another lock.
func (c *chatConn) tryEnqueueQLocked(item queueItem) bool {
	maxB, maxI := c.limits()
	if c.hasSnapMarker {
		return c.enqueueBehindMarkerLocked(item, maxB, maxI)
	}
	if c.queuedBytes+len(item.raw) <= maxB && c.queuedItems+1 <= maxI {
		c.q = append(c.q, item)
		c.queuedBytes += len(item.raw)
		c.queuedItems++
		return true
	}
	if c.inCompactionWindowQLocked() {
		// A snapshot+retained-tail replacement is still in its catch-up window:
		// keep post-cut arrivals in FIFO order behind it (all carry strictly
		// higher seqs) rather than re-collapsing into snapshot storms, bounded
		// by the hard retention ceiling so stalled consumers still detach.
		return c.enqueueBoundedRetentionLocked(item)
	}
	// First overflow: collapse to a zero-cost snapshot marker (kept).
	c.q = []queueItem{{snapMarker: true}}
	c.queuedBytes = 0
	c.queuedItems = 0
	c.hasSnapMarker = true
	c.compacting = false
	c.compactUntil = time.Time{}
	return true
}

// inCompactionWindowQLocked reports whether c is still inside the post-overflow
// snapshot catch-up window (caller holds c.qmu). Expired windows are lazily
// cleared so normal maxQItems/maxQBytes overflow re-arms once the burst settles.
func (c *chatConn) inCompactionWindowQLocked() bool {
	if !c.compacting {
		return false
	}
	if c.clockOrReal().Now().Before(c.compactUntil) {
		return true
	}
	c.compacting = false
	return false
}

func (c *chatConn) enqueueBehindMarkerLocked(item queueItem, maxB, maxI int) bool {
	// Retain post-marker arrivals after the marker (updating counters under qmu).
	c.q = append(c.q, item)
	c.queuedBytes += len(item.raw)
	c.queuedItems++
	if c.writerInWrite.Load() {
		// Writer is occupied in a socket write and cannot drain q right now:
		// enforce the tighter 2*max budget so genuinely stalled consumers are
		// detached instead of buffering indefinitely.
		if c.queuedBytes > 2*maxB || c.queuedItems > 2*maxI {
			return false
		}
		return true
	}
	// Writer is actively servicing the queue/snapshot: bound by the spec §9.7
	// hard memory ceiling so transient bursts recover via snapshot.
	return c.withinHardRetentionBounds()
}

func (c *chatConn) enqueueBoundedRetentionLocked(item queueItem) bool {
	c.q = append(c.q, item)
	c.queuedBytes += len(item.raw)
	c.queuedItems++
	return c.withinHardRetentionBounds()
}

func (c *chatConn) withinHardRetentionBounds() bool {
	return c.queuedBytes <= 2*maxClientQueueBytes && c.queuedItems <= 2*maxClientQueueItems
}

func (c *chatConn) enqueueCtrl(raw []byte) bool {
	c.qmu.Lock()
	if len(c.ctrlQ)+1 > maxCtrlQueueItems || c.ctrlBytes+len(raw) > maxCtrlQueueBytes {
		c.qmu.Unlock()
		return false
	}
	c.ctrlQ = append(c.ctrlQ, raw)
	c.ctrlBytes += len(raw)
	c.qmu.Unlock()
	c.signalWake()
	return true
}

func (c *chatConn) fireCtrlOverflow() {
	if c.onCtrlOverflow != nil {
		c.onCtrlOverflow()
		return
	}
	if c.srv != nil {
		c.srv.detachConn(c, "slow_client")
	}
}

// replaceQueueLocked (caller holds c.qmu) atomically replaces c.q with prefix
// plus (optionally) retained sequenced non-snapshot items with seq > cutSeq.
func (c *chatConn) replaceQueueLocked(prefix []queueItem, cutSeq uint64, retainAfterCut bool) {
	newQ := make([]queueItem, 0, len(prefix)+len(c.q))
	for _, it := range prefix {
		if !it.snapMarker {
			newQ = append(newQ, it)
		}
	}
	if retainAfterCut {
		for _, it := range c.q {
			if !it.snapMarker && it.seq > cutSeq && !it.isSnapshot {
				newQ = append(newQ, it)
			}
		}
	}
	c.q = newQ
	c.recomputeQueueCountersLocked(newQ)
	c.compacting = false
	c.compactUntil = time.Time{}
	c.signalWake()
}

func (c *chatConn) recomputeQueueCountersLocked(q []queueItem) {
	bytesSum, items := 0, 0
	for _, it := range q {
		if !it.snapMarker {
			bytesSum += len(it.raw)
			items++
		}
	}
	c.queuedBytes = bytesSum
	c.queuedItems = items
	c.hasSnapMarker = false
}

func (c *chatConn) initiateClose(code int, reason string, byeRaw []byte) {
	c.closeOnce.Do(func() {
		c.closeInfo = writerClose{code: code, reason: reason, byeEnvelopeRaw: byeRaw}
		if c.closed != nil {
			close(c.closed)
		}
		// Bounded wall-clock fallback transport teardown if writer never drains.
		go func() {
			t := time.NewTimer(time.Second)
			defer t.Stop()
			select {
			case <-t.C:
				c.closeTransportNow()
			case <-c.writerDone:
			}
		}()
	})
}

func (c *chatConn) closeTransportNow() {
	c.transportOnce.Do(func() {
		if c.transport == "ws" && c.conn != nil {
			_ = c.conn.Close()
		}
		if c.transport == "sse" {
			c.sseClosed.Store(true)
			if c.cancelSSE != nil {
				c.cancelSSE()
			}
		}
	})
}

func (c *chatConn) closeReasonOr(fallback string) string {
	select {
	case <-c.closed:
		if c.closeInfo.reason != "" {
			return c.closeInfo.reason
		}
	default:
	}
	return fallback
}

func truncateCloseReason(s string) string {
	const maxBytes = 100
	if len(s) <= maxBytes && utf8.ValidString(s) {
		return s
	}
	if len(s) > maxBytes {
		s = s[:maxBytes]
	}
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

func resetWriterTimer(timer *time.Timer, d time.Duration) {
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(d)
}

// writeLoop is the single writer goroutine per connection (§9.7, §9.8).
func (c *chatConn) writeLoop() {
	defer func() {
		if r := recover(); r != nil {
			if c.srv != nil {
				c.srv.logPanic("writeLoop", r)
				c.srv.detachConn(c, "write_error")
			}
		}
		if c.writerDone != nil {
			close(c.writerDone)
		}
	}()

	interval := c.keepaliveInterval()
	timer := time.NewTimer(interval)
	defer timer.Stop()

	for c.writeLoopStep(timer, interval) {
	}
}

func (c *chatConn) writeLoopStep(timer *time.Timer, interval time.Duration) bool {
	select {
	case <-c.closed:
		c.handleCloseWC(c.closeInfo)
		return false
	default:
	}
	if !c.drainPingRequests() {
		return false
	}
	select {
	case <-timer.C:
		if !c.fireKeepalive() {
			return false
		}
		resetWriterTimer(timer, interval)
	default:
	}
	return c.drainCtrlQueue() && c.processQueueHead(timer, interval)
}

func (c *chatConn) keepaliveInterval() time.Duration {
	if c.srv != nil && c.srv.opts.PingInterval > 0 {
		return c.srv.opts.PingInterval
	}
	if c.transport == "sse" {
		return sseKeepalive
	}
	return wsPingInterval
}

func (c *chatConn) popCtrlQueue() [][]byte {
	c.qmu.Lock()
	defer c.qmu.Unlock()
	n := len(c.ctrlQ)
	if n == 0 {
		return nil
	}
	if n > maxCtrlQueueItems {
		n = maxCtrlQueueItems
	}
	out := make([][]byte, n)
	copy(out, c.ctrlQ[:n])
	for i := 0; i < n; i++ {
		c.ctrlQ[i] = nil
	}
	c.ctrlQ = c.ctrlQ[n:]
	if len(c.ctrlQ) == 0 {
		c.ctrlQ = nil
		c.ctrlBytes = 0
	} else {
		sum := 0
		for _, b := range c.ctrlQ {
			sum += len(b)
		}
		c.ctrlBytes = sum
	}
	return out
}

func (c *chatConn) handleCloseWC(wc writerClose) {
	deadline := time.Now().Add(200 * time.Millisecond)
	for _, raw := range c.popCtrlQueue() {
		if time.Now().After(deadline) {
			break
		}
		_ = c.tw.writeText(raw)
	}
	_ = c.tw.flush()
	if len(wc.byeEnvelopeRaw) > 0 {
		_ = c.tw.writeText(wc.byeEnvelopeRaw)
		_ = c.tw.flush()
	}
	code := wc.code
	if code <= 0 {
		code = 1001
	}
	_ = c.tw.writeControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, truncateCloseReason(wc.reason)))
	c.closeTransportNow()
	if c.srv != nil {
		c.srv.detachConn(c, wc.reason)
	}
}

func (c *chatConn) drainPingRequests() bool {
	wrote := false
	for {
		select {
		case p := <-c.pingReq:
			if err := c.tw.writeControl(websocket.PongMessage, p); err != nil {
				c.detachWriteError()
				return false
			}
			wrote = true
		default:
			if wrote {
				if err := c.tw.flush(); err != nil {
					c.detachWriteError()
					return false
				}
			}
			return true
		}
	}
}

func (c *chatConn) fireKeepalive() bool {
	var err error
	if c.transport == "sse" {
		err = c.tw.writeKeepalive()
		if err == nil {
			err = c.tw.flush()
		}
		if err != nil {
			c.detachWriteError()
			return false
		}
		return true
	}
	if c.pingsOutstanding.Load() >= 2 {
		c.initiateClose(1001, "ping_timeout", nil)
		return true
	}
	c.pingsOutstanding.Add(1)
	payload := []byte(strconv.FormatInt(c.clockOrReal().Now().UnixMilli(), 10))
	err = c.tw.writeControl(websocket.PingMessage, payload)
	if err == nil {
		err = c.tw.flush()
	}
	if err != nil {
		c.detachWriteError()
		return false
	}
	return true
}

func (c *chatConn) detachWriteError() {
	if c.srv != nil {
		c.srv.detachConn(c, "write_error")
	}
	c.closeTransportNow()
}

func (c *chatConn) drainCtrlQueue() bool {
	items := c.popCtrlQueue()
	if len(items) == 0 {
		return true
	}
	for _, raw := range items {
		if err := c.tw.writeText(raw); err != nil {
			c.detachWriteError()
			return false
		}
	}
	if err := c.tw.flush(); err != nil {
		c.detachWriteError()
		return false
	}
	return true
}

func (c *chatConn) processQueueHead(timer *time.Timer, interval time.Duration) bool {
	c.qmu.Lock()
	if len(c.q) == 0 {
		c.qmu.Unlock()
		return c.waitIdle(timer, interval)
	}
	if c.q[0].snapMarker {
		c.qmu.Unlock()
		if c.srv != nil {
			c.srv.buildSnapshotForOverflow(c)
		}
		return true
	}
	item := c.popOneQLocked()
	c.qmu.Unlock()

	if !c.shouldWriteItem(item) {
		return true
	}
	c.writerInWrite.Store(true)
	werr := c.tw.writeItem(item)
	if werr == nil {
		werr = c.tw.flush()
	}
	c.writerInWrite.Store(false)
	if werr != nil {
		c.detachWriteError()
		return false
	}
	c.recordWrittenItem(item)
	return true
}

func (c *chatConn) popOneQLocked() queueItem {
	item := c.q[0]
	c.q[0] = queueItem{}
	c.q = c.q[1:]
	if len(c.q) == 0 {
		c.q = nil
	}
	c.queuedBytes -= len(item.raw)
	if c.queuedBytes < 0 {
		c.queuedBytes = 0
	}
	c.queuedItems--
	if c.queuedItems < 0 {
		c.queuedItems = 0
	}
	return item
}

func (c *chatConn) shouldWriteItem(it queueItem) bool {
	if it.isSnapshot {
		return !c.hasWrittenSeq || it.seq >= c.highWater
	}
	if it.seq != 0 {
		return !c.hasWrittenSeq || it.seq > c.highWater
	}
	return true
}

func (c *chatConn) recordWrittenItem(it queueItem) {
	if it.rotated {
		c.highWater = 0
		c.hasWrittenSeq = false
		return
	}
	if it.isSnapshot {
		if it.seq > c.highWater {
			c.highWater = it.seq
		}
		c.hasWrittenSeq = true
		return
	}
	if it.seq != 0 {
		c.highWater = it.seq
		c.hasWrittenSeq = true
	}
}

func (c *chatConn) waitIdle(timer *time.Timer, interval time.Duration) bool {
	select {
	case <-c.wake:
		return true
	case <-c.closed:
		c.handleCloseWC(c.closeInfo)
		return false
	case <-timer.C:
		ok := c.fireKeepalive()
		resetWriterTimer(timer, interval)
		return ok
	case p := <-c.pingReq:
		if err := c.tw.writeControl(websocket.PongMessage, p); err != nil {
			c.detachWriteError()
			return false
		}
		if err := c.tw.flush(); err != nil {
			c.detachWriteError()
			return false
		}
		return true
	}
}

// buildSnapshotForOverflow runs on writeLoop when head of q is snapMarker.
// Lock order projector.mu -> c.qmu; never holds c.qmu during clone/marshal.
func (s *Server) buildSnapshotForOverflow(c *chatConn) {
	p := s.proj
	p.mu.Lock()
	curEpoch := p.epoch
	cutSeq := p.seq
	curSessionID := p.state.SessionID
	snap := p.state.cloneSnapshot()
	snap.Items, snap.OldestCursor = snapshotTailWindow(p.state.Items)
	snap.Epoch = curEpoch
	snap.Seq = cutSeq
	snap.SessionID = curSessionID
	env := NewSnapshotEnvelope(curEpoch, cutSeq, snap)
	snapshotRaw, err := MarshalEnvelopeClock(env, s.clock)
	if err != nil {
		p.mu.Unlock()
		return
	}
	snapItem := queueItem{seq: cutSeq, raw: snapshotRaw, isSnapshot: true}
	compactUntil := c.clockOrReal().Now().Add(overflowCompactCooldown)
	c.qmu.Lock()
	c.replaceQueueLocked([]queueItem{snapItem}, cutSeq, true)
	c.compacting = true
	c.compactUntil = compactUntil
	c.qmu.Unlock()
	p.mu.Unlock()

	s.metrics.IncSnapshot("queue_overflow")
	c.signalWake()
}

func marshalErrorRaw(code, msg string, fatal bool) []byte {
	return mustMarshalEnvelope(Envelope{
		V:    ProtocolVersion,
		T:    TypeChatError,
		Data: mustMarshalJSON(ErrorData{Code: code, Message: msg, Fatal: fatal}),
	})
}

func fatalErrorRaw(code, msg string) []byte {
	return marshalErrorRaw(code, msg, true)
}

func marshalByeRaw(reason string) []byte {
	return mustMarshalEnvelope(Envelope{
		V:    ProtocolVersion,
		T:    TypeChatBye,
		Data: mustMarshalJSON(ByeData{Reason: reason}),
	})
}

func marshalAckRaw(id string, ack AckData) []byte {
	if ack.Result == nil && ack.OK {
		ack.Result = jsonRawObjectEmpty()
	}
	return mustMarshalEnvelope(Envelope{
		V:    ProtocolVersion,
		T:    TypeChatAck,
		ID:   id,
		Data: mustMarshalJSON(ack),
	})
}

func rateLimitedAckRaw(id, msg string, retryMS int) []byte {
	if msg == "" {
		msg = "rate limit exceeded"
	}
	if retryMS <= 0 {
		retryMS = 250
	}
	ack := AckData{
		OK:      false,
		Code:    "rate_limited",
		Message: msg,
		Result:  mustMarshalJSON(map[string]int{"retry_after_ms": retryMS}),
	}
	return marshalAckRaw(id, ack)
}

// HandleHubControl maps Hub controls to chatConn wire effects (§9.9). Called
// via bridgeClient outside Hub.mu; touches only qmu, atomics, or coalesced channel.
func (c *chatConn) HandleHubControl(kind, session, text string) {
	switch kind {
	case "error":
		raw := marshalErrorRaw("server_error", cleanPlainText(text, 512), false)
		if !c.enqueueCtrl(raw) {
			c.fireCtrlOverflow()
		}
	case "read_only":
		c.handleHubReadOnly(text)
	case "bye":
		c.handleHubBye(text)
	case "session_rotated":
		if c.srv != nil {
			if c.srv.hubRotPending.CompareAndSwap(false, true) {
				select {
				case c.srv.hubRotCh <- struct{}{}:
				default:
				}
			}
		}
	default:
		_ = session
	}
}

func (c *chatConn) handleHubReadOnly(text string) {
	c.readOnly.Store(true)
	clean := cleanPlainText(text, 200)
	patch := StatusPatch{ReadOnly: boolPtr(true)}
	if clean != "" {
		patch.ReadOnlyReason = &clean
	}
	c.helloMu.Lock()
	cid := c.clientID
	c.helloMu.Unlock()
	op := Op{Op: OpStatusChanged, TargetClientID: cid, Data: mustMarshalJSON(patch)}
	env, err := NewCtrlEnvelope(TypeChatCtrl, op)
	if err != nil {
		return
	}
	raw := mustMarshalEnvelopeClock(env, c.clockOrReal())
	if !c.enqueueCtrl(raw) {
		c.fireCtrlOverflow()
	}
}

func (c *chatConn) handleHubBye(text string) {
	cleanText := cleanPlainText(text, 200)
	byeRaw := marshalByeRaw(cleanText)
	code, wcReason := hubByeCloseCode(cleanText)
	c.initiateClose(code, wcReason, byeRaw)
}

func hubByeCloseCode(cleanText string) (int, string) {
	switch cleanText {
	case "session ended":
		return 1000, "session ended"
	case "viewer limit reached":
		return 1001, "viewer limit reached"
	case "slow_client":
		return 1001, "slow_client"
	default:
		return 1001, "server_close"
	}
}

// HandleHubClose is invoked from Hub detach / Hub.Close via bridgeClient.Close.
// Exactly one initiateClose line; never calls detachConn synchronously.
func (c *chatConn) HandleHubClose() {
	c.initiateClose(1001, "shutdown", nil)
}

func (c *chatConn) clockOrReal() Clock {
	if c.srv != nil {
		return c.srv.clock
	}
	return realClock{}
}

func mustMarshalEnvelopeClock(env Envelope, clock Clock) []byte {
	raw, err := MarshalEnvelopeClock(env, clock)
	if err != nil {
		return []byte(`{"v":1,"t":"chat.error","data":{"code":"internal_error","message":"encoding error","fatal":true}}`)
	}
	return raw
}

func boolPtr(b bool) *bool { return &b }

var errWriterClosed = errors.New("chat: transport writer unavailable")
