// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

//go:build !(go1.27 && goexperiment.jsonv2)

package core

import (
	"encoding/json"

	"github.com/pijalu/goa/internal/agentic"
)

// sessionDecodeUsesArena reports whether newSessionLineDecoder decodes strings
// through the jsonv2 arena path (session_decode_jsonv2.go). Tests asserting
// allocation-optimization invariants only apply when this is true.
const sessionDecodeUsesArena = false

// newSessionLineDecoder falls back to standard library JSON unmarshaling on
// toolchains without encoding/json/v2 enabled.
func newSessionLineDecoder() func([]byte, *agentic.OutputEvent) error {
	return func(line []byte, event *agentic.OutputEvent) error {
		return json.Unmarshal(line, event)
	}
}
