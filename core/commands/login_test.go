// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	oauth "github.com/pijalu/goa/internal/agentic/provider/oauth"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/auth"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
)

type fakePrompter struct {
	value    string
	ok       bool
	title    string
	question string
}

func (f *fakePrompter) Prompt(title, question string) (string, bool) {
	f.title, f.question = title, question
	return f.value, f.ok
}

type fakeWriter struct {
	lines []string
}

func (f *fakeWriter) Writef(format string, args ...any) {
	f.lines = append(f.lines, format)
	_ = args
}

// mustStore builds an auth store in a temp dir for login command tests.
func mustStore(t *testing.T) *auth.Store {
	t.Helper()
	s, err := auth.NewStore(filepath.Join(t.TempDir(), "tokens.json"))
	if err != nil {
		t.Fatalf("auth store: %v", err)
	}
	return s
}

func TestLoginCommandStoreAPIKey(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	if err := cmd.Run(core.Context{}, []string{"github", "apikey", "mytoken"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	got, ok := store.Get("github")
	if !ok || !got.IsAPIKey() || got.APISecret != "mytoken" {
		t.Errorf("credential = %+v", got)
	}
}

func TestLoginCommandLegacyTokenAsAPIKey(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	if err := cmd.Run(core.Context{}, []string{"github", "mytoken"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	got, ok := store.Get("github")
	if !ok || !got.IsAPIKey() || got.APISecret != "mytoken" {
		t.Errorf("credential = %+v", got)
	}
}

func TestLoginCommandList(t *testing.T) {
	store := mustStore(t)
	_ = store.SetAPIKey("github", "x")
	cmd := &LoginCommand{Store: store}
	if err := cmd.Run(core.Context{}, nil); err != nil {
		t.Fatalf("list: %v", err)
	}
}

func TestLoginCommandNoStore(t *testing.T) {
	cmd := &LoginCommand{}
	if err := cmd.Run(core.Context{}, []string{"github"}); err == nil {
		t.Fatal("expected error")
	}
}

func TestLoginCommandListKinds(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	w := &fakeWriter{}
	ctx := core.Context{}
	if err := cmd.Run(ctx, []string{"anthropic"}); err != nil {
		t.Fatalf("list kinds: %v", err)
	}
	if len(w.lines) == 0 {
		// Core.Context.Writef is a real method; we don't capture it here.
		// Test just verifies no error.
	}
}

func TestLoginCommandOAuthUnsupported(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	if err := cmd.Run(core.Context{}, []string{"kimi", "oauth"}); err == nil {
		t.Fatal("expected error for unsupported OAuth provider")
	}
}

// TestSupportedAuthKinds_AnthropicApikeyOnly verifies Anthropic does not
// advertise OAuth (which the flow factory cannot fulfil), keeping the
// advertised kinds consistent with newOAuthFlow (E4).
func TestSupportedAuthKinds_AnthropicApikeyOnly(t *testing.T) {
	kinds := supportedAuthKinds("anthropic")
	if len(kinds) != 1 || kinds[0] != "apikey" {
		t.Errorf("anthropic kinds = %v, want [apikey]", kinds)
	}
}

func TestLoginCommand_AnthropicOauth_Rejected(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	if err := cmd.Run(core.Context{}, []string{"anthropic", "oauth"}); err == nil {
		t.Fatal("expected error for /login anthropic oauth")
	}
}

func TestLoginCommandPromptedAPIKey(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store, prompter: &fakePrompter{value: "prompted-key", ok: true}}
	if err := cmd.Run(core.Context{}, []string{"kimi", "apikey"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	got, ok := store.GetAPIKey("kimi")
	if !ok || got != "prompted-key" {
		t.Errorf("api key = %q", got)
	}
}

func TestLoginCommandPromptCancelled(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store, prompter: &fakePrompter{ok: false}}
	if err := cmd.Run(core.Context{}, []string{"kimi", "apikey"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	if store.HasAuth("kimi") {
		t.Fatal("expected no credential after cancel")
	}
}

func TestLoginCommandFakeOAuthFlow(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store, prompter: &fakePrompter{ok: true}}
	if err := cmd.Run(core.Context{}, []string{"openai", "apikey", "sk-test"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	got, ok := store.GetAPIKey("openai")
	if !ok || got != "sk-test" {
		t.Errorf("api key = %q", got)
	}
}

// TestLoginCommand_RejectsSlashCommandAsAPIKey pins the entry-point guard: the
// credential prompt shares the chat input line, so a command typed while it is
// open ("/provider") must not be stored as the provider's API key. The
// failure mode was silent: kimi-code got a 9-char "/provider" key and every
// request 401'd while the user believed a key was set.
func TestLoginCommand_RejectsSlashCommandAsAPIKey(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store, prompter: &fakePrompter{value: "/provider", ok: true}}
	err := cmd.Run(core.Context{}, []string{"kimi-code", "apikey"})
	if err == nil {
		t.Fatal("login accepted /provider as an API key; want an error")
	}
	if !strings.Contains(err.Error(), "slash command") {
		t.Errorf("error = %q, want it to name the slash-command shape", err)
	}
	if _, ok := store.GetAPIKey("kimi-code"); ok {
		t.Fatal("a slash command reached the auth store")
	}
}

// TestLoginCommand_LegacyInlineTokenPreservesCase pins the bug that made a
// valid key look expired: `/login:<provider>:<token>` lowercased the TOKEN
// (authKind := strings.ToLower(args[1]) was reused as the stored value), so
// /login:kimi-code:sk-kimi-XqG0c… stored sk-kimi-xqg0c… and every request 401'd
// even though the same key worked in another client.
func TestLoginCommand_LegacyInlineTokenPreservesCase(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	const key = "sk-Kimi-MiXeD-Case-Key-0123456789"
	if err := cmd.Run(core.Context{}, []string{"kimi-code", key}); err != nil {
		t.Fatalf("login: %v", err)
	}
	got, ok := store.GetAPIKey("kimi-code")
	if !ok {
		t.Fatal("no credential stored")
	}
	if got != key {
		t.Errorf("stored key = %q, want the token verbatim (case preserved)", got)
	}
}

// The explicit `apikey <key>` form must also store the key verbatim.
func TestLoginCommand_InlineAPIKeyPreservesCase(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	const key = "sk-Kimi-MiXeD-Case-Key-0123456789"
	if err := cmd.Run(core.Context{}, []string{"kimi-code", "apikey", key}); err != nil {
		t.Fatalf("login: %v", err)
	}
	got, ok := store.GetAPIKey("kimi-code")
	if !ok || got != key {
		t.Errorf("stored key = %q (ok=%v), want verbatim %q", got, ok, key)
	}
}

// TestLoginCommand_ListingShowsKeySize makes a wrong stored key visible: the
// listing reports the credential's length (never the key), so the 9-char
// "/provider" accident is obvious next to a real key's tens of characters.
func TestLoginCommand_ListingShowsKeySize(t *testing.T) {
	store := mustStore(t)
	if err := store.SetAPIKey("kimi-code", "sk-1234567890"); err != nil {
		t.Fatalf("seed key: %v", err)
	}
	cmd := &LoginCommand{Store: store}
	out := runCapturing(t, cmd, nil)
	if !strings.Contains(out, "kimi-code (apikey 13 chars)") {
		t.Errorf("listing missing key size\n---\n%s", out)
	}
}

type fakeOAuthFlow struct {
	tokens *oauth.Tokens
	err    error
	// ran is atomic: with the picker dispatching its flow off the command loop
	// (bugs.md B27) the flow can complete on another goroutine.
	ran atomic.Bool
}

func (f *fakeOAuthFlow) Run(_ context.Context, _ uiWriter, _ prompter) (*oauth.Tokens, error) {
	f.ran.Store(true)
	return f.tokens, f.err
}

func TestLoginCommandOAuthStoresTokens(t *testing.T) {
	store := mustStore(t)
	expected := &oauth.Tokens{AccessToken: "oauth-token", TokenType: "bearer"}
	cmd := &LoginCommand{
		Store:       store,
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{tokens: expected} },
	}
	if err := cmd.Run(core.Context{}, []string{"copilot", "oauth"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	got, ok := store.GetOAuth("copilot")
	if !ok || got.AccessToken != "oauth-token" {
		t.Errorf("token = %+v", got)
	}
}

type panickingOAuthFlow struct{}

func (panickingOAuthFlow) Run(context.Context, uiWriter, prompter) (*oauth.Tokens, error) {
	panic("oauth boom")
}

func TestLoginCommandAsyncOAuthPanicBecomesError(t *testing.T) {
	bus := event.MakeBus(4, 4, 4, 4)
	cmd := &LoginCommand{
		Store:       mustStore(t),
		flowFactory: func(string) oauthFlow { return panickingOAuthFlow{} },
	}
	if err := cmd.Run(core.Context{EventBus: bus}, []string{"opencode", "oauth"}); err != nil {
		t.Fatalf("async login launch: %v", err)
	}

	deadline := time.After(time.Second)
	for {
		select {
		case ev := <-bus.Chat:
			if ev.Flash != nil && strings.Contains(ev.Flash.Text, "oauth boom") {
				return
			}
		case <-deadline:
			t.Fatal("expected OAuth panic to be reported as a login error")
		}
	}
}

func TestLoginCommandSyncOAuthPanicBecomesError(t *testing.T) {
	cmd := &LoginCommand{
		Store:       mustStore(t),
		flowFactory: func(string) oauthFlow { return panickingOAuthFlow{} },
	}
	err := cmd.Run(core.Context{}, []string{"opencode", "oauth"})
	if err == nil || !strings.Contains(err.Error(), "oauth boom") {
		t.Fatalf("sync OAuth panic error = %v, want oauth boom", err)
	}
}

func TestLoginContinuationPanicBecomesError(t *testing.T) {
	bus := event.MakeBus(4, 4, 4, 4)
	runOffCommandLoop(core.Context{EventBus: bus}, "Login to opencode", func() error {
		panic("continuation boom")
	})

	select {
	case ev := <-bus.Chat:
		if ev.Flash == nil || !strings.Contains(ev.Flash.Text, "continuation boom") {
			t.Fatalf("continuation panic event = %+v, want flash error", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("expected continuation panic to be reported as a login error")
	}
}

func TestLoginCommandOAuthFlowError(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{
		Store:       store,
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{err: fmt.Errorf("boom")} },
	}
	if err := cmd.Run(core.Context{}, []string{"copilot", "oauth"}); err == nil {
		t.Fatal("expected error")
	}
	if store.HasAuth("copilot") {
		t.Fatal("expected no credential on flow error")
	}
}

// --- W3: OpenAI/Codex apikey+oauth selection ---

func TestSupportedAuthKinds_OpenAIHasBoth(t *testing.T) {
	kinds := supportedAuthKinds("openai")
	if len(kinds) != 2 || kinds[0] != "apikey" || kinds[1] != "oauth" {
		t.Errorf("openai kinds = %v, want [apikey oauth]", kinds)
	}
	kinds = supportedAuthKinds("codex")
	if len(kinds) != 2 || kinds[0] != "apikey" || kinds[1] != "oauth" {
		t.Errorf("codex kinds = %v, want [apikey oauth]", kinds)
	}
}

func TestLoginCommandOpenAIAPIKey(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	if err := cmd.Run(core.Context{}, []string{"openai", "apikey", "sk-live"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	got, ok := store.GetAPIKey("openai")
	if !ok || got != "sk-live" {
		t.Errorf("api key = %q", got)
	}
}

func TestLoginCommandOpenAIOAuthBrowserDefault(t *testing.T) {
	store := mustStore(t)
	expected := &oauth.Tokens{AccessToken: "codex-token", AccountID: "acct-1"}
	cmd := &LoginCommand{
		Store:       store,
		prompter:    &fakePrompter{value: "browser", ok: true},
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{tokens: expected} },
	}
	if err := cmd.Run(core.Context{}, []string{"openai", "oauth"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	got, ok := store.GetOAuth("openai")
	if !ok || got.AccessToken != "codex-token" || got.AccountID != "acct-1" {
		t.Errorf("token = %+v", got)
	}
}

func TestLoginCommandOpenAIOAuthDeviceSelection(t *testing.T) {
	store := mustStore(t)
	expected := &oauth.Tokens{AccessToken: "device-token"}
	cmd := &LoginCommand{
		Store:       store,
		prompter:    &fakePrompter{value: "device", ok: true},
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{tokens: expected} },
	}
	if err := cmd.Run(core.Context{}, []string{"openai", "oauth"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	if !store.HasAuth("openai") {
		t.Error("expected stored oauth credential")
	}
}

func TestLoginCommandOpenAIOAuthExplicitDeviceSuffix(t *testing.T) {
	store := mustStore(t)
	expected := &oauth.Tokens{AccessToken: "device-token"}
	cmd := &LoginCommand{
		Store:       store,
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{tokens: expected} },
	}
	if err := cmd.Run(core.Context{}, []string{"openai", "oauth", "device"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	if !store.HasAuth("openai") {
		t.Error("expected stored oauth credential via :device suffix")
	}
}

func TestLoginCommandOpenAIOAuthUnknownVariant(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	if err := cmd.Run(core.Context{}, []string{"openai", "oauth", "bogus"}); err == nil {
		t.Fatal("expected error for unknown oauth variant")
	}
}

func TestLoginCommandCodexMethodCancelDefaultsBrowser(t *testing.T) {
	store := mustStore(t)
	expected := &oauth.Tokens{AccessToken: "tok"}
	cmd := &LoginCommand{
		Store:       store,
		prompter:    &fakePrompter{ok: false}, // cancelled prompt
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{tokens: expected} },
	}
	if err := cmd.Run(core.Context{}, []string{"codex", "oauth"}); err != nil {
		t.Fatalf("cancelled method prompt must default to browser: %v", err)
	}
	// /login:codex normalizes to the "openai" store key.
	if !store.HasAuth("openai") {
		t.Error("expected stored credential after browser default (normalized to openai)")
	}
}

func TestLoginCommandCodexMethodUnknown(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{
		Store:       store,
		prompter:    &fakePrompter{value: "weird", ok: true},
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{} },
	}
	if err := cmd.Run(core.Context{}, []string{"codex", "oauth"}); err == nil {
		t.Fatal("expected unknown-method error")
	}
}

func TestLoginCommandNoPrompterNoCrash(t *testing.T) {
	// /login:openai with no ClarifyFunc and no injected prompter must not
	// panic — it lists the supported kinds.
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	if err := cmd.Run(core.Context{}, []string{"openai"}); err != nil {
		t.Fatalf("listing kinds must not error: %v", err)
	}
}

func TestLoginCommandAPIKeyNoPrompterNoPanic(t *testing.T) {
	// /login:openai:apikey without prompter must fail gracefully, not panic.
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	if err := cmd.Run(core.Context{}, []string{"openai", "apikey"}); err != nil {
		t.Fatalf("cancelled prompt returns nil error: %v", err)
	}
	if store.HasAuth("openai") {
		t.Error("no credential stored after cancelled prompt")
	}
}

func TestDeviceFlowFactoryInjection(t *testing.T) {
	cmd := &LoginCommand{}
	flow := cmd.deviceFlow("openai")
	if flow == nil {
		t.Fatal("openai device flow must exist")
	}
	if _, ok := flow.(*codexDeviceFlow); !ok {
		t.Errorf("flow type = %T, want *codexDeviceFlow", flow)
	}
	if got := cmd.deviceFlow("unknown"); got != nil {
		t.Errorf("unknown provider device flow = %v, want nil", got)
	}
}

func TestNewOAuthFlowCodex(t *testing.T) {
	cmd := &LoginCommand{}
	flow := cmd.newOAuthFlow("openai")
	if flow == nil {
		t.Fatal("openai oauth flow must exist")
	}
	if _, ok := flow.(*codexBrowserFlow); !ok {
		t.Errorf("flow type = %T, want *codexBrowserFlow", flow)
	}
	if got := cmd.newOAuthFlow("kimi"); got != nil {
		t.Errorf("kimi oauth flow = %v, want nil", got)
	}
}

func TestNormalizeProviderID(t *testing.T) {
	tests := []struct{ in, want string }{
		{"codex", "openai"},
		{"openai-codex", "openai"},
		{"openai", "openai"},
		{"github", "github"},
		{"OpenAI-Codex", "openai"},
	}
	for _, tt := range tests {
		if got := normalizeProviderID(tt.in); got != tt.want {
			t.Errorf("normalizeProviderID(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestLoginCommandOpenAICodexAliasStoresUnderOpenAI(t *testing.T) {
	store := mustStore(t)
	expected := &oauth.Tokens{AccessToken: "tok", AccountID: "acct-x"}
	cmd := &LoginCommand{
		Store:       store,
		prompter:    &fakePrompter{value: "browser", ok: true},
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{tokens: expected} },
	}
	if err := cmd.Run(core.Context{}, []string{"openai-codex", "oauth"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	got, ok := store.GetOAuth("openai")
	if !ok || got.AccessToken != "tok" {
		t.Errorf("stored under openai key = %+v", got)
	}
}

// --- Guideline 5: validate the actual terminal output a user sees ---

// runCapturing executes the command with an OutputBuffer and returns the
// exact text the TUI would display.
func runCapturing(t *testing.T, cmd *LoginCommand, args []string) string {
	t.Helper()
	var buf strings.Builder
	ctx := core.Context{OutputBuffer: &buf}
	if err := cmd.Run(ctx, args); err != nil {
		t.Fatalf("run %v: %v", args, err)
	}
	return buf.String()
}

func TestLoginOpenAI_TerminalOutput_KindMenu(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	out := runCapturing(t, cmd, []string{"openai"})
	for _, want := range []string{`Provider "openai" supports:`, "apikey", "oauth", "/login:openai:<kind>"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q\n---\n%s", want, out)
		}
	}
}

func TestLoginOpenAI_TerminalOutput_APIKeyStored(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	out := runCapturing(t, cmd, []string{"openai", "apikey", "sk-live-1"})
	if !strings.Contains(out, "Stored API key for openai") {
		t.Errorf("output = %q", out)
	}
}

func TestLoginOpenAI_TerminalOutput_OAuthSuccess(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{
		Store:    store,
		prompter: &fakePrompter{value: "browser", ok: true},
		flowFactory: func(string) oauthFlow {
			return &fakeOAuthFlow{tokens: &oauth.Tokens{AccessToken: "tok", AccountID: "a"}}
		},
	}
	out := runCapturing(t, cmd, []string{"openai", "oauth"})
	if !strings.Contains(out, "OAuth login for openai succeeded.") {
		t.Errorf("output = %q", out)
	}
}

// --- Login UX: discovery list, kind completion, interactive picker ---

func TestCompleteArgs_ProviderPrefix(t *testing.T) {
	cmd := &LoginCommand{}
	comps := cmd.CompleteArgs(core.Context{}, "open")
	var vals []string
	for _, c := range comps {
		vals = append(vals, c.Value)
	}
	for _, want := range []string{"openai", "openai-codex"} {
		if !contains(vals, want) {
			t.Errorf("provider completion missing %q in %v", want, vals)
		}
	}
}

func TestCompleteArgs_KindCompletion(t *testing.T) {
	cmd := &LoginCommand{}
	// "openai-codex " (trailing space) → complete auth kinds.
	comps := cmd.CompleteArgs(core.Context{}, "openai-codex ")
	var vals []string
	for _, c := range comps {
		vals = append(vals, c.Value)
	}
	for _, want := range []string{"apikey", "oauth", "oauth:device"} {
		if !contains(vals, want) {
			t.Errorf("kind completion missing %q in %v", want, vals)
		}
	}
}

func TestCompleteArgs_KindPrefixFilter(t *testing.T) {
	cmd := &LoginCommand{}
	comps := cmd.CompleteArgs(core.Context{}, "openai-codex o")
	for _, c := range comps {
		if !strings.HasPrefix(c.Value, "o") {
			t.Errorf("unexpected completion %q for prefix 'o'", c.Value)
		}
	}
}

func TestLoginList_ShowsAvailableSignOn(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	out := runCapturing(t, cmd, nil)
	for _, want := range []string{"Available sign-on:", "openai-codex", "Run /login:<provider>:<kind>"} {
		if !strings.Contains(out, want) {
			t.Errorf("discovery output missing %q\n---\n%s", want, out)
		}
	}
}

func TestLoginKindPicker_SelectsOAuthDevice(t *testing.T) {
	store := mustStore(t)
	flow := &fakeOAuthFlow{tokens: &oauth.Tokens{AccessToken: "tok"}}
	cmd := &LoginCommand{Store: store, flowFactory: func(string) oauthFlow { return flow }}

	var gotTitle string
	var gotItems []tui.SelectorItem
	ctx := core.Context{
		OutputBuffer: &strings.Builder{},
		SelectOptionFunc: func(title string, items []tui.SelectorItem, current string, onSel func(string, bool)) {
			gotTitle, gotItems = title, items
			onSel("oauth:device", true) // user picks device-code
		},
	}
	if err := cmd.Run(ctx, []string{"openai-codex"}); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(gotTitle, "openai-codex") {
		t.Errorf("picker title = %q", gotTitle)
	}
	// Picker must offer oauth, apikey, and oauth:device.
	var vals []string
	for _, it := range gotItems {
		vals = append(vals, it.Value)
	}
	for _, want := range []string{"oauth", "apikey", "oauth:device"} {
		if !contains(vals, want) {
			t.Errorf("picker items missing %q in %v", want, vals)
		}
	}
	// The selected flow is dispatched OFF the command loop (the callback is
	// delivered by that loop, which the flow would otherwise park — bugs.md B27),
	// so the effect lands asynchronously: wait for it instead of assuming the
	// callback ran the flow inline. The store is the observable completion point
	// (the flow's own flag is set before runOAuthFlowSync persists the tokens).
	waitForCondition(t, func() bool { return store.HasAuth("openai") })
	if !flow.ran.Load() {
		t.Error("device flow was not invoked")
	}
}

func TestLoginKindPicker_HeadlessFallsBackToText(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{Store: store}
	// No SelectOptionFunc → text list, no panic.
	out := runCapturing(t, cmd, []string{"openai"})
	if !strings.Contains(out, "supports:") {
		t.Errorf("headless output = %q, want kind list", out)
	}
}

func TestLoginList_TerminalOutput_ShowsKind(t *testing.T) {
	store := mustStore(t)
	_ = store.SetOAuth("openai", &oauth.Tokens{AccessToken: "tok", AccountID: "acct-1"})
	cmd := &LoginCommand{Store: store}
	out := runCapturing(t, cmd, nil)
	if !strings.Contains(out, "openai (oauth)") {
		t.Errorf("list output = %q, want 'openai (oauth)'", out)
	}
}

// --- codexUIFromWriter bridging ---

// fmtWriter adapts a strings.Builder to the uiWriter interface for tests.
type fmtWriter struct{ b *strings.Builder }

func (w fmtWriter) Writef(format string, args ...any) { fmt.Fprintf(w.b, format, args...) }

func TestCodexUIFromWriter_SurfacesURLAndDeviceCode(t *testing.T) {
	var b strings.Builder
	opts := codexUIFromWriter(fmtWriter{&b}, nil)
	if opts.NotifyURL == nil {
		t.Fatal("NotifyURL nil")
	}
	opts.NotifyURL("https://auth.openai.com/oauth/authorize?client_id=x")
	out := b.String()
	if !strings.Contains(out, "auth.openai.com") {
		t.Errorf("NotifyURL did not write URL, got %q", out)
	}
	// The URL must be a clickable OSC-8 hyperlink with a click-to-open hint
	// (Pi showAuth style).
	if !strings.Contains(out, "\x1b]8;;https://auth.openai.com/oauth/authorize?client_id=x\x07") {
		t.Errorf("NotifyURL missing OSC-8 hyperlink, got %q", out)
	}
	if !strings.Contains(ansi.Strip(out), "click to open") {
		t.Errorf("NotifyURL missing click-to-open hint, got %q", out)
	}
	// The browser auto-open bridge must be wired.
	if opts.OpenURL == nil {
		t.Error("OpenURL nil — browser auto-open not wired")
	}

	b.Reset()
	opts.NotifyDevice(oauth.CodexDeviceAuth{UserCode: "ABCD-1234"})
	dev := b.String()
	// Device flow: hyperlinked verification URL + prominent "Enter code:" +
	// waiting message (Pi showDeviceCode/showWaiting style).
	if !strings.Contains(dev, "\x1b]8;;"+oauth.CodexDeviceVerificationURI+"\x07") {
		t.Errorf("NotifyDevice missing OSC-8 hyperlink, got %q", dev)
	}
	for _, want := range []string{"Enter code: ABCD-1234", "Waiting for authentication..."} {
		if !strings.Contains(ansi.Strip(dev), want) {
			t.Errorf("NotifyDevice missing %q, got %q", want, dev)
		}
	}
}

func TestCodexUIFromWriter_ManualPromptBridged(t *testing.T) {
	p := &fakePrompter{value: "code123", ok: true}
	opts := codexUIFromWriter(fmtWriter{&strings.Builder{}}, p)
	if opts.PromptManualCode == nil {
		t.Fatal("PromptManualCode nil despite prompter")
	}
	code, ok := opts.PromptManualCode()
	if !ok || code != "code123" {
		t.Errorf("PromptManualCode = %q,%v", code, ok)
	}
	// The manual-paste prompt advertises the esc/enter hint (Pi showManualInput).
	if !strings.Contains(p.question, "esc to cancel, enter to submit") {
		t.Errorf("manual prompt missing esc/enter hint, got %q", p.question)
	}
	// nil prompter disables manual paste.
	opts = codexUIFromWriter(fmtWriter{&strings.Builder{}}, nil)
	if opts.PromptManualCode != nil {
		t.Error("PromptManualCode should be nil with nil prompter")
	}
}

// --- codex method selection: navigable option list (Pi showAuthSelect) ---

// syncSelectOption builds a SelectOptionFunc that immediately delivers sel
// through the callback (synchronous test double for the production async
// wiring).
func syncSelectOption(t *testing.T, wantItems []string, sel string, ok bool) func(string, []tui.SelectorItem, string, func(string, bool)) {
	t.Helper()
	return func(title string, items []tui.SelectorItem, current string, onSel func(string, bool)) {
		var vals []string
		for _, it := range items {
			vals = append(vals, it.Value)
		}
		for _, want := range wantItems {
			if !contains(vals, want) {
				t.Errorf("method selector missing %q in %v", want, vals)
			}
		}
		if current != codexMethodBrowser {
			t.Errorf("selector default = %q, want browser highlighted first", current)
		}
		onSel(sel, ok)
	}
}

func TestSelectCodexMethod_SelectorBrowser(t *testing.T) {
	store := mustStore(t)
	expected := &oauth.Tokens{AccessToken: "tok"}
	cmd := &LoginCommand{
		Store:       store,
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{tokens: expected} },
	}
	ctx := core.Context{
		SelectOptionFunc: syncSelectOption(t, []string{codexMethodBrowser, codexMethodDevice}, codexMethodBrowser, true),
	}
	if err := cmd.Run(ctx, []string{"openai", "oauth"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	if !store.HasAuth("openai") {
		t.Error("browser pick must store the oauth credential")
	}
}

func TestSelectCodexMethod_SelectorDevice(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{
		Store:       store,
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{tokens: &oauth.Tokens{AccessToken: "d"}} },
	}
	ctx := core.Context{
		SelectOptionFunc: syncSelectOption(t, nil, codexMethodDevice, true),
	}
	if err := cmd.Run(ctx, []string{"openai", "oauth"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	if !store.HasAuth("openai") {
		t.Error("device pick must store the oauth credential")
	}
}

func TestSelectCodexMethod_SelectorCancelDefaultsBrowser(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{
		Store:       store,
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{tokens: &oauth.Tokens{AccessToken: "b"}} },
	}
	ctx := core.Context{
		SelectOptionFunc: syncSelectOption(t, nil, "", false), // esc
	}
	if err := cmd.Run(ctx, []string{"openai", "oauth"}); err != nil {
		t.Fatalf("cancelled selector must default to browser: %v", err)
	}
	if !store.HasAuth("openai") {
		t.Error("browser default must store the oauth credential")
	}
}

// TestSelectCodexMethod_HeadlessKeepsTextPrompt verifies the free-text
// prompter path is kept when no selector is wired (scripts, headless).
func TestSelectCodexMethod_HeadlessKeepsTextPrompt(t *testing.T) {
	store := mustStore(t)
	cmd := &LoginCommand{
		Store:       store,
		prompter:    &fakePrompter{value: "device", ok: true},
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{tokens: &oauth.Tokens{AccessToken: "d"}} },
	}
	if err := cmd.Run(core.Context{}, []string{"openai", "oauth"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	if !store.HasAuth("openai") {
		t.Error("headless device pick must store the oauth credential")
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// --- z.ai / BigModel Coding Plan OAuth wiring ---

// TestSupportedAuthKinds_ZaiHasBoth pins that the Coding Plan families offer
// BOTH kinds. The API key alone cannot authenticate the reset surface, so
// advertising only apikey would leave the user with no way to sign in.
func TestSupportedAuthKinds_ZaiHasBoth(t *testing.T) {
	for _, provider := range []string{"zai", "bigmodel"} {
		kinds := supportedAuthKinds(provider)
		if len(kinds) != 2 || kinds[0] != "apikey" || kinds[1] != "oauth" {
			t.Errorf("%s kinds = %v, want [apikey oauth]", provider, kinds)
		}
	}
}

// TestNormalizeProviderID_ZaiAliases pins that the branding spellings resolve to
// one auth-store key. Splitting them would let a user sign in as "z.ai" and
// then find the reset surface looking for "zai" and finding nothing.
func TestNormalizeProviderID_ZaiAliases(t *testing.T) {
	for _, alias := range []string{"zai", "z.ai", "Z.AI", "zai-coding", "zai-coding-plan", "zai-coding-cn"} {
		if got := normalizeProviderID(alias); got != "zai" {
			t.Errorf("normalizeProviderID(%q) = %q, want %q", alias, got, "zai")
		}
	}
	if got := normalizeProviderID("bigmodel"); got != "bigmodel" {
		t.Errorf("normalizeProviderID(bigmodel) = %q, want bigmodel", got)
	}
}

// The Start Plan identities are credential aliases of their family (the plan
// backend validates the same zcode JWT the Coding Plan login mints), so both
// /login entries must resolve onto the family store keys — codex→openai
// precedent.
func TestNormalizeProviderID_StartPlanAliases(t *testing.T) {
	for _, alias := range []string{"zai-start-plan", "ZAI-START-PLAN", "z.ai-start-plan"} {
		if got := normalizeProviderID(alias); got != "zai" {
			t.Errorf("normalizeProviderID(%q) = %q, want zai", alias, got)
		}
	}
	for _, alias := range []string{"bigmodel-start-plan", "BigModel-Start-Plan"} {
		if got := normalizeProviderID(alias); got != "bigmodel" {
			t.Errorf("normalizeProviderID(%q) = %q, want bigmodel", alias, got)
		}
	}
}

// The /login discovery surface must advertise both Start Plan entries so a
// user selecting the provider in /models can find its login without docs.
func TestLoginCuratedListsStartPlan(t *testing.T) {
	found := map[string]bool{}
	for _, id := range curatedLoginProviders {
		found[id] = true
	}
	for _, id := range []string{"zai-start-plan", "bigmodel-start-plan"} {
		if !found[id] {
			t.Errorf("curatedLoginProviders missing %q", id)
		}
		if curatedLoginNames[id] == "" {
			t.Errorf("curatedLoginNames[%q] empty", id)
		}
	}
}

// TestNewOAuthFlow_ZaiAndBigModelResolve proves both families get a real flow
// (not nil), which is what /login:zai:oauth dispatches into.
func TestNewOAuthFlow_ZaiAndBigModelResolve(t *testing.T) {
	cmd := &LoginCommand{}
	for _, provider := range []string{"zai", "bigmodel"} {
		if cmd.newOAuthFlow(provider) == nil {
			t.Errorf("newOAuthFlow(%q) = nil, want a Coding Plan flow", provider)
		}
	}
}

// TestZaiBrowserFlow_PersistsBothCredentials is the wiring payoff: the tokens
// the flow returns — including the zcode JWT — must reach the auth store intact,
// since that store is the only source the quota plugin reads later.
func TestZaiBrowserFlow_PersistsBothCredentials(t *testing.T) {
	store := mustStore(t)
	expected := &oauth.Tokens{
		AccessToken: "business-token",
		ZcodeJWT:    "zcode-jwt",
		AccountID:   "u-1",
		TokenType:   "Bearer",
	}
	cmd := &LoginCommand{
		Store:       store,
		flowFactory: func(string) oauthFlow { return &fakeOAuthFlow{tokens: expected} },
	}
	if err := cmd.Run(core.Context{}, []string{"z.ai", "oauth"}); err != nil {
		t.Fatalf("login: %v", err)
	}
	// Stored under the CANONICAL key, not the typed alias.
	got, ok := store.GetOAuth("zai")
	if !ok {
		t.Fatal("no zai credential stored")
	}
	if got.AccessToken != "business-token" {
		t.Errorf("AccessToken = %q, want business-token", got.AccessToken)
	}
	if got.ZcodeJWT != "zcode-jwt" {
		t.Errorf("ZcodeJWT = %q, want zcode-jwt — the reset surface cannot authenticate without it", got.ZcodeJWT)
	}
}

// TestLoginListAdvertisesZaiOAuth pins the discoverability half: /login must
// actually offer the Coding Plan OAuth, otherwise the flow is unreachable.
func TestLoginListAdvertisesZaiOAuth(t *testing.T) {
	for _, want := range []string{"zai", "bigmodel"} {
		entry := findLoginProvider(t, want)
		if !entry.Curated {
			t.Errorf("%s must be curated so it is listed as a sign-on option", want)
		}
		if !containsKind(entry.Kinds, "oauth") {
			t.Errorf("%s kinds = %v, want oauth advertised", want, entry.Kinds)
		}
	}
}

// findLoginProvider returns the sign-on entry for id, failing the test when it
// is absent.
func findLoginProvider(t *testing.T, id string) loginProvider {
	t.Helper()
	for _, p := range loginProviderList() {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("loginProviderList is missing %q", id)
	return loginProvider{}
}

// containsKind reports whether kinds lists kind.
func containsKind(kinds []string, kind string) bool {
	for _, k := range kinds {
		if k == kind {
			return true
		}
	}
	return false
}
