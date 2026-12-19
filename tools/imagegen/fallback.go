// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"fmt"
	"strings"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// refusal is one model that did not answer, with the kind of failure, so the
// result can name the substitution (§10.1 forbids a silent one) and an
// exhausted walk can account for every model that was asked.
type refusal struct {
	ref  schema.ImageModelRef
	kind schema.ImageErrorKind
}

// attempts is the bookkeeping of one call's fallback walk: the models already
// passed over and why each said no. It owns the two decisions that need that
// history — what a finished call reports about the substitutions it made, and
// what an exhausted walk tells the reader.
type attempts struct {
	refused []refusal
	// first is the requested model's own failure; it is the one the final error
	// reports, because that is the model the caller asked for.
	first *internal.ToolError
}

// add records one model that did not answer.
func (a *attempts) add(ref schema.ImageModelRef, err *internal.ToolError) {
	if a.first == nil {
		a.first = err
	}
	a.refused = append(a.refused, refusal{ref: ref, kind: schema.ImageErrorKind(err.Type)})
}

// empty reports whether no model has been walked past yet: it is what keeps the
// first candidate's own preparation error as the whole answer instead of one
// line of a fallback narrative.
func (a *attempts) empty() bool { return len(a.refused) == 0 }

// exhausted renders the error for a walk in which every allowed model refused.
// The first refusal keeps its own diagnosis and advice, and the models asked
// after it are named beside it, so a reader sees the whole attempt list rather
// than one line out of N identical refusals. A single refusal is returned
// untouched, which is what keeps the one-model case reading exactly as before.
func (a *attempts) exhausted() *internal.ToolError {
	if a.first == nil || len(a.refused) <= 1 {
		return a.first
	}
	rest := make([]string, 0, len(a.refused)-1)
	for _, r := range a.refused[1:] {
		rest = append(rest, fmt.Sprintf("%s (%s)", refNames(r.ref), r.kind))
	}
	out := *a.first
	line := "Also refused: " + strings.Join(rest, ", ")
	if out.HintText == "" {
		out.HintText = line + "."
	} else {
		out.HintText += "\n" + line + "."
	}
	return &out
}

// fallbackLine names every model that refused before the one that answered: a
// substitution the reader cannot see is the silent kind §10.1 forbids, so the
// report says which models were asked and why the earlier ones said no.
func fallbackLine(refused []refusal, winner schema.ImageModelRef) string {
	if len(refused) == 0 {
		return ""
	}
	parts := make([]string, 0, len(refused))
	for _, r := range refused {
		parts = append(parts, fmt.Sprintf("%s refused the call (%s)", refNames(r.ref), r.kind))
	}
	return fmt.Sprintf("Note: %s; fell back to %s.\n", strings.Join(parts, ", "), refNames(winner))
}
