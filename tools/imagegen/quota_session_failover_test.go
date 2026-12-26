// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

const providerAModelRef = "openrouter/google/gemini-3-pro-image"

// scriptedImageHost is a scriptable local image host whose reply function can be
// swapped safely between synchronous calls.
type scriptedImageHost struct {
	mu     sync.Mutex
	answer func(map[string]any) (int, string)
	calls  atomic.Int32
	server *httptest.Server
}

func newScriptedImageHost(t *testing.T, answer func(map[string]any) (int, string)) *scriptedImageHost {
	t.Helper()
	h := &scriptedImageHost{answer: answer}
	h.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		body := map[string]any{}
		_ = json.Unmarshal(raw, &body)
		h.mu.Lock()
		fn := h.answer
		h.mu.Unlock()
		code, payload := fn(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(h.server.Close)
	return h
}

func (h *scriptedImageHost) setAnswer(fn func(map[string]any) (int, string)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.answer = fn
}

func quotaAnswer403(body map[string]any) (int, string) {
	return http.StatusForbidden, `{"error":{"message":"Key limit exceeded (total limit)","code":403,"type":"insufficient_quota"}}`
}

func quotaAnswer200InBand(body map[string]any) (int, string) {
	return http.StatusOK, `{"id":"gen-x","object":"chat.completion","choices":[],"error":{"message":"Key limit exceeded (total limit)","code":"insufficient_quota","type":"insufficient_quota"}}`
}

func pngAnswerB(body map[string]any) (int, string) {
	payload := fmt.Sprintf(`{"created":1,"output_format":"png","size":"1024x1024","data":[{"b64_json":%q}],"usage":{"input_tokens":12,"output_tokens":100}}`, onePixelPNG)
	return http.StatusOK, payload
}

// attachSharedExhaustion attaches one shared exhaustion tracker pointer to every
// given Environment using reflection so the RED test compiles before the field exists.
func attachSharedExhaustion(t *testing.T, envs ...*Environment) {
	t.Helper()
	f, ok := reflect.TypeOf(Environment{}).FieldByName("Exhaustion")
	if !ok || f.Type.Kind() != reflect.Pointer {
		t.Fatalf("Environment is missing shared Exhaustion tracker pointer field")
		return
	}
	shared := reflect.New(f.Type.Elem())
	for _, e := range envs {
		reflect.ValueOf(e).Elem().FieldByName("Exhaustion").Set(shared)
	}
}

func envForImageSession(cfg *config.Config, dir, sid string) Environment {
	env := testEnv(cfg, dir)
	env.SessionID = func() string { return sid }
	return env
}

func twoProviderImageConfig(urlA, urlB string) *config.Config {
	enabled := true
	return &config.Config{
		Providers: []config.ProviderConfig{
			{ID: "openrouter", API: "openrouter", BaseURL: urlA},
			{ID: "openai", API: "openai", BaseURL: urlB},
		},
		Tools: config.ToolsConfig{ImageGeneration: config.ImageGenConfig{
			Enabled: &enabled,
			Models:  []string{providerAModelRef, "openai/gpt-image-1"},
		}},
	}
}

func assertSavedPNGResult(t *testing.T, result agentic.ToolResult) {
	t.Helper()
	if result.Error != nil {
		t.Fatalf("generate_image failed, want success: %+v", result.Error)
	}
	if len(result.Images) != 1 {
		t.Fatalf("saved image paths = %v, want one path", result.Images)
	}
	data, err := os.ReadFile(result.Images[0])
	if err != nil {
		t.Fatalf("reading saved PNG %q: %v", result.Images[0], err)
	}
	if len(data) == 0 || !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("saved file %q is not a non-empty PNG (%d bytes)", result.Images[0], len(data))
	}
}

func assertSkipNoteNamesProvider(t *testing.T, output string) {
	t.Helper()
	if !strings.Contains(output, "openrouter") {
		t.Fatalf("output %q does not name skipped provider openrouter", output)
	}
	if !strings.Contains(strings.ToLower(output), "skipped") {
		t.Fatalf("output %q does not contain a skip note (want substring 'skipped')", output)
	}
	if !strings.Contains(output, "openai") {
		t.Fatalf("output %q does not name fallback winner on openai", output)
	}
}

// TestImageGenQuotaFailureFallsBackAndMarksProviderForSession covers automatic
// failover on call 1, zero-request up-front skip on later calls in the same
// session (default model and explicit model on the exhausted provider) through
// fresh NewTool instances sharing the tracker, and per-session isolation.
func TestImageGenQuotaFailureFallsBackAndMarksProviderForSession(t *testing.T) {
	modes := []struct {
		name string
		ansA func(map[string]any) (int, string)
	}{
		{"http 403 key limit", quotaAnswer403},
		{"in-band 200 quota", quotaAnswer200InBand},
	}
	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			hostA := newScriptedImageHost(t, mode.ansA)
			hostB := newScriptedImageHost(t, pngAnswerB)
			cfg := twoProviderImageConfig(hostA.server.URL, hostB.server.URL)
			dir := t.TempDir()
			env1 := envForImageSession(cfg, dir, "sess-1")
			env2 := envForImageSession(cfg, dir, "sess-1")
			env3 := envForImageSession(cfg, dir, "sess-2")
			attachSharedExhaustion(t, &env1, &env2, &env3)

			// Call 1: A fails quota, B serves and saves a real PNG.
			res1 := run(t, NewTool(env1), map[string]any{"prompt": "first fox"})
			assertSavedPNGResult(t, res1)
			if hostA.calls.Load() < 1 || hostB.calls.Load() < 1 {
				t.Fatalf("call 1 counts: A=%d B=%d, want both >= 1 (A tried, B served)", hostA.calls.Load(), hostB.calls.Load())
			}
			aAfter1, bAfter1 := hostA.calls.Load(), hostB.calls.Load()

			// Call 2: brand-new Tool instance in same session skips A up front.
			bAfter2 := assertSessionSkipsA(t, NewTool(env2), map[string]any{"prompt": "second forest"}, hostA, hostB, aAfter1, bAfter1)

			// Call 3: explicit model on exhausted A still skips A and uses B.
			_ = assertSessionSkipsA(t, NewTool(env2), map[string]any{
				"prompt": "third lake", "model": providerAModelRef,
			}, hostA, hostB, aAfter1, bAfter2)

			// Call 4: different session ID does not inherit sess-1 marks -> A tried again.
			res4 := run(t, NewTool(env3), map[string]any{"prompt": "fourth meadow"})
			assertSavedPNGResult(t, res4)
			if hostA.calls.Load() <= aAfter1 {
				t.Fatalf("new session did not retry provider A: A calls = %d, want > %d", hostA.calls.Load(), aAfter1)
			}
		})
	}
}

// assertSessionSkipsA runs one call and asserts A saw zero new requests, B served
// more than before, and the output names the skipped provider and winner.
func assertSessionSkipsA(t *testing.T, tool *Tool, args map[string]any, hostA, hostB *scriptedImageHost, wantACalls, prevBCalls int32) int32 {
	t.Helper()
	res := run(t, tool, args)
	assertSavedPNGResult(t, res)
	assertSkipNoteNamesProvider(t, res.Output)
	if got := hostA.calls.Load(); got != wantACalls {
		t.Fatalf("provider A received %d calls, want unchanged %d (must be skipped up front)", got, wantACalls)
	}
	gotB := hostB.calls.Load()
	if gotB <= prevBCalls {
		t.Fatalf("provider B calls = %d, want > %d", gotB, prevBCalls)
	}
	return gotB
}

// TestImageGenSessionMarksSelfHealWhenAllProvidersExhausted: when every allowed
// provider is session-marked, the next call clears session marks once and retries
// fresh, then resumes normal session marking afterwards.
func TestImageGenSessionMarksSelfHealWhenAllProvidersExhausted(t *testing.T) {
	hostA := newScriptedImageHost(t, quotaAnswer403)
	bQuota := func(body map[string]any) (int, string) {
		return http.StatusPaymentRequired, `{"error":{"message":"insufficient_quota: spend limit reached","code":"insufficient_quota"}}`
	}
	hostB := newScriptedImageHost(t, bQuota)
	cfg := twoProviderImageConfig(hostA.server.URL, hostB.server.URL)
	dir := t.TempDir()
	env1 := envForImageSession(cfg, dir, "sess-heal")
	env2 := envForImageSession(cfg, dir, "sess-heal")
	attachSharedExhaustion(t, &env1, &env2)

	// Both providers refuse quota on call 1 -> exhausted error, both marked.
	res1 := run(t, NewTool(env1), map[string]any{"prompt": "all exhausted"})
	toolErr := toolErrorOf(t, res1.Error)
	if toolErr.Type != string(schema.ImageErrorInsufficientQuota) {
		t.Fatalf("call 1 error Type = %q, want insufficient_quota", toolErr.Type)
	}
	if hostA.calls.Load() < 1 || hostB.calls.Load() < 1 {
		t.Fatalf("call 1 must try both A and B: A=%d B=%d", hostA.calls.Load(), hostB.calls.Load())
	}

	// Provider B recovers (top-up). Call 2 sees every allowed provider marked
	// exhausted -> clears session marks once and retries full list fresh.
	hostB.setAnswer(pngAnswerB)
	aBeforeHeal := hostA.calls.Load()
	res2 := run(t, NewTool(env2), map[string]any{"prompt": "after top-up"})
	assertSavedPNGResult(t, res2)
	if hostA.calls.Load() <= aBeforeHeal {
		t.Fatalf("self-heal did not retry provider A fresh: A calls = %d, want > %d", hostA.calls.Load(), aBeforeHeal)
	}

	// Normal marking resumed during the retried walk (A failed quota again):
	// call 3 skips A up front without another session clear.
	aAfterHeal := hostA.calls.Load()
	_ = assertSessionSkipsA(t, NewTool(env2), map[string]any{"prompt": "after self-heal"}, hostA, hostB, aAfterHeal, hostB.calls.Load())
}

// TestImageGenNonQuotaFailureDoesNotMarkProviderForSession: server failures and
// content-policy refusals neither fall back nor mark the provider session-exhausted.
func TestImageGenNonQuotaFailureDoesNotMarkProviderForSession(t *testing.T) {
	cases := []struct {
		name     string
		ansA     func(map[string]any) (int, string)
		wantType string
	}{
		{
			name: "server error 500",
			ansA: func(map[string]any) (int, string) {
				return http.StatusInternalServerError, `{"error":{"message":"upstream exploded","code":"server_error"}}`
			},
			wantType: string(schema.ImageErrorServer),
		},
		{
			name: "content policy refusal",
			ansA: func(map[string]any) (int, string) {
				return http.StatusBadRequest, `{"error":{"message":"prompt refused by moderation","code":"content_policy_violation"}}`
			},
			wantType: string(schema.ImageErrorContentPolicy),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hostA := newScriptedImageHost(t, tc.ansA)
			hostB := newScriptedImageHost(t, pngAnswerB)
			cfg := twoProviderImageConfig(hostA.server.URL, hostB.server.URL)
			dir := t.TempDir()
			env1 := envForImageSession(cfg, dir, "sess-nonquota")
			env2 := envForImageSession(cfg, dir, "sess-nonquota")
			attachSharedExhaustion(t, &env1, &env2)

			res1 := run(t, NewTool(env1), map[string]any{"prompt": "first"})
			if got := toolType(t, res1); got != tc.wantType {
				t.Fatalf("call 1 error type = %q, want %q", got, tc.wantType)
			}
			res2 := run(t, NewTool(env2), map[string]any{"prompt": "second"})
			if got := toolType(t, res2); got != tc.wantType {
				t.Fatalf("call 2 error type = %q, want %q", got, tc.wantType)
			}
			if got := hostA.calls.Load(); got != 2 {
				t.Fatalf("provider A calls = %d, want 2 (A must not be session-marked)", got)
			}
			if got := hostB.calls.Load(); got != 0 {
				t.Fatalf("provider B calls = %d, want 0 (non-refusal must not fall back)", got)
			}
		})
	}
}

// TestImageGenNewToolInitializesPrivateExhaustion: with Environment.Exhaustion
// nil, NewTool allocates a non-nil per-instance tracker so direct construction
// never panics and still skips exhausted providers on that instance.
func TestImageGenNewToolInitializesPrivateExhaustion(t *testing.T) {
	hostA := newScriptedImageHost(t, quotaAnswer403)
	hostB := newScriptedImageHost(t, pngAnswerB)
	cfg := twoProviderImageConfig(hostA.server.URL, hostB.server.URL)
	dir := t.TempDir()
	env := testEnv(cfg, dir) // Exhaustion deliberately nil
	env.SessionID = func() string { return "sess-private" }

	tool := NewTool(env)
	field := reflect.ValueOf(tool.env).FieldByName("Exhaustion")
	if !field.IsValid() || field.Kind() != reflect.Pointer || field.IsNil() {
		t.Fatalf("NewTool did not initialize a non-nil Exhaustion tracker pointer")
	}
	other := NewTool(env)
	otherField := reflect.ValueOf(other.env).FieldByName("Exhaustion")
	if otherField.IsNil() || otherField.Pointer() == field.Pointer() {
		t.Fatalf("two NewTool calls with nil Environment.Exhaustion must each get their own private tracker")
	}

	res1 := run(t, tool, map[string]any{"prompt": "private first"})
	assertSavedPNGResult(t, res1)
	aAfter1 := hostA.calls.Load()
	_ = assertSessionSkipsA(t, tool, map[string]any{"prompt": "private second"}, hostA, hostB, aAfter1, hostB.calls.Load())

	// A different tool instance with its own private tracker has not marked A.
	resOther := run(t, other, map[string]any{"prompt": "other instance"})
	assertSavedPNGResult(t, resOther)
	if hostA.calls.Load() <= aAfter1 {
		t.Fatalf("separate private tracker inherited another instance's mark: A calls = %d, want > %d", hostA.calls.Load(), aAfter1)
	}
}

// TestImageGenSessionExhaustionConcurrentToolCalls exercises concurrent Mark and
// IsExhausted on one shared tracker from many Tool instances under -race.
func TestImageGenSessionExhaustionConcurrentToolCalls(t *testing.T) {
	hostA := newScriptedImageHost(t, quotaAnswer403)
	hostB := newScriptedImageHost(t, pngAnswerB)
	cfg := twoProviderImageConfig(hostA.server.URL, hostB.server.URL)
	dir := t.TempDir()
	base := envForImageSession(cfg, dir, "sess-conc")
	attachSharedExhaustion(t, &base)

	const workers = 8
	const perWorker = 5
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				envCopy := base
				tool := NewTool(envCopy)
				res := run(t, tool, map[string]any{"prompt": fmt.Sprintf("concurrent %d-%d", worker, j)})
				if res.Error != nil {
					t.Errorf("concurrent call failed: %+v", res.Error)
					return
				}
			}
		}(i)
	}
	wg.Wait()
	if hostB.calls.Load() != workers*perWorker {
		t.Fatalf("provider B served %d calls, want %d", hostB.calls.Load(), workers*perWorker)
	}
}
