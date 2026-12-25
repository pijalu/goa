// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"reflect"
	"testing"

	"github.com/pijalu/goa/core"
)

func TestLoginProviderListCachedAndComplete(t *testing.T) {
	first := loginProviderList()
	if len(first) == 0 {
		t.Fatal("loginProviderList returned empty list")
	}
	if !reflect.DeepEqual(first, loginProviderList()) {
		t.Fatal("loginProviderList changed between calls")
	}
	allocs := testing.AllocsPerRun(20, func() {
		_ = loginProviderList()
	})
	if allocs != 0 {
		t.Errorf("loginProviderList allocated %.1f times per call; want 0 (cached)", allocs)
	}

	cmd := &LoginCommand{}
	comps := cmd.CompleteArgs(core.Context{}, "openai")
	if len(comps) == 0 {
		t.Fatal("CompleteArgs(openai) returned no completions")
	}
}
