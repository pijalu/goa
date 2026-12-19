// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// quotaRefusal is the answer an OpenRouter key with a spent balance gives: a 429
// whose machine-readable code, not its status, says the balance is the problem.
// The tool classifies with the code, so the fixture carries it.
func quotaRefusal() func(map[string]any) (int, string) {
	return refuseWith(http.StatusTooManyRequests, "insufficient_quota",
		"Key limit exceeded (total limit). $0.00 of $0.00 used; does not reset.")
}

// refuseWith builds a host answer with the given status, code and message.
func refuseWith(status int, code, message string) func(map[string]any) (int, string) {
	return func(map[string]any) (int, string) {
		payload, _ := json.Marshal(map[string]any{
			"error": map[string]string{"message": message, "code": code},
		})
		return status, string(payload)
	}
}

// refuseModel answers with the quota refusal for one model and a normal image
// envelope for every other, so one host can serve a refused model and the
// healthy model it falls back to. Keying on the wire model is what proves the
// ORDER of the attempts, not just their number.
func refuseModel(refused string) func(map[string]any) (int, string) {
	return func(body map[string]any) (int, string) {
		if body["model"] == refused {
			code, payload := quotaRefusal()(body)
			return code, payload
		}
		return http.StatusOK, imageEnvelope(body, nil)
	}
}

// fallbackConfig builds a config whose allowed image model set is exactly models.
// The set order is the fallback order: entry 0 is the default, and the rest are
// tried only after a refusal that cost nothing.
func fallbackConfig(host *fakeHost, models ...string) *config.Config {
	enabled := true
	return &config.Config{
		Providers: []config.ProviderConfig{{ID: "openai", API: "openai", BaseURL: host.server.URL}},
		Tools: config.ToolsConfig{ImageGeneration: config.ImageGenConfig{
			Enabled: &enabled, Models: models,
		}},
	}
}

// toolErrorOf unwraps the *internal.ToolError a failed result carries.
func toolErrorOf(t *testing.T, resultErr error) *internal.ToolError {
	t.Helper()
	if resultErr == nil {
		t.Fatal("error = nil, want a *internal.ToolError")
	}
	var toolErr *internal.ToolError
	if !errors.As(resultErr, &toolErr) {
		t.Fatalf("error %v is not a *internal.ToolError", resultErr)
	}
	return toolErr
}

// TestQuotaRefusalFallsBackToNextAllowedModel is the reported failure: the first
// model's key has no balance, so the call must move to the next model the user
// allowed instead of ending there — and the result must name the substitution,
// because a silent one is what §10.1 forbids.
func TestQuotaRefusalFallsBackToNextAllowedModel(t *testing.T) {
	host := newFakeHost(t)
	host.answer = refuseModel("gpt-image-1")
	dir := t.TempDir()
	tool := NewTool(testEnv(fallbackConfig(host, "openai/gpt-image-1", "openai/gpt-image-2"), dir))

	result := run(t, tool, map[string]any{"prompt": "a red fox in snow"})
	if result.Error != nil {
		t.Fatalf("ExecuteContextWithResult() error = %v, want the fallback model to answer", result.Error)
	}
	if host.calls.Load() != 2 {
		t.Fatalf("host calls = %d, want one refusal then one success", host.calls.Load())
	}
	if got := host.lastBody(t)["model"]; got != "gpt-image-2" {
		t.Fatalf("model on the winning request = %v, want gpt-image-2", got)
	}
	for _, want := range []string{
		"Generated 1 image with openai/gpt-image-2",
		"openai/gpt-image-1 refused the call (insufficient_quota)",
		"fell back to openai/gpt-image-2",
	} {
		if !strings.Contains(result.Output, want) {
			t.Fatalf("output %q does not contain %q", result.Output, want)
		}
	}
	if len(result.Images) != 1 {
		t.Fatalf("Images = %v, want the one saved path", result.Images)
	}
}

// TestRequestedModelIsTriedFirstThenFallsBack: the attempt list starts with the
// model the caller asked for, not the set's default — the requested model is the
// intent, the rest are only what may be tried after it refuses.
func TestRequestedModelIsTriedFirstThenFallsBack(t *testing.T) {
	host := newFakeHost(t)
	host.answer = refuseModel("gpt-image-2")
	dir := t.TempDir()
	tool := NewTool(testEnv(fallbackConfig(host, "openai/gpt-image-1", "openai/gpt-image-2"), dir))

	result := run(t, tool, map[string]any{"prompt": "a red fox", "model": "openai/gpt-image-2"})
	if result.Error != nil {
		t.Fatalf("ExecuteContextWithResult() error = %v, want the default model to answer", result.Error)
	}
	if host.calls.Load() != 2 {
		t.Fatalf("host calls = %d, want the requested model first, then the fallback", host.calls.Load())
	}
	if got := host.lastBody(t)["model"]; got != "gpt-image-1" {
		t.Fatalf("fallback model on the wire = %v, want gpt-image-1", got)
	}
	if !strings.Contains(result.Output, "openai/gpt-image-2 refused the call (insufficient_quota)") {
		t.Fatalf("output %q does not name the refused model", result.Output)
	}
}

// TestNonRefusalDoesNotFallBack pins the boundary: a prompt the host rejected on
// content policy is about the prompt, so the next model is never asked — and no
// second billable call exists.
func TestNonRefusalDoesNotFallBack(t *testing.T) {
	host := newFakeHost(t)
	host.answer = refuseWith(http.StatusBadRequest, "content_policy_violation", "prompt refused by moderation")
	dir := t.TempDir()
	tool := NewTool(testEnv(fallbackConfig(host, "openai/gpt-image-1", "openai/gpt-image-2"), dir))

	result := run(t, tool, map[string]any{"prompt": "a red fox"})
	if got := toolType(t, result); got != string(schema.ImageErrorContentPolicy) {
		t.Fatalf("error type = %q, want content_policy", got)
	}
	if host.calls.Load() != 1 {
		t.Fatalf("host calls = %d, want 1: a prompt problem is not another model's to answer", host.calls.Load())
	}
}

// TestAllModelsRefusedReportsFirstFailure: when every allowed model refuses, the
// error reports the requested model's own diagnosis and names the rest, so N
// refusals never collapse into one line that hides the other attempts.
func TestAllModelsRefusedReportsFirstFailure(t *testing.T) {
	host := newFakeHost(t)
	host.answer = quotaRefusal()
	dir := t.TempDir()
	tool := NewTool(testEnv(fallbackConfig(host, "openai/gpt-image-1", "openai/gpt-image-2"), dir))

	result := run(t, tool, map[string]any{"prompt": "a red fox"})
	toolErr := toolErrorOf(t, result.Error)
	if toolErr.Type != string(schema.ImageErrorInsufficientQuota) {
		t.Fatalf("Type = %q, want insufficient_quota", toolErr.Type)
	}
	if !strings.Contains(toolErr.Detail, "Key limit exceeded") {
		t.Fatalf("Detail = %q, want the first model's own message", toolErr.Detail)
	}
	if !strings.Contains(toolErr.HintText, "Also refused: openai/gpt-image-2 (insufficient_quota)") {
		t.Fatalf("HintText = %q, want the fallback model accounted for", toolErr.HintText)
	}
	if host.calls.Load() != 2 {
		t.Fatalf("host calls = %d, want one attempt per allowed model", host.calls.Load())
	}
}

// TestSingleModelRefusalKeepsTheSingleError: a set of one has nothing to fall back
// to, so the error must read exactly as it did before fallback existed — no
// "Also refused" line accounting for a model that was never configured.
func TestSingleModelRefusalKeepsTheSingleError(t *testing.T) {
	host := newFakeHost(t)
	host.answer = quotaRefusal()
	dir := t.TempDir()
	tool := NewTool(testEnv(fallbackConfig(host, "openai/gpt-image-1"), dir))

	result := run(t, tool, map[string]any{"prompt": "a red fox"})
	toolErr := toolErrorOf(t, result.Error)
	if toolErr.Type != string(schema.ImageErrorInsufficientQuota) {
		t.Fatalf("Type = %q, want insufficient_quota", toolErr.Type)
	}
	if strings.Contains(toolErr.HintText, "Also refused") {
		t.Fatalf("HintText = %q, want no fallback narrative for a single-model set", toolErr.HintText)
	}
	if host.calls.Load() != 1 {
		t.Fatalf("host calls = %d, want 1", host.calls.Load())
	}
}

// TestFallbackSkipsACandidateThatCannotHonourTheRequest: a candidate whose route
// rejects the request is passed over rather than ending the walk, and its refusal
// is reported under its own kind — the headline stays the requested model's.
func TestFallbackSkipsACandidateThatCannotHonourTheRequest(t *testing.T) {
	host := newFakeHost(t)
	host.answer = quotaRefusal()
	dir := t.TempDir()
	// "ghost" is not a configured provider, so its ref has no route and no
	// capabilities: an explicitly requested aspect is refused before any call.
	tool := NewTool(testEnv(fallbackConfig(host, "openai/gpt-image-1", "ghost/model-x"), dir))

	result := run(t, tool, map[string]any{"prompt": "a red fox", "aspect": "16:9"})
	toolErr := toolErrorOf(t, result.Error)
	if toolErr.Type != string(schema.ImageErrorInsufficientQuota) {
		t.Fatalf("Type = %q, want the requested model's refusal to stay the headline", toolErr.Type)
	}
	if !strings.Contains(toolErr.HintText, "Also refused: ghost/model-x (unsupported_option)") {
		t.Fatalf("HintText = %q, want the skipped candidate named with its own kind", toolErr.HintText)
	}
	if host.calls.Load() != 1 {
		t.Fatalf("host calls = %d, want 1: an unconfigured route must never be called", host.calls.Load())
	}
}

// TestFallbackLine pins the report note: empty when nothing refused, and a
// config-spelled line naming every refusal when something did.
func TestFallbackLine(t *testing.T) {
	winner := schema.ImageModelRef{Provider: "acme", Model: "img-2"}
	if got := fallbackLine(nil, winner); got != "" {
		t.Fatalf("fallbackLine(nil) = %q, want empty", got)
	}
	got := fallbackLine([]refusal{
		{ref: schema.ImageModelRef{Provider: "openai", Model: "gpt-image-1"}, kind: schema.ImageErrorInsufficientQuota},
		{ref: schema.ImageModelRef{Provider: "other", Model: "m"}, kind: schema.ImageErrorAuth},
	}, winner)
	want := "Note: openai/gpt-image-1 refused the call (insufficient_quota), " +
		"other/m refused the call (auth); fell back to acme/img-2.\n"
	if got != want {
		t.Fatalf("fallbackLine() = %q, want %q", got, want)
	}
}

// TestModelSetCandidates: the attempt list starts with the resolved ref, keeps
// the set's priority order, and never repeats a ref — which is what stops one
// refusal from asking the same model twice.
func TestModelSetCandidates(t *testing.T) {
	set := modelSetFixture()
	requested := set.Refs[2] // openrouter/gpt-image-1: mid-set, not the default
	got := set.Candidates(requested)
	want := []string{
		"openrouter/gpt-image-1",
		"openai/gpt-image-1",
		"openrouter/google/gemini-3-pro-image",
		"google/imagen-4",
	}
	if len(got) != len(want) {
		t.Fatalf("Candidates() = %d entries, want %d", len(got), len(want))
	}
	for i, name := range want {
		if refNames(got[i]) != name {
			t.Fatalf("Candidates()[%d] = %q, want %q", i, refNames(got[i]), name)
		}
	}
	if single := (ModelSet{Refs: set.Refs[:1]}).Candidates(set.Refs[0]); len(single) != 1 {
		t.Fatalf("Candidates() on a one-model set = %d entries, want 1", len(single))
	}
}
