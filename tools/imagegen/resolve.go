// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package imagegen implements the generate_image tool: prompt in, one or more
// raster files out.
//
// The package is deliberately the only config-aware layer in the feature. Below
// it, provider/images owns the config-free protocol registry (ImageProvider,
// detectors, parameter domains) and each provider package owns one wire codec.
// Above it, the agent loop sees a Tool like any other. So this package's job is
// exactly the translation config → endpoint → codec → files, and nothing else
// (§3, specs/image-generation-plan.md).
package imagegen

import (
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// Credential is the wire credential for one provider. Whether it came from the
// config file, an environment variable or a refreshed OAuth token is not this
// package's business, which is why it arrives as an interface (§6.1 condition 3).
type Credential struct {
	// APIKey is the bearer/key value; empty means no credential.
	APIKey string
	// AccountID is the account the credential belongs to, when the host
	// authenticates a subscription rather than a plain key: the ChatGPT account
	// id for a Codex OAuth token. Empty means the key-only contract.
	AccountID string
	// Headers are additional auth-bearing headers a host needs on top of the
	// bearer. They are applied last, so they win over the protocol defaults.
	Headers map[string]string
}

// Credentials resolves the credential for a configured provider id.
//
// This is the one seam the app must fill: the tool cannot read the auth store,
// and it must not learn how OAuth refresh works. A resolver returns ok=false for
// "no credential", which is what makes the gate report a missing credential
// instead of failing at request time.
type Credentials interface {
	Resolve(providerID string) (Credential, bool)
}

// CredentialsFunc adapts a function to Credentials.
type CredentialsFunc func(providerID string) (Credential, bool)

// Resolve implements Credentials.
func (f CredentialsFunc) Resolve(providerID string) (Credential, bool) { return f(providerID) }

// Skip is one refused provider and the reason its models are not offered.
type Skip struct {
	Provider string
	Reason   string
}

// ModelSet is the evaluated, ordered set of models the tool may use (§10.1).
type ModelSet struct {
	// Refs is the servable set in priority order; entry 0 is the default.
	Refs []schema.ImageModelRef
	// Skipped records why an image-capable provider contributed nothing, so a
	// missing entry is never a mystery.
	Skipped []Skip
	// Disabled is the parsed disable list that was applied last.
	Disabled []images.DisablePattern
	// Explicit is true when the set came from `models` rather than detection.
	Explicit bool
	// Fallback is true when the set came from route defaults because everything
	// else was empty (§10.3).
	Fallback bool
}

// Empty reports whether no model may be selected.
func (s ModelSet) Empty() bool { return len(s.Refs) == 0 }

// Default returns the default ref, if the set is non-empty.
func (s ModelSet) Default() (schema.ImageModelRef, bool) {
	if len(s.Refs) == 0 {
		return schema.ImageModelRef{}, false
	}
	return s.Refs[0], true
}

// Find resolves a model argument: an exact "provider/model" ref, or a bare model
// id that is unique in the set (§10.4). Ambiguity is an error, not a guess.
func (s ModelSet) Find(model string) (schema.ImageModelRef, bool, error) {
	name := strings.TrimSpace(model)
	if name == "" {
		ref, ok := s.Default()
		return ref, ok, nil
	}
	if strings.Contains(name, "/") {
		for _, ref := range s.Refs {
			if refNames(ref) == name {
				return ref, true, nil
			}
		}
		return schema.ImageModelRef{}, false, nil
	}
	matches := s.byBareModel(name)
	switch len(matches) {
	case 1:
		return matches[0], true, nil
	case 0:
		return schema.ImageModelRef{}, false, nil
	default:
		return schema.ImageModelRef{}, false, fmt.Errorf("model %q is ambiguous, use one of: %s", name, joinRefs(matches))
	}
}

// byBareModel collects the refs whose model id equals name.
func (s ModelSet) byBareModel(name string) []schema.ImageModelRef {
	var matches []schema.ImageModelRef
	for _, ref := range s.Refs {
		if ref.Model == name {
			matches = append(matches, ref)
		}
	}
	return matches
}

// Candidates returns the ordered attempt list for a request: the resolved ref
// first, then every other ref in the set in priority order, never the same ref
// twice. It turns "the provider refused the call" into "try the next model the
// user allowed" — the set IS the user's allow-list, so every candidate is one
// they configured (§10.1).
func (s ModelSet) Candidates(ref schema.ImageModelRef) []schema.ImageModelRef {
	out := make([]schema.ImageModelRef, 0, len(s.Refs)+1)
	out = append(out, ref)
	chosen := refNames(ref)
	for _, candidate := range s.Refs {
		if refNames(candidate) != chosen {
			out = append(out, candidate)
		}
	}
	return out
}

// Names lists the refs as the user writes them, for the schema enum.
func (s ModelSet) Names() []string {
	names := make([]string, 0, len(s.Refs))
	for _, ref := range s.Refs {
		names = append(names, refNames(ref))
	}
	return names
}

// refNames renders one ref the way config spells it.
func refNames(ref schema.ImageModelRef) string {
	if ref.Provider == "" {
		return ref.Model
	}
	return ref.Provider + "/" + ref.Model
}

// joinRefs renders refs for an error message, in a stable order.
func joinRefs(refs []schema.ImageModelRef) string {
	names := make([]string, 0, len(refs))
	for _, ref := range refs {
		names = append(names, refNames(ref))
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// imageProvider is one configured provider plus the image routes it serves. The
// base URL rides here because a route describes a protocol, not a host: the same
// route can be served by api.openai.com or by any compatible gateway.
type imageProvider struct {
	id       string
	endpoint string
	routes   []images.ImageRoute
	// models are the ids the provider is configured with. A hosted route (§10.2
	// rule 3) names no default model because the provider's own chat model renders
	// the image, so its set is exactly these ids.
	models []string
}

// Evaluate resolves the model set and the gate reasons together (§6.1, §10.1).
//
// It is config-only on purpose: no network, no catalog lookup. That is what makes
// it cheap enough to run on every config reload and stable across chat-model
// switches, and it is why discovery lives in Discover instead of here.
func Evaluate(cfg *config.Config, creds Credentials) Evaluation {
	evaluation := Evaluation{}
	if cfg == nil {
		evaluation.Reasons = append(evaluation.Reasons, "no configuration is loaded")
		return evaluation
	}
	candidates := imageProviders(cfg)
	if len(candidates) == 0 {
		evaluation.Reasons = append(evaluation.Reasons, noProviderReason())
		return evaluation
	}
	evaluation.ImageCapable = candidateIDs(candidates)
	evaluation.Set = evaluateSet(cfg, creds, candidates)
	evaluation.Reasons = append(evaluation.Reasons, setReasons(evaluation.Set)...)
	return evaluation
}

// Evaluation is the full result of resolving the model set for the current
// config, so the tool listing can explain rejections without re-walking config.
type Evaluation struct {
	// Set is the selectable model set.
	Set ModelSet
	// Reasons explains why the gate is closed, first one being the headline.
	// Empty means the tool is available.
	Reasons []string
	// ImageCapable lists the provider ids that can serve images.
	ImageCapable []string
}

// Reason returns the first blocking reason, or "".
func (e Evaluation) Reason() string {
	if len(e.Reasons) == 0 {
		return ""
	}
	return e.Reasons[0]
}

// ImageGenAvailable is the single source of truth for the tool gate (§6.1). It
// takes no active model: the chat model is not an input to whether this tool
// exists. The string is the reason the user sees when the gate is closed,
// phrased as the config change that would open it.
func ImageGenAvailable(cfg *config.Config, creds Credentials) (bool, string) {
	if cfg == nil {
		return false, "no configuration is loaded"
	}
	if !cfg.Tools.ImageGeneration.ImageGenEnabled() {
		return false, "tools.image_generation.enabled is false"
	}
	evaluation := Evaluate(cfg, creds)
	if reason := evaluation.Reason(); reason != "" {
		return false, reason
	}
	return true, ""
}

// ImageCapableProviders lists, in stable order, the configured provider ids that
// can serve images. It is config-only — no credential, no network — so a config
// surface can show which providers the discovery walk would visit without paying
// for a resolution it does not own (§6.1 condition 3 belongs to the host).
func ImageCapableProviders(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	return candidateIDs(imageProviders(cfg))
}

// providerRoutes resolves every configured provider's image routes.
func imageProviders(cfg *config.Config) []imageProvider {
	var out []imageProvider
	for _, provider := range cfg.Providers {
		routes := images.DetectRoutes(images.ProviderSignature{
			Name:     provider.ID,
			API:      provider.API,
			Endpoint: providerEndpoint(provider),
		})
		if len(routes) == 0 {
			continue
		}
		out = append(out, imageProvider{
			id:       provider.ID,
			endpoint: providerEndpoint(provider),
			routes:   routes,
			models:   configuredModelIDs(cfg, provider.ID),
		})
	}
	return out
}

// configuredModelIDs lists the ids a provider is configured with, in config order
// and deduplicated. They are the model set of a hosted image route (§10.2 rule 3):
// the account's chat model is what generates, so every configured model is a valid
// choice for the call.
func configuredModelIDs(cfg *config.Config, providerID string) []string {
	seen := make(map[string]bool, len(cfg.Models))
	out := make([]string, 0, len(cfg.Models))
	for _, model := range cfg.Models {
		if model.ProviderID != providerID {
			continue
		}
		id := strings.TrimSpace(model.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// routeModels lists the model ids one route serves. A route that names a default
// model is a fixed endpoint and serves exactly that id; a hosted route names none,
// so it serves every model the provider is configured with, in config order.
func routeModels(provider imageProvider, route images.ImageRoute) []string {
	if route.DefaultModel != "" {
		return []string{route.DefaultModel}
	}
	return provider.models
}

// providerEndpoint is the base URL a provider is configured with.
func providerEndpoint(provider config.ProviderConfig) string {
	if provider.BaseURL != "" {
		return provider.BaseURL
	}
	return provider.Endpoint
}

// candidateIDs lists the ids that can serve images, sorted for stable output.
func candidateIDs(candidates []imageProvider) []string {
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.id)
	}
	sort.Strings(ids)
	return ids
}

// noProviderReason names the fix for the most common closed gate (§6.1 cond. 2).
func noProviderReason() string {
	apis := images.ImageAPIs()
	names := make([]string, len(apis))
	for i, api := range apis {
		names[i] = string(api)
	}
	return fmt.Sprintf("no configured provider can serve images (add one with api: %s)", strings.Join(names, " | "))
}

// evaluateSet applies the documented order: explicit list, else the routes'
// default models, then the disable list last, then the default fallback (§10.1).
//
// Every branch ends with the credential filter, because gate condition 3 (§6.1) is
// about the provider that will actually be called: offering a ref whose provider has
// no reachable credential only moves the failure to request time, after the user has
// written the prompt.
func evaluateSet(cfg *config.Config, creds Credentials, candidates []imageProvider) ModelSet {
	ig := cfg.Tools.ImageGeneration
	disabled, _ := ig.ParseDisabledModels()
	set := ModelSet{Disabled: disabled}
	if refs, err := ig.ParseModelRefs(); err == nil && len(refs) > 0 {
		set.Explicit = true
		set.Refs = subtractDisabled(configuredRefs(refs, candidates), disabled)
		set.Refs, set.Skipped = requireCredentials(creds, set.Refs, set.Skipped)
		return set
	}
	if !ig.AutoDetectOrDefault() {
		return set
	}
	set.Refs, set.Skipped = detectedRefs(creds, candidates)
	set.Refs = subtractDisabled(set.Refs, disabled)
	if set.Empty() {
		set.Refs = defaultRefs(candidates, disabled)
		set.Refs, set.Skipped = requireCredentials(creds, set.Refs, set.Skipped)
		set.Fallback = len(set.Refs) > 0
	}
	return set
}

// requireCredentials drops the refs of every provider whose credential does not
// resolve, recording one skip per provider so the closed gate names the provider that
// needs a key rather than "no model available".
func requireCredentials(creds Credentials, refs []schema.ImageModelRef, skips []Skip) ([]schema.ImageModelRef, []Skip) {
	if len(refs) == 0 {
		return refs, skips
	}
	resolved := make(map[string]bool, len(refs))
	kept := make([]schema.ImageModelRef, 0, len(refs))
	for _, ref := range refs {
		ok, known := resolved[ref.Provider]
		if !known {
			_, ok = credentialFor(creds, ref.Provider)
			resolved[ref.Provider] = ok
			if !ok {
				skips = append(skips, Skip{Provider: ref.Provider, Reason: noCredentialReason(ref.Provider)})
			}
		}
		if ok {
			kept = append(kept, ref)
		}
	}
	markDefault(kept)
	return kept, skips
}

// noCredentialReason is the closed-gate wording for gate condition 3 (§6.1), phrased as
// the change that opens it.
func noCredentialReason(providerID string) string {
	return fmt.Sprintf("provider %q can serve images but has no credential (set providers.%s.api_key or log in)",
		providerID, providerID)
}

// configuredRefs maps the configured list onto known routes, keeping the user's
// order. A ref whose route is unknown stays in the set: the host is the authority
// on its own model ids, and a 404 names the ref (§10.4 rule 3).
func configuredRefs(configured []images.ModelRefSpec, candidates []imageProvider) []schema.ImageModelRef {
	out := make([]schema.ImageModelRef, 0, len(configured))
	for _, spec := range configured {
		out = append(out, schema.ImageModelRef{
			Provider: spec.Provider,
			Model:    spec.Model,
			API:      apiFor(candidates, spec.Provider),
		})
	}
	return out
}

// routeFor finds a provider's routes.
func routeFor(candidates []imageProvider, providerID string) []images.ImageRoute {
	for _, candidate := range candidates {
		if candidate.id == providerID {
			return candidate.routes
		}
	}
	return nil
}

// apiFor is the route an unqualified ref is assumed to use: the first route the
// provider serves. A ref whose route stays unknown is still offered — the host is
// the authority on its own model ids, and its 404 names the ref (§10.4 rule 3).
func apiFor(candidates []imageProvider, providerID string) schema.Api {
	routes := routeFor(candidates, providerID)
	if len(routes) == 0 {
		return ""
	}
	return routes[0].API
}

// detectedRefs lists the refs of every candidate whose credential resolves.
// Discovery is not consulted here (it needs the network), so the ids come from the
// route: a fixed route contributes its default model, a hosted route every model the
// provider is configured with (§10.2 rule 3). Discover replaces them when a caller
// can afford a round trip (§10.2).
func detectedRefs(creds Credentials, candidates []imageProvider) ([]schema.ImageModelRef, []Skip) {
	var refs []schema.ImageModelRef
	var skips []Skip
	for _, candidate := range candidates {
		if _, ok := credentialFor(creds, candidate.id); !ok {
			skips = append(skips, Skip{Provider: candidate.id, Reason: noCredentialReason(candidate.id)})
			continue
		}
		skips = append(skips, routeRefs(&refs, candidate)...)
	}
	markDefault(refs)
	return refs, skips
}

// routeRefs appends every model one provider's routes serve, returning the skips for
// routes that could offer nothing.
func routeRefs(refs *[]schema.ImageModelRef, candidate imageProvider) []Skip {
	var skips []Skip
	for _, route := range candidate.routes {
		models := routeModels(candidate, route)
		if len(models) == 0 {
			skips = append(skips, Skip{Provider: candidate.id, Reason: noModelsReason(candidate.id)})
			continue
		}
		for _, model := range models {
			*refs = append(*refs, schema.ImageModelRef{
				Provider: candidate.id,
				Model:    model,
				API:      route.API,
			})
		}
	}
	return skips
}

// noModelsReason is the closed-gate wording for a hosted route on a provider the user
// never listed a model on: the account can generate, but there is no model id to send.
func noModelsReason(providerID string) string {
	return fmt.Sprintf("provider %q generates images with its own chat model but has no models configured (add models: to providers.%s)",
		providerID, providerID)
}

// markDefault flags the first ref as the default and clears the rest.
func markDefault(refs []schema.ImageModelRef) {
	for i := range refs {
		refs[i].Default = i == 0
	}
}

// credentialFor resolves the credential, tolerating a nil resolver so the gate
// degrades to "no credential" instead of panicking.
func credentialFor(creds Credentials, providerID string) (Credential, bool) {
	if creds == nil {
		return Credential{}, false
	}
	return creds.Resolve(providerID)
}

// subtractDisabled applies the disable list last, so an explicit off always wins
// even over an explicit allow entry (§10.1 step 4).
func subtractDisabled(refs []schema.ImageModelRef, disabled []images.DisablePattern) []schema.ImageModelRef {
	if len(disabled) == 0 {
		return refs
	}
	kept := make([]schema.ImageModelRef, 0, len(refs))
	for _, ref := range refs {
		spec := images.ModelRefSpec{Provider: ref.Provider, Model: ref.Model}
		if images.AnyMatches(disabled, spec) {
			continue
		}
		kept = append(kept, ref)
	}
	markDefault(kept)
	return kept
}

// defaultRefs is the "nothing is configured" fallback: each route's model set, minus
// anything disabled (§10.3). A provider with no credential and no listing is described
// as an explicit model still works, so this is a last resort, not a gate.
func defaultRefs(candidates []imageProvider, disabled []images.DisablePattern) []schema.ImageModelRef {
	var refs []schema.ImageModelRef
	for _, candidate := range candidates {
		for _, route := range candidate.routes {
			for _, model := range routeModels(candidate, route) {
				spec := images.ModelRefSpec{Provider: candidate.id, Model: model}
				if images.AnyMatches(disabled, spec) {
					continue
				}
				refs = append(refs, schema.ImageModelRef{
					Provider: candidate.id,
					Model:    model,
					API:      route.API,
				})
			}
		}
	}
	markDefault(refs)
	return refs
}

// setReasons turns an empty final set into the config-shaped reason (§6.1).
func setReasons(set ModelSet) []string {
	if !set.Empty() {
		return nil
	}
	if len(set.Disabled) > 0 {
		return []string{"every image model is disabled by tools.image_generation.disabled_models"}
	}
	reasons := make([]string, 0, len(set.Skipped))
	for _, skip := range set.Skipped {
		reasons = append(reasons, skip.Reason)
	}
	if len(reasons) > 0 {
		return reasons
	}
	return []string{"no image model is available (set tools.image_generation.models or add a credential)"}
}

// BaseURLFor resolves the endpoint a ref's codec posts to, applying the per
// protocol base-URL rule. A Codex account needs the "/codex" segment that a plain
// OpenAI account must not get (§7.5).
func BaseURLFor(ref schema.ImageModelRef, provider config.ProviderConfig) string {
	base := providerEndpoint(provider)
	if ref.API == schema.ApiOpenAIResponsesImages {
		return schema.ResponsesBaseURL(base, isCodexEndpoint(base))
	}
	return strings.TrimRight(base, "/")
}

// isCodexEndpoint reports whether the base URL belongs to the ChatGPT/Codex
// transport, the only host family that serves the Responses API under "/codex".
func isCodexEndpoint(base string) bool {
	parsed, err := url.Parse(base)
	if err != nil {
		return false
	}
	return strings.HasSuffix(parsed.Host, "chatgpt.com")
}

// EndpointFor builds the provider endpoint for one ref: the config-aware half of
// the boundary. Everything a codec needs crosses as data, so the provider layer
// never sees a config type (§3).
func EndpointFor(cfg *config.Config, ref schema.ImageModelRef, creds Credentials) (images.ImageEndpoint, error) {
	if cfg == nil {
		return images.ImageEndpoint{}, fmt.Errorf("no configuration is loaded")
	}
	provider, found := findProvider(cfg, ref.Provider)
	if !found {
		return images.ImageEndpoint{}, fmt.Errorf("provider %q is not configured", ref.Provider)
	}
	credential, ok := credentialFor(creds, ref.Provider)
	if !ok {
		return images.ImageEndpoint{}, fmt.Errorf("provider %q has no credential", ref.Provider)
	}
	return images.ImageEndpoint{
		Provider: ref.Provider,
		BaseURL:  BaseURLFor(ref, provider),
		APIKey:   credential.APIKey,
		Auth:     images.AuthSchemeFor(ref.API),
		Headers:  endpointHeaders(credential, provider),
		Timeout:  cfg.Tools.ImageGeneration.Timeout(),
		Options:  imageOptions(provider),
		// The input cap is the user's, not a constant buried in a codec (§5.1).
		MaxInputBytes: cfg.Tools.ImageGeneration.MaxInputBytesOrDefault(),
	}, nil
}

// endpointHeaders assembles every request header one endpoint needs, in the order
// each layer is allowed to override the last:
//
//	the provider's configured `headers:` block  (a custom host's own auth)
//	the credential's headers                    (resolved auth extras)
//	the protocol's identity headers             (Codex account id, beta flag)
//
// The last group is filled in only where nothing else claimed the name, so a user
// who spelled a header out in config keeps their value: the point of the block is
// to describe hosts this code has never seen. It is also gated on the credential
// carrying an account id — that is what distinguishes a subscription credential from
// a plain API key, and only the subscription transport wants the Codex identity.
func endpointHeaders(credential Credential, provider config.ProviderConfig) map[string]string {
	headers := make(map[string]string, len(provider.Headers)+len(credential.Headers)+4)
	for key, value := range provider.Headers {
		headers[key] = value
	}
	for key, value := range credential.Headers {
		headers[key] = value
	}
	if credential.AccountID != "" {
		for key, value := range schema.CodexIdentityHeaders(credential.AccountID) {
			if _, claimed := headers[key]; !claimed {
				headers[key] = value
			}
		}
	}
	if len(headers) == 0 {
		return nil
	}
	return headers
}

// imageOptions carries the per-provider option overrides the codecs read (the
// input-mode switch of §7.2, for instance). They come from the provider's `extra`
// block, so a host quirk needs no code change.
func imageOptions(provider config.ProviderConfig) map[string]string {
	options := map[string]string{}
	for key, value := range provider.Extra {
		text, ok := value.(string)
		if !ok {
			continue
		}
		options[key] = text
	}
	return options
}

// findProvider looks a provider up by id.
func findProvider(cfg *config.Config, id string) (config.ProviderConfig, bool) {
	for _, provider := range cfg.Providers {
		if provider.ID == id {
			return provider, true
		}
	}
	return config.ProviderConfig{}, false
}
