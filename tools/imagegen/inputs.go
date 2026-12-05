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

// resolveInputSpecs authorises every input image before the paid call (§11.3).
//
// A path is resolved against the project, refused when it walks upwards, and held
// to the same protected-path and jail rules as an output: without this an
// unprivileged prompt could hand the bytes of a file outside the jail to a paid
// host. URLs are not downloaded here — the codec does that through the endpoint,
// where the byte cap and the redirect policy live, so a reference stays a
// reference until the wire needs bytes.
//
// The returned specs are what the request carries: paths absolutised, so the codec
// does not have to guess a working directory.
func resolveInputSpecs(entries []string, l layout) ([]schema.ImageAssetSpec, *internal.ToolError) {
	if len(entries) == 0 {
		return nil, nil
	}
	specs := make([]schema.ImageAssetSpec, len(entries))
	for i, entry := range entries {
		spec, err := resolveInputSpec(i, entry, l)
		if err != nil {
			return nil, err
		}
		specs[i] = spec
	}
	return specs, nil
}

// resolveInputSpec authorises one input reference.
func resolveInputSpec(index int, entry string, l layout) (schema.ImageAssetSpec, *internal.ToolError) {
	trimmed := strings.TrimSpace(entry)
	if trimmed == "" {
		return schema.ImageAssetSpec{}, errInvalidInput(
			fmt.Sprintf("input image %d is empty", index+1),
			"pass a path, an http(s) URL or a data: URL, or omit images")
	}
	if isReferenceURL(trimmed) {
		return schema.ImageAssetSpec{URL: trimmed}, nil
	}
	if err := rejectTraversal(trimmed); err != nil {
		return schema.ImageAssetSpec{}, err
	}
	absolute := resolveAgainst(trimmed, l.projectDir)
	if err := checkAllowed(absolute, l, "read"); err != nil {
		return schema.ImageAssetSpec{}, err
	}
	return schema.ImageAssetSpec{Path: absolute}, nil
}

// isReferenceURL reports whether an input entry names bytes the host fetches or
// carries itself, rather than a file this process must read.
func isReferenceURL(entry string) bool {
	return strings.HasPrefix(entry, "http://") ||
		strings.HasPrefix(entry, "https://") ||
		strings.HasPrefix(entry, "data:")
}
