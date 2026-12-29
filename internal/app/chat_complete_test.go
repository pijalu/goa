// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/stretchr/testify/require"
)

func TestCompletionSpanResolution(t *testing.T) {
	ca := &chatActions{}
	cases := []struct {
		name      string
		text      string
		cursor    int
		wantTrig  string
		wantStart int
		wantPos   int
	}{
		{"slash-at-zero", "/help", 5, "slash", 0, 5},
		{"slash-not-at-zero", "read /help", 10, "none", 10, 10},
		{"slash-mid-line-after-newline", "hi\n/help", 8, "none", 8, 8},
		{"colon-arg", "/session:res", 12, "arg", 0, 12},
		{"at-plain", "look at @foo", 12, "at", 8, 12},
		{"at-quoted-open", `@"my fi`, 7, "at", 0, 7},
		{"at-quoted-closed-none", `@"my fi" tail`, 13, "none", 13, 13},
		{"at-after-space", "hello @world", 12, "at", 6, 12},
		{"astral-prefix-at", "🚀 @abc", 7, "at", 5, 9},
		{"none-empty", "", 0, "none", 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pos, trig, startByte, pathPrefix, err := ca.resolveCompletionSpan(chat.CompletionRequest{Text: tc.text, CursorUTF16: tc.cursor})
			require.NoError(t, err)
			require.Equal(t, tc.wantTrig, trig)
			require.Equal(t, tc.wantStart, startByte, "startByte")
			require.Equal(t, tc.wantPos, pos, "pos")
			if trig == "at" {
				wantPrefix := tc.text[startByte+1:]
				wantPrefix = strings.TrimPrefix(wantPrefix, `"`)
				require.Equal(t, wantPrefix, pathPrefix)
			}
		})
	}

	t.Run("surrogate and invalid cursor codes", func(t *testing.T) {
		for _, cur := range []int{-1, 1, 99} {
			_, _, _, _, err := ca.resolveCompletionSpan(chat.CompletionRequest{Text: "🚀", CursorUTF16: cur})
			assertActionErr(t, err, "invalid_cursor", 400)
		}
		// Valid cursor after astral char is 2 UTF-16 units.
		pos, trig, _, _, err := ca.resolveCompletionSpan(chat.CompletionRequest{Text: "🚀", CursorUTF16: 2})
		require.NoError(t, err)
		require.Equal(t, 4, pos)
		require.Equal(t, "none", trig)
	})

	t.Run("NUL and oversized text", func(t *testing.T) {
		_, _, _, _, err := ca.resolveCompletionSpan(chat.CompletionRequest{Text: "a\x00b", CursorUTF16: 1})
		assertActionErr(t, err, "validation_error", 400)
		_, _, _, _, err = ca.resolveCompletionSpan(chat.CompletionRequest{Text: strings.Repeat("a", chat.MaxPromptTextBytes+1), CursorUTF16: 1})
		assertActionErr(t, err, "text_too_large", 413)
	})
}

func TestChatFileCompletionContainmentAndPrefixes(t *testing.T) {
	rawDir := t.TempDir()
	workdir, err := filepath.EvalSymlinks(rawDir)
	require.NoError(t, err)
	outside, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(workdir, "inside.txt"), []byte("ok"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(workdir, "subdir"), 0o755))
	outFile := filepath.Join(outside, "secret.txt")
	require.NoError(t, os.WriteFile(outFile, []byte("secret"), 0o600))
	require.NoError(t, os.Symlink(outFile, filepath.Join(workdir, "escape-link.txt")))
	require.NoError(t, os.Symlink(filepath.Join(workdir, "inside.txt"), filepath.Join(workdir, "safe-link.txt")))

	t.Run("atPrefixBlocked table", func(t *testing.T) {
		blocked := []string{"~", "~/secret", "file:///etc/passwd", "FILE://x", `\\host\share`, `\\`, "C:", `C:\windows`, "z:anything"}
		for _, p := range blocked {
			require.True(t, atPrefixBlocked(p), "expected %q blocked", p)
		}
		allowed := []string{"src/a.go", "./x", "sub/dir", "C", "a/b", "@"}
		for _, p := range allowed {
			require.False(t, atPrefixBlocked(p), "expected %q allowed", p)
		}
	})

	t.Run("chatFileCompletionAllowed table", func(t *testing.T) {
		cases := []struct {
			path  string
			isDir bool
			want  string
			ok    bool
		}{
			{"inside.txt", false, "inside.txt", true},
			{"subdir", true, "subdir/", true},
			{"subdir/", true, "subdir/", true},
			{"../outside/secret.txt", false, "", false},
			{"escape-link.txt", false, "", false},
			{"safe-link.txt", false, "safe-link.txt", true},
			{"missing.txt", false, "", false},
			{outFile, false, "", false},
			{"", false, "", false},
			{".", false, "", false},
		}
		for _, tc := range cases {
			got, ok := chatFileCompletionAllowed(workdir, workdir, tc.path, tc.isDir)
			require.Equal(t, tc.ok, ok, "path=%q", tc.path)
			require.Equal(t, tc.want, got, "path=%q", tc.path)
		}
	})

	t.Run("atItemValue and keepOpenForValue table", func(t *testing.T) {
		require.Equal(t, "@foo.txt", atItemValue("foo.txt"))
		require.Equal(t, "@sub/", atItemValue("sub/"))
		require.Equal(t, `@"my file.txt"`, atItemValue("my file.txt"))
		require.Equal(t, `@"my dir/`, atItemValue("my dir/"))

		keepCases := map[string]bool{
			"dir/":       true,
			"/session:":  true,
			`@"my dir/`:  true,
			`@"my file"`: false,
			"plain":      false,
			"":           false,
		}
		for in, want := range keepCases {
			require.Equal(t, want, keepOpenForValue(in), "keepOpenForValue(%q)", in)
		}
	})
}

func newCompletionTestActions(t *testing.T) (*chatActions, string) {
	t.Helper()
	workdir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(workdir, "hello world.txt"), []byte("hi"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(workdir, "plain.go"), []byte("package x"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(workdir, "srcdir"), 0o755))

	reg := core.NewCommandRegistry()
	require.NoError(t, reg.Register(&commands.ThinkingCommand{}))
	require.NoError(t, reg.Register(&commands.SessionCommand{}))
	subs := testSubsystems()
	subs.registry = reg
	subs.projectDir = workdir
	app := &App{subs: subs}
	ca := newChatActions(app, chatSyncRunner{}, nil, nil, newChatFixedClock(), workdir)
	return ca, workdir
}

func testCompleteSlashSubtest(t *testing.T, ca *chatActions, ctx context.Context) {
	t.Helper()
	res, err := ca.Complete(ctx, chat.CompletionRequest{Text: "/think", CursorUTF16: 6, ClientSeq: 7, Generation: 3})
	require.NoError(t, err)
	require.Equal(t, "slash", res.Trigger)
	require.Equal(t, 0, res.ReplaceFrom)
	require.Equal(t, 6, res.ReplaceTo)
	require.Equal(t, int64(7), res.ClientSeq)
	require.Equal(t, int64(3), res.Generation)
	require.NotNil(t, res.Items)
	foundThinking := false
	for _, it := range res.Items {
		require.True(t, strings.HasPrefix(it.Value, "/"), "slash candidate Value must start with /: %+v", it)
		if it.Value == "/thinking" {
			foundThinking = true
		}
	}
	require.True(t, foundThinking, "expected /thinking in %v", res.Items)
}

func testCompleteArgSubtest(t *testing.T, ca *chatActions, ctx context.Context) {
	t.Helper()
	text := "/session:res"
	cur := utf16LenStringLocal(text)
	res, err := ca.Complete(ctx, chat.CompletionRequest{Text: text, CursorUTF16: cur})
	require.NoError(t, err)
	require.Equal(t, "arg", res.Trigger)
	require.Equal(t, 0, res.ReplaceFrom, "arg replacement replaces whole /cmd:arg span from 0")
	require.Equal(t, cur, res.ReplaceTo)
	require.NotNil(t, res.Items)
	foundRestore := false
	for _, it := range res.Items {
		require.True(t, strings.HasPrefix(it.Value, "/session:"), "arg Value must be full /cmd:arg: %q", it.Value)
		if it.Value == "/session:restore" {
			foundRestore = true
		}
	}
	require.True(t, foundRestore, "expected /session:restore in %+v", res.Items)
}

func testCompleteArgBusySubtest(t *testing.T, ca *chatActions, ctx context.Context) {
	t.Helper()
	// Saturate argSem (cap 4) -> immediate command_loop_busy 503, no hang.
	for i := 0; i < cap(ca.argSem); i++ {
		ca.argSem <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(ca.argSem); i++ {
			<-ca.argSem
		}
	}()
	text := "/session:res"
	_, err := ca.Complete(ctx, chat.CompletionRequest{Text: text, CursorUTF16: utf16LenStringLocal(text)})
	assertActionErr(t, err, "command_loop_busy", 503)
}

func testCompleteAtFilesSubtest(t *testing.T, ca *chatActions, ctx context.Context) {
	t.Helper()
	res, err := ca.Complete(ctx, chat.CompletionRequest{Text: "@", CursorUTF16: 1})
	require.NoError(t, err)
	require.Equal(t, "at", res.Trigger)
	require.NotNil(t, res.Items)
	require.LessOrEqual(t, len(res.Items), completionMaxItems)
	vals := map[string]bool{}
	for _, it := range res.Items {
		vals[it.Value] = true
	}
	require.True(t, vals["@plain.go"] || vals[`@"hello world.txt"`], "expected workspace files in %+v", res.Items)
	require.True(t, vals[`@"hello world.txt"`], "space-containing file must be quoted")

	// Blocked prefixes return soft-empty 200.
	for _, p := range []string{"~", "file://", `\\`} {
		text := "@" + p
		res, err := ca.Complete(ctx, chat.CompletionRequest{Text: text, CursorUTF16: utf16LenStringLocal(text)})
		require.NoError(t, err, "blocked prefix %q must be soft-empty 200", p)
		require.Equal(t, "at", res.Trigger)
		require.NotNil(t, res.Items)
		require.Empty(t, res.Items)
		require.False(t, res.KeepOpen)
	}
}

func testCompleteNoneTriggerSubtest(t *testing.T, ca *chatActions, ctx context.Context) {
	t.Helper()
	res, err := ca.Complete(ctx, chat.CompletionRequest{Text: "hello world", CursorUTF16: 5})
	require.NoError(t, err)
	require.Equal(t, "none", res.Trigger)
	require.NotNil(t, res.Items)
	require.Empty(t, res.Items)
	require.Equal(t, 5, res.ReplaceFrom)
	require.Equal(t, 5, res.ReplaceTo)
	require.False(t, res.KeepOpen)
}

func TestCompleteSlashAtArgAndNone(t *testing.T) {
	ca, _ := newCompletionTestActions(t)
	ctx := context.Background()

	t.Run("slash", func(t *testing.T) { testCompleteSlashSubtest(t, ca, ctx) })
	t.Run("arg", func(t *testing.T) { testCompleteArgSubtest(t, ca, ctx) })
	t.Run("arg concurrency cap busy error", func(t *testing.T) { testCompleteArgBusySubtest(t, ca, ctx) })
	t.Run("at files and blocked prefixes", func(t *testing.T) { testCompleteAtFilesSubtest(t, ca, ctx) })
	t.Run("none trigger", func(t *testing.T) { testCompleteNoneTriggerSubtest(t, ca, ctx) })
}
