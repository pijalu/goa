// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic"
)

func TestSteeringQueue_AppendAndFlushOrdering(t *testing.T) {
	sq := NewSteeringQueue()
	sq.Append("first")
	sq.Append("second")
	sq.Append("third")

	if got := sq.Len(); got != 3 {
		t.Errorf("Len() = %d, want 3", got)
	}

	pending := sq.Flush()
	want := []string{"first", "second", "third"}
	if len(pending) != len(want) {
		t.Fatalf("Flush() = %v, want %v", pending, want)
	}
	for i := range want {
		if pending[i] != want[i] {
			t.Errorf("pending[%d] = %q, want %q", i, pending[i], want[i])
		}
	}

	if got := sq.Len(); got != 0 {
		t.Errorf("Len() after Flush = %d, want 0", got)
	}
}

func TestSteeringQueue_Merge(t *testing.T) {
	sq := NewSteeringQueue()
	sq.Append("a")
	sq.Append("b")
	merged := strings.Join(sq.Flush(), "\n\n")
	want := "a\n\nb"
	if merged != want {
		t.Errorf("merged = %q, want %q", merged, want)
	}
}

func TestSteeringQueue_EmptyFlush(t *testing.T) {
	sq := NewSteeringQueue()
	if got := sq.Flush(); got != nil {
		t.Errorf("Flush() on empty = %v, want nil", got)
	}
}

// Tagged entries keep their metadata through the drain while Flush() still
// yields plain texts for the existing consumers.
func TestSteeringQueue_TaggedEntries(t *testing.T) {
	sq := NewSteeringQueue()
	sq.Append("typed by the user")
	sq.AppendTagged("[bg_exec] proc-1 finished", map[string]string{"category": "system-notification"})
	sq.Append("more typing")

	if got := sq.Len(); got != 3 {
		t.Fatalf("Len() = %d, want 3", got)
	}
	entries := sq.FlushEntries()
	if len(entries) != 3 {
		t.Fatalf("FlushEntries() = %d entries, want 3", len(entries))
	}
	if entries[0].Text != "typed by the user" || entries[0].Metadata != nil {
		t.Errorf("entries[0] = %+v, want plain user text without metadata", entries[0])
	}
	if entries[1].Text != "[bg_exec] proc-1 finished" || entries[1].Metadata["category"] != "system-notification" {
		t.Errorf("entries[1] = %+v, want the tagged notice with its metadata", entries[1])
	}
	if entries[2].Text != "more typing" || entries[2].Metadata != nil {
		t.Errorf("entries[2] = %+v, want plain user text", entries[2])
	}
	if got := sq.Len(); got != 0 {
		t.Errorf("Len() after FlushEntries = %d, want 0", got)
	}
}

// Flush returns the texts in order and drops any tags with them.
func TestSteeringQueue_FlushDropsTags(t *testing.T) {
	sq := NewSteeringQueue()
	sq.AppendTagged("notice", map[string]string{"category": "system-notification"})
	if got := sq.Flush(); len(got) != 1 || got[0] != "notice" {
		t.Fatalf("Flush() = %v, want [notice]", got)
	}
	sq.Append("plain")
	entries := sq.FlushEntries()
	if len(entries) != 1 || entries[0].Metadata != nil {
		t.Errorf("stale tag leaked onto a later plain entry: %+v", entries)
	}
}

// The adapter the agent polls implements the tagged source, so a queued
// notice keeps its metadata when it is woven into the turn mid-flight.
func TestSteeringSourceAdapter_DrainTagged(t *testing.T) {
	sq := NewSteeringQueue()
	sq.AppendTagged("[bg_exec] proc-2 finished", map[string]string{"category": "system-notification"})
	adapter := steeringSourceAdapter{q: sq}
	var src agentic.SteeringSource = adapter
	tagged, ok := src.(agentic.TaggedSteeringSource)
	if !ok {
		t.Fatal("steeringSourceAdapter does not implement agentic.TaggedSteeringSource")
	}
	entries := tagged.DrainTagged()
	if len(entries) != 1 || entries[0].Metadata["category"] != "system-notification" {
		t.Fatalf("DrainTagged() = %+v", entries)
	}
	if sq.Len() != 0 {
		t.Errorf("queue not drained: Len() = %d", sq.Len())
	}
}
