// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import "testing"

func TestConversationReserveEntriesPreallocatesAndPreservesState(t *testing.T) {
	var nilConv *Conversation
	nilConv.ReserveEntries(100) // must not panic on nil receiver

	c := NewConversation()
	for i := 0; i < 3; i++ {
		c.Append(MessageEntry{Data: MessageData{Type: ConsoleUserMessage, Text: "pre"}})
	}
	c.ReserveEntries(1000)
	if c.Len() != 3 {
		t.Fatalf("ReserveEntries changed Len to %d, want 3", c.Len())
	}
	if cap(c.entries) < 1000 {
		t.Fatalf("cap(entries) = %d, want >= 1000", cap(c.entries))
	}
	for i, e := range c.entries {
		if e.Data.ID != i+1 {
			t.Fatalf("entry %d ID = %d, want %d", i, e.Data.ID, i+1)
		}
	}

	// Reserving smaller capacity must not shrink or reallocate an existing slice.
	backing := &c.entries[0]
	c.ReserveEntries(10)
	if &c.entries[0] != backing || cap(c.entries) < 1000 {
		t.Fatal("ReserveEntries shrank or reallocated existing backing array")
	}

	// Appends after reservation continue ID sequence without allocating.
	next := c.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage, Text: "after"}})
	if next != 4 {
		t.Fatalf("post-reserve Append ID = %d, want 4", next)
	}
}

func TestConversationReserveEntriesEliminatesAppendSliceGrowthAllocs(t *testing.T) {
	// Warm the allocator first so measurement reflects steady state.
	warm := NewConversation()
	warm.ReserveEntries(1000)
	for i := 0; i < 500; i++ {
		warm.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage, Text: "x"}})
	}

	const batch = 1000
	allocs := testing.AllocsPerRun(20, func() {
		c := NewConversation()
		c.ReserveEntries(batch)
		for i := 0; i < batch; i++ {
			c.Append(MessageEntry{Data: MessageData{Type: ConsoleAssistantMessage, Text: "payload"}})
		}
	})
	// One backing-slice allocation per Conversation (make) is allowed; repeated
	// growslice doublings are not.
	if allocs > 2 {
		t.Fatalf("appending %d reserved entries allocated %.1f times, want <= 2", batch, allocs)
	}
}
