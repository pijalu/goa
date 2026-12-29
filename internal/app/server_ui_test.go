// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"flag"
	"strings"
	"testing"
)

func TestServerUIOptionValidate(t *testing.T) {
	cases := []struct {
		name        string
		opts        RuntimeOptions
		wantErrPart string
	}{
		{"unset defaults cleanly", RuntimeOptions{Server: true}, ""},
		{"explicit blocks", RuntimeOptions{Server: true, ServerUI: "blocks"}, ""},
		{"explicit chat", RuntimeOptions{Server: true, ServerUI: "chat"}, ""},
		{"explicit cells", RuntimeOptions{Server: true, ServerUI: "cells"}, ""},
		{"case-insensitive CHAT", RuntimeOptions{Server: true, ServerUI: "CHAT"}, ""},
		{"spaces trimmed", RuntimeOptions{Server: true, ServerUI: " chat "}, ""},
		{"invalid value rejected", RuntimeOptions{Server: true, ServerUI: "fancy"}, "--server-ui"},
		{"plain is not a server UI", RuntimeOptions{Server: true, ServerUI: "plain"}, "--server-ui"},
		{"legacy cells flag alone", RuntimeOptions{Server: true, ServerCells: true}, ""},
		{"legacy cells flag with explicit cells agrees", RuntimeOptions{Server: true, ServerCells: true, ServerUI: "cells"}, ""},
		{"legacy cells flag conflicts with chat", RuntimeOptions{Server: true, ServerCells: true, ServerUI: "chat"}, "cannot combine --server-cells with --server-ui chat"},
		{"legacy cells flag conflicts with blocks", RuntimeOptions{Server: true, ServerCells: true, ServerUI: "blocks"}, "cannot combine --server-cells with --server-ui blocks"},
		{"legacy cells flag conflict ignores case", RuntimeOptions{Server: true, ServerCells: true, ServerUI: "Chat"}, "cannot combine --server-cells with --server-ui chat"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.opts.Validate()
			if tc.wantErrPart == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErrPart) {
				t.Fatalf("Validate() = %v, want error containing %q", err, tc.wantErrPart)
			}
		})
	}
}

func TestServerFlagsUIRegistrationAndCollect(t *testing.T) {
	if cliFlags().fs.Lookup("server-ui") == nil {
		t.Fatal("--server-ui is not registered on the CLI flag set")
	}
	if cliFlags().fs.Lookup("server-ui").DefValue != "" {
		t.Fatalf("--server-ui default = %q, want empty (unset lets YAML/env apply)", cliFlags().fs.Lookup("server-ui").DefValue)
	}

	// Fresh FlagSet so tests never mutate the shared singleton.
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	defs := defineRuntimeFlags(fs)
	if err := fs.Parse([]string{"--server-ui", "CHAT"}); err != nil {
		t.Fatalf("parse --server-ui: %v", err)
	}
	opts := defs.collectInto(fs)
	if opts.ServerUI != "chat" {
		t.Fatalf("collectInto ServerUI = %q, want normalized chat", opts.ServerUI)
	}
	flags := map[string]string{}
	defs.collectServerUIFlag(flags)
	if flags["server_ui"] != "CHAT" {
		t.Fatalf("collectServerUIFlag = %v, want server_ui forwarded to config overrides", flags)
	}

	// Unset flag produces no server_ui key so env/YAML are not clobbered.
	fs2 := flag.NewFlagSet("test-unset", flag.ContinueOnError)
	defs2 := defineRuntimeFlags(fs2)
	if err := fs2.Parse(nil); err != nil {
		t.Fatalf("parse empty: %v", err)
	}
	flags2 := map[string]string{}
	defs2.collectServerUIFlag(flags2)
	if _, ok := flags2["server_ui"]; ok {
		t.Fatalf("unset --server-ui wrote server_ui override: %v", flags2)
	}

	// Help text and usage documentation mention the new flag.
	if !strings.Contains(webServerUsage, "--server-ui") {
		t.Fatal("webServerUsage does not document --server-ui")
	}
}
