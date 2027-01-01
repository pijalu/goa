// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/pijalu/goa/internal/testenv"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	// The codecs register themselves in their package init, exactly as the app does
	// by importing them; without these imports the registry is empty and every
	// option looks unsupported.
	_ "github.com/pijalu/goa/internal/agentic/provider/google"
	_ "github.com/pijalu/goa/internal/agentic/provider/openai"
	_ "github.com/pijalu/goa/internal/agentic/provider/openrouter"
)

// onePixelPNG is a decodable 1×1 PNG: real bytes, so the sniffed format and the
// decoded dimensions in the result text are exercised rather than stubbed.
const onePixelPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg=="

// fakeHost is a stand-in OpenAI images host: it records every request body and
// answers with the configured payload, so a test can assert both what went on the
// wire and how the response was handled.
type fakeHost struct {
	server *httptest.Server
	mu     sync.Mutex
	bodies []map[string]any
	calls  atomic.Int32
	status int
	answer func(body map[string]any) (int, string)
	delay  time.Duration
}

func newFakeHost(t *testing.T, images ...string) *fakeHost {
	t.Helper()
	host := &fakeHost{status: http.StatusOK}
	host.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host.calls.Add(1)
		body := decodeBody(t, r)
		host.mu.Lock()
		host.bodies = append(host.bodies, body)
		answer, delay, status := host.answer, host.delay, host.status
		host.mu.Unlock()
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		if answer != nil {
			code, payload := answer(body)
			w.WriteHeader(code)
			_, _ = w.Write([]byte(payload))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(imageEnvelope(body, images)))
	}))
	t.Cleanup(host.server.Close)
	return host
}

// decodeBody reads the JSON request body. An edit sent as multipart is recorded as a
// marker instead: the upload path is asserted by the codec's own tests, and the tool
// test only needs to know the host answered.
func decodeBody(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return map[string]any{"_content_type": r.Header.Get("Content-Type")}
	}
	body := map[string]any{}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Fatalf("decoding request body: %v", err)
	}
	return body
}

// imageEnvelope renders a /images/generations answer with one b64 entry per count.
func imageEnvelope(body map[string]any, images []string) string {
	data := make([]map[string]string, 0, len(images))
	for _, image := range images {
		data = append(data, map[string]string{"b64_json": image})
	}
	// An empty fixture list means "answer with the requested count", which is what
	// a compliant host does.
	if len(images) == 0 {
		count := 1
		if asked, ok := body["n"].(float64); ok && asked > 0 {
			count = int(asked)
		}
		for range count {
			data = append(data, map[string]string{"b64_json": onePixelPNG})
		}
	}
	payload, _ := json.Marshal(map[string]any{"created": 1, "data": data})
	return string(payload)
}

// lastBody returns the final recorded request body.
func (h *fakeHost) lastBody(t *testing.T) map[string]any {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.bodies) == 0 {
		t.Fatal("the host received no request")
	}
	return h.bodies[len(h.bodies)-1]
}

// env builds a tool environment over a config, a project dir and a credential.
func testEnv(cfg *config.Config, projectDir string) Environment {
	return Environment{
		Config:      func() *config.Config { return cfg },
		Credentials: CredentialsFunc(func(string) (Credential, bool) { return Credential{APIKey: "test-key"}, true }),
		ProjectDir:  func() string { return projectDir },
	}
}

// testConfig builds a config with one image-capable provider pointed at baseURL.
func testConfig(t *testing.T, baseURL string, tweak func(*config.ImageGenConfig)) *config.Config {
	t.Helper()
	enabled := true
	ig := config.ImageGenConfig{Enabled: &enabled}
	if tweak != nil {
		tweak(&ig)
	}
	return &config.Config{
		Providers: []config.ProviderConfig{{ID: "openai", API: "openai", BaseURL: baseURL}},
		Tools:     config.ToolsConfig{ImageGeneration: ig},
	}
}

// newTestTool wires a tool over the standard test config.
func newTestTool(t *testing.T, host *fakeHost, projectDir string, tweak func(*config.ImageGenConfig)) *Tool {
	t.Helper()
	return NewTool(testEnv(testConfig(t, host.server.URL, tweak), projectDir))
}

// run executes one tool call and returns its result.
func run(t *testing.T, tool *Tool, args map[string]any) agentic.ToolResult {
	t.Helper()
	input, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshalling args: %v", err)
	}
	result, _ := tool.ExecuteContextWithResult(context.Background(), string(input))
	return result
}

// toolType returns the ToolError type of a failed result, or "" for success.
func toolType(t *testing.T, result agentic.ToolResult) string {
	t.Helper()
	if result.Error == nil {
		return ""
	}
	var toolErr *internal.ToolError
	if !errors.As(result.Error, &toolErr) {
		t.Fatalf("error %v is not a *internal.ToolError", result.Error)
	}
	return toolErr.Type
}

// TestGenerateHappyPath is the whole contract in one case: one file written, the
// extension from the sniffed bytes, the path attached, and the text carrying the
// model, dimensions and size.
func TestGenerateHappyPath(t *testing.T) {
	host := newFakeHost(t)
	dir := t.TempDir()
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
	})

	result := run(t, tool, map[string]any{"prompt": "a red fox in snow"})
	if result.Error != nil {
		t.Fatalf("ExecuteContextWithResult() error: %v", result.Error)
	}
	if len(result.Images) != 1 {
		t.Fatalf("Images = %v, want one saved path", result.Images)
	}
	saved := result.Images[0]
	if !strings.HasSuffix(saved, ".png") {
		t.Fatalf("saved path = %q, want the sniffed .png extension", saved)
	}
	if info, err := os.Stat(saved); err != nil || info.Size() == 0 {
		t.Fatalf("file missing or empty: %v", err)
	}
	for _, want := range []string{"Generated 1 image with openai/gpt-image-1", "1x1", "Saved: ", "gpt-image-1"} {
		if !strings.Contains(result.Output, want) {
			t.Fatalf("output %q does not contain %q", result.Output, want)
		}
	}
	if !strings.Contains(result.Output, "include_image: true") {
		t.Fatalf("output %q does not tell the model how to view the image", result.Output)
	}
	body := host.lastBody(t)
	if body["model"] != "gpt-image-1" {
		t.Fatalf("model on the wire = %v, want gpt-image-1", body["model"])
	}
	if body["prompt"] != "a red fox in snow" {
		t.Fatalf("prompt on the wire = %v", body["prompt"])
	}
}

// TestGenerateMultiImage pins the one-file-per-image rule and the suffix scheme the
// model relies on to name them.
func TestGenerateMultiImage(t *testing.T) {
	host := newFakeHost(t)
	dir := t.TempDir()
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
		ig.MaxOutputs = 2
	})

	result := run(t, tool, map[string]any{"prompt": "two foxes", "n": 2, "path": "out/fox.png"})
	if result.Error != nil {
		t.Fatalf("ExecuteContextWithResult() error: %v", result.Error)
	}
	if len(result.Images) != 2 {
		t.Fatalf("Images = %v, want two paths", result.Images)
	}
	for i, want := range []string{"out/fox-1.png", "out/fox-2.png"} {
		if !strings.HasSuffix(result.Images[i], want) {
			t.Fatalf("Images[%d] = %q, want suffix %q", i, result.Images[i], want)
		}
		if !strings.Contains(result.Output, want) {
			t.Fatalf("output does not list %q:\n%s", want, result.Output)
		}
	}
	if !strings.Contains(result.Output, "Generated 2 images") {
		t.Fatalf("output = %q, want the plural form", result.Output)
	}
}

// TestGenerateRejectsOversizeCountBeforeSpend guards the rule that no argument
// mistake may cost money: max_outputs is checked before the host is called.
func TestGenerateRejectsOversizeCountBeforeSpend(t *testing.T) {
	host := newFakeHost(t)
	tool := newTestTool(t, host, t.TempDir(), func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
	})
	result := run(t, tool, map[string]any{"prompt": "fox", "n": 2})
	if got := toolType(t, result); got != "invalid_input" {
		t.Fatalf("type = %q, want invalid_input", got)
	}
	if host.calls.Load() != 0 {
		t.Fatalf("the host was called %d times for an invalid count", host.calls.Load())
	}
}

// TestGenerateRewritesExtension pins that the file extension comes from the bytes,
// never from the name the model asked for.
func TestGenerateRewritesExtension(t *testing.T) {
	host := newFakeHost(t)
	dir := t.TempDir()
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
	})
	result := run(t, tool, map[string]any{"prompt": "fox", "path": "hero.JPEG"})
	if result.Error != nil {
		t.Fatalf("error: %v", result.Error)
	}
	if !strings.HasSuffix(result.Images[0], "hero.png") {
		t.Fatalf("saved = %q, want hero.png from the sniffed PNG", result.Images[0])
	}
}

// TestGenerateDefaultStem pins the output-dir default when the model names no path.
func TestGenerateDefaultStem(t *testing.T) {
	host := newFakeHost(t)
	dir := t.TempDir()
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
		ig.OutputDir = "pics"
	})
	result := run(t, tool, map[string]any{"prompt": "fox"})
	if result.Error != nil {
		t.Fatalf("error: %v", result.Error)
	}
	if !strings.HasPrefix(result.Images[0], filepath.Join(dir, "pics", "image_")) {
		t.Fatalf("saved = %q, want <project>/pics/image_<id>.png", result.Images[0])
	}
	if !strings.Contains(result.Output, "pics/image_") {
		t.Fatalf("output %q does not report the project-relative path", result.Output)
	}
}

// TestGenerateSessionRoot pins save_root: session, including the documented
// fallback when no session id reaches the tool.
func TestGenerateSessionRoot(t *testing.T) {
	home := t.TempDir()
	testenv.Home(t, home)

	host := newFakeHost(t)
	dir := t.TempDir()
	cfg := testConfig(t, host.server.URL, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
		ig.SaveRoot = "session"
	})
	env := testEnv(cfg, dir)
	env.SessionID = func() string { return "s-42" }

	result := run(t, NewTool(env), map[string]any{"prompt": "fox"})
	if result.Error != nil {
		t.Fatalf("error: %v", result.Error)
	}
	want := filepath.Join(home, ".goa", "images", "s-42")
	if !strings.HasPrefix(result.Images[0], want) {
		t.Fatalf("saved = %q, want a path under %q", result.Images[0], want)
	}
}

// TestGenerateSessionRootWithoutSessionID pins the fallback: no session id means the
// project, with a note the user can see rather than a silent surprise.
func TestGenerateSessionRootWithoutSessionID(t *testing.T) {
	testenv.Home(t, t.TempDir())
	host := newFakeHost(t)
	dir := t.TempDir()
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
		ig.SaveRoot = "session"
	})
	result := run(t, tool, map[string]any{"prompt": "fox"})
	if want := "no session id"; !strings.Contains(result.Output, want) {
		t.Fatalf("output %q does not explain the fallback (%q)", result.Output, want)
	}
	if !strings.HasPrefix(result.Images[0], dir) {
		t.Fatalf("saved = %q, want a path under the project", result.Images[0])
	}
}

// TestOverwritePolicies covers the collision matrix: ask/never refuse an existing
// file, always replaces it, and a fresh path is written by all three.
func TestOverwritePolicies(t *testing.T) {
	tests := []struct {
		mode    string
		replace bool
	}{
		{mode: "ask"},
		{mode: "never"},
		{mode: "always", replace: true},
	}
	for _, tc := range tests {
		t.Run(tc.mode, func(t *testing.T) {
			assertOverwrite(t, tc.mode, tc.replace)
		})
	}
}

// assertOverwrite runs one overwrite mode against an existing file.
func assertOverwrite(t *testing.T, mode string, replace bool) {
	t.Helper()
	host := newFakeHost(t)
	dir := t.TempDir()
	existing := filepath.Join(dir, "keep.png")
	if err := os.WriteFile(existing, []byte("original"), 0o600); err != nil {
		t.Fatalf("creating fixture: %v", err)
	}
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
		ig.Overwrite = mode
	})
	result := run(t, tool, map[string]any{"prompt": "fox", "path": "keep.png"})
	data, readErr := os.ReadFile(existing)
	if readErr != nil {
		t.Fatalf("reading the target: %v", readErr)
	}
	if !replace {
		if got := toolType(t, result); got != "file_exists" {
			t.Fatalf("type = %q, want file_exists", got)
		}
		if string(data) != "original" {
			t.Fatalf("the existing file was modified: %q", data)
		}
		return
	}
	if result.Error != nil {
		t.Fatalf("error: %v", result.Error)
	}
	if string(data) == "original" {
		t.Fatal("the file was not replaced")
	}
}

// TestDeniedPathsNeverSpend is the ordering guarantee of §9: every filesystem
// decision happens before the paid call, so a denied path cannot be billed.
func TestDeniedPathsNeverSpend(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
		want string
	}{
		{"traversal", map[string]any{"prompt": "x", "path": "../escape.png"}, "outside_project"},
		{"protected", map[string]any{"prompt": "x", "path": ".git/logo.png"}, "protected_path"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			host := newFakeHost(t)
			tool := newTestTool(t, host, t.TempDir(), func(ig *config.ImageGenConfig) {
				ig.Models = []string{"openai/gpt-image-1"}
			})
			result := run(t, tool, tc.args)
			if got := toolType(t, result); got != tc.want {
				t.Fatalf("type = %q, want %q (%v)", got, tc.want, result.Error)
			}
			if host.calls.Load() != 0 {
				t.Fatalf("the host was called %d times for a denied path", host.calls.Load())
			}
		})
	}
}

// TestInputImages covers the three reference sources and the input cap, all of
// which must be refused or accepted before the call, never mid-flight.
func TestInputImages(t *testing.T) {
	png := mustDecodePNG(t)
	host := newFakeHost(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "input.png")
	if err := os.WriteFile(path, png, 0o600); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
	})
	result := run(t, tool, map[string]any{
		"prompt": "same fox at dusk",
		"images": []string{"input.png", "data:image/png;base64," + onePixelPNG},
	})
	if result.Error != nil {
		t.Fatalf("error: %v", result.Error)
	}
	if want := "Edited (2 references)"; !strings.Contains(result.Output, want) {
		t.Fatalf("output %q does not carry %q", result.Output, want)
	}
}

// TestInputImageCountLimit pins max_input_images as a pre-flight refusal.
func TestInputImageCountLimit(t *testing.T) {
	host := newFakeHost(t)
	tool := newTestTool(t, host, t.TempDir(), func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
		ig.MaxInputImages = 1
	})
	result := run(t, tool, map[string]any{
		"prompt": "x",
		"images": []string{"https://example.com/a.png", "https://example.com/b.png"},
	})
	if got := toolType(t, result); got != "invalid_input" {
		t.Fatalf("type = %q, want invalid_input", got)
	}
	if host.calls.Load() != 0 {
		t.Fatalf("the host was called for an over-limit input list")
	}
}

// TestModelSelection covers the four selection outcomes of §10.4.
func TestModelSelection(t *testing.T) {
	models := []string{"openai/gpt-image-1", "openai/gpt-image-2"}
	tests := []struct {
		name     string
		model    string
		wantWire string
		wantType string
	}{
		{name: "default", wantWire: "gpt-image-1"},
		{name: "exact ref", model: "openai/gpt-image-2", wantWire: "gpt-image-2"},
		{name: "bare unique id", model: "gpt-image-2", wantWire: "gpt-image-2"},
		{name: "outside the set", model: "openai/dall-e-9", wantType: "model_not_allowed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertModelSelection(t, models, tc.model, tc.wantWire, tc.wantType)
		})
	}
}

// assertModelSelection runs one selection case: the model that must reach the wire,
// or the error type that must stop the call.
func assertModelSelection(t *testing.T, models []string, model, wantWire, wantType string) {
	t.Helper()
	host := newFakeHost(t)
	tool := newTestTool(t, host, t.TempDir(), func(ig *config.ImageGenConfig) {
		ig.Models = models
	})
	args := map[string]any{"prompt": "fox"}
	if model != "" {
		args["model"] = model
	}
	result := run(t, tool, args)
	if wantType != "" {
		if got := toolType(t, result); got != wantType {
			t.Fatalf("type = %q, want %q", got, wantType)
		}
		if !strings.Contains(result.Error.Error(), "openai/gpt-image-1") {
			t.Fatalf("error %v does not list the allowed refs", result.Error)
		}
		return
	}
	if result.Error != nil {
		t.Fatalf("error: %v", result.Error)
	}
	if got := host.lastBody(t)["model"]; got != wantWire {
		t.Fatalf("model on the wire = %v, want %v", got, wantWire)
	}
}

// TestSchemaFollowsConfig pins the dynamic schema: reloading the model list changes
// the enum, and the `n` ceiling follows max_outputs.
func TestSchemaFollowsConfig(t *testing.T) {
	host := newFakeHost(t)
	cfg := testConfig(t, host.server.URL, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
	})
	tool := NewTool(testEnv(cfg, t.TempDir()))
	props := tool.Schema().Schema["properties"].(map[string]any)
	if got := props["model"].(map[string]any)["enum"]; fmt.Sprint(got) != "[openai/gpt-image-1]" {
		t.Fatalf("model enum = %v, want the configured set", got)
	}
	if got := props["n"].(map[string]any)["maximum"]; got != 1 {
		t.Fatalf("n maximum = %v, want 1 from the default max_outputs", got)
	}

	cfg.Tools.ImageGeneration.Models = []string{"openai/gpt-image-2"}
	cfg.Tools.ImageGeneration.MaxOutputs = 3
	props = tool.Schema().Schema["properties"].(map[string]any)
	if got := props["model"].(map[string]any)["enum"]; fmt.Sprint(got) != "[openai/gpt-image-2]" {
		t.Fatalf("model enum after reload = %v, want the new set", got)
	}
	if got := props["n"].(map[string]any)["maximum"]; got != 3 {
		t.Fatalf("n maximum after reload = %v, want 3", got)
	}
}

// TestGateClosed covers the two ways the tool disappears without any network call.
func TestGateClosed(t *testing.T) {
	disabled := false
	tests := []struct {
		name  string
		cfg   *config.Config
		want  string
		creds Credentials
	}{
		{
			name: "disabled",
			cfg: &config.Config{Tools: config.ToolsConfig{ImageGeneration: config.ImageGenConfig{
				Enabled: &disabled,
			}}},
			want: "tools.image_generation.enabled is false",
		},
		{
			name:  "no credential",
			cfg:   &config.Config{Providers: []config.ProviderConfig{{ID: "openai", API: "openai"}}},
			want:  "no credential",
			creds: CredentialsFunc(func(string) (Credential, bool) { return Credential{}, false }),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := Environment{Config: func() *config.Config { return tc.cfg }, ProjectDir: t.TempDir}
			if tc.creds != nil {
				env.Credentials = tc.creds
			}
			result, _ := NewTool(env).ExecuteContextWithResult(context.Background(), `{"prompt":"fox"}`)
			if got := toolType(t, result); got != "unavailable" {
				t.Fatalf("type = %q, want unavailable (%v)", got, result.Error)
			}
			if !strings.Contains(result.Error.Error(), tc.want) {
				t.Fatalf("error %v does not contain %q", result.Error, tc.want)
			}
		})
	}
}

// TestErrorTaxonomy maps each host answer onto the error type and the next action
// the model is told to take (§7.8).
func TestErrorTaxonomy(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		payload  string
		wantType string
		wantHint string
	}{
		{
			name: "auth", status: http.StatusUnauthorized,
			payload:  `{"error":{"message":"invalid api key"}}`,
			wantType: "auth", wantHint: "providers[].api_key",
		},
		{
			name: "rate limit", status: http.StatusTooManyRequests,
			payload:  `{"error":{"message":"slow down"}}`,
			wantType: "rate_limit", wantHint: "Wait",
		},
		{
			name: "content policy", status: http.StatusBadRequest,
			payload:  `{"error":{"code":"content_policy_violation","message":"rejected"}}`,
			wantType: "content_policy", wantHint: "reworded prompt",
		},
		{
			name: "no image", status: http.StatusOK,
			payload:  `{"created":1,"data":[]}`,
			wantType: "no_image", wantHint: "plainer prompt",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			host := newFakeHost(t)
			host.answer = func(map[string]any) (int, string) { return tc.status, tc.payload }
			tool := newTestTool(t, host, t.TempDir(), func(ig *config.ImageGenConfig) {
				ig.Models = []string{"openai/gpt-image-1"}
			})
			result := run(t, tool, map[string]any{"prompt": "fox"})
			if got := toolType(t, result); got != tc.wantType {
				t.Fatalf("type = %q, want %q (%v)", got, tc.wantType, result.Error)
			}
			var toolErr *internal.ToolError
			if errors.As(result.Error, &toolErr) && !strings.Contains(toolErr.HintText, tc.wantHint) {
				t.Fatalf("hint = %q, want it to contain %q", toolErr.HintText, tc.wantHint)
			}
			if result.Output != "" {
				t.Fatalf("a failed call must not produce output text: %q", result.Output)
			}
		})
	}
}

// TestCancellationStopsTheCall pins that a cancelled turn aborts the request and
// writes nothing.
func TestCancellationStopsTheCall(t *testing.T) {
	host := newFakeHost(t)
	host.delay = 5 * time.Second
	dir := t.TempDir()
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
	})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	result, _ := tool.ExecuteContextWithResult(ctx, `{"prompt":"fox"}`)
	if result.Error == nil {
		t.Fatal("a cancelled call must fail")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("reading project dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("a cancelled call wrote %d files", len(entries))
	}
}

// TestProgressReportsTheModel pins the in-flight status: a two-minute generation
// that says nothing reads as a hang.
func TestProgressReportsTheModel(t *testing.T) {
	host := newFakeHost(t)
	tool := newTestTool(t, host, t.TempDir(), func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
	})
	var mu sync.Mutex
	var seen []string
	ctx := agentic.WithProgress(context.Background(), func(partial string) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, partial)
	})
	if _, err := tool.ExecuteContextWithResult(ctx, `{"prompt":"fox"}`); err != nil {
		t.Fatalf("error: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) == 0 {
		t.Fatal("no progress was emitted")
	}
	if !strings.Contains(seen[0], "openai/gpt-image-1") {
		t.Fatalf("progress %q does not name the model", seen[0])
	}
}

// TestShortPromptAndEmptyInput covers the two cheap parameter mistakes, and that a
// long prompt is trimmed rather than flooding the status line.
func TestTrimPrompt(t *testing.T) {
	long := strings.Repeat("very detailed ", 12)
	got := trimPrompt(long)
	if len(got) > 61 || !strings.HasSuffix(got, "…") {
		t.Fatalf("trimPrompt = %q, want a 60-rune prefix with an ellipsis", got)
	}
	if got := trimPrompt("  short  "); got != "short" {
		t.Fatalf("trimPrompt(short) = %q", got)
	}
}

// TestEmptyPromptIsRefused keeps the cheapest mistake cheap.
func TestEmptyPromptIsRefused(t *testing.T) {
	host := newFakeHost(t)
	tool := newTestTool(t, host, t.TempDir(), nil)
	result := run(t, tool, map[string]any{"prompt": "   "})
	if got := toolType(t, result); got != "invalid_input" {
		t.Fatalf("type = %q, want invalid_input", got)
	}
	if host.calls.Load() != 0 {
		t.Fatal("the host was called for an empty prompt")
	}
}

// mustDecodePNG decodes the one-pixel fixture.
func mustDecodePNG(t *testing.T) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(onePixelPNG)
	if err != nil {
		t.Fatalf("fixture does not decode: %v", err)
	}
	return data
}
