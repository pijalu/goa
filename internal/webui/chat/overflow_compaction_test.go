package chat

import (
	"fmt"
	"testing"
	"time"
)

func newOverflowTestConn(t *testing.T, s *Server) *chatConn {
	t.Helper()
	c := s.newChatConn("sse")
	c.mode = "driver"
	c.clientID = testClientID(901)
	c.maxQItems = 2
	c.maxQBytes = 1 << 20
	c.tw = newChanRecordingWriter()

	s.proj.mu.Lock()
	s.conns[c] = struct{}{}
	s.tokens[c.token] = c
	s.liveConns.Add(1)
	s.proj.mu.Unlock()
	t.Cleanup(func() { s.detachConn(c, "session ended") })
	return c
}

func TestOverflowCompactionWindowSuppressesReCompactionUntilCooldown(t *testing.T) {
	env := newChatTestEnv(t, func(o *Options) {
		o.MaxQueueItems = 2
		o.MaxQueueBytes = 1 << 20
	})
	s := env.s
	c := newOverflowTestConn(t, s)

	// Fill tiny queue (maxQItems=2) to trigger overflow marker collapse.
	for i := 0; i < 3; i++ {
		env.proj.Emit([]Op{noticeOp(t, fmt.Sprintf("pre-%d", i+1))})
	}
	c.qmu.Lock()
	hasMarkerBefore := c.hasSnapMarker && len(c.q) == 1 && c.q[0].snapMarker
	c.qmu.Unlock()
	if !hasMarkerBefore {
		t.Fatal("expected initial overflow marker before snapshot build")
	}

	s.buildSnapshotForOverflow(c)

	assertOverflowWindowRetainsBurst(t, s, env, c)
	assertOverflowWindowRearmsAfterCooldown(t, s, env, c)
}

func assertOverflowWindowRetainsBurst(t *testing.T, s *Server, env *chatTestEnv, c *chatConn) {
	t.Helper()
	c.qmu.Lock()
	snapSeq := uint64(0)
	okSnap := len(c.q) == 1 && c.q[0].isSnapshot
	if okSnap {
		snapSeq = c.q[0].seq
	}
	firstPop := c.popOneQLocked()
	stillCompactingAfterPop := c.compacting
	c.qmu.Unlock()
	if !okSnap {
		t.Fatalf("expected single overflow snapshot at head of q after replace, firstPop.isSnapshot=%v", firstPop.isSnapshot)
	}
	if !firstPop.isSnapshot || !stillCompactingAfterPop {
		t.Fatalf("popping overflow snapshot must keep compaction window active, got compacting=%v", stillCompactingAfterPop)
	}

	// Burst arrivals exceed maxQItems=2 repeatedly during cooldown window:
	// they must be retained in FIFO order (never dropped, no new marker).
	const burstCount = 12
	for i := 1; i <= burstCount; i++ {
		env.proj.Emit([]Op{noticeOp(t, fmt.Sprintf("burst-%d", i))})
	}
	if !s.isLiveConn(c) {
		t.Fatal("healthy retaining connection was detached during cooldown burst")
	}
	assertRetainedBurstDrainedInWindow(t, c, snapSeq, burstCount)
}

func assertOverflowWindowRearmsAfterCooldown(t *testing.T, s *Server, env *chatTestEnv, c *chatConn) {
	t.Helper()
	// After cooldown expires, normal maxQItems overflow recovery re-arms.
	env.clock.Advance(overflowCompactCooldown + time.Millisecond)
	for i := 0; i < 5; i++ {
		env.proj.Emit([]Op{noticeOp(t, fmt.Sprintf("post-cooldown-%d", i))})
	}
	c.qmu.Lock()
	rearmedMarker := c.hasSnapMarker && len(c.q) > 0 && c.q[0].snapMarker
	c.qmu.Unlock()
	if !rearmedMarker {
		t.Fatal("normal maxQItems overflow did not re-arm after compaction cooldown expired")
	}
}

func assertRetainedBurstDrainedInWindow(t *testing.T, c *chatConn, snapSeq uint64, wantCount int) {
	t.Helper()
	c.qmu.Lock()
	gotLen := len(c.q)
	hasMarkerMid := c.hasSnapMarker
	seqs := make([]uint64, 0, gotLen)
	for _, it := range c.q {
		seqs = append(seqs, it.seq)
	}
	for range c.q {
		_ = c.popOneQLocked()
	}
	afterDrainCompacting := c.compacting
	c.qmu.Unlock()

	if hasMarkerMid {
		t.Fatal("unexpected snapMarker created during compaction cooldown window")
	}
	if gotLen != wantCount {
		t.Fatalf("retained post-snapshot items = %d, want %d (deltas must not be dropped)", gotLen, wantCount)
	}
	for i, sq := range seqs {
		want := snapSeq + uint64(i) + 1
		if sq != want {
			t.Fatalf("retained seq[%d] = %d, want %d (non-contiguous FIFO order)", i, sq, want)
		}
	}
	if !afterDrainCompacting {
		t.Fatal("compacting flag must remain set until cooldown expiry, not momentary q emptiness")
	}
}

func TestOverflowCompactionWindowEnforcesHardRetentionCeiling(t *testing.T) {
	env := newChatTestEnv(t, nil)
	s := env.s
	c := newOverflowTestConn(t, s)

	s.buildSnapshotForOverflow(c)
	c.qmu.Lock()
	_ = c.popOneQLocked() // pop snapshot; stay in cooldown window
	c.qmu.Unlock()

	raw := make([]byte, 1024)
	for i := 0; i < 2*maxClientQueueItems; i++ {
		if ok := c.tryEnqueue(queueItem{seq: uint64(i + 1), raw: raw}); !ok {
			t.Fatalf("tryEnqueue returned false at item %d below hard item ceiling %d", i+1, 2*maxClientQueueItems)
		}
	}
	if ok := c.tryEnqueue(queueItem{seq: 2*maxClientQueueItems + 1, raw: raw}); ok {
		t.Fatalf("tryEnqueue must return false above hard item ceiling %d", 2*maxClientQueueItems)
	}

	c.qmu.Lock()
	defer c.qmu.Unlock()
	if c.hasSnapMarker {
		t.Fatal("snapMarker must not be set during compaction-window bounded retention")
	}
	if c.queuedItems != 2*maxClientQueueItems+1 || len(c.q) != 2*maxClientQueueItems+1 {
		t.Fatalf("queued items = %d (len %d), want %d retained items plus rejected trigger item", c.queuedItems, len(c.q), 2*maxClientQueueItems+1)
	}
}
