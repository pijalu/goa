// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pijalu/goa/internal/agentic"
)

// ListSessionIDs returns the ids (file names without the .jsonl suffix) of
// all persisted session files, including abandoned/empty ones, ordered newest
// first by file modification time. Missing sessions dir yields an empty list.
func (s *SessionStore) ListSessionIDs() ([]string, error) {
	sessionDir := filepath.Join(s.dir, "sessions")
	entries, err := os.ReadDir(sessionDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	// Read directory metadata once. Calling Stat from the sort comparator causes
	// O(n log n) filesystem calls and can also observe inconsistent timestamps.
	type sessionEntry struct {
		id   string
		when time.Time
	}
	items := make([]sessionEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		items = append(items, sessionEntry{
			id: strings.TrimSuffix(entry.Name(), ".jsonl"), when: info.ModTime(),
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if !items[i].when.Equal(items[j].when) {
			return items[i].when.After(items[j].when)
		}
		return items[i].id > items[j].id
	})
	ids := make([]string, len(items))
	for i := range items {
		ids[i] = items[i].id
	}
	return ids, nil
}

// SessionModifiedTime returns the modification time of a persisted session
// file. The second result is false when the session does not exist.
func (s *SessionStore) SessionModifiedTime(sessionID string) (time.Time, bool) {
	info, err := os.Stat(s.sessionFilePath(sessionID))
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime(), true
}

// sessionFilePath resolves a session id to its JSONL path, rejecting ids that
// would escape the sessions directory (path traversal).
func (s *SessionStore) sessionFilePath(sessionID string) string {
	// Guard: session ids are opaque tokens; anything with a separator or a
	// parent reference must never become a filesystem path.
	if sessionID == "" || strings.ContainsAny(sessionID, `/\`) || sessionID == ".." {
		return ""
	}
	return filepath.Join(s.dir, "sessions", sessionID+".jsonl")
}

const (
	maxSessionLineBytes        = 64 * 1024 * 1024
	sessionLineReadBufferBytes = 4 * 1024 * 1024
)

// sessionLineReaderPool reuses the 4 MiB line-scan buffers across LoadSession
// and session scans so a 39 MB session restore does not allocate and page in a
// fresh 4 MiB array on every scan. Readers are Reset(nil) before returning so
// neither the underlying file nor unread buffered lines are retained.
var sessionLineReaderPool = sync.Pool{
	New: func() any {
		return bufio.NewReaderSize(nil, sessionLineReadBufferBytes)
	},
}

func getSessionLineReader(r io.Reader) *bufio.Reader {
	br, _ := sessionLineReaderPool.Get().(*bufio.Reader)
	if br == nil {
		return bufio.NewReaderSize(r, sessionLineReadBufferBytes)
	}
	br.Reset(r)
	return br
}

func putSessionLineReader(br *bufio.Reader) {
	if br == nil {
		return
	}
	br.Reset(nil)
	sessionLineReaderPool.Put(br)
}

// sessionLineReader reads JSONL lines in multi-megabyte chunks (bufio.Reader
// ReadSlice) instead of bufio.Scanner's shifting 512KB buffer, eliminating the
// hundreds of small tail-refill read syscalls large session files cause.
type sessionLineReader struct {
	reader *bufio.Reader
}

// scanSessionJSONLLines iterates non-empty JSONL lines from r with 1-based
// sequence numbers and invokes yield. Empty/whitespace-only lines are skipped
// without consuming a sequence number. It stops early when yield returns false
// and enforces the session line size cap (64 MiB). line is only valid for the
// duration of the yield call.
func scanSessionJSONLLines(r io.Reader, yield func(seq int, line []byte) bool) (int, error) {
	br := getSessionLineReader(r)
	defer putSessionLineReader(br)
	lr := &sessionLineReader{reader: br}
	seq := 0
	for {
		line, err := lr.next()
		if len(line) > 0 {
			seq++
			if !yield(seq, line) {
				return seq, nil
			}
		}
		if err != nil {
			if err == io.EOF {
				return seq, nil
			}
			return seq, err
		}
	}
}

// next returns the next non-blank trimmed line. The final unterminated line is
// returned together with io.EOF so the caller yields it exactly once and then
// finishes; subsequent calls return io.EOF with a nil line.
func (lr *sessionLineReader) next() ([]byte, error) {
	for {
		raw, err := lr.readLineChunk()
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 {
			return trimmed, err
		}
		if err != nil {
			return nil, err
		}
	}
}

func (lr *sessionLineReader) readLineChunk() ([]byte, error) {
	frag, err := lr.reader.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		if len(frag) > maxSessionLineBytes {
			return nil, bufio.ErrTooLong
		}
		return frag, err
	}
	return lr.readLongLine(frag)
}

// readLongLine assembles a line exceeding the 4 MiB read buffer without
// retaining a reference to the bufio internal buffer across yields.
func (lr *sessionLineReader) readLongLine(first []byte) ([]byte, error) {
	carry := append([]byte(nil), first...)
	for {
		frag, err := lr.reader.ReadSlice('\n')
		if len(carry)+len(frag) > maxSessionLineBytes {
			return nil, bufio.ErrTooLong
		}
		carry = append(carry, frag...)
		if err != bufio.ErrBufferFull {
			return carry, err
		}
	}
}

// ScanSessionEvents streams the events of a persisted session file in order.
// visit is called with the 1-based event sequence number (line number) and
// the parsed event. The scan stops early when visit returns false. Lines that
// fail to parse are counted in the sequence number but not visited. Returns
// the number of non-empty lines scanned. Returns an error when the session
// does not exist.
func (s *SessionStore) ScanSessionEvents(sessionID string, visit func(seq int, ev agentic.OutputEvent) bool) (int, error) {
	path := s.sessionFilePath(sessionID)
	if path == "" {
		return 0, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()

	var ev agentic.OutputEvent
	return scanSessionJSONLLines(f, func(seq int, line []byte) bool {
		// Reuse one struct across lines (cleared each iteration so maps/slices
		// never alias the previous event); decode from the read buffer without
		// per-line string/byte copies.
		ev = agentic.OutputEvent{}
		if err := json.Unmarshal(line, &ev); err != nil {
			return true
		}
		return visit(seq, ev)
	})
}
