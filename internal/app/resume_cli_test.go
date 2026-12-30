// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"flag"
	"testing"

	"github.com/stretchr/testify/require"
)

func countFlagGroupEntry(name string) int {
	count := 0
	for _, g := range flagGroups {
		for _, f := range g.Flags {
			if f == name {
				count++
			}
		}
	}
	return count
}

func TestResumeCLIFlagParsingAndHelpGroup(t *testing.T) {
	fs := flag.NewFlagSet("goa-test", flag.ContinueOnError)
	defs := defineRuntimeFlags(fs)
	require.NoError(t, fs.Parse([]string{"--resume"}))
	require.True(t, defs.collectInto(fs).Resume)

	fs2 := flag.NewFlagSet("goa-test-default", flag.ContinueOnError)
	defs2 := defineRuntimeFlags(fs2)
	require.NoError(t, fs2.Parse(nil))
	require.False(t, defs2.collectInto(fs2).Resume)

	require.NotNil(t, cliFlags().fs.Lookup("resume"))
	require.Equal(t, 1, countFlagGroupEntry("resume"))
	require.Contains(t, cliShortUsage, "--resume")
	require.Contains(t, cliOptionsSection(), "--resume")
}

func TestCLIManual_ResumeSectionComplete(t *testing.T) {
	preamble := cliPreamble()
	for _, want := range []string{
		"## Resuming the last session",
		"goa --resume",
		"--prompt",
		"--goal",
		"goa server --resume",
		"--server-projects-root",
		".goa/sessions",
		"--model",
		"--provider",
		"no previous session",
		"--orchestrate",
		"--acp",
	} {
		require.Contains(t, preamble, want)
	}
	require.Contains(t, cliManual(), "goa --resume")
}

func TestRuntimeOptionsValidate_ResumeModes(t *testing.T) {
	cases := []struct {
		name    string
		opts    RuntimeOptions
		wantErr bool
	}{
		{"interactive TUI resume", RuntimeOptions{Resume: true}, false},
		{"headless prompt resume", RuntimeOptions{Resume: true, PromptArg: "hi"}, false},
		{"headless prompt-file resume", RuntimeOptions{Resume: true, PromptFile: "prompt.md"}, false},
		{"headless goal prompt resume", RuntimeOptions{Resume: true, PromptArg: "goal", Goal: true}, false},
		{"web server resume", RuntimeOptions{Resume: true, Server: true}, false},
		{"supervisor resume", RuntimeOptions{Resume: true, Server: true, ServerProjectsRoot: "/tmp"}, false},
		{"reject orchestrate", RuntimeOptions{Resume: true, Orchestrate: "run-1"}, true},
		{"reject acp", RuntimeOptions{Resume: true, ACP: true}, true},
		{"reject dream", RuntimeOptions{Resume: true, Dream: true}, true},
		{"reject dream-apply", RuntimeOptions{Resume: true, DreamApply: true}, true},
		{"reject check-update", RuntimeOptions{Resume: true, CheckUpdate: true}, true},
		{"reject perf-load", RuntimeOptions{Resume: true, PerfLoad: true}, true},
		{"reject export-output", RuntimeOptions{Resume: true, ExportOutput: "out.zip"}, true},
		{"reject export-session", RuntimeOptions{Resume: true, ExportSession: "sess-1"}, true},
		{"reject include-global-log", RuntimeOptions{Resume: true, IncludeGlobalLog: true}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.opts.Validate()
			if tc.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), "--resume")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestSupervisorServerArgsForwardsResume(t *testing.T) {
	got := supervisorServerArgs(RuntimeOptions{Resume: true, ServerReadOnly: true})
	require.Equal(t, []string{"--server-read-only", "--resume"}, got)
}

func TestResumeKeepModelOverride(t *testing.T) {
	t.Run("flags only", func(t *testing.T) {
		t.Setenv("GOA_MODEL", "")
		t.Setenv("GOA_PROVIDER", "")
		require.False(t, resumeKeepModel(map[string]string{}))
		require.True(t, resumeKeepModel(map[string]string{"model": "custom"}))
		require.True(t, resumeKeepModel(map[string]string{"provider": "openai"}))
	})
	t.Run("env only", func(t *testing.T) {
		t.Setenv("GOA_MODEL", "env-model")
		t.Setenv("GOA_PROVIDER", "")
		require.True(t, resumeKeepModel(nil))
		t.Setenv("GOA_MODEL", "")
		t.Setenv("GOA_PROVIDER", "env-provider")
		require.True(t, resumeKeepModel(nil))
	})
}
