// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"encoding/json"
	"strings"

	"github.com/pijalu/goa/internal/toolaccess"
)

// Access declares the resources one call touches, so the concurrent tool scheduler
// serializes exactly the calls that would collide (§11.4).
//
// Only `WritePaths` is load-bearing. Category stays empty on purpose: a shared
// category would serialize *every* pair of generate_image calls for up to a full
// timeout each, which is the normal case (several images asked for at once, each to
// its own file). Two calls aimed at the same `path` still conflict through their
// write paths, which is the property that matters: interleaved temp-file renames
// must never happen.
func (t *Tool) Access(input string) toolaccess.Access {
	var p params
	if err := json.Unmarshal([]byte(input), &p); err != nil {
		return toolaccess.Access{}
	}
	cfg := t.env.config()
	if cfg == nil {
		return toolaccess.Access{}
	}
	return accessFor(t.layout(cfg, p), p)
}

// accessFor derives the access set from a resolved layout: the input files this
// process opens for reading, and the files the call writes.
func accessFor(l layout, p params) toolaccess.Access {
	return toolaccess.Access{
		ReadPaths:  readPaths(l, p.Images),
		WritePaths: writePaths(l),
	}
}

// readPaths lists the input references that name a local file. A URL — http(s) or
// data: — is fetched or decoded inside the codec and names no path this process
// holds, so it cannot conflict with another tool.
func readPaths(l layout, entries []string) []string {
	var paths []string
	for _, entry := range entries {
		trimmed := strings.TrimSpace(entry)
		if trimmed == "" || isReferenceURL(trimmed) {
			continue
		}
		paths = append(paths, resolveAgainst(trimmed, l.projectDir))
	}
	return paths
}

// writePaths lists the destinations the call will write.
//
// With an explicit `path` the answer is exact, so two calls aimed at one file are
// serialized. Without one the tool mints a random name per call, so the honest
// answer is "no shared destination": reporting the output *directory* instead would
// serialize unrelated generations for no benefit, and these calls cannot collide
// because their names differ by construction.
func writePaths(l layout) []string {
	if strings.TrimSpace(l.requested) == "" {
		return nil
	}
	stem, err := requestedStem(l)
	if err != nil {
		return nil
	}
	return stemList(l.count, stem)
}
