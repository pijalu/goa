// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tools/imagegen"
)

// Image generation wiring (specs/image-generation-plan.md §6.3): the application is
// the only place that knows about config, the credential store, the session and the
// bash jail, so it is where generate_image gets its environment and where the gate
// is decided.
//
// The tool itself is config-aware but application-blind: it asks its Environment for
// the live config and a credential per provider id. That is why registration is a
// gate decision here and not a build-time one, and why the same call can be re-run
// on every config change without re-creating anything the tool holds.

// refreshImageGenTool recomputes the generate_image gate and registers or
// unregisters the tool to match. It reports whether the tool is now registered.
//
// It is idempotent and cheap — the gate walks the configured providers and their
// routes, and never touches the network — so callers may run it at boot, on a config
// hot reload, and at session start (which is what makes a `/login` that supplies a
// credential visible without a restart).
//
// The reason the gate closed is deliberately not logged: a closed gate is the
// normal state for a workspace with no image-capable provider, and a startup log
// line about a tool the user never asked for is noise. The tool explains itself when
// the model calls it, and the config is the documented switch.
func (s *subsystems) refreshImageGenTool() bool {
	if s == nil || s.toolRegistry == nil {
		return false
	}
	env := s.imageGenEnvironment()
	if available, _ := imagegen.ImageGenAvailable(env.Config(), env.Credentials); !available {
		s.toolRegistry.Unregister(imagegen.ToolImageGen)
		return false
	}
	s.toolRegistry.Register(imagegen.NewTool(env))
	return true
}

// imageGenEnvironment wires the tool to the live application state.
//
// Every field is a closure over the application rather than a snapshot: /config, a
// hot reload, a new session and a jail toggle all move while the tool stays
// registered, and a snapshot would freeze the tool onto the values that happened to
// be current at registration.
func (s *subsystems) imageGenEnvironment() imagegen.Environment {
	return imagegen.Environment{
		Config:      s.liveConfig,
		Credentials: s.imageGenCredentials(),
		ProjectDir:  func() string { return s.projectDir },
		SessionID:   s.currentSessionID,
		BashJail:    s.imageGenJail,
		Exhaustion:  s.imageGenExhaustionTracker(),
	}
}

// imageGenExhaustionTracker returns the lazily allocated shared exhaustion
// tracker for this application instance (guarded for concurrent tool builds).
func (s *subsystems) imageGenExhaustionTracker() *imagegen.ExhaustionTracker {
	s.imageGenExhaustionMu.Lock()
	defer s.imageGenExhaustionMu.Unlock()
	if s.imageGenExhaustion == nil {
		s.imageGenExhaustion = imagegen.NewExhaustionTracker()
	}
	return s.imageGenExhaustion
}

// imageGenCredentials resolves a provider's credential through the provider manager,
// so config keys, environment keys, the encrypted auth store and refreshed OAuth
// tokens all resolve exactly as they do for a chat request: one credential policy in
// the application, not a second one for images.
//
// A provider with no reachable credential resolves to ok=false, which closes the gate
// with a reason instead of failing after the prompt was written.
func (s *subsystems) imageGenCredentials() imagegen.Credentials {
	return imagegen.CredentialsFunc(func(providerID string) (imagegen.Credential, bool) {
		if s.providerMgr == nil {
			return imagegen.Credential{}, false
		}
		apiKey := s.providerMgr.ResolveAPIKey(providerID)
		if apiKey == "" {
			return imagegen.Credential{}, false
		}
		// The account id is set only for a subscription credential (Codex OAuth),
		// and it is what turns the endpoint into the identity-tagged transport: the
		// ChatGPT backend rejects an untagged bearer with an authentication error
		// that reads like an expired token.
		return imagegen.Credential{
			APIKey:    apiKey,
			AccountID: s.providerMgr.ResolveOAuthAccountID(providerID),
		}, true
	})
}

// currentSessionID names the per-session output root. An unknown session returns "",
// which the tool reports as a note while falling back to the project directory: a
// missing name must never fail a generation.
func (s *subsystems) currentSessionID() string {
	if s == nil || s.agentMgr == nil {
		return ""
	}
	return s.agentMgr.SessionID()
}

// imageGenJail reports whether the image tool inherits the bash jail.
//
// It reads the live bash tool rather than the config value, because the jail is also
// switched at runtime by the SOLO autonomy mode: the tool registration set it from
// config, and every later mode change mutates the field. Reading config would report
// the boot value and let an image write escape a jail the user turned on mid-session.
func (s *subsystems) imageGenJail() bool {
	if s == nil {
		return false
	}
	if s.toolRegistry != nil {
		if enabled, ok := tools.BashJailEnabled(s.toolRegistry); ok {
			return enabled
		}
	}
	cfg := s.liveConfig()
	return cfg != nil && cfg.Tools.Bash.Jail
}
