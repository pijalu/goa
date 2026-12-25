// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "sync"

const (
	// blocksLogMaxFrames bounds how many recently shipped PlaneBlocks frames
	// are remembered for catch-up.
	blocksLogMaxFrames = 128
	// blocksLogMaxOps bounds the total number of block ops retained across
	// the remembered frames, so large frames cannot pile up an unbounded
	// backlog of text in memory.
	blocksLogMaxOps = 8192
	// blocksLogMaxEntryOps skips recording a single full-rebuild frame
	// (reset + every block set) in the delta log: a frame that large is a
	// full snapshot in all but name and is not worth replaying piecemeal.
	blocksLogMaxEntryOps = 1024
)

type blocksOpEntry struct {
	seq uint64
	ops []BlockOp
}

// blocksOpLog remembers the ops of recently shipped PlaneBlocks frames keyed
// by their contiguous blocks sequence numbers.
//
// A client that missed a handful of frames only needs the ops of those frames,
// not the whole conversation journal: replaying a few deltas is kilobytes and
// touches a handful of DOM nodes, whereas re-shipping a long session's entire
// journal costs megabytes of JSON and rebuilds every block in the browser (the
// main-thread stall that drops the next deltas and starts another resync).
type blocksOpLog struct {
	mu       sync.Mutex
	ring     [blocksLogMaxFrames]blocksOpEntry
	start    int
	count    int
	totalOps int
}

// add records one shipped frame's ops at seq. The log only ever holds one
// contiguous run of sequence numbers: a gap resets the run, and an oversized
// entry clears it so catch-up never silently omits a frame's ops.
func (l *blocksOpLog) add(seq uint64, ops []BlockOp) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(ops) > blocksLogMaxEntryOps {
		l.clearLocked()
		return
	}
	if l.count > 0 && seq != l.newestSeqLocked()+1 {
		l.clearLocked()
	}
	if l.count == blocksLogMaxFrames {
		l.evictOldestLocked()
	}
	idx := (l.start + l.count) % blocksLogMaxFrames
	l.ring[idx] = blocksOpEntry{seq: seq, ops: ops}
	l.totalOps += len(ops)
	l.count++
	for l.count > 1 && l.totalOps > blocksLogMaxOps {
		l.evictOldestLocked()
	}
}

// opsSince returns the concatenated ops of every recorded frame in (since, cur],
// reporting false when the log does not hold that exact contiguous range (the
// caller then falls back to a full journal).
func (l *blocksOpLog) opsSince(since, cur uint64) ([]BlockOp, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.count == 0 || since == 0 || since >= cur {
		return nil, false
	}
	if l.newestSeqLocked() != cur {
		return nil, false
	}
	oldest := l.ring[l.start].seq
	wantFirst := since + 1
	if wantFirst < oldest {
		return nil, false
	}
	skip := int(wantFirst - oldest)
	if skip >= l.count {
		return nil, false
	}
	total := 0
	for i := skip; i < l.count; i++ {
		total += len(l.entryAtLocked(i).ops)
	}
	out := make([]BlockOp, 0, total)
	for i := skip; i < l.count; i++ {
		out = append(out, l.entryAtLocked(i).ops...)
	}
	return out, true
}

func (l *blocksOpLog) entryAtLocked(i int) blocksOpEntry {
	return l.ring[(l.start+i)%blocksLogMaxFrames]
}

func (l *blocksOpLog) newestSeqLocked() uint64 {
	return l.entryAtLocked(l.count - 1).seq
}

func (l *blocksOpLog) evictOldestLocked() {
	l.totalOps -= len(l.ring[l.start].ops)
	l.ring[l.start] = blocksOpEntry{}
	l.start = (l.start + 1) % blocksLogMaxFrames
	l.count--
	if l.count == 0 {
		l.start = 0
		l.totalOps = 0
	}
}

func (l *blocksOpLog) clearLocked() {
	for i := 0; i < l.count; i++ {
		idx := (l.start + i) % blocksLogMaxFrames
		l.ring[idx] = blocksOpEntry{}
	}
	l.start = 0
	l.count = 0
	l.totalOps = 0
}
