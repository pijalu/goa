package chat

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sync/atomic"
	"time"
)

const (
	eventLogMaxEntries = 2048
	eventLogMaxBytes   = 32 << 20 // 32 MiB
)

var (
	clientIDRe     = regexp.MustCompile(`^ci_[0-9a-f]{32}$`)
	actionIDRe     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	clientReqIDRe  = regexp.MustCompile(`^crq_[0-9a-f]{32}$`)
	attachmentIDRe = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

type logEntry struct {
	seq uint64
	raw []byte
}

// EventLog is a contiguous suffix ring of sequenced chat.events envelopes within
// one epoch. Owned by Projector under projector.mu (no internal mutex).
type EventLog struct {
	entries        []logEntry
	totalBytes     int
	maxEntries     int
	maxBytes       int
	evictedThrough uint64 // highest seq evicted from ring in this epoch (0 initially)
}

func newEventLog(limits ...int) *EventLog {
	maxE, maxB := eventLogMaxEntries, eventLogMaxBytes
	if len(limits) >= 1 && limits[0] > 0 {
		maxE = limits[0]
	}
	if len(limits) >= 2 && limits[1] > 0 {
		maxB = limits[1]
	}
	return &EventLog{maxEntries: maxE, maxBytes: maxB}
}

func (l *EventLog) setLimits(maxEntries, maxBytes int) {
	if maxEntries > 0 {
		l.maxEntries = maxEntries
	}
	if maxBytes > 0 {
		l.maxBytes = maxBytes
	}
	l.evict()
}

// append records one sequenced envelope and evicts oldest entries over budget.
// Must only be called with non-empty raw for seq >= 1.
func (l *EventLog) append(seq uint64, raw []byte) {
	if seq == 0 {
		return
	}
	l.entries = append(l.entries, logEntry{seq: seq, raw: raw})
	l.totalBytes += len(raw)
	l.evict()
}

func (l *EventLog) evict() {
	for len(l.entries) > 0 {
		overCount := l.maxEntries > 0 && len(l.entries) > l.maxEntries
		overBytes := l.maxBytes > 0 && l.totalBytes > l.maxBytes
		if !overCount && !overBytes {
			break
		}
		popped := l.entries[0]
		l.entries[0] = logEntry{}
		l.entries = l.entries[1:]
		if l.entries != nil && len(l.entries) == 0 {
			l.entries = nil
		}
		l.totalBytes -= len(popped.raw)
		if l.totalBytes < 0 {
			l.totalBytes = 0
		}
		l.evictedThrough = popped.seq
	}
}

// canServeSince reports whether (since, curSeq] is fully retained in the ring.
// Exact rule (§9.2): since <= curSeq && since >= evictedThrough, guarded by the
// ring's contiguous suffix invariant (first entry seq == evictedThrough+1).
func (l *EventLog) canServeSince(since, curSeq uint64) bool {
	if since > curSeq || since < l.evictedThrough {
		return false
	}
	if since == curSeq {
		return true
	}
	if len(l.entries) == 0 || l.entries[0].seq != l.evictedThrough+1 || l.entries[0].seq > since+1 {
		return false
	}
	return l.entries[len(l.entries)-1].seq >= curSeq
}

// entriesSince returns log entries with since < seq <= curSeq in ascending order.
func (l *EventLog) entriesSince(since, curSeq uint64) []logEntry {
	out := make([]logEntry, 0)
	for _, e := range l.entries {
		if e.seq > since && e.seq <= curSeq {
			out = append(out, e)
		}
	}
	return out
}

// reset clears retained entries for an epoch rotation (preserving limits).
func (l *EventLog) reset() {
	l.entries = nil
	l.totalBytes = 0
	l.evictedThrough = 0
}

func (l *EventLog) len() int { return len(l.entries) }

var fallbackRandCounter atomic.Uint64

// newEpoch returns 32 lowercase hex characters from 16 crypto/rand bytes.
func newEpoch() string { return newHexRandom(16) }

func newHexRandom(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err == nil {
		return hex.EncodeToString(buf)
	}
	sum := sha256.Sum256([]byte(string(rune(time.Now().UnixNano())) + string(rune(fallbackRandCounter.Add(1)))))
	return hex.EncodeToString(sum[:])[:nBytes*2]
}

func newClientID() string { return "ci_" + newHexRandom(16) }

func newRequestID() string { return "ir_" + newHexRandom(16) }

func validClientID(s string) bool { return clientIDRe.MatchString(s) }

// ValidClientID reports whether s matches ^ci_[0-9a-f]{32}$.
func ValidClientID(s string) bool { return validClientID(s) }
