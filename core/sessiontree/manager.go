// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package sessiontree

import (
	"sort"
	"sync"
)

// Manager wraps a Tree with concurrency-safe access and persistence.
type Manager struct {
	mu    sync.RWMutex
	tree  *Tree
	store Store
}

// NewManager loads or creates a session tree.
func NewManager(store Store) *Manager {
	m := &Manager{store: store}
	if store != nil {
		t, _ := store.Load()
		m.tree = t
	}
	if m.tree == nil {
		m.tree = NewTree("root")
	}
	return m
}

// Tree returns the underlying tree.
func (m *Manager) Tree() *Tree {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.tree
}

// Fork creates a new child node.
func (m *Manager) Fork(parentID, message, summary string) (*Node, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, err := m.tree.AddChild(parentID, message, summary)
	if err != nil {
		return nil, err
	}
	_ = m.saveLocked()
	return n, nil
}

// Clone copies a subtree.
func (m *Manager) Clone(sourceID, parentID string) (*Node, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n, err := m.tree.Clone(sourceID, parentID)
	if err != nil {
		return nil, err
	}
	_ = m.saveLocked()
	return n, nil
}

// SnapshotNodes returns value copies of all nodes in the session tree,
// sorted by CreatedAt ascending with ID tie-break, under m.mu read lock.
// Never returns the live *Tree or pointers into it.
func (m *Manager) SnapshotNodes() []Node {
	if m == nil {
		return []Node{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Node, 0)
	if m.tree != nil {
		out = make([]Node, 0, len(m.tree.nodes))
		for _, n := range m.tree.nodes {
			if n != nil {
				out = append(out, *n)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].CreatedAt.Before(out[j].CreatedAt)
	})
	return out
}

// RootID returns the session tree's root node ID ("" when unset). Safe under
// concurrent Fork/Clone and on nil Manager.
func (m *Manager) RootID() string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.tree == nil {
		return ""
	}
	return m.tree.rootID
}

func (m *Manager) saveLocked() error {
	if m.store == nil {
		return nil
	}
	return m.store.Save(m.tree)
}
