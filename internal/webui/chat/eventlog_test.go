package chat

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestEventLogCanServeSince(t *testing.T) {
	t.Run("empty-and-ordering", checkEventLogEmptyRules)
	t.Run("full-ring", checkEventLogFullRingRules)
	t.Run("contiguity-and-tail", checkEventLogContiguityRules)
	t.Run("eviction-boundaries", checkEventLogEvictionBoundaries)
}

func checkEventLogEmptyRules(t *testing.T) {
	l := newEventLog(4, 1<<20)
	if l.len() != 0 || !l.canServeSince(0, 0) {
		t.Fatal("empty log can serve empty delta (0,0]")
	}
	for _, pair := range [][2]uint64{{1, 0}, {2, 1}, {5, 4}} {
		if l.canServeSince(pair[0], pair[1]) {
			t.Fatalf("since=%d > curSeq=%d must be false", pair[0], pair[1])
		}
	}
	l.append(0, []byte("ignored-zero-seq"))
	if l.len() != 0 {
		t.Fatal("append seq 0 must be ignored")
	}
}

func checkEventLogFullRingRules(t *testing.T) {
	l := newEventLog(4, 1<<20)
	for seq := uint64(1); seq <= 4; seq++ {
		l.append(seq, []byte(fmt.Sprintf(`{"seq":%d}`, seq)))
	}
	if l.len() != 4 || l.totalBytes == 0 {
		t.Fatalf("expected 4 entries, got %d bytes=%d", l.len(), l.totalBytes)
	}
	for _, since := range []uint64{0, 1, 2, 3, 4} {
		if !l.canServeSince(since, 4) {
			t.Errorf("expected canServeSince(%d, 4) true on full ring", since)
		}
	}
	if l.canServeSince(1, 5) || l.canServeSince(4, 3) {
		t.Fatal("curSeq beyond ring tail or inverted range must be false")
	}
	got := l.entriesSince(1, 3)
	if len(got) != 2 || got[0].seq != 2 || got[1].seq != 3 {
		t.Fatalf("entriesSince(1,3) = %+v", got)
	}
	if len(l.entriesSince(4, 3)) != 0 {
		t.Fatal("inverted entriesSince range must be empty")
	}
}

func checkEventLogContiguityRules(t *testing.T) {
	l := newEventLog(10, 1<<20)
	for seq := uint64(1); seq <= 3; seq++ {
		l.append(seq, []byte("x"))
	}
	l.entries[0].seq = 5
	if l.canServeSince(0, 3) {
		t.Fatal("broken first-entry contiguity must fail canServeSince")
	}
	l.entries[0].seq = 1
	l.entries[2].seq = 2 // tail behind curSeq=3? entries[2] is last entry (seq=2 < 3)
	if l.canServeSince(0, 3) {
		t.Fatal("tail before curSeq must fail canServeSince")
	}
}

func checkEventLogEvictionBoundaries(t *testing.T) {
	l := newEventLog(4, 1<<20)
	for seq := uint64(1); seq <= 5; seq++ {
		l.append(seq, []byte(`{"seq":1}`))
	}
	if l.len() != 4 || l.evictedThrough != 1 {
		t.Fatalf("after 5th append: len=%d evictedThrough=%d", l.len(), l.evictedThrough)
	}
	if l.canServeSince(0, 5) {
		t.Fatal("since=0 < evictedThrough=1 must fail")
	}
	if !l.canServeSince(1, 5) || !l.canServeSince(2, 5) || !l.canServeSince(5, 5) {
		t.Fatal("since >= evictedThrough and since == curSeq must be servable")
	}
}

func TestEventLogByteBudgetAndLimits(t *testing.T) {
	t.Run("byte-budget", checkByteBudgetEviction)
	t.Run("set-limits-and-reset", checkSetLimitsAndReset)
}

func checkByteBudgetEviction(t *testing.T) {
	lb := newEventLog(100, 50)
	lb.append(1, make([]byte, 30))
	lb.append(2, make([]byte, 30))
	if lb.len() != 1 || lb.evictedThrough != 1 || lb.totalBytes != 30 {
		t.Fatalf("byte eviction failed: len=%d evictedThrough=%d bytes=%d", lb.len(), lb.evictedThrough, lb.totalBytes)
	}
	lb.append(3, make([]byte, 100))
	if lb.len() != 0 || lb.evictedThrough != 3 || lb.totalBytes != 0 {
		t.Fatalf("oversized entry must be evicted: len=%d evictedThrough=%d", lb.len(), lb.evictedThrough)
	}
	if lb.canServeSince(2, 3) || !lb.canServeSince(3, 3) {
		t.Fatal("empty ring canServeSince rules wrong after full eviction")
	}
}

func checkSetLimitsAndReset(t *testing.T) {
	lb2 := newEventLog()
	lb2.append(1, []byte("1234567890"))
	lb2.append(2, []byte("1234567890"))
	lb2.setLimits(1, 15)
	lb2.setLimits(0, -1)
	if lb2.len() != 1 || lb2.evictedThrough != 1 || lb2.maxEntries != 1 || lb2.maxBytes != 15 {
		t.Fatalf("setLimits failed: %+v", lb2)
	}
	lDef := newEventLog()
	lDef.setLimits(5, 100)
	lDef.reset()
	if lDef.len() != 0 || lDef.evictedThrough != 0 || lDef.totalBytes != 0 || lDef.entries != nil || lDef.maxEntries != 5 || lDef.maxBytes != 100 {
		t.Fatal("reset must clear ring state and preserve limits")
	}
}

func TestEventLogDefaultsAndProjectorLimits(t *testing.T) {
	lDef := newEventLog()
	if lDef.maxEntries != 2048 || lDef.maxBytes != 32<<20 {
		t.Fatalf("default event log limits wrong: %d %d", lDef.maxEntries, lDef.maxBytes)
	}
	p := NewProjector(newFakeClock())
	p.Emit([]Op{noticeOp(t, "a")})
	p.Emit([]Op{noticeOp(t, "b")})
	p.Emit([]Op{noticeOp(t, "c")})
	p.setEventLogLimits(2, 1<<20)
	p.mu.Lock()
	gotLen := p.eventLog.len()
	p.mu.Unlock()
	if gotLen != 2 {
		t.Fatalf("projector setEventLogLimits did not evict: len=%d", gotLen)
	}
}

func TestIDGeneratorsAndRegexes(t *testing.T) {
	t.Run("unique-valid-ids", checkGeneratedIDsValid)
	t.Run("regexes", checkIDRegexes)
}

func checkGeneratedIDsValid(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		ep := newEpoch()
		if len(ep) != 32 || seen[ep] {
			t.Fatalf("bad/duplicate epoch %q", ep)
		}
		seen[ep] = true
		cid := newClientID()
		if !validClientID(cid) || !ValidClientID(cid) || len(cid) != 35 {
			t.Fatalf("bad client ID %q", cid)
		}
		rid := newRequestID()
		if !strings.HasPrefix(rid, "ir_") || len(rid) != 35 {
			t.Fatalf("bad request ID %q", rid)
		}
	}
	for _, bad := range []string{"", "ci_", "ci_" + strings.Repeat("A", 32), "ci_" + strings.Repeat("g", 32), "x" + strings.Repeat("a", 32)} {
		if validClientID(bad) {
			t.Errorf("validClientID(%q) must be false", bad)
		}
	}
}

func checkIDRegexes(t *testing.T) {
	cases := []struct{ ok, got bool }{
		{true, actionIDRe.MatchString("act_1-ABC")},
		{false, actionIDRe.MatchString("")},
		{false, actionIDRe.MatchString(strings.Repeat("a", 129))},
		{true, clientReqIDRe.MatchString(testCRID(1))},
		{false, clientReqIDRe.MatchString("crq_123")},
		{true, attachmentIDRe.MatchString(strings.Repeat("a", 32))},
		{false, attachmentIDRe.MatchString(strings.Repeat("A", 32))},
	}
	for i, rc := range cases {
		if rc.got != rc.ok {
			t.Errorf("regex case %d got %v, want %v", i, rc.got, rc.ok)
		}
	}
}

func TestClockPortBehavior(t *testing.T) {
	fc := newFakeClock()
	if _, ok := clockOrReal(nil).(realClock); !ok {
		t.Fatal("clockOrReal(nil) must return realClock")
	}
	if clockOrReal(fc) != fc {
		t.Fatal("clockOrReal(fc) must return fc")
	}
	rc := realClock{}
	tNow := time.Now()
	if rc.Now().Before(tNow.Add(-time.Second)) || rc.Now().After(tNow.Add(time.Second)) {
		t.Fatal("realClock.Now far from time.Now")
	}
	select {
	case <-rc.After(time.Millisecond):
	case <-time.After(2 * time.Second):
		t.Fatal("realClock.After(1ms) did not fire")
	}
}

func TestFakeClockTimers(t *testing.T) {
	fc := newFakeClock()
	if !channelFired(fc.After(0)) {
		t.Fatal("After(<=0) must fire immediately")
	}
	ch1 := fc.After(10 * time.Second)
	ch2 := fc.After(20 * time.Second)
	if fc.pendingTimers() != 2 {
		t.Fatal("expected 2 pending fake timers")
	}
	fc.Advance(5 * time.Second)
	if channelFired(ch1) {
		t.Fatal("ch1 must not fire after 5s")
	}
	fc.Advance(5 * time.Second)
	if !channelFired(ch1) {
		t.Fatal("ch1 must fire after total 10s")
	}
	if channelFired(ch2) {
		t.Fatal("ch2 must not fire before 20s")
	}
	fc.Advance(10 * time.Second)
	if !channelFired(ch2) || fc.pendingTimers() != 0 {
		t.Fatal("ch2 must have fired and pendingTimers be 0")
	}
}

func channelFired(ch <-chan time.Time) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
