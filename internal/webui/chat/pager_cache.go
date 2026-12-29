package chat

import (
	"strings"
	"time"
)

const (
	pagerSnapshotTTL      = 10 * time.Minute
	maxPagerCacheEntries  = 32
	maxPagerSnapshotBytes = 2 << 20 // 2 MiB
	pagerJanitorInterval  = 60 * time.Second
	pagerTruncationMarker = "… [snapshot truncated at 2 MiB]"
)

type pagerSnapEntry struct {
	lines     []string
	createdAt time.Time
	expiresAt time.Time
	seq       uint64
}

// PutPagerSnapshot stores a plain-text pager snapshot (requestID -> lines) with
// 10 minute TTL and FIFO cap of 32 entries. Never touches on-disk files.
func (s *Server) PutPagerSnapshot(requestID, plainText string) (int64, error) {
	if requestID == "" {
		return 0, NewActionError("validation_error", "request_id is required")
	}
	lines, _ := splitPagerLines(plainText)
	now := s.clock.Now()

	s.pagerMu.Lock()
	defer s.pagerMu.Unlock()
	s.pagerSeq++
	e := pagerSnapEntry{
		lines:     lines,
		createdAt: now,
		expiresAt: now.Add(pagerSnapshotTTL),
		seq:       s.pagerSeq,
	}
	s.pagerSnaps[requestID] = e
	s.evictExpiredAndOverflowPagerLocked(now)
	return e.expiresAt.UnixMilli(), nil
}

func splitPagerLines(plainText string) ([]string, bool) {
	parts := strings.Split(plainText, "\n")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	out := make([]string, 0, len(parts))
	total := 0
	truncated := false
	for _, line := range parts {
		add := len(line) + 1
		if total+add > maxPagerSnapshotBytes {
			truncated = true
			break
		}
		out = append(out, line)
		total += add
	}
	if truncated {
		out = append(out, pagerTruncationMarker)
	}
	return nonNilSlice(out), truncated
}

// DeletePagerSnapshot drops one cached snapshot immediately (idempotent).
func (s *Server) DeletePagerSnapshot(requestID string) {
	s.pagerMu.Lock()
	delete(s.pagerSnaps, requestID)
	s.pagerMu.Unlock()
}

func (s *Server) evictExpiredAndOverflowPagerLocked(now time.Time) {
	for id, e := range s.pagerSnaps {
		if !now.Before(e.expiresAt) {
			delete(s.pagerSnaps, id)
		}
	}
	for len(s.pagerSnaps) > maxPagerCacheEntries {
		oldestID := ""
		var oldest pagerSnapEntry
		first := true
		for id, e := range s.pagerSnaps {
			if first || e.createdAt.Before(oldest.createdAt) ||
				(e.createdAt.Equal(oldest.createdAt) && e.seq < oldest.seq) {
				oldestID = id
				oldest = e
				first = false
			}
		}
		if oldestID == "" {
			break
		}
		delete(s.pagerSnaps, oldestID)
	}
}

func (s *Server) getPagerSnapshot(id string) (pagerSnapEntry, bool) {
	now := s.clock.Now()
	s.pagerMu.Lock()
	defer s.pagerMu.Unlock()
	e, ok := s.pagerSnaps[id]
	if !ok {
		return pagerSnapEntry{}, false
	}
	if !now.Before(e.expiresAt) {
		delete(s.pagerSnaps, id)
		return pagerSnapEntry{}, false
	}
	return e, true
}

func (s *Server) pagerJanitorTick() {
	s.pagerMu.Lock()
	s.evictExpiredAndOverflowPagerLocked(s.clock.Now())
	s.pagerMu.Unlock()
}

func (s *Server) pagerJanitorLoop() {
	t := time.NewTicker(pagerJanitorInterval)
	defer t.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-t.C:
			s.pagerJanitorTick()
		}
	}
}
