// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"reflect"
	"testing"
)

func TestSupervisorServerArgs(t *testing.T) {
	for _, tc := range supervisorServerArgsCases() {
		t.Run(tc.name, tc.run)
	}
}

type supervisorServerArgsCase struct {
	name string
	opts RuntimeOptions
	want []string
}

func supervisorServerArgsCases() []supervisorServerArgsCase {
	return []supervisorServerArgsCase{
		{"defaults empty", RuntimeOptions{}, nil},
		{"chat and read-only", RuntimeOptions{ServerUI: "chat", ServerReadOnly: true}, []string{"--server-ui", "chat", "--server-read-only"}},
		{"read-only only", RuntimeOptions{ServerReadOnly: true}, []string{"--server-read-only"}},
		{"server-ui normalized lowercase and trimmed", RuntimeOptions{ServerUI: " CHAT "}, []string{"--server-ui", "chat"}},
		{"blocks forwarded explicitly", RuntimeOptions{ServerUI: "blocks"}, []string{"--server-ui", "blocks"}},
		{"legacy server-cells forwarded when UI unset", RuntimeOptions{ServerCells: true}, []string{"--server-cells"}},
		{"server-cells and explicit cells UI not duplicated", RuntimeOptions{ServerCells: true, ServerUI: "cells"}, []string{"--server-ui", "cells"}},
		{"resume forwarded", RuntimeOptions{Resume: true}, []string{"--resume"}},
	}
}

func (c supervisorServerArgsCase) run(t *testing.T) {
	got := supervisorServerArgs(c.opts)
	if !reflect.DeepEqual(got, c.want) {
		t.Fatalf("supervisorServerArgs(%+v) = %v, want %v", c.opts, got, c.want)
	}
	// Every produced argument set must itself pass child RuntimeOptions validation
	// and validateServerUI rules for consistency.
	if forwardsExplicitServerUI(c.opts) {
		return
	}
	probe := probeForwardedServerOptions(got)
	if err := probe.Validate(); err != nil {
		t.Fatalf("forwarded args %v fail RuntimeOptions.Validate: %v", got, err)
	}
}

func forwardsExplicitServerUI(opts RuntimeOptions) bool {
	return opts.ServerCells && opts.ServerUI != "" && opts.ServerUI != "cells"
}

func probeForwardedServerOptions(got []string) RuntimeOptions {
	probe := RuntimeOptions{Server: true}
	for i := 0; i < len(got); i++ {
		switch got[i] {
		case "--server-ui":
			i++
			probe.ServerUI = got[i]
		case "--server-cells":
			probe.ServerCells = true
		case "--server-read-only":
			probe.ServerReadOnly = true
		case "--resume":
			probe.Resume = true
		}
	}
	return probe
}

func TestSupervisorRunValidatesRuntimeOptions(t *testing.T) {
	// runSupervisorServer calls opts.Validate() first and passes supervisorServerArgs(opts)
	// into supervisor.Options.ServerArgs. Pin the validation + arg contract directly.
	bad := []RuntimeOptions{
		{Server: true, ServerProjectsRoot: t.TempDir(), ServerUI: "not-a-ui"},
		{Server: true, ServerProjectsRoot: t.TempDir(), ServerUI: "chat", ServerCells: true},
		{Server: true, ServerProjectsRoot: t.TempDir(), MaxTurns: -1},
	}
	for i, opts := range bad {
		if err := opts.Validate(); err == nil {
			t.Errorf("case %d: invalid supervisor RuntimeOptions %+v passed Validate", i, opts)
		}
	}

	good := RuntimeOptions{Server: true, ServerProjectsRoot: t.TempDir(), ServerUI: "chat", ServerReadOnly: true}
	if err := good.Validate(); err != nil {
		t.Fatalf("valid supervisor RuntimeOptions failed Validate: %v", err)
	}
}
