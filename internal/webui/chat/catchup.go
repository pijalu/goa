package chat

type catchUpParams struct {
	Since         uint64
	Epoch         string
	ForceSnapshot bool
	SendHelloAck  bool
}

// performCatchUp serializes per-connection hello/resync on c.helloMu and builds
// an atomic prefix + registration cut under projector.mu (lock order:
// c.helloMu -> projector.mu -> c.qmu). Never writes socket bytes itself.
func (s *Server) performCatchUp(c *chatConn, params catchUpParams) {
	c.helloMu.Lock()
	p := s.proj
	p.mu.Lock()

	if s.isClosing() {
		p.mu.Unlock()
		c.helloMu.Unlock()
		byeRaw := marshalByeRaw("session ended")
		c.initiateClose(1000, "session ended", byeRaw)
		c.writerOnce.Do(func() { go c.writeLoop() })
		s.detachConn(c, "session ended")
		return
	}
	select {
	case <-c.closed:
		p.mu.Unlock()
		c.helloMu.Unlock()
		c.writerOnce.Do(func() { go c.writeLoop() })
		return
	default:
	}

	alreadyRegistered, builtSnapshot := s.queueCatchUpLocked(c, params)
	p.mu.Unlock()
	c.helloMu.Unlock()

	if builtSnapshot {
		if !alreadyRegistered && params.SendHelloAck {
			s.metrics.IncSnapshot("initial")
		} else {
			s.metrics.IncSnapshot("resync")
		}
	}
	c.signalWake()
	c.writerOnce.Do(func() { go c.writeLoop() })
}

// queueCatchUpLocked requires c.helloMu and projector.mu held and releases
// neither (caller unlocks in order).
func (s *Server) queueCatchUpLocked(c *chatConn, params catchUpParams) (alreadyRegistered, builtSnapshot bool) {
	p := s.proj
	_, alreadyRegistered = s.conns[c]
	curEpoch := p.epoch
	curSeq := p.seq
	cutSeq := curSeq
	curSessionID := p.state.SessionID
	if curSessionID == "" {
		curSessionID = s.liveSessionID()
	}

	useDelta := !params.ForceSnapshot && params.Epoch == curEpoch && p.eventLog.canServeSince(params.Since, curSeq)
	if !alreadyRegistered {
		c.clientID = s.uniqueClientIDLocked(c)
	} else if !validClientID(c.clientID) {
		c.clientID = newClientID()
	}

	prefix, builtSnapshot := s.buildCatchUpPrefixLocked(c, params, useDelta, curEpoch, curSessionID, curSeq, cutSeq)
	c.qmu.Lock()
	c.replaceQueueLocked(prefix, cutSeq, true)
	c.qmu.Unlock()

	c.helloAckSent = true
	c.epoch = curEpoch
	if !alreadyRegistered {
		s.conns[c] = struct{}{}
		s.tokens[c.token] = c
		s.liveConns.Add(1)
		if c.modeName() == "driver" {
			s.liveDrivers.Add(1)
		}
		s.metrics.IncConnection(c.modeName())
	}
	return alreadyRegistered, builtSnapshot
}

// uniqueClientIDLocked ensures c's clientID is well-formed and unique among
// live registered connections (Duplicate-tab sessionStorage handling).
// Must be called with c.helloMu and projector.mu held.
func (s *Server) uniqueClientIDLocked(self *chatConn) string {
	cid := self.clientID
	if validClientID(cid) && !s.clientIDTakenLocked(cid, self) {
		return cid
	}
	for i := 0; i < 16; i++ {
		fresh := newClientID()
		if !s.clientIDTakenLocked(fresh, self) {
			return fresh
		}
	}
	return newClientID()
}

func (s *Server) clientIDTakenLocked(cid string, self *chatConn) bool {
	for other := range s.conns {
		if other != self && other.clientID == cid {
			return true
		}
	}
	return false
}

// buildCatchUpPrefixLocked builds [hello_ack?] + (delta tail | snapshot) under
// projector.mu so snapshot JSON and cutSeq are one consistent cut.
func (s *Server) buildCatchUpPrefixLocked(c *chatConn, params catchUpParams, useDelta bool, curEpoch, curSessionID string, curSeq, cutSeq uint64) ([]queueItem, bool) {
	prefix := make([]queueItem, 0, 16)
	if params.SendHelloAck && !c.helloAckSent {
		ack := HelloAckData{
			ProtocolVersion: ProtocolVersion,
			SessionID:       curSessionID,
			Epoch:           curEpoch,
			ServerSeq:       curSeq,
			ClientID:        c.clientID,
			ClientToken:     c.token,
			Role:            c.modeName(),
			ReadOnly:        c.effectiveReadOnly(),
			Resumed:         useDelta,
		}
		raw := mustMarshalEnvelopeClock(Envelope{
			V:     ProtocolVersion,
			T:     TypeChatHelloAck,
			Epoch: curEpoch,
			Data:  mustMarshalJSON(ack),
		}, s.clock)
		prefix = append(prefix, queueItem{seq: 0, raw: raw})
	}

	if useDelta {
		for _, e := range s.proj.eventLog.entriesSince(params.Since, curSeq) {
			prefix = append(prefix, queueItem{seq: e.seq, raw: e.raw})
		}
		return prefix, false
	}

	snap := s.proj.state.cloneSnapshot()
	snap.Items, snap.OldestCursor = snapshotTailWindow(s.proj.state.Items)
	snap.Epoch = curEpoch
	snap.Seq = cutSeq
	snap.SessionID = curSessionID
	snap.PendingInteractions = nonNilSlice(snap.PendingInteractions)
	env := NewSnapshotEnvelope(curEpoch, cutSeq, snap)
	raw := mustMarshalEnvelopeClock(env, s.clock)
	prefix = append(prefix, queueItem{seq: cutSeq, raw: raw, isSnapshot: true})
	return prefix, true
}
