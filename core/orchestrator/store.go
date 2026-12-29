// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// EventType enumerates the state transitions appended to a run's event log.
type EventType string

const (
	EventRunStarted      EventType = "run_started"
	EventAgentStarted    EventType = "agent_started"
	EventAgentMessage    EventType = "agent_message"
	EventAgentThinking   EventType = "agent_thinking"
	EventAgentToolCall   EventType = "agent_tool_call"
	EventAgentToolResult EventType = "agent_tool_result"
	EventAgentSteered    EventType = "agent_steered"
	// EventAgentSteeringDrained is a LIVE-ONLY consumption notification emitted
	// when a role agent weaves mid-turn steering into its history. It is sent
	// only on the live bus/fanout (never persisted to events.jsonl) and ignored
	// by run_snapshot.go replay; consumption removes pending steering chrome.
	EventAgentSteeringDrained EventType = "agent_steering_drained"
	EventAgentStats           EventType = "agent_stats"
	EventAgentFinished        EventType = "agent_finished"
	EventAskUser              EventType = "ask_user"
	EventLoopState            EventType = "loop_state"
	EventRunFinished          EventType = "run_finished"
)

// Event is a single append-only record in a run's event log. The redundant
// Seq field preserves ordering even if a replaying reader sees partial lines.
type Event struct {
	Seq       int64          `json:"seq"`
	Type      EventType      `json:"type"`
	RunID     string         `json:"run_id"`
	Timestamp time.Time      `json:"ts"`
	AgentID   string         `json:"agent_id,omitempty"`
	Role      string         `json:"role,omitempty"`
	Model     string         `json:"model,omitempty"`
	Payload   map[string]any `json:"payload,omitempty"`
}

// EventStore persists and replays orchestrator events. The interface is
// modeled on core/goal/store.go so the same NDJSON-on-disk strategy backs
// both subsystems.
//
// Implementations MAY additionally implement Flush() and Close() (checked via
// type assertion by the runtime's async durable sink) so buffered writes can
// be flushed to disk on a timer and at shutdown without forcing every caller
// to depend on those methods.
type EventStore interface {
	Append(evt Event) error
	Replay() ([]Event, error)
	Path() string
}

const storeBufferSize = 32 * 1024

// sharedStore is the per-log state shared by every FileEventStore handle for the
// same events.jsonl path in this process. Sharing one mutex, seq counter, and
// bufio.Writer prevents two handles from interleaving seq numbers or losing each
// other's unflushed tail bytes.
type sharedStore struct {
	mu     sync.Mutex
	seq    int64
	bw     *bufio.Writer
	closer io.Closer
}

var (
	storeRegistryMu sync.Mutex
	storeRegistry   = make(map[string]*sharedStore)
)

// sharedStoreFor returns the canonical shared state for path, creating it on
// first use. Registry entries are held strongly for the life of the process so
// GC can never reclaim a sharedStore whose bufio.Writer still holds unflushed
// Append bytes (closing the underlying os.File via finalizer would drop those
// buffered lines and reset seq on a fresh sharedStore). Close() flushes and
// closes the file descriptor (niling bw and closer) and read-only handles never
// open a write fd, so closed logs pin neither open fds nor unflushed data.
func sharedStoreFor(path string) *sharedStore {
	key := filepath.Clean(path)
	storeRegistryMu.Lock()
	defer storeRegistryMu.Unlock()
	if st, ok := storeRegistry[key]; ok {
		return st
	}
	st := &sharedStore{}
	storeRegistry[key] = st
	return st
}

// FileEventStore is a file-backed EventStore using newline-delimited JSON
// under .goa/orchestrator/<run-id>/events.jsonl.
//
// The file is opened lazily on the first Append and KEPT OPEN, wrapped in a
// bufio.Writer protected by the shared store mutex. Append assigns Seq and
// writes the JSON line into the buffer in one critical section (so line order
// always matches seq order), while the durable sink's Flush() calls write
// batched bytes to the OS file descriptor in far fewer write syscalls. Close
// flushes then closes; Replay flushes before reading so readers never miss
// buffered tail lines. The JSONL line schema is unchanged.
type FileEventStore struct {
	path string
	dir  string
	st   *sharedStore
	// openSink, when non-nil, overrides file opening for package-internal tests.
	openSink func() (io.Writer, io.Closer, error)
}

// NewFileEventStore constructs a store for the given run id rooted at rootDir
// (typically ".goa/orchestrator"). The directory/file is created lazily so
// simply constructing a store never fails on a read-only filesystem.
func NewFileEventStore(rootDir, runID string) *FileEventStore {
	dir := filepath.Join(rootDir, runID)
	path := filepath.Join(dir, "events.jsonl")
	return &FileEventStore{
		path: path,
		dir:  dir,
		st:   sharedStoreFor(path),
	}
}

// Path returns the absolute event-log path.
func (s *FileEventStore) Path() string { return s.path }

// ensureOpenLocked opens the buffered output for append. It is idempotent;
// caller must hold st.mu.
func (st *sharedStore) ensureOpenLocked(dir, path string, openSink func() (io.Writer, io.Closer, error)) error {
	if st.bw != nil {
		return nil
	}
	w, c, err := openStoreSink(dir, path, openSink)
	if err != nil {
		return err
	}
	st.closer = c
	st.bw = bufio.NewWriterSize(w, storeBufferSize)
	return nil
}

func openStoreSink(dir, path string, openSink func() (io.Writer, io.Closer, error)) (io.Writer, io.Closer, error) {
	if openSink != nil {
		return openSink()
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, nil, fmt.Errorf("orchestrator: create event dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, nil, err
	}
	return f, f, nil
}

// Append writes a single event as a JSON line into the store's buffer. Seq and
// Timestamp are stamped if unset; Seq is always assigned monotonically under
// the store lock alongside the buffered write. Flush (called per sink batch
// and on Stop/Close/Replay) writes buffered lines through to the OS fd.
func (s *FileEventStore) Append(evt Event) error {
	st := s.st
	st.mu.Lock()
	defer st.mu.Unlock()

	if err := st.ensureOpenLocked(s.dir, s.path, s.openSink); err != nil {
		return err
	}
	st.seq++
	evt.Seq = st.seq
	if evt.Timestamp.IsZero() {
		evt.Timestamp = time.Now()
	}

	data, err := json.Marshal(evt)
	if err != nil {
		return err
	}
	if _, err := st.bw.Write(append(data, '\n')); err != nil {
		return err
	}
	return nil
}

// Flush writes all buffered JSON lines to the underlying file descriptor (or
// test sink). It intentionally does not fsync, matching the durability of the
// previous implementation (OS page cache visibility).
func (s *FileEventStore) Flush() {
	if s == nil || s.st == nil {
		return
	}
	st := s.st
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.bw != nil {
		_ = st.bw.Flush()
	}
}

// Close flushes any buffered bytes to the file descriptor and then closes it.
// Safe to call multiple times; a subsequent Append lazily reopens the file and
// continues the monotonic Seq sequence.
func (s *FileEventStore) Close() error {
	if s == nil || s.st == nil {
		return nil
	}
	st := s.st
	st.mu.Lock()
	defer st.mu.Unlock()
	var flushErr, closeErr error
	if st.bw != nil {
		flushErr = st.bw.Flush()
	}
	if st.closer != nil {
		closeErr = st.closer.Close()
	}
	st.bw = nil
	st.closer = nil
	return errors.Join(flushErr, closeErr)
}

// Replay reads all events in seq order. A missing file yields nil (fresh run).
// Corrupt lines are skipped rather than failing the whole replay, mirroring
// core/goal/store.go. Any buffered-but-unflushed events are flushed first so
// the snapshot includes in-flight writes.
func (s *FileEventStore) Replay() ([]Event, error) {
	s.Flush()
	f, err := os.Open(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var events []Event
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var evt Event
		if err := json.Unmarshal(line, &evt); err != nil {
			continue
		}
		events = append(events, evt)
	}
	if err := scanner.Err(); err != nil {
		return events, err
	}

	st := s.st
	st.mu.Lock()
	for _, evt := range events {
		if evt.Seq > st.seq {
			st.seq = evt.Seq
		}
	}
	st.mu.Unlock()
	return events, nil
}
