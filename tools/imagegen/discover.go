// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"context"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// discoveryTimeout bounds the whole discovery round trip. Discovery is an
// enrichment: it may be slow, but it may not delay a tool listing or an actual
// render, and its failure must never fail the call (§10.2).
const discoveryTimeout = 5 * time.Second

// Discover replaces the detected set's default-model entries with the models the
// host actually lists (§10.2). It is deliberately separate from Evaluate, which
// must stay network-free: the gate runs on every config reload, discovery runs
// once per tool listing at most.
//
// Every failure degrades: a host that does not answer, a route with no source, or
// a listing that yields nothing leaves the set exactly as Evaluate computed it, so
// a missing catalog can never close a gate that a credential opened.
func Discover(ctx context.Context, cfg *config.Config, creds Credentials) ModelSet {
	set := Evaluate(cfg, creds).Set
	if set.Explicit || !cfg.Tools.ImageGeneration.AutoDetectOrDefault() {
		return set
	}
	candidates := imageProviders(cfg)
	discovered := discoverRefs(ctx, creds, candidates)
	if len(discovered) == 0 {
		return set
	}
	set.Refs = subtractDisabled(discovered, set.Disabled)
	set.Fallback = false
	return set
}

// discoverRefs asks every candidate route's source for its model ids, skipping
// providers whose credential does not resolve.
func discoverRefs(ctx context.Context, creds Credentials, candidates []imageProvider) []schema.ImageModelRef {
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	var refs []schema.ImageModelRef
	for _, candidate := range candidates {
		credential, ok := credentialFor(creds, candidate.id)
		if !ok {
			continue
		}
		refs = append(refs, discoverProvider(ctx, candidate, credential)...)
	}
	markDefault(refs)
	return refs
}

// discoverProvider asks one provider's routes. A route without a source, or whose
// listing fails, contributes its default model instead of nothing, so a flaky
// catalog does not silently empty a provider the user configured.
func discoverProvider(ctx context.Context, candidate imageProvider, credential Credential) []schema.ImageModelRef {
	var refs []schema.ImageModelRef
	for _, route := range candidate.routes {
		listed := routeListing(ctx, route, candidate, credential)
		if len(listed) == 0 {
			if route.DefaultModel == "" {
				continue
			}
			listed = []schema.ImageModelRef{{Provider: candidate.id, Model: route.DefaultModel, API: route.API}}
		}
		refs = append(refs, listed...)
	}
	return refs
}

// routeListing queries one route's model source against the provider's host.
func routeListing(ctx context.Context, route images.ImageRoute, candidate imageProvider, credential Credential) []schema.ImageModelRef {
	if route.Source == nil || candidate.endpoint == "" {
		return nil
	}
	listing, err := route.Source.Models(ctx, images.ImageEndpoint{
		Provider: candidate.id,
		BaseURL:  candidate.endpoint,
		APIKey:   credential.APIKey,
		Auth:     images.AuthSchemeFor(route.API),
		Headers:  credential.Headers,
	})
	if err != nil {
		return nil
	}
	return listing
}
