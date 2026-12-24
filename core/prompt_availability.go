// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import "github.com/pijalu/goa/prompts"

// augmentAvailabilityParts appends availability-gated review and agent-driven
// prompt fragments to parts. avail == nil preserves legacy prompt behavior.
func augmentAvailabilityParts(parts []string, reviewSet, reviewOn, agentDrivenOn bool, avail func(string) bool, legacyAgentDriven string) []string {
	parts = appendCompanionReviewParts(parts, reviewSet, reviewOn, avail)
	if agentDrivenOn {
		parts = appendAgentDrivenParts(parts, avail, legacyAgentDriven)
	}
	return parts
}

func appendCompanionReviewParts(parts []string, set, enabled bool, avail func(string) bool) []string {
	if !set {
		return parts
	}
	// Both companion review prompts name request_review; omit both when the
	// request_review tool is not currently registered and enabled.
	if avail != nil && !avail("request_review") {
		return parts
	}
	if enabled {
		return appendLoadedPrompt(parts, prompts.LoadCompanionReviewEnabledPrompt)
	}
	return appendLoadedPrompt(parts, prompts.LoadCompanionReviewDisabledPrompt)
}

func appendAgentDrivenParts(parts []string, avail func(string) bool, legacyPrompt string) []string {
	if avail == nil {
		return appendNonEmptyPrompt(parts, legacyPrompt)
	}
	availRR := avail("request_review")
	availDT := avail("delegate_to")
	switch {
	case availRR && availDT:
		return appendLoadedPrompt(parts, prompts.LoadAgentDrivenPrompt)
	case availRR:
		return appendLoadedPrompt(parts, prompts.LoadAgentDrivenReviewOnlyPrompt)
	case availDT:
		return appendLoadedPrompt(parts, prompts.LoadAgentDrivenDelegateOnlyPrompt)
	default:
		return parts
	}
}

func appendLoadedPrompt(parts []string, load func() (string, error)) []string {
	p, err := load()
	if err != nil {
		return parts
	}
	return appendNonEmptyPrompt(parts, p)
}

func appendNonEmptyPrompt(parts []string, p string) []string {
	if p == "" {
		return parts
	}
	return append(parts, p)
}
