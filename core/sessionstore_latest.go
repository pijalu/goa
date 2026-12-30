// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// latestSessionCandidate is one regular .jsonl session file considered by
// LatestSession before its contents are scanned.
type latestSessionCandidate struct {
	name    string
	path    string
	modTime time.Time
}

// LatestSession returns metadata for the most recently active non-empty session
// in the store's sessions directory — i.e. the project this store belongs to.
// "Non-empty" matches ListSessions (at least one user or assistant content
// event); empty startup files and marker-only sessions are skipped. Candidates
// are ordered exactly like ListSessions (ModTime newest first, then name
// descending on ties), and files are scanned lazily in that order so older
// session logs are never read once a match is found.
//
// Returns (SessionInfo{}, false, nil) when no saved session exists yet (including
// a missing sessions directory). Returns a non-nil error only when the sessions
// directory itself cannot be read.
func (s *SessionStore) LatestSession() (SessionInfo, bool, error) {
	if s == nil {
		return SessionInfo{}, false, nil
	}
	candidates, err := latestSessionCandidates(filepath.Join(s.dir, "sessions"))
	if err != nil || len(candidates) == 0 {
		return SessionInfo{}, false, err
	}
	for _, c := range candidates {
		sc := s.scanSessionForLatest(c.path)
		if !sc.hasConversation {
			continue
		}
		return sessionInfoFromScan(c.name, c.modTime, sc), true, nil
	}
	return SessionInfo{}, false, nil
}

// latestSessionCandidates lists regular .jsonl session files in sessionDir in
// the same newest-first order as ListSessions. Missing directory is not an error.
func latestSessionCandidates(sessionDir string) ([]latestSessionCandidate, error) {
	entries, err := os.ReadDir(sessionDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var candidates []latestSessionCandidate
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".jsonl")
		if !validSessionMetaName(name) {
			continue
		}
		// Match ListSessions' Date (entry.Info().ModTime()) and SessionMeta's
		// regular-target rule (os.Stat follows symlinks to regular files, while
		// directories, FIFOs, and broken symlinks are skipped).
		entryInfo, err := entry.Info()
		if err != nil {
			continue
		}
		fullPath := filepath.Join(sessionDir, entry.Name())
		targetInfo, err := os.Stat(fullPath)
		if err != nil || !targetInfo.Mode().IsRegular() {
			continue
		}
		candidates = append(candidates, latestSessionCandidate{
			name:    name,
			path:    fullPath,
			modTime: entryInfo.ModTime(),
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].name > candidates[j].name
		}
		return candidates[i].modTime.After(candidates[j].modTime)
	})
	return candidates, nil
}

// scanSessionForLatest streams one session JSONL file into a sessionScan so even
// very large logs are not read into memory as one contiguous byte slice.
func (s *SessionStore) scanSessionForLatest(path string) sessionScan {
	var sc sessionScan
	f, err := os.Open(path)
	if err != nil {
		return sc
	}
	defer f.Close()
	_, _ = scanSessionJSONLLines(f, func(_ int, line []byte) bool {
		sc.count++
		sc.absorb(string(line))
		return true
	})
	return sc
}
