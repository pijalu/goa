// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands/help"
	"github.com/pijalu/goa/internal/agentic/provider/models"
	oauth "github.com/pijalu/goa/internal/agentic/provider/oauth"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/auth"
	"github.com/pijalu/goa/plugins"
	"github.com/pijalu/goa/tui"
)

// prompter abstracts a single-line user prompt so the command can be tested
// without a real TUI.
type prompter interface {
	Prompt(title, question string) (string, bool)
}

// clarifier adapts core.Context.ClarifyFunc to the prompter interface.
type clarifier struct {
	ctx *core.Context
}

func (c *clarifier) Prompt(title, question string) (string, bool) {
	if c.ctx == nil || c.ctx.ClarifyFunc == nil {
		return "", false
	}
	card := tui.NewClarifyCard(title, "", question, nil)
	return c.ctx.ClarifyFunc(card)
}

// oauthFlow abstracts the two supported OAuth flows (device code and
// authorization code) so tests can inject a fake flow.
type oauthFlow interface {
	Run(ctx context.Context, writer uiWriter, prompter prompter) (*oauth.Tokens, error)
}

// uiWriter matches the subset of core.Context used for writing output.
type uiWriter interface {
	Writef(format string, args ...any)
}

// LoginCommand handles /login for managing provider credentials.
type LoginCommand struct {
	Store *auth.Store
	// prompter is optional; if nil, the command uses ctx.ClarifyFunc.
	prompter prompter
	// flowFactory is optional; if nil, the command uses the built-in providers.
	flowFactory func(string) oauthFlow
}

// Name returns the command name.
func (c *LoginCommand) Name() string { return "login" }

// Aliases returns command aliases.
func (c *LoginCommand) Aliases() []string { return nil }

// NewLoginCommand builds a login command bound to an auth store.
func NewLoginCommand(store *auth.Store) *LoginCommand { return &LoginCommand{Store: store} }

// loginStoreFactory supplies the shared auth store to other commands (the
// provider picker) that need to launch a codex OAuth login without holding a
// *LoginCommand. Set during RegisterAll; nil until then.
var loginStoreFactory func() *auth.Store

// registerLoginStore wires the auth-store accessor used by the provider
// picker's codex auth choice.
func registerLoginStore(store *auth.Store) { loginStoreFactory = func() *auth.Store { return store } }

// sharedAuthStore returns the registered auth store, or nil.
func sharedAuthStore() *auth.Store {
	if loginStoreFactory == nil {
		return nil
	}
	return loginStoreFactory()
}

// loginFlowRunner runs a provider OAuth login from another command. It is a
// package-level seam so tests can substitute a fake flow and avoid real
// network/browser interaction. Defaults to the real login command.
var loginFlowRunner = func(ctx core.Context, provider string) error {
	store := sharedAuthStore()
	if store == nil {
		return fmt.Errorf("auth store not configured")
	}
	return NewLoginCommand(store).Run(ctx, []string{provider, "oauth"})
}

// ShortHelp returns a short description.
func (c *LoginCommand) ShortHelp() string { return "Manage OAuth logins and API keys for providers" }

// AsyncHint implements core.AsyncCommand: a `/login` invocation that waits on the
// user or on the provider must run OFF the TUI command loop.
//
// Two of its steps block by contract — the codex browser/device method selector
// (selectCodexMethod waits on a result channel) and the API-key clarifier prompt
// (core.Context.ClarifyFunc blocks until the answer lands). The production host
// runs a command body on the command loop and delivers selector callbacks *from*
// that same loop, so running those steps there parks the loop: the picker renders
// but every keystroke is queued behind it and the whole UI looks frozen (bugs.md
// B27). Returning a label here routes the body through runAsyncCommand instead.
//
// Invocations that return immediately stay synchronous: discovery (`/login`), the
// auth-kind picker (`/login:<provider>` — it returns right after showing the
// selector, whose callback dispatches the continuation itself), a legacy inline
// token, and `apikey <key>`.
func (c *LoginCommand) AsyncHint(args []string) string {
	if len(args) < 2 {
		return ""
	}
	provider := normalizeProviderID(args[0])
	switch strings.ToLower(args[1]) {
	case "oauth":
		// Browser login (waits for the localhost callback) and device-code login
		// (polls until the user authorizes) both park on the provider.
		return fmt.Sprintf("Signing in to %s…", provider)
	case "apikey":
		// Only the interactive variant blocks: with the key inline there is
		// nothing to wait for.
		if len(args) == 2 {
			return fmt.Sprintf("Waiting for the %s API key…", provider)
		}
	}
	return ""
}

// LongHelp returns usage help.
func (c *LoginCommand) LongHelp() string {
	return help.LongHelp(c.Name())
}

// curatedLoginProviders lists the providers whose sign-on flows the bare
// catalog cannot express — OAuth and device-code — in display order. It is a
// capability OVERLAY on top of the catalog, not the boundary of what can be
// authenticated: /login offers every catalog provider too, because a provider
// Goa can select must always be giveable a credential (bugs.md "Vercel AI
// Gateway: no way to add an API key"). openai-codex is the canonical Codex
// entry; codex is kept as a credential alias of "openai".
var curatedLoginProviders = []string{"copilot", "github", "openai", "openai-codex", "codex", "anthropic", "kimi", "zai", "bigmodel", "zai-start-plan", "bigmodel-start-plan"}

// curatedLoginNames are the display names of the curated entries. Aliases that
// share an auth-store key are named after the credential they store.
var curatedLoginNames = map[string]string{
	"copilot":             "GitHub Copilot",
	"github":              "GitHub Copilot",
	"openai":              "OpenAI",
	"openai-codex":        "OpenAI Codex",
	"codex":               "OpenAI Codex (alias)",
	"anthropic":           "Anthropic",
	"kimi":                "Moonshot",
	"zai":                 "Z.ai Coding Plan",
	"bigmodel":            "BigModel Coding Plan",
	"zai-start-plan":      "Z.ai Start Plan (free tier)",
	"bigmodel-start-plan": "BigModel Start Plan (free tier)",
}

// loginProvider is one sign-on option advertised by /login.
type loginProvider struct {
	// ID is the provider id shown in the list and typed in
	// /login:<id>:<kind> (the auth-store key follows normalizeProviderID).
	ID string
	// Name is the display name.
	Name string
	// Kinds are the supported auth kinds, in preference order.
	Kinds []string
	// EnvKeys are the catalog's API-key environment variables, in priority
	// order — the "where do I put the key" hint.
	EnvKeys []string
	// Curated marks the entries that carry OAuth/device-code capabilities.
	Curated bool
}

// cachedLoginProviders memoizes the immutable sign-on surface derived from the
// embedded catalog. Argument completion can query /login hundreds of times for
// one keystroke; deriving it once keeps those queries allocation-free.
var cachedLoginProviders = sync.OnceValue(func() []loginProvider {
	catalog := models.CatalogProviders()
	seen := make(map[string]bool, len(curatedLoginProviders)+len(catalog))
	out := make([]loginProvider, 0, len(curatedLoginProviders)+len(catalog))
	for _, id := range curatedLoginProviders {
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, loginProvider{
			ID:      id,
			Name:    curatedLoginName(id),
			Kinds:   supportedAuthKinds(normalizeProviderID(id)),
			EnvKeys: loginEnvKeys(id),
			Curated: true,
		})
	}
	for _, cp := range catalog {
		if seen[cp.ID] {
			continue
		}
		seen[cp.ID] = true
		out = append(out, loginProvider{
			ID:      cp.ID,
			Name:    cp.Name,
			Kinds:   []string{"apikey"},
			EnvKeys: cp.EnvKeys,
		})
	}
	return out
})

// loginProviderList returns the shared, read-only sign-on entries derived from
// the provider catalog: the curated entries first (they keep their richer auth
// kinds), then every remaining catalog provider as an API-key entry. Callers
// must not mutate the slice or its elements.
func loginProviderList() []loginProvider {
	return cachedLoginProviders()
}

// curatedLoginName returns the display name of a curated entry, falling back to
// the catalog name and finally the id itself.
func curatedLoginName(id string) string {
	if name, ok := curatedLoginNames[id]; ok {
		return name
	}
	if def := schema.LookupProviderDefByID(id); def != nil && def.Name != "" {
		return def.Name
	}
	if def := schema.LookupProviderDef(schema.Provider(normalizeProviderID(id))); def != nil && def.Name != "" {
		return def.Name
	}
	return id
}

// loginEnvKeys returns the catalog env vars for an entry, including those of
// the credential key it aliases (codex → openai).
func loginEnvKeys(id string) []string {
	keys := models.CatalogEnvKeys(id)
	if alias := normalizeProviderID(id); alias != id {
		keys = append(keys, models.CatalogEnvKeys(alias)...)
	}
	return keys
}

// CompleteArgs provides argument completions for providers and auth kinds.
// prefix is the raw text after "/login:" (e.g. "openai-codex o"). When the
// first token is a known provider, the second token completes to that
// provider's auth kinds.
func (c *LoginCommand) CompleteArgs(ctx core.Context, prefix string) []core.ArgCompletion {
	provider, kindPrefix, completingKind := splitLoginPrefix(prefix)
	if completingKind {
		return completeAuthKinds(provider, kindPrefix)
	}
	var comps []core.ArgCompletion
	for _, p := range loginProviderList() {
		if prefix == "" || strings.HasPrefix(p.ID, prefix) {
			comps = append(comps, core.ArgCompletion{Value: p.ID, Description: loginCompletionDesc(p)})
		}
	}
	return comps
}

// loginCompletionDesc renders the hint shown next to a provider completion:
// the catalog env var to export, or the supported auth kinds when the catalog
// declares no env name.
func loginCompletionDesc(p loginProvider) string {
	if len(p.EnvKeys) > 0 {
		return "API key: " + strings.Join(p.EnvKeys, " or ")
	}
	return strings.Join(p.Kinds, ", ")
}

// splitLoginPrefix splits the raw completion prefix into the provider token and
// the in-progress kind token. completingKind is true once the user has typed a
// provider followed by a space.
func splitLoginPrefix(prefix string) (provider, kindPrefix string, completingKind bool) {
	i := strings.IndexByte(prefix, ' ')
	if i < 0 {
		return prefix, "", false
	}
	return prefix[:i], prefix[i+1:], true
}

// completeAuthKinds returns kind completions for a provider. Codex providers
// additionally expose the explicit oauth:device variant.
func completeAuthKinds(provider, prefix string) []core.ArgCompletion {
	kinds := supportedAuthKinds(normalizeProviderID(provider))
	var comps []core.ArgCompletion
	for _, k := range kinds {
		if prefix == "" || strings.HasPrefix(k, prefix) {
			comps = append(comps, core.ArgCompletion{Value: k, Description: "auth kind"})
		}
		if k == "oauth" && isCodexProvider(normalizeProviderID(provider)) {
			if prefix == "" || strings.HasPrefix("oauth:device", prefix) {
				comps = append(comps, core.ArgCompletion{Value: "oauth:device", Description: "headless device code"})
			}
		}
	}
	return comps
}

// normalizeProviderID maps login aliases onto the canonical auth-store key.
// /login:codex and /login:openai-codex share the "openai" Codex credential.
// "z.ai" is a branding spelling of the same "zai" Coding Plan credential.
// The Start Plan identities are aliases too — by design: the plan backend
// validates the SAME zcode JWT the family's Coding Plan login mints, so both
// entries write one credential (codex→openai precedent). /login:<sp>​:apikey
// therefore lands in the family's API-key slot, exactly like /login:zai:apikey.
func normalizeProviderID(provider string) string {
	switch strings.ToLower(provider) {
	case "codex", "openai-codex":
		return "openai"
	case "z.ai", "zai-coding", "zai-coding-plan", "zai-coding-cn":
		return "zai"
	case "zai-start-plan", "z.ai-start-plan":
		return "zai"
	case "bigmodel-start-plan":
		return "bigmodel"
	default:
		return strings.ToLower(provider)
	}
}

// recoverLoginPanic converts a login panic into an ordinary command error. It
// must be deferred by the goroutine executing the login work: recovery does not
// cross goroutine boundaries.
func recoverLoginPanic(what string, err *error) {
	if r := recover(); r != nil {
		*err = fmt.Errorf("%s panicked: %v", what, r)
	}
}

// Run executes the login command.
func (c *LoginCommand) Run(ctx core.Context, args []string) (err error) {
	defer recoverLoginPanic("login", &err)

	if c.Store == nil {
		return fmt.Errorf("auth store not configured")
	}

	if len(args) == 0 {
		return c.listProviders(ctx)
	}

	provider := normalizeProviderID(args[0])
	if len(args) == 1 {
		return c.listKindsOrStartDefault(ctx, provider, args[0])
	}

	authKind := strings.ToLower(args[1])
	rest := args[2:]

	switch authKind {
	case "apikey":
		return c.handleAPIKey(ctx, provider, rest)
	case "oauth":
		return c.handleOAuth(ctx, provider, rest)
	default:
		// Legacy: /login:<provider>:<token> stored as API key. The token is NOT a
		// keyword: it is passed verbatim (args[1], never the lowercased authKind).
		// Lowercasing it silently corrupted every mixed-case key — a Kimi Code
		// key typed inline ("sk-kimi-XqG0c…") was stored as "sk-kimi-xqg0c…" and
		// every request 401'd while the key was perfectly valid elsewhere.
		return c.handleAPIKey(ctx, provider, []string{args[1]})
	}
}

func (c *LoginCommand) listProviders(ctx uiWriter) error {
	providers := c.Store.Providers()
	if len(providers) > 0 {
		ctx.Writef("Stored providers:\n")
		for _, p := range providers {
			cred, _ := c.Store.Get(p)
			ctx.Writef("  %s (%s%s)\n", p, credentialKindLabel(cred), credentialSizeNote(cred))
		}
		ctx.Writef("\n")
	}
	// Always advertise the available sign-on options so /login doubles as
	// discovery, not only a view of stored credentials. The curated entries
	// (OAuth / device-code) come first; every other catalog provider follows,
	// grouped so the list stays readable.
	ctx.Writef("Available sign-on:\n")
	var catalog []loginProvider
	for _, p := range loginProviderList() {
		if !p.Curated {
			catalog = append(catalog, p)
			continue
		}
		ctx.Writef("  %-14s %s\n", p.ID, strings.Join(p.Kinds, ", "))
	}
	if len(catalog) > 0 {
		ctx.Writef("\nCatalog providers (API key):\n%s\n", wrapProviderIDs(catalog))
		ctx.Writef("Run /login:<provider>:apikey to store the key; the catalog's env var (e.g. %s) is read automatically.\n",
			envHintExample(catalog))
	}
	ctx.Writef("Run /login:<provider>:<kind> to authenticate.\n")
	return nil
}

// wrapProviderIDs renders the catalog provider ids as comma-separated wrapped
// lines so discovering "can I give provider X a key?" stays readable in the
// chat viewport.
func wrapProviderIDs(ps []loginProvider) string {
	const width = 72
	var b strings.Builder
	lineLen := 0
	for i, p := range ps {
		entry := p.ID
		if i > 0 {
			entry = ", " + entry
		}
		if lineLen > 0 && lineLen+len(entry) > width {
			b.WriteString("\n  ")
			lineLen = 2
			entry = p.ID
		}
		b.WriteString(entry)
		lineLen += len(entry)
	}
	return "  " + b.String()
}

// envHintExample returns a concrete env-var example for the catalog section
// hint: the first provider that declares one.
func envHintExample(ps []loginProvider) string {
	for _, p := range ps {
		if len(p.EnvKeys) > 0 {
			return p.EnvKeys[0]
		}
	}
	return "PROVIDER_API_KEY"
}

func (c *LoginCommand) listKindsOrStartDefault(ctx core.Context, provider, display string) error {
	kinds := supportedAuthKinds(provider)
	if len(kinds) == 0 {
		ctx.Writef("Unknown provider %q. Supported auth: apikey.\n", provider)
		return nil
	}
	if len(kinds) == 1 {
		// Default to the only supported kind.
		return c.Run(ctx, []string{provider, kinds[0]})
	}
	// Multi-kind provider: offer an interactive picker when a selector callback
	// is available (pi wizard style); otherwise print the kinds as text.
	if ctx.SelectOptionFunc != nil {
		return c.pickAuthKind(ctx, provider, display, kinds)
	}
	ctx.Writef("Provider %q supports:\n", provider)
	for _, k := range kinds {
		ctx.Writef("  %s\n", k)
	}
	ctx.Writef("Run /login:%s:<kind> to authenticate.\n", provider)
	return nil
}

// pickAuthKind renders a selectable auth-kind menu for a multi-kind provider
// and dispatches the chosen kind into the normal Run path. display is the
// user-typed provider alias shown in the title; provider is the store key.
func (c *LoginCommand) pickAuthKind(ctx core.Context, provider, display string, kinds []string) error {
	items := make([]tui.SelectorItem, 0, len(kinds)+1)
	for _, k := range kinds {
		items = append(items, tui.SelectorItem{
			Value:       k,
			Label:       authKindLabel(k),
			Description: authKindDescription(k, provider),
			// The kinds are a preference order (kinds[0] is the default the selector
			// highlights), not an unordered set: opt out of the selector's
			// alphabetical default (bugs.md B28).
			PreserveOrder: true,
		})
	}
	if isCodexProvider(provider) {
		items = append(items, tui.SelectorItem{
			Value:         "oauth:device",
			Label:         "Sign in with ChatGPT (device code)",
			Description:   "Headless login — paste a code on another device",
			PreserveOrder: true,
		})
	}
	ctx.SelectOption("Sign in to "+display+":", items, kinds[0], func(v string, ok bool) {
		if !ok || v == "" {
			return
		}
		args := []string{provider, v}
		if v == "oauth:device" {
			args = []string{provider, "oauth", "device"}
		}
		// This callback is delivered ON the command loop, so the chosen flow must not
		// run here: every kind except an inline key waits on the user (the codex
		// browser/device selector, the API-key prompt) or on the provider.
		runOffCommandLoop(ctx, "Login to "+display, func() error { return c.Run(ctx, args) })
	})
	return nil
}

// runOffCommandLoop runs a continuation that blocks on the user or on the network on
// a background goroutine, so the TUI command loop stays free to process the input and
// deliver the callbacks that continuation is waiting for (bugs.md B27). Selector
// callbacks are delivered by the command loop itself (internal/app
// wireInteractiveCallbacks → app.apply) and cannot return an error, so failures are
// surfaced as a flash instead.
func runOffCommandLoop(ctx core.Context, what string, run func() error) {
	go func() {
		var err error
		func() {
			defer recoverLoginPanic("login continuation", &err)
			err = run()
		}()
		if err != nil {
			ctx.Flash(fmt.Sprintf("%s failed: %v", what, err))
		}
	}()
}

// credentialKindLabel names the stored credential kind for the /login listing.
func credentialKindLabel(cred auth.Credential) string {
	if cred.Kind == "" {
		return "unknown"
	}
	return string(cred.Kind)
}

// credentialSizeNote renders the stored API key's length, e.g. " 9 chars", or
// "" for OAuth credentials. Only the length is shown — never key material —
// but it is enough to catch the failure where a prompt-time mis-paste stored a
// word instead of a key (a real key is tens of characters; the observed
// accident stored "/provider", 9 of them).
func credentialSizeNote(cred auth.Credential) string {
	if !cred.IsAPIKey() {
		return ""
	}
	return fmt.Sprintf(" %d chars", len(cred.APISecret))
}

func authKindLabel(kind string) string {
	switch kind {
	case "oauth":
		return "Sign in with OAuth (browser)"
	case "apikey":
		return "Use an API key"
	default:
		return kind
	}
}

func authKindDescription(kind, provider string) string {
	switch kind {
	case "oauth":
		return "Browser-based sign-in for " + provider
	case "apikey":
		return "Paste a pre-generated API key"
	default:
		return ""
	}
}

func (c *LoginCommand) handleAPIKey(ctx core.Context, provider string, rest []string) error {
	key := ""
	if len(rest) > 0 {
		key = rest[0]
	} else {
		p := c.resolvePrompter(ctx)
		var ok bool
		key, ok = p.Prompt(fmt.Sprintf("API key for %s", provider), "Paste the API key and press Enter:")
		if !ok {
			ctx.Writef("API key entry cancelled.\n")
			return nil
		}
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("API key cannot be empty")
	}
	if err := c.Store.SetAPIKey(provider, key); err != nil {
		return fmt.Errorf("API key for %s was not stored: %w", provider, err)
	}
	ctx.Writef("Stored API key for %s\n", provider)
	return nil
}

func (c *LoginCommand) handleOAuth(ctx core.Context, provider string, rest []string) error {
	// Explicit device-code variant: /login:<provider>:oauth:device
	if len(rest) > 0 && strings.EqualFold(rest[0], "device") {
		return c.runOAuthFlow(ctx, provider, c.deviceFlow(provider))
	}
	if len(rest) > 0 {
		return fmt.Errorf("unknown oauth variant %q (supported: device)", rest[0])
	}

	flow := c.resolveFlowFactory()(provider)
	if flow == nil {
		return fmt.Errorf("provider %q does not support OAuth", provider)
	}

	// Codex/OpenAI offers browser (default) and device-code login methods,
	// mirroring pi's method selection prompt.
	if isCodexProvider(provider) {
		method, err := c.selectCodexMethod(ctx)
		if err != nil {
			return err
		}
		if method == codexMethodDevice {
			flow = c.deviceFlow(provider)
		}
	}
	return c.runOAuthFlow(ctx, provider, flow)
}

// codex login method identifiers.
const (
	codexMethodBrowser = "browser"
	codexMethodDevice  = "device"
)

func isCodexProvider(provider string) bool {
	switch provider {
	case "codex", "openai", "openai-codex":
		return true
	default:
		return false
	}
}

// codexMethodSelectorItems renders the browser-vs-device choice as a
// navigable list, mirroring pi's showAuthSelect option list (arrow-key
// navigate, enter to pick, esc cancels → default).
func codexMethodSelectorItems() []tui.SelectorItem {
	return []tui.SelectorItem{
		{
			Value:         codexMethodBrowser,
			Label:         "Sign in with browser",
			Description:   "Opens a browser tab; paste the redirect URL if the callback is missed",
			PreserveOrder: true,
		},
		{
			Value:         codexMethodDevice,
			Label:         "Use a device code",
			Description:   "Headless login — paste a code shown here on another device",
			PreserveOrder: true,
		},
	}
}

// selectCodexMethod asks the user to pick browser vs device-code login. In a
// live TUI (SelectOptionFunc wired) the choice is a navigable option list
// (Pi showAuthSelect style), not a free-text prompt; headless falls back to
// the text prompter. A nil/cancelled prompt defaults to browser (the common
// case) so scripted flows keep working.
//
// This BLOCKS on the selection result, so its caller must not be the TUI command
// loop: production delivers the selector callback from that loop (app.apply), so
// parking there would make the choice it waits for undeliverable (bugs.md B27).
// Both callers satisfy that — `handleOAuth` runs off-loop for `/login:<p>:oauth`
// (core.AsyncCommand) and the auth-kind picker dispatches through
// runOffCommandLoop — while the sibling goroutine spawned by the SelectOptionFunc
// wiring ("returns immediately, delivers later") fills the result channel.
func (c *LoginCommand) selectCodexMethod(ctx core.Context) (string, error) {
	if ctx.SelectOptionFunc != nil {
		type result struct {
			v  string
			ok bool
		}
		resCh := make(chan result, 1)
		ctx.SelectOption("OpenAI Codex login method", codexMethodSelectorItems(), codexMethodBrowser,
			func(v string, ok bool) { resCh <- result{v, ok} })
		r := <-resCh
		if !r.ok || r.v == "" {
			return codexMethodBrowser, nil
		}
		return r.v, nil
	}
	p := c.resolvePrompter(ctx)
	choice, ok := p.Prompt(
		"OpenAI Codex login method",
		"Select login method — 'browser' (default) or 'device' (headless):",
	)
	if !ok || strings.TrimSpace(choice) == "" {
		return codexMethodBrowser, nil
	}
	switch strings.ToLower(strings.TrimSpace(choice)) {
	case codexMethodBrowser:
		return codexMethodBrowser, nil
	case codexMethodDevice, "device_code":
		return codexMethodDevice, nil
	default:
		return "", fmt.Errorf("unknown login method %q (browser|device)", choice)
	}
}

// deviceFlow returns the device-code flow for the provider, honouring test
// injection via flowFactory.
func (c *LoginCommand) deviceFlow(provider string) oauthFlow {
	if c.flowFactory != nil {
		return c.flowFactory(provider)
	}
	switch {
	case isCodexProvider(provider):
		return &codexDeviceFlow{login: oauth.LoginCodexDevice, loginUI: oauth.LoginCodexDeviceUI}
	case provider == "copilot" || provider == "github":
		return &deviceCodeFlow{provider: oauth.NewGitHubCopilotOAuth()}
	default:
		return nil
	}
}

// runOAuthFlow executes the flow and persists the resulting tokens.
//
// The flow is blocking — it waits for a browser callback or device-code poll.
// In a live TUI (EventBus wired) it must run on a background goroutine so it
// does not freeze the UI. Because the originating command has already
// returned by the time the flow emits its auth URL / device code, those
// progress lines must NOT go to the command's OutputBuffer (echoed only at
// command end — i.e. never); they are posted live to the chat viewport via
// ctx.WriteSystem. The result is delivered via ctx.Flash. Headless (no
// EventBus — tests, scripts) runs synchronously with the normal Writef
// (OutputBuffer) writer so the caller observes output/completion directly.
func (c *LoginCommand) runOAuthFlow(ctx core.Context, provider string, flow oauthFlow) error {
	if flow == nil {
		return fmt.Errorf("provider %q does not support OAuth", provider)
	}
	if ctx.EventBus == nil {
		return c.runOAuthFlowSync(ctx, provider, flow, ctx)
	}
	go func() {
		var err error
		func() {
			defer recoverLoginPanic("oauth flow", &err)
			err = c.runOAuthFlowSync(ctx, provider, flow, liveOAuthWriter{ctx: ctx})
		}()
		if err != nil {
			ctx.Flash(fmt.Sprintf("OAuth login for %s failed: %v", provider, err))
		}
	}()
	return nil
}

// liveOAuthWriter routes flow output to the chat viewport as preformatted
// system messages (preserving OSC-8 hyperlinks) so the auth URL / device code
// appear live while the async flow is parked. It satisfies uiWriter.
type liveOAuthWriter struct{ ctx core.Context }

func (w liveOAuthWriter) Writef(format string, args ...any) {
	w.ctx.WriteSystem(fmt.Sprintf(format, args...), true)
}

// runOAuthFlowSync runs the flow to completion and persists the tokens. out is
// the writer the flow uses for its progress output (live chat writer when
// async, the command's Writef when synchronous).
func (c *LoginCommand) runOAuthFlowSync(ctx core.Context, provider string, flow oauthFlow, out uiWriter) error {
	out.Writef("Starting OAuth login for %s...\n", provider)
	tokens, err := flow.Run(context.Background(), out, c.resolvePrompter(ctx))
	if err != nil {
		return fmt.Errorf("oauth flow: %w", err)
	}
	if err := c.Store.SetOAuth(provider, tokens); err != nil {
		return fmt.Errorf("store oauth tokens: %w", err)
	}
	out.Writef("OAuth login for %s succeeded.\n", provider)
	return nil
}

func (c *LoginCommand) resolvePrompter(ctx core.Context) prompter {
	if c.prompter != nil {
		return c.prompter
	}
	return &clarifier{ctx: &ctx}
}

// supportedAuthKinds returns the supported authentication kinds for a provider.
// Unknown providers default to API key only.
func supportedAuthKinds(provider string) []string {
	switch provider {
	case "copilot", "github":
		return []string{"oauth"}
	case "codex", "openai", "openai-codex":
		return []string{"apikey", "oauth"}
	case "zai", "z.ai", "bigmodel":
		// The Coding Plan families accept BOTH: the API key drives inference
		// and the consumption quota, the OAuth login mints the second credential
		// the Coding Plan RESET surface needs (a plain API key can never
		// authenticate there). They are independent, so both kinds are offered.
		return []string{"apikey", "oauth"}
	case "anthropic":
		return []string{"apikey"}
	case "kimi":
		return []string{"apikey"}
	default:
		return []string{"apikey"}
	}
}

// resolveFlowFactory returns the OAuth flow factory, overridable in tests.
func (c *LoginCommand) resolveFlowFactory() func(string) oauthFlow {
	if c.flowFactory != nil {
		return c.flowFactory
	}
	return c.newOAuthFlow
}

func (c *LoginCommand) newOAuthFlow(provider string) oauthFlow {
	switch provider {
	case "copilot", "github":
		return &deviceCodeFlow{provider: oauth.NewGitHubCopilotOAuth()}
	case "codex", "openai":
		// Default to the browser login; the device-code variant is selected by
		// the explicit ":device" suffix in handleOAuth.
		return &codexBrowserFlow{login: oauth.LoginCodexBrowser, loginUI: oauth.LoginCodexBrowserUI}
	case "zai":
		return &zaiBrowserFlow{
			login: oauth.LoginZai,
			loginUI: func(ctx context.Context, ui oauth.ZaiUIOpts) (*oauth.Tokens, error) {
				return oauth.LoginZaiUI(ctx, ui)
			},
		}
	case "bigmodel":
		// The CN family shares the broker but mints its business token on
		// open.bigmodel.cn, so it gets its own entry rather than a parameter.
		return &zaiBrowserFlow{
			login: oauth.LoginBigModel,
			loginUI: func(ctx context.Context, ui oauth.ZaiUIOpts) (*oauth.Tokens, error) {
				return oauth.LoginBigModelUI(ctx, ui)
			},
		}
	default:
		return nil
	}
}

// zaiBrowserFlow wraps the z.ai / BigModel Coding Plan OAuth login.
//
// Unlike the Codex flow there is NO local callback listener: the flow opens a
// broker transaction, hands the user a URL, and polls until the browser
// authorization lands. That is what makes it work over SSH/headless, where a
// localhost redirect could never come back — the same reason ZCode ships a
// dedicated CLI flow rather than reusing its desktop deep-link one.
type zaiBrowserFlow struct {
	login   func(ctx context.Context) (*oauth.Tokens, error)
	loginUI func(ctx context.Context, ui oauth.ZaiUIOpts) (*oauth.Tokens, error)
}

func (f *zaiBrowserFlow) Run(ctx context.Context, w uiWriter, _ prompter) (*oauth.Tokens, error) {
	if f.loginUI != nil && w != nil {
		opts := oauth.ZaiUIOpts{}
		opts.NotifyURL = func(u string) {
			w.Writef("Open this URL to sign in to your z.ai Coding Plan:\n%s\n(%s)\nWaiting for authorization...\n",
				ansi.Hyperlink(u, u), clickHint(u))
		}
		bridge := plugins.NewBrowserBridge()
		opts.OpenURL = func(u string) { _ = bridge.OpenURL(u) }
		return f.loginUI(ctx, opts)
	}
	return f.login(ctx)
}

// codexBrowserFlow wraps the oauth package browser login so the command layer
// can substitute a fake in tests via LoginCommand.flowFactory. When running
// against a real TUI it bridges the auth URL and manual-code prompt into the
// host UI via CodexUIOpts.
type codexBrowserFlow struct {
	login func(ctx context.Context) (*oauth.Tokens, error)
	// loginUI, when set, is the UI-bridged variant preferred in a TUI context.
	loginUI func(ctx context.Context, ui oauth.CodexUIOpts) (*oauth.Tokens, error)
}

func (f *codexBrowserFlow) Run(ctx context.Context, w uiWriter, p prompter) (*oauth.Tokens, error) {
	if f.loginUI != nil {
		return f.loginUI(ctx, codexUIFromWriter(w, p))
	}
	return f.login(ctx)
}

// codexDeviceFlow wraps the oauth package device-code login.
type codexDeviceFlow struct {
	login   func(ctx context.Context) (*oauth.Tokens, error)
	loginUI func(ctx context.Context, ui oauth.CodexUIOpts) (*oauth.Tokens, error)
}

func (f *codexDeviceFlow) Run(ctx context.Context, w uiWriter, p prompter) (*oauth.Tokens, error) {
	if f.loginUI != nil {
		return f.loginUI(ctx, codexUIFromWriter(w, p))
	}
	return f.login(ctx)
}

// codexUIFromWriter builds CodexUIOpts that surface the auth URL / device code
// through the command's writer and the manual-paste prompt through the
// prompter, mirroring Pi's login dialog:
//   - the authorization URL is an OSC-8 clickable hyperlink with a dim
//     "Ctrl/Cmd+click to open" hint, and the browser is auto-opened
//     (best-effort — failures fall back to the printed link),
//   - the device flow shows the verification URL as a hyperlink plus a
//     prominent "Enter code: <userCode>" line and a waiting message,
//   - the manual-paste prompt advertises "(esc to cancel, enter to submit)".
//
// A nil prompter disables the manual-paste fallback.
func codexUIFromWriter(w uiWriter, p prompter) oauth.CodexUIOpts {
	opts := oauth.CodexUIOpts{}
	if w != nil {
		// Each notification is a single multi-line message so it renders as
		// ONE chat panel (Pi login-dialog style), not one box per line.
		opts.NotifyURL = func(u string) {
			w.Writef("Open this URL to sign in:\n%s\n(%s — browser opened automatically)\n",
				ansi.Hyperlink(u, u), clickHint(u))
		}
		opts.NotifyDevice = func(a oauth.CodexDeviceAuth) {
			w.Writef("Open %s\n(%s)\nEnter code: %s\nWaiting for authentication...\n",
				ansi.Hyperlink(oauth.CodexDeviceVerificationURI, oauth.CodexDeviceVerificationURI),
				clickHint(oauth.CodexDeviceVerificationURI),
				a.UserCode)
		}
		// Auto-open the browser (pi showAuth behavior). Best-effort: the
		// printed hyperlink remains as the manual fallback on failure.
		bridge := plugins.NewBrowserBridge()
		opts.OpenURL = func(u string) { _ = bridge.OpenURL(u) }
	}
	if p != nil {
		opts.PromptManualCode = func() (string, bool) {
			return p.Prompt("Paste authorization code",
				"Paste the redirect URL or code and press Enter (esc to cancel, enter to submit):")
		}
	}
	return opts
}

// clickHint renders the platform-appropriate "click to open" hint as a dim
// clickable hyperlink (pi showAuth/showDeviceCode style).
func clickHint(u string) string {
	hint := "Ctrl+click to open"
	if runtime.GOOS == "darwin" {
		hint = "Cmd+click to open"
	}
	return ansi.Hyperlink(u, hint)
}

// deviceCodeFlow performs GitHub's device-code OAuth flow.
type deviceCodeFlow struct {
	provider *oauth.GitHubCopilotOAuth
}

func (f *deviceCodeFlow) Run(ctx context.Context, writer uiWriter, _ prompter) (*oauth.Tokens, error) {
	resp, err := f.provider.RequestDeviceCode(ctx)
	if err != nil {
		return nil, fmt.Errorf("request device code: %w", err)
	}
	writer.Writef("Open %s and enter code: %s\n", resp.VerificationURI, resp.UserCode)
	writer.Writef("Waiting for authorization...\n")

	tokens, err := f.provider.PollForToken(ctx, resp.DeviceCode, resp.Interval)
	if err != nil {
		return nil, fmt.Errorf("poll token: %w", err)
	}
	return tokens, nil
}
