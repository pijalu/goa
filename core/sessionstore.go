// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
)

// SessionInfo holds metadata about a saved session.
type SessionInfo struct {
	Name         string    `json:"name"`
	Date         time.Time `json:"date"`
	EventCount   int       `json:"event_count"`
	TokenTotal   int       `json:"token_total"`
	FirstMessage string    `json:"first_message,omitempty"`
	// HasModelTurn reports whether the session holds at least one assistant
	// text reply. The /session picker hides sessions without a model turn;
	// export/dream flows still see them via ListSessions.
	HasModelTurn bool `json:"has_model_turn"`
	// Models lists the model IDs the session ran on, in first-use order
	// (deduplicated), taken from the stream's model_selected markers. Empty
	// for legacy sessions that carry no marker.
	Models []string `json:"models,omitempty"`
}

// ErrEmptySession is returned by SaveCurrent when there is no conversation to
// persist. Callers can surface a friendly message instead of creating a file.
var ErrEmptySession = errors.New("session is empty")

// SessionStore manages session persistence using JSONL format.
// Sessions are stored in .goa/sessions/<timestamp>_<name>.jsonl.
// Writes are asynchronous: events are queued to a dedicated goroutine that
// batches them to disk so the streaming hot path never blocks on I/O.
type SessionStore struct {
	mu           sync.Mutex
	dir          string
	sessionID    string
	writer       *sessionWriter
	eventCount   int
	tokenTotal   int
	writerBroken bool
	logger       *agentic.Logger
	beforeClose  func()
}

// sessionWriter owns a single session file and flushes events asynchronously.
type sessionWriter struct {
	file    *os.File
	ch      chan agentic.OutputEvent
	done    chan struct{}
	wg      sync.WaitGroup
	onError func(error)
}

// newSessionWriter opens path for append and starts the background writer.
func newSessionWriter(path string, onError func(error)) (*sessionWriter, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return nil, err
	}
	sw := &sessionWriter{
		file:    f,
		ch:      make(chan agentic.OutputEvent, 256),
		done:    make(chan struct{}),
		onError: onError,
	}
	sw.wg.Add(1)
	go sw.run()
	return sw, nil
}

// run reads events from the channel and writes them to the session file.
// It flushes on every event so crashes lose at most the in-flight event.
func (sw *sessionWriter) run() {
	defer sw.wg.Done()
	bw := bufio.NewWriter(sw.file)

	for {
		select {
		case ev := <-sw.ch:
			if !sw.writeAndFlush(bw, ev) {
				return
			}
		case <-sw.done:
			sw.drainAndClose(bw)
			return
		}
	}
}

// writeAndFlush serializes one event and flushes it to disk.
// Returns false if an error occurred and the writer should stop.
func (sw *sessionWriter) writeAndFlush(bw *bufio.Writer, ev agentic.OutputEvent) bool {
	data, err := json.Marshal(ev)
	if err != nil {
		sw.onError(fmt.Errorf("marshal session event: %w", err))
		return false
	}
	if _, err := bw.Write(append(data, '\n')); err != nil {
		sw.onError(fmt.Errorf("write session event: %w", err))
		return false
	}
	if err := bw.Flush(); err != nil {
		sw.onError(fmt.Errorf("flush session file: %w", err))
		return false
	}
	return true
}

// drainAndClose flushes any remaining buffered events before shutdown.
func (sw *sessionWriter) drainAndClose(bw *bufio.Writer) {
	for {
		select {
		case ev := <-sw.ch:
			if !sw.writeAndFlush(bw, ev) {
				return
			}
		default:
			_ = bw.Flush()
			return
		}
	}
}

// Write enqueues an event. It blocks only while the buffer is full.
func (sw *sessionWriter) Write(ev agentic.OutputEvent) {
	sw.ch <- ev
}

// Close stops the writer, flushes buffered events, and closes the file.
func (sw *sessionWriter) Close() error {
	close(sw.done)
	sw.wg.Wait()
	return sw.file.Close()
}

// NewSessionStore creates a session store rooted at the given directory.
func NewSessionStore(dir string) *SessionStore {
	return &SessionStore{dir: dir}
}

// SetLogger configures a logger for reporting async write errors.
func (s *SessionStore) SetLogger(logger *agentic.Logger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logger = logger
}

// SessionID returns the active session ID, or an empty string if no session is
// currently running.
func (s *SessionStore) SessionID() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionID
}

// CurrentSessionPath returns the filesystem path to the active session file,
// or an empty string if no session is active.
func (s *SessionStore) CurrentSessionPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessionID == "" {
		return ""
	}
	return filepath.Join(s.dir, "sessions", s.sessionID+".jsonl")
}

// SetBeforeCloseHook registers an optional callback run immediately before
// StartSession, StartSessionWithID, SaveCurrent or Close closes/replaces the
// active session writer. The hook runs OUTSIDE s.mu so it may call WriteEvent to
// flush queued async producer events into sessionWriter's channel; sessionWriter
// is still running at that point and drains them before closing. Passing nil
// clears the hook. sessionWriter's contract itself is unchanged.
func (s *SessionStore) SetBeforeCloseHook(fn func()) {
	s.mu.Lock()
	s.beforeClose = fn
	s.mu.Unlock()
}

// runBeforeCloseHook reads beforeClose under s.mu and invokes it outside s.mu.
func (s *SessionStore) runBeforeCloseHook() {
	s.mu.Lock()
	fn := s.beforeClose
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// StartSession creates a new session file and returns the session ID.
func (s *SessionStore) StartSession() string {
	s.runBeforeCloseHook()
	s.mu.Lock()
	defer s.mu.Unlock()

	// Close existing writer before creating new one.
	if s.writer != nil {
		if err := s.writer.Close(); err != nil {
			s.logError("close previous session writer", err)
		}
	}
	s.sessionID = fmt.Sprintf("%d_%s", time.Now().Unix(), randomID(8))
	return s.openSessionWriterLocked()
}

// StartSessionWithID starts a session with the given ID, re-opening the
// existing session file for append. The ID must be a valid session name
// (filename without .jsonl). Used by session restore so the restored
// conversation keeps its original identity.
func (s *SessionStore) StartSessionWithID(id string) string {
	s.runBeforeCloseHook()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.writer != nil {
		if err := s.writer.Close(); err != nil {
			s.logError("close previous session writer", err)
		}
	}
	s.sessionID = id
	return s.openSessionWriterLocked()
}

// openSessionWriterLocked creates the session writer for the current sessionID.
// Caller must hold s.mu.
func (s *SessionStore) openSessionWriterLocked() string {
	sessionDir := filepath.Join(s.dir, "sessions")
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		s.logError("create sessions dir", err)
	}

	path := filepath.Join(sessionDir, s.sessionID+".jsonl")
	w, err := newSessionWriter(path, s.onWriteError)
	if err != nil {
		// Fall back to in-memory only; the next write will report the error.
		s.writer = nil
		s.writerBroken = true
		s.logError("create session file", err)
	} else {
		s.writer = w
		s.writerBroken = false
	}
	s.eventCount = 0
	s.tokenTotal = 0
	return s.sessionID
}

func (s *SessionStore) onWriteError(err error) {
	s.mu.Lock()
	s.writerBroken = true
	logger := s.logger
	s.mu.Unlock()

	if logger != nil {
		logger.Log(agentic.Error, "session write failed: %v", err)
	}
}

func (s *SessionStore) logError(action string, err error) {
	if s.logger != nil {
		s.logger.Log(agentic.Error, "%s: %v", action, err)
	}
}

// WriteEvent enqueues an event for asynchronous persistence.
func (s *SessionStore) WriteEvent(event agentic.OutputEvent) {
	// Streaming tool-call deltas carry the accumulated arguments so far.
	// For a single streamed call (e.g. write of a large file) the provider
	// emits one delta per chunk, each containing the full content written so
	// far. Persisting those deltas in the session file produces quadratic
	// growth (observed: a 6.4GB session file from ~9k events). The final
	// completed (non-delta) tool-call event is sufficient for replay/export.
	if event.Type == agentic.EventToolCall && event.IsDelta {
		return
	}
	// Live summarize progress carries the full accumulated summary snapshot
	// every throttle tick (same quadratic shape as tool-call deltas) and is
	// pure transient UI telemetry — replay ignores it and the durable summary
	// already lands on EventCompactionSummary. Never persist it.
	if event.Type == agentic.EventCompactionProgress {
		return
	}

	s.mu.Lock()
	writer := s.writer
	broken := s.writerBroken
	s.eventCount++
	s.updateTokenTotalsLocked(event)
	s.mu.Unlock()

	if writer == nil || broken {
		return
	}
	writer.Write(event)
}

func (s *SessionStore) updateTokenTotalsLocked(event agentic.OutputEvent) {
	if event.Type == agentic.EventTokenStats && event.Timings != nil {
		s.tokenTotal += event.Timings.PromptN + event.Timings.PredictedN
	}
	if event.Type == agentic.EventContextStats && event.ContextStats != nil {
		s.tokenTotal = event.ContextStats.EstimatedTokens
	}
}

// Close flushes and closes the current session writer.
func (s *SessionStore) Close() error {
	s.runBeforeCloseHook()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writer == nil {
		return nil
	}
	err := s.writer.Close()
	s.writer = nil
	return err
}

// SaveCurrent creates a named save point for the current session.
func (s *SessionStore) SaveCurrent(name string) error {
	s.runBeforeCloseHook()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.writer == nil {
		return fmt.Errorf("no active session")
	}

	if s.eventCount == 0 && s.tokenTotal == 0 {
		// Empty session — close and discard the file without creating a save.
		filePath := s.writer.file.Name()
		if err := s.writer.Close(); err != nil {
			s.logError("close empty session writer", err)
		}
		os.Remove(filePath)
		s.writer = nil
		s.sessionID = ""
		return ErrEmptySession
	}

	if err := s.writer.Close(); err != nil {
		return err
	}
	s.writer = nil
	s.sessionID = ""
	return nil
}

// ListSessions returns metadata about all saved sessions.
func (s *SessionStore) ListSessions() ([]SessionInfo, error) {
	sessionDir := filepath.Join(s.dir, "sessions")
	entries, err := os.ReadDir(sessionDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var sessions []SessionInfo
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			continue
		}

		name := strings.TrimSuffix(entry.Name(), ".jsonl")

		// Count events by reading the file
		sc := s.scanSessionFile(filepath.Join(sessionDir, entry.Name()))
		if !sc.hasConversation {
			// Empty session: no user/assistant conversation content (e.g.
			// only system or stats events, or a session abandoned before the
			// first reply). Restoring it would show a blank transcript, so it
			// is hidden from pickers and listings. The file is kept on disk.
			continue
		}

		sessions = append(sessions, sessionInfoFromScan(name, info.ModTime(), sc))
	}

	// Sort newest first; break ModTime ties by name (session names embed a
	// timestamp, so the tiebreak stays chronological) for a stable order
	// when several sessions share a timestamp.
	sort.Slice(sessions, func(i, j int) bool {
		if sessions[i].Date.Equal(sessions[j].Date) {
			return sessions[i].Name > sessions[j].Name
		}
		return sessions[i].Date.After(sessions[j].Date)
	})

	return sessions, nil
}

// SessionMeta returns the SessionInfo for a single persisted session by its
// stem name (without .jsonl), matching ListSessions semantics: only regular
// files whose scan contains conversation content (hasConversation) are
// returned. Invalid, dot, traversal, slash-containing, or control-character
// names are rejected with (SessionInfo{}, false).
func (s *SessionStore) SessionMeta(name string) (SessionInfo, bool) {
	if s == nil || !validSessionMetaName(name) {
		return SessionInfo{}, false
	}
	path := s.sessionFilePath(name)
	if path == "" {
		return SessionInfo{}, false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return SessionInfo{}, false
	}
	sc := s.scanSessionFile(path)
	if !sc.hasConversation {
		return SessionInfo{}, false
	}
	return sessionInfoFromScan(name, info.ModTime(), sc), true
}

// sessionInfoFromScan builds the listing record for one session file from its
// scan result and modification time.
func sessionInfoFromScan(name string, date time.Time, sc sessionScan) SessionInfo {
	return SessionInfo{
		Name:         name,
		Date:         date,
		EventCount:   sc.count,
		TokenTotal:   sc.tokens,
		FirstMessage: sc.firstMsg,
		HasModelTurn: sc.hasModelTurn,
		Models:       sc.models,
	}
}

func validSessionMetaName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// PruneSessions deletes session logs whose last write is older than maxAge and
// returns how many were removed. maxAge <= 0 keeps every file.
//
// The session currently open by this store is never removed, whatever its age:
// the writer holds the file open for the life of the run, so its mtime stands
// still while a long model turn or tool call is in flight — age alone would
// eventually look like an abandoned session. Deletion is best-effort: a file
// that disappears under us, or cannot be removed, never fails the caller (the
// store is a record of history, not a source of truth).
func (s *SessionStore) PruneSessions(maxAge time.Duration) int {
	if maxAge <= 0 {
		return 0
	}
	s.mu.Lock()
	active := s.sessionID
	s.mu.Unlock()

	sessionDir := filepath.Join(s.dir, "sessions")
	entries, err := os.ReadDir(sessionDir)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		if active != "" && e.Name() == active+".jsonl" {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().Before(cutoff) {
			continue
		}
		if os.Remove(filepath.Join(sessionDir, e.Name())) == nil {
			removed++
		}
	}
	return removed
}

// LoadSession reads all events from a session file and returns them.
// DeleteSession removes a saved session file.
func (s *SessionStore) DeleteSession(name string) error {
	sessionDir := filepath.Join(s.dir, "sessions")
	path := filepath.Join(sessionDir, name+".jsonl")
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("delete session %q: %w", name, err)
	}
	return nil
}

// sessionEventCapacityHint estimates event count from file size (~600 B or
// smaller typical JSONL event line) so LoadSession avoids O(n) backing-array
// growths and the dead pointer-rich arrays those growths leave for the GC to
// scan. Bounded so sessions with huge tool-result lines never cause an
// outsized preallocation.
func sessionEventCapacityHint(path string) int {
	if path == "" {
		return 64
	}
	info, err := os.Stat(path)
	if err != nil {
		return 64
	}
	return sessionEventHintBytes(info.Size())
}

func sessionEventHintBytes(size int64) int {
	const minHint, maxHint = 64, 200_000
	if size <= 0 {
		return minHint
	}
	est := int(size / 600)
	if est < minHint {
		return minHint
	}
	if est > maxHint {
		return maxHint
	}
	return est
}

func (s *SessionStore) LoadSession(name string) ([]agentic.OutputEvent, error) {
	path := s.sessionFilePath(name)
	if path == "" {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	// Stream the JSONL file in multi-megabyte reads instead of loading the whole
	// file into memory, preallocating event capacity from file size and decoding
	// directly into slice slots so 58k+ events never allocate a heap OutputEvent
	// struct per line or copy structs twice.
	events := make([]agentic.OutputEvent, 0, sessionEventCapacityHint(path))
	decodeLine := newSessionLineDecoder()
	_, err = scanSessionJSONLLines(f, func(_ int, line []byte) bool {
		events = append(events, agentic.OutputEvent{})
		if err := decodeLine(line, &events[len(events)-1]); err != nil {
			events = events[:len(events)-1]
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	return events, nil
}

// ImportSession copies a JSONL file from sourcePath into the sessions
// directory under the given name. Returns an error if a session with
// that name already exists.
func (s *SessionStore) ImportSession(name, sourcePath string) error {
	sessionDir := filepath.Join(s.dir, "sessions")
	if err := os.MkdirAll(sessionDir, 0755); err != nil {
		return fmt.Errorf("create sessions dir: %w", err)
	}

	targetPath := filepath.Join(sessionDir, name+".jsonl")
	if _, err := os.Stat(targetPath); err == nil {
		return fmt.Errorf("session %q already exists", name)
	}

	data, err := os.ReadFile(sourcePath)
	if err != nil {
		return fmt.Errorf("read source: %w", err)
	}

	// Validate that it looks like valid JSONL (at least one parseable event).
	lines := strings.Split(string(data), "\n")
	found := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var event agentic.OutputEvent
		if err := json.Unmarshal([]byte(line), &event); err == nil {
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("no valid session events in %q", sourcePath)
	}

	if err := os.WriteFile(targetPath, data, 0644); err != nil {
		return fmt.Errorf("write session: %w", err)
	}
	return nil
}

// sessionScan accumulates listing metadata while scanning a session file.
type sessionScan struct {
	count           int
	tokens          int
	firstMsg        string
	hasConversation bool
	hasModelTurn    bool
	models          []string
}

// absorb folds one JSONL line into the scan: event count, token totals, the
// first user message, the conversation/model-turn markers, and the models the
// session ran on.
func (sc *sessionScan) absorb(line string) {
	var event agentic.OutputEvent
	if err := json.Unmarshal([]byte(line), &event); err != nil {
		return
	}
	sc.absorbTokens(&event)
	sc.absorbRoles(&event)
	sc.absorbModel(&event)
}

// absorbModel records the model a model_selected marker binds the session to
// (core/session_model.go), keeping first-use order and dropping repeats so a
// long session with many markers still names each model once.
func (sc *sessionScan) absorbModel(event *agentic.OutputEvent) {
	if !isModelSelectedMarker(*event) {
		return
	}
	modelID := event.Metadata[modelMetaModel]
	if modelID == "" {
		return
	}
	for _, m := range sc.models {
		if m == modelID {
			return
		}
	}
	sc.models = append(sc.models, modelID)
}

// absorbTokens folds an event's token accounting into the scan.
func (sc *sessionScan) absorbTokens(event *agentic.OutputEvent) {
	if event.Timings != nil {
		sc.tokens += event.Timings.PromptN + event.Timings.PredictedN
	}
	if event.ContextStats != nil {
		sc.tokens = event.ContextStats.EstimatedTokens
	}
}

// absorbRoles folds an event's conversation markers into the scan: the
// hasConversation flag (any user/assistant text), the hasModelTurn flag (at
// least one assistant reply), and the first user message text.
func (sc *sessionScan) absorbRoles(event *agentic.OutputEvent) {
	isContent := event.Type == agentic.EventContent && event.Text != ""
	if !isContent {
		return
	}
	// Conversation content: any real user or assistant text. Sessions
	// holding only system/stats/progress events are "empty" for listing
	// purposes — restoring them would show a blank transcript.
	if event.Role == agentic.User || event.Role == agentic.Assistant {
		sc.hasConversation = true
	}
	// Model-turn marker: at least one assistant text reply. The session
	// picker hides sessions without one ("must not list sessions
	// without an actual model turn") while the store still lists them for
	// export/dream flows.
	if event.Role == agentic.Assistant {
		sc.hasModelTurn = true
	}
	// Capture the first user message text.
	if sc.firstMsg == "" && event.Role == agentic.User {
		sc.firstMsg = event.Text
	}
}

// scanSessionFile reads a JSONL file and folds every event into a sessionScan:
// event/token counts, the first user message text, the conversation and
// model-turn markers, and the models the session ran on.
func (s *SessionStore) scanSessionFile(path string) sessionScan {
	var sc sessionScan
	data, err := os.ReadFile(path)
	if err != nil {
		return sc
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		sc.count++
		sc.absorb(line)
	}
	return sc
}

// randomID generates a short cryptographically random string for session IDs.
// Uses crypto/rand (via the shared internal.RandomString helper) rather than a
// time-seeded LCG, which collided/predicted IDs when two sessions started in
// the same nanosecond. See CORE-BUG-6.
func randomID(length int) string {
	return internal.RandomString(length)
}

// ── Input History ──

// InputEntry records a single user input in a session's input history file.
type InputEntry struct {
	Text      string `json:"t"`
	Timestamp int64  `json:"ts"` // unix nano
}

// inputHistoryDir returns the directory for per-session input history files.
func (s *SessionStore) inputHistoryDir() string {
	return filepath.Join(s.dir, "sessions", "inputs")
}

// inputHistoryPath returns the path to a session's input history file.
func (s *SessionStore) inputHistoryPath(sessionID string) string {
	return filepath.Join(s.inputHistoryDir(), sessionID+".jsonl")
}

// RecordInput appends a user input to the current session's input history file.
// Creates the file if it doesn't exist. Safe for concurrent append by multiple
// processes because each process writes to a different session file.
func (s *SessionStore) RecordInput(sessionID, text string) error {
	if sessionID == "" || text == "" {
		return nil
	}
	dir := s.inputHistoryDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create input history dir: %w", err)
	}
	entry := InputEntry{Text: text, Timestamp: time.Now().UnixNano()}
	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("marshal input entry: %w", err)
	}
	path := s.inputHistoryPath(sessionID)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("open input history file: %w", err)
	}
	defer f.Close()
	if _, err := f.Write(append(data, '\n')); err != nil {
		return fmt.Errorf("write input history: %w", err)
	}
	return nil
}

// LoadAllInputHistory scans all session input history files and returns
// deduplicated input texts, sorted by recency (oldest-first for the editor),
// capped at max entries. If excludeSession is non-empty, entries from that
// session are omitted. If max <= 0, returns nil (disabled).
func (s *SessionStore) LoadAllInputHistory(max int, excludeSession string) []string {
	if max <= 0 {
		return nil
	}
	entries := s.readAllInputEntries()
	return s.buildHistory(entries, max, excludeSession)
}

// LoadSessionInputHistory loads input entries for a specific session.
func (s *SessionStore) LoadSessionInputHistory(sessionName string) []InputEntry {
	path := s.inputHistoryPath(sessionName)
	return s.readInputFile(path)
}

// readAllInputEntries reads InputEntry from all files in the input history directory.
func (s *SessionStore) readAllInputEntries() []InputEntry {
	dir := s.inputHistoryDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return nil
	}
	var all []InputEntry
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		all = append(all, s.readInputFile(path)...)
	}
	return all
}

// readInputFile reads all InputEntry from a single JSONL file.
func (s *SessionStore) readInputFile(path string) []InputEntry {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var entries []InputEntry
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var entry InputEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if entry.Text != "" {
			entries = append(entries, entry)
		}
	}
	return entries
}

// buildHistory deduplicates InputEntry by text (keep most recent), sorts by
// timestamp descending, caps at max, then reverses to oldest-first for the
// editor. If excludeSession is non-empty, entries whose source file matches
// that session name are excluded.
func (s *SessionStore) buildHistory(all []InputEntry, max int, excludeSession string) []string {
	// Dedup by text, keep most recent timestamp
	seen := make(map[string]int64) // text → latest timestamp
	for _, entry := range all {
		if ts, ok := seen[entry.Text]; ok {
			if entry.Timestamp > ts {
				seen[entry.Text] = entry.Timestamp
			}
		} else {
			seen[entry.Text] = entry.Timestamp
		}
	}

	// Build slice and sort by timestamp descending (most recent first)
	deduped := make([]InputEntry, 0, len(seen))
	for text, ts := range seen {
		deduped = append(deduped, InputEntry{Text: text, Timestamp: ts})
	}
	sort.Slice(deduped, func(i, j int) bool {
		return deduped[i].Timestamp > deduped[j].Timestamp
	})

	// Cap at max
	if len(deduped) > max {
		deduped = deduped[:max]
	}

	// Reverse to oldest-first for editor
	result := make([]string, len(deduped))
	for i, entry := range deduped {
		result[len(result)-1-i] = entry.Text
	}
	return result
}
