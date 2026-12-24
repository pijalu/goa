// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/pijalu/goa/config"
)

// ReviewVerdict is the normalized verdict of one reviewer.
type ReviewVerdict string

const (
	// VerdictApprove approves the reviewed work.
	VerdictApprove ReviewVerdict = "APPROVE"
	// VerdictRequestChanges rejects the reviewed work and requests changes.
	VerdictRequestChanges ReviewVerdict = "REQUEST_CHANGES"
)

const (
	verdictApproveLine        = "VERDICT: APPROVE"
	verdictRequestChangesLine = "VERDICT: REQUEST_CHANGES"
)

// ParseReviewVerdict extracts a reviewer verdict from text. Only the LAST
// non-empty line of the response is examined and must equal (case-insensitively,
// after trimming surrounding whitespace) `VERDICT: APPROVE` or
// `VERDICT: REQUEST_CHANGES`. Requiring the last non-empty line makes prose
// mentions ("do not approve") and quoted code-block examples earlier in the
// response unable to spoof a verdict. When found is false, the returned verdict
// is VerdictRequestChanges (fail-safe non-approve).
func ParseReviewVerdict(text string) (ReviewVerdict, bool) {
	lines := strings.Split(text, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if strings.EqualFold(line, verdictApproveLine) {
			return VerdictApprove, true
		}
		if strings.EqualFold(line, verdictRequestChangesLine) {
			return VerdictRequestChanges, true
		}
		// First non-empty line is the last non-empty line — must be the marker.
		return VerdictRequestChanges, false
	}
	return VerdictRequestChanges, false
}

// ReviewerVerdict records one reviewer's outcome. MissingMarker marks output
// without a parseable anchored marker; Err records an infrastructure/run error
// from that reviewer's turn. Both are treated as fail-safe non-approve.
type ReviewerVerdict struct {
	Reviewer      string
	Verdict       ReviewVerdict
	MissingMarker bool
	Text          string
	Err           error
}

// ReviewRoundResult is the aggregated outcome of one quorum review round.
type ReviewRoundResult struct {
	Pass     bool
	Feedback string
	Results  []ReviewerVerdict
	// Err is non-nil ONLY for round-level context cancellation (ctx.Err()).
	// Per-reviewer infrastructure errors live on ReviewerVerdict.Err and fail safe
	// via quorum rules; cancellation is never treated as a review rejection.
	Err error
}

func isValidApprove(rv ReviewerVerdict) bool {
	return rv.Err == nil && !rv.MissingMarker && rv.Verdict == VerdictApprove
}

func normalizeQuorum(quorum string) string {
	if strings.EqualFold(strings.TrimSpace(quorum), config.TeamQuorumAny) {
		return config.TeamQuorumAny
	}
	// "" and any unknown value fail safe to all.
	return config.TeamQuorumAll
}

// AggregateQuorum combines per-reviewer verdicts under quorum ("all" or "any";
// "" defaults to "all", unknown values fail safe to "all").
//   - "all" passes iff every reviewer validly approved (marker APPROVE, no error).
//   - "any" passes iff at least one reviewer validly approved.
//
// Missing markers ("<reviewer> gave no parseable verdict") and reviewer run
// errors count as non-approve. On pass feedback is empty so main agent is not
// spammed with change instructions; on failure feedback lists per-reviewer
// findings/notes under "### <reviewer>" headers in stable results order.
func AggregateQuorum(results []ReviewerVerdict, quorum string) (pass bool, feedback string) {
	q := normalizeQuorum(quorum)
	approved := 0
	for _, rv := range results {
		if isValidApprove(rv) {
			approved++
		}
	}
	switch q {
	case config.TeamQuorumAny:
		pass = approved > 0
	default:
		pass = len(results) > 0 && approved == len(results)
	}
	if pass {
		return true, ""
	}
	return false, formatQuorumFailureFeedback(results, q, approved)
}

func formatQuorumFailureFeedback(results []ReviewerVerdict, quorum string, approved int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Team review requested changes (quorum: %s, %d/%d reviewers approved):\n", quorum, approved, len(results))
	for _, rv := range results {
		if isValidApprove(rv) {
			continue
		}
		name := strings.TrimSpace(rv.Reviewer)
		if name == "" {
			name = "reviewer"
		}
		b.WriteString("\n### ")
		b.WriteString(name)
		b.WriteByte('\n')
		if rv.Err != nil {
			fmt.Fprintf(&b, "Reviewer error: %v\n", rv.Err)
			continue
		}
		if rv.MissingMarker {
			fmt.Fprintf(&b, "%s gave no parseable verdict\n", name)
		}
		if text := strings.TrimSpace(rv.Text); text != "" {
			b.WriteString(text)
			b.WriteByte('\n')
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// RunQuorumReview runs runFn concurrently for each reviewer, storing outputs
// into stable per-reviewer index slots. For quorum "any", the first valid
// APPROVE cancels sibling child contexts via sync.Once; wg.Wait() always waits
// for every started goroutine to return before RunQuorumReview returns (no
// goroutine leaks). If the PARENT ctx was cancelled (ctx.Err() != nil — distinct
// from any-induced child cancellation), returns Pass=false and Err=ctx.Err().
func RunQuorumReview(ctx context.Context, reviewers []string, quorum string, runFn func(ctx context.Context, reviewer string) (string, error)) ReviewRoundResult {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ReviewRoundResult{Pass: false, Err: err}
	}
	if len(reviewers) == 0 || runFn == nil {
		return ReviewRoundResult{Pass: false, Feedback: "Team review requested changes: no reviewers available for review."}
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	isAny := normalizeQuorum(quorum) == config.TeamQuorumAny

	texts := make([]string, len(reviewers))
	errs := make([]error, len(reviewers))
	var wg sync.WaitGroup
	var approveOnce sync.Once

	for i, reviewer := range reviewers {
		wg.Add(1)
		go func(i int, reviewer string) {
			defer wg.Done()
			text, err := runFn(runCtx, reviewer)
			texts[i] = text
			errs[i] = err
			if isAny && err == nil {
				if v, ok := ParseReviewVerdict(text); ok && v == VerdictApprove {
					approveOnce.Do(cancel)
				}
			}
		}(i, reviewer)
	}
	wg.Wait()

	results := buildReviewerResults(reviewers, texts, errs)
	// Cancellation of parent ctx is NOT a review rejection.
	if err := ctx.Err(); err != nil {
		return ReviewRoundResult{Pass: false, Err: err, Results: results}
	}
	pass, feedback := AggregateQuorum(results, quorum)
	return ReviewRoundResult{Pass: pass, Feedback: feedback, Results: results}
}

func buildReviewerResults(reviewers, texts []string, errs []error) []ReviewerVerdict {
	results := make([]ReviewerVerdict, len(reviewers))
	for i, reviewer := range reviewers {
		rv := ReviewerVerdict{Reviewer: reviewer, Text: texts[i], Err: errs[i], Verdict: VerdictRequestChanges}
		if errs[i] == nil {
			v, ok := ParseReviewVerdict(texts[i])
			rv.Verdict = v
			rv.MissingMarker = !ok
		}
		results[i] = rv
	}
	return results
}
