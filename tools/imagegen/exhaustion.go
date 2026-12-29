// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"sync"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// ExhaustionTracker remembers which providers ran out of spend quota during a
// session. Marks are in-memory only (never written to config or disabled_models),
// scoped by session ID so `/new` or session restore never inherits another
// session's marks, and shared across every Tool instance built for that session.
type ExhaustionTracker struct {
	mu        sync.Mutex
	bySession map[string]map[string]string
}

// NewExhaustionTracker builds an empty tracker.
func NewExhaustionTracker() *ExhaustionTracker {
	return &ExhaustionTracker{bySession: make(map[string]map[string]string)}
}

// Mark records that provider refused a call with insufficient_quota in sessionID.
func (t *ExhaustionTracker) Mark(sessionID, provider, detail string) {
	if t == nil || provider == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.bySession == nil {
		t.bySession = make(map[string]map[string]string)
	}
	providers := t.bySession[sessionID]
	if providers == nil {
		providers = make(map[string]string)
		t.bySession[sessionID] = providers
	}
	providers[provider] = detail
}

// IsExhausted reports whether provider is marked quota-exhausted in sessionID.
func (t *ExhaustionTracker) IsExhausted(sessionID, provider string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.bySession[sessionID][provider]
	return ok
}

// ClearSession drops every exhaustion mark for sessionID.
func (t *ExhaustionTracker) ClearSession(sessionID string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.bySession, sessionID)
}

// sessionCandidates filters the walk list before the first request by removing
// providers already marked quota-exhausted in this session. Marks made DURING
// this walk do not shrink activeRefs — `active` is computed once up front so a
// model-level quota failure can still be served by another model on the same
// provider within this call.
//
// When every candidate's provider is marked (and the candidate list is non-empty)
// the session's marks are cleared once and the full list is retried fresh, so a
// top-up or quota reset self-heals without manual intervention.
func (t *Tool) sessionCandidates(refs []schema.ImageModelRef) (string, []schema.ImageModelRef, []string) {
	sid := t.env.sessionID()
	active, skipped := partitionExhaustedRefs(refs, func(provider string) bool {
		return t.env.Exhaustion.IsExhausted(sid, provider)
	})
	if len(active) == 0 && len(refs) > 0 {
		t.env.Exhaustion.ClearSession(sid)
		return sid, refs, nil
	}
	return sid, active, skipped
}

// markQuotaExhausted records a provider session mark only for insufficient_quota
// refusals: throttles, auth failures and server faults never mark a provider for
// the whole session.
func (t *Tool) markQuotaExhausted(sid, provider string, attemptErr *internal.ToolError) {
	if attemptErr == nil || schema.ImageErrorKind(attemptErr.Type) != schema.ImageErrorInsufficientQuota {
		return
	}
	t.env.Exhaustion.Mark(sid, provider, attemptErr.Detail)
}

// partitionExhaustedRefs splits refs into non-exhausted candidates and the
// deduplicated list of skipped provider IDs in first-seen order.
func partitionExhaustedRefs(refs []schema.ImageModelRef, isExhausted func(string) bool) (active []schema.ImageModelRef, skipped []string) {
	seen := make(map[string]bool)
	for _, ref := range refs {
		if isExhausted(ref.Provider) {
			skipped = appendSkippedProvider(skipped, seen, ref.Provider)
			continue
		}
		active = append(active, ref)
	}
	return active, skipped
}

func appendSkippedProvider(skipped []string, seen map[string]bool, provider string) []string {
	if seen[provider] {
		return skipped
	}
	seen[provider] = true
	return append(skipped, provider)
}
