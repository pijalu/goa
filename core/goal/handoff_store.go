// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// HandoffStore persists full handover text outside the per-turn goal snapshot
// and queue JSON, returning the absolute path of a Markdown file that the
// model can read with the read tool.
type HandoffStore interface {
	SaveHandoff(content string) (path string, err error)
}

// FileHandoffStore stores handovers as content-addressed Markdown files under
// a directory (production: <project>/.goa/goals/handoffs/, already gitignored).
// Content addressing deduplicates identical handovers and makes SaveHandoff
// idempotent across retries without any cross-process coordination.
type FileHandoffStore struct {
	dir string
}

// NewFileHandoffStore creates a file-backed handover store rooted at dir.
func NewFileHandoffStore(dir string) *FileHandoffStore {
	return &FileHandoffStore{dir: dir}
}

// SaveHandoff writes content verbatim to handover-<sha256[:16]>.md inside the
// store directory (atomic temp-file + rename) and returns its absolute path.
func (s *FileHandoffStore) SaveHandoff(content string) (string, error) {
	if s == nil || strings.TrimSpace(s.dir) == "" {
		return "", errors.New("handoff store directory is not configured")
	}
	absDir, err := filepath.Abs(s.dir)
	if err != nil {
		return "", fmt.Errorf("resolve handoff store directory: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return "", fmt.Errorf("create handoff store directory: %w", err)
	}
	sum := sha256.Sum256([]byte(content))
	path := filepath.Join(absDir, "handover-"+hex.EncodeToString(sum[:])[:16]+".md")
	if err := writeHandoffFileAtomic(path, []byte(content)); err != nil {
		return "", err
	}
	return path, nil
}

func writeHandoffFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".handover-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary handover file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write handover file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close handover file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename handover file into place: %w", err)
	}
	return nil
}

// NormalizeHandoffWithStore normalizes a handover note and offloads oversized
// notes to durable files instead of rejecting or truncating them:
//   - nil / blank input → nil (no handover), matching NormalizeHandover.
//   - notes of at most MaxHandoverLength bytes → kept inline unchanged.
//   - notes longer than MaxHandoverLength with a non-nil store → full original
//     bytes saved verbatim via store.SaveHandoff (no trimming/truncation), and
//     a compact reference (≤ ExcerptFieldLen runes when the path fits) returned
//     inline so per-turn reminders never cut the file path.
//   - nil store → legacy NormalizeHandover behavior (inline cap error), so
//     unwired bare callers never silently lose handover text.
func NormalizeHandoffWithStore(value *string, store HandoffStore) (*string, error) {
	if value == nil {
		return nil, nil
	}
	raw := *value
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	if len(raw) <= MaxHandoverLength || store == nil {
		return NormalizeHandover(value)
	}
	path, err := store.SaveHandoff(raw)
	if err != nil {
		return nil, fmt.Errorf("save oversized handover to file: %w", err)
	}
	ref := buildHandoffReference(path, raw)
	return &ref, nil
}

// buildHandoffReference formats the inline pointer stored on the goal/queue
// item. The path sits alone on line 2 so models copy it cleanly into `read`,
// and the optional excerpt is sized so the whole reference fits inside
// ExcerptFieldLen (280 runes) — the exact budget BuildStaticGoalReminder uses
// before injecting <untrusted_handover>.
func buildHandoffReference(path, fullText string) string {
	line1 := "Full handover (" + strconv.Itoa(len(fullText)) + " bytes) saved to file. Read it with the read tool:"
	ref := line1 + "\n" + path
	const label = "\nExcerpt: "
	remain := ExcerptFieldLen - utf8.RuneCountInString(ref) - utf8.RuneCountInString(label)
	if remain < 24 {
		return ref
	}
	return ref + label + excerptRunesWithin(fullText, remain)
}

func excerptRunesWithin(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return string(r)
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(r[:maxRunes-1]) + "…"
}
