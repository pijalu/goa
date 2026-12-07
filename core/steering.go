// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"sync"

	"github.com/pijalu/goa/internal/agentic"
)

// SteeringQueue buffers user messages sent while the agent is still running.
// They are merged and delivered as a single follow-up turn when the current
// turn completes, or woven into the running turn between stream rounds.
//
// Entries may carry host metadata (AppendTagged): a host-originated notice
// such as a background-process completion is queued exactly like typed
// input — same drain points, same ordering — but the metadata lets the agent
// attach it to the woven message so the UI renders a system line instead of
// text the user supposedly typed. Plain Append entries have no metadata.
type SteeringQueue struct {
	mu      sync.Mutex
	pending []agentic.SteeringEntry
}

// NewSteeringQueue creates an empty steering queue.
func NewSteeringQueue() *SteeringQueue {
	return &SteeringQueue{}
}

// Append adds a user message to the queue.
func (sq *SteeringQueue) Append(input string) {
	sq.AppendTagged(input, nil)
}

// AppendTagged adds a message with host metadata (see SteeringQueue). meta
// is copied; the caller may reuse the map.
func (sq *SteeringQueue) AppendTagged(input string, meta map[string]string) {
	entry := agentic.SteeringEntry{Text: input}
	if len(meta) > 0 {
		entry.Metadata = make(map[string]string, len(meta))
		for k, v := range meta {
			entry.Metadata[k] = v
		}
	}
	sq.mu.Lock()
	defer sq.mu.Unlock()
	sq.pending = append(sq.pending, entry)
}

// Flush returns all pending messages and clears the queue. An empty queue
// drains to nil (callers compare against nil).
func (sq *SteeringQueue) Flush() []string {
	entries := sq.FlushEntries()
	if len(entries) == 0 {
		return nil
	}
	texts := make([]string, len(entries))
	for i, e := range entries {
		texts[i] = e.Text
	}
	return texts
}

// FlushEntries drains the queue, metadata included.
func (sq *SteeringQueue) FlushEntries() []agentic.SteeringEntry {
	sq.mu.Lock()
	defer sq.mu.Unlock()
	pending := sq.pending
	sq.pending = nil
	return pending
}

// Len returns the number of pending steering messages.
func (sq *SteeringQueue) Len() int {
	sq.mu.Lock()
	defer sq.mu.Unlock()
	return len(sq.pending)
}
