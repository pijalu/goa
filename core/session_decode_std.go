// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

//go:build !(go1.27 && goexperiment.jsonv2)

package core

import (
	"encoding/json"

	"github.com/pijalu/goa/internal/agentic"
)

// newSessionLineDecoder falls back to standard library JSON unmarshaling on
// toolchains without encoding/json/v2 enabled.
func newSessionLineDecoder() func([]byte, *agentic.OutputEvent) error {
	return json.Unmarshal
}
