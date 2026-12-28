// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"context"
	"encoding/base64"
	"github.com/pijalu/goa/internal/testenv"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// TestToolAccessors pins the metadata the registry reads: the name the model calls,
// the deferred marker, and the embedded docs, so a missing `//go:embed` fails here
// rather than as an empty tool description at runtime.
func TestToolAccessors(t *testing.T) {
	tool := NewTool(Environment{})
	if !tool.Deferred() {
		t.Error("Deferred() = false, want true: the schema stays out of the wire tool array")
	}
	if got := tool.Name(); got != ToolImageGen {
		t.Errorf("Name() = %q, want %q", got, ToolImageGen)
	}
	if got := tool.ShortDoc(); strings.TrimSpace(got) == "" {
		t.Error("ShortDoc() is empty, want the embedded one-liner")
	}
	if got := tool.LongDoc(); !strings.Contains(got, ToolImageGen) {
		t.Errorf("LongDoc() does not mention %q, got %q", ToolImageGen, got)
	}
	if got := tool.Examples(); len(got) != 2 {
		t.Fatalf("Examples() = %d entries, want 2", len(got))
	}
}

// TestExecuteAndExecuteContextDriveTheSameRun covers both entry points: they exist so
// an older caller and a context-aware one reach one implementation.
func TestExecuteAndExecuteContextDriveTheSameRun(t *testing.T) {
	host := newFakeHost(t, onePixelPNG)
	tool := newTestTool(t, host, t.TempDir(), nil)

	out, err := tool.Execute(`{"prompt":"a red fox"}`)
	if err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	if !strings.Contains(out, "Saved:") {
		t.Fatalf("Execute() output = %q, want it to report the saved file", out)
	}

	out, err = tool.ExecuteContext(context.Background(), `{"prompt":"a red fox"}`)
	if err != nil {
		t.Fatalf("ExecuteContext() error = %v", err)
	}
	if !strings.Contains(out, "Saved:") {
		t.Fatalf("ExecuteContext() output = %q, want it to report the saved file", out)
	}
	if got := host.calls.Load(); got != 2 {
		t.Fatalf("host calls = %d, want 2 (one per entry point)", got)
	}
}

// TestLoopHintsStatus is the pre-execution status line: it must name the prompt while
// the request is in flight, and stay empty rather than panic on unparsable arguments.
func TestLoopHintsStatus(t *testing.T) {
	status := NewTool(Environment{}).LoopHints().Status
	if got := status(`{"prompt":"a red fox in snow"}`); !strings.Contains(got, "a red fox in snow") {
		t.Errorf("status = %q, want it to carry the prompt", got)
	}
	if got := status(`not json`); got != "" {
		t.Errorf("status on bad JSON = %q, want empty", got)
	}
}

// TestImageGenAvailabilityStrings keeps the reported reason identical to the gate's
// own wording, so a closed tool reads the same wherever it is described.
func TestImageGenAvailabilityStrings(t *testing.T) {
	cases := []struct {
		name string
		cfg  *config.Config
		want string
	}{
		{"no config", nil, "no configuration is loaded"},
		{"disabled", func() *config.Config {
			off := false
			cfg := gateConfig(nil)
			cfg.Tools.ImageGeneration.Enabled = &off
			return cfg
		}(), "tools.image_generation.enabled is false"},
		{"no image provider", &config.Config{}, "no configured provider can serve images"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ImageGenAvailability(tc.cfg, anyCreds); !strings.Contains(got, tc.want) {
				t.Fatalf("ImageGenAvailability() = %q, want it to contain %q", got, tc.want)
			}
		})
	}
	if got := ImageGenAvailability(gateConfig(nil), anyCreds); got != "" {
		t.Fatalf("ImageGenAvailability() on an open gate = %q, want empty", got)
	}
}

// TestNoCodecErrorNamesTheProtocol covers both branches: a ref that names a protocol
// with no codec, and a ref whose provider has no image protocol at all.
func TestNoCodecErrorNamesTheProtocol(t *testing.T) {
	withAPI := noCodecError(schema.ImageModelRef{Provider: "acme", Model: "m", API: "acme-images"})
	if withAPI.Type != "unavailable" {
		t.Errorf("Type = %q, want unavailable", withAPI.Type)
	}
	if !strings.Contains(withAPI.Detail, `"acme-images"`) {
		t.Errorf("Detail = %q, want it to name the unregistered protocol", withAPI.Detail)
	}
	withoutAPI := noCodecError(schema.ImageModelRef{Provider: "acme", Model: "m"})
	if !strings.Contains(withoutAPI.Detail, `provider "acme"`) {
		t.Errorf("Detail = %q, want it to name the provider", withoutAPI.Detail)
	}
	if !strings.Contains(withoutAPI.HintText, string(schema.ApiOpenAIImages)) {
		t.Errorf("HintText = %q, want it to list the protocols this build serves", withoutAPI.HintText)
	}
}

// TestNoProtocolDetail distinguishes "the ref names a protocol" from "the provider
// declares none".
func TestNoProtocolDetail(t *testing.T) {
	if got := noProtocolDetail(schema.ApiGoogleImages); got != string(schema.ApiGoogleImages) {
		t.Errorf("noProtocolDetail() = %q, want the api back", got)
	}
	if got := noProtocolDetail(""); !strings.Contains(got, "none of its declared APIs") {
		t.Errorf("noProtocolDetail(\"\") = %q, want the empty-api wording", got)
	}
}

// TestImageProtocolNames is the hint's protocol list: stable, non-empty, and free of
// blanks a formatter could render as an empty bullet.
func TestImageProtocolNames(t *testing.T) {
	names := imageProtocolNames()
	if len(names) == 0 {
		t.Fatal("imageProtocolNames() is empty, want every registered protocol")
	}
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			t.Fatalf("imageProtocolNames() = %v, want no empty entries", names)
		}
	}
}

// TestNoImageDetail surfaces the host's own sentence, on one line, because that is
// where a refusal is explained.
func TestNoImageDetail(t *testing.T) {
	if got := noImageDetail(nil); !strings.Contains(got, "no text") {
		t.Errorf("noImageDetail(nil) = %q, want the no-response wording", got)
	}
	if got := noImageDetail(&schema.ImageResponse{}); !strings.Contains(got, "no text") {
		t.Errorf("noImageDetail(empty) = %q, want the no-text wording", got)
	}
	response := &schema.ImageResponse{Text: "\n  the prompt was refused\nbecause policy\n"}
	if got := noImageDetail(response); got != "the prompt was refused" {
		t.Errorf("noImageDetail() = %q, want the first non-empty line", got)
	}
}

// TestFirstLine is the small helper every one-line rendering shares.
func TestFirstLine(t *testing.T) {
	cases := map[string]string{
		"":                      "",
		"\n \t\n":               "",
		"only line":             "only line",
		"  padded  \nsecond":    "padded",
		"\n\nthird\nfourth\n":   "third",
		"no trailing newline":   "no trailing newline",
		"win\r\nline\r\nsecond": "win",
	}
	for input, want := range cases {
		if got := firstLine(input); got != want {
			t.Errorf("firstLine(%q) = %q, want %q", input, got, want)
		}
	}
}

// TestSavedOrZero returns the produced images so the cost multiplies by what was
// rendered, not by what was asked for.
func TestSavedOrZero(t *testing.T) {
	if got := savedOrZero(nil); got != nil {
		t.Fatalf("savedOrZero(nil) = %v, want nil", got)
	}
	assets := []schema.ImageAsset{{MimeType: "image/png"}}
	if got := savedOrZero(&schema.ImageResponse{Images: assets}); len(got) != 1 {
		t.Fatalf("savedOrZero() = %d assets, want 1", len(got))
	}
}

// TestCostLine omits both halves when unknown: a guessed cost is worse than none.
func TestCostLine(t *testing.T) {
	ref := schema.ImageModelRef{Provider: "openai", Model: "gpt-image-1"}
	free := call{ref: ref, jail: layout{cfg: config.ImageGenConfig{}}}
	if got := costLine(free, &schema.ImageResponse{Images: []schema.ImageAsset{{}}}); got != "" {
		t.Errorf("costLine() with no price and no usage = %q, want empty", got)
	}
	priced := call{ref: ref, jail: layout{cfg: config.ImageGenConfig{ImageCostUSD: 0.04}}}
	got := costLine(priced, &schema.ImageResponse{Images: []schema.ImageAsset{{}, {}}})
	if !strings.Contains(got, "≈ $0.08") {
		t.Errorf("costLine() = %q, want two images at $0.04 rendered as ≈ $0.08", got)
	}
	withUsage := costLine(priced, &schema.ImageResponse{
		Images: []schema.ImageAsset{{}},
		Usage:  map[string]any{"input_tokens": float64(120), "output_tokens": float64(4)},
	})
	if !strings.Contains(withUsage, "120 in / 4 out tokens") {
		t.Errorf("costLine() = %q, want the host's usage in the same line", withUsage)
	}
	if !strings.Contains(withUsage, " · ") {
		t.Errorf("costLine() = %q, want the two halves joined", withUsage)
	}
}

// TestUsageLine covers the four shapes a host's usage block can take.
func TestUsageLine(t *testing.T) {
	cases := []struct {
		name  string
		usage map[string]any
		want  string
	}{
		{"none", nil, ""},
		{"empty", map[string]any{}, ""},
		{"both", map[string]any{"prompt_tokens": float64(9), "completion_tokens": float64(3)}, "9 in / 3 out tokens"},
		{"input only", map[string]any{"promptTokenCount": float64(9)}, "9 in tokens"},
		{"output only", map[string]any{"candidatesTokenCount": float64(3)}, "3 out tokens"},
		{"int values", map[string]any{"input_tokens": 7}, "7 in tokens"},
		{"unusable", map[string]any{"input_tokens": "many"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := usageLine(&schema.ImageResponse{Usage: tc.usage}); got != tc.want {
				t.Fatalf("usageLine() = %q, want %q", got, tc.want)
			}
		})
	}
	if got := usageLine(nil); got != "" {
		t.Fatalf("usageLine(nil) = %q, want empty", got)
	}
}

// TestByteSize is the size rendering every path line shares.
func TestByteSize(t *testing.T) {
	cases := map[int]string{
		0:                         "0 B",
		1023:                      "1023 B",
		1024:                      "1.0 KiB",
		1536:                      "1.5 KiB",
		1024 * 1024:               "1.0 MiB",
		3 * 1024 * 1024 / 2:       "1.5 MiB",
		1024 * 1024 * 1024:        "1.0 GiB",
		5 * 1024 * 1024 * 1024:    "5.0 GiB",
		1024 * 1024 * 1024 * 1024: "1.0 TiB",
	}
	for count, want := range cases {
		if got := byteSize(count); got != want {
			t.Errorf("byteSize(%d) = %q, want %q", count, got, want)
		}
	}
}

// TestExtensionFor maps the sniffed formats a host can return.
func TestExtensionFor(t *testing.T) {
	cases := map[string]string{"jpeg": ".jpg", "webp": ".webp", "png": ".png", "": ".png"}
	for format, want := range cases {
		if got := extensionFor(format); got != want {
			t.Errorf("extensionFor(%q) = %q, want %q", format, got, want)
		}
	}
}

// TestWriteErrorShape keeps every filesystem failure in the one taxonomy the model
// reads, with the target named so the fix is obvious.
func TestWriteErrorShape(t *testing.T) {
	err := writeError("/tmp/x.png", os.ErrPermission)
	if err.Type != "invalid_input" {
		t.Errorf("Type = %q, want invalid_input", err.Type)
	}
	if !strings.Contains(err.Detail, "/tmp/x.png") {
		t.Errorf("Detail = %q, want it to name the target", err.Detail)
	}
	if !strings.Contains(err.HintText, "permissions") {
		t.Errorf("HintText = %q, want it to name the likely fix", err.HintText)
	}
}

// TestWriteAtomicFailsWhenTheDirectoryIsAFile exercises the create-temp failure path
// through a real filesystem condition rather than a stub.
func TestWriteAtomicFailsWhenTheDirectoryIsAFile(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("seeding the blocker: %v", err)
	}
	err := writeAtomic(filepath.Join(blocker, "image.png"), []byte("bytes"))
	if err == nil {
		t.Fatal("writeAtomic() = nil, want a failure when the directory cannot be created")
	}
	if err.Type != "invalid_input" {
		t.Fatalf("Type = %q, want invalid_input", err.Type)
	}
	if !strings.Contains(err.Detail, "cannot create directory") {
		t.Fatalf("Detail = %q, want it to name the directory that could not be created", err.Detail)
	}
}

// TestDefaultStemIsUniqueAndPrefixed: two calls must never collide, and the name must
// carry no clock reading.
func TestDefaultStemIsUniqueAndPrefixed(t *testing.T) {
	dir := t.TempDir()
	first, err := defaultStem(dir)
	if err != nil {
		t.Fatalf("defaultStem() error = %v", err)
	}
	second, err := defaultStem(dir)
	if err != nil {
		t.Fatalf("defaultStem() error = %v", err)
	}
	if first == second {
		t.Fatalf("defaultStem() returned %q twice, want unique names", first)
	}
	if want := filepath.Join(dir, "image_"); !strings.HasPrefix(first, want) {
		t.Fatalf("defaultStem() = %q, want the %q prefix", first, want)
	}
	if got := len(filepath.Base(first)); got != len("image_")+16 {
		t.Fatalf("defaultStem() basename length = %d, want image_ + 16 hex characters", got)
	}
}

// TestJoinRefsRendersAStableList is the ambiguity message: sorted, config-spelled, and
// tolerant of a ref with no provider (the bare-model case).
func TestJoinRefsRendersAStableList(t *testing.T) {
	got := joinRefs([]schema.ImageModelRef{
		{Provider: "openrouter", Model: "b-model"},
		{Provider: "openai", Model: "a-model"},
		{Model: "bare-model"},
	})
	if got != "bare-model, openai/a-model, openrouter/b-model" {
		t.Fatalf("joinRefs() = %q, want the refs sorted and spelled as config does", got)
	}
	if got := joinRefs(nil); got != "" {
		t.Fatalf("joinRefs(nil) = %q, want empty", got)
	}
}

// TestNoProviderReason lists the protocols a provider could declare, because the fix
// is choosing one.
func TestNoProviderReason(t *testing.T) {
	reason := noProviderReason()
	if !strings.Contains(reason, "no configured provider can serve images") {
		t.Fatalf("noProviderReason() = %q, want the headline", reason)
	}
	for _, api := range imageProtocolNames() {
		if !strings.Contains(reason, api) {
			t.Errorf("noProviderReason() = %q, want it to offer %q", reason, api)
		}
	}
}

// TestImageOptionsKeepsOnlyStrings: the provider `extra` block is free-form YAML, and
// only scalar strings are request options — a nested map is a config shape this layer
// must not guess at.
func TestImageOptionsKeepsOnlyStrings(t *testing.T) {
	provider := config.ProviderConfig{Extra: map[string]any{
		"image_input": "edits",
		"nested":      map[string]any{"mode": "edits"},
		"count":       3,
	}}
	options := imageOptions(provider)
	if got := options["image_input"]; got != "edits" {
		t.Fatalf("imageOptions()[image_input] = %q, want edits", got)
	}
	if len(options) != 1 {
		t.Fatalf("imageOptions() = %v, want only the string-valued key", options)
	}
	if got := imageOptions(config.ProviderConfig{}); len(got) != 0 {
		t.Fatalf("imageOptions(empty) = %v, want an empty map", got)
	}
}

// TestModelSetDefaultAndFind covers every way a model argument resolves: the empty
// default, an exact `provider/model` ref, a unique bare id, and the not-found cases.
func TestModelSetDefaultAndFind(t *testing.T) {
	if _, ok := (ModelSet{}).Default(); ok {
		t.Fatal("Default() on an empty set = true, want false")
	}
	set := modelSetFixture()
	if ref, ok := set.Default(); !ok || refNames(ref) != "openai/gpt-image-1" {
		t.Fatalf("Default() = %q, %v, want the first ref", refNames(ref), ok)
	}
	cases := []findCase{
		{"empty asks for the default", "", "openai/gpt-image-1"},
		{"exact ref", "openrouter/google/gemini-3-pro-image", "openrouter/google/gemini-3-pro-image"},
		{"unique bare id", "imagen-4", "google/imagen-4"},
		{"unknown ref", "openrouter/unknown", ""},
		{"unknown bare", "nothing-like-this", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { tc.assertResolution(t, set) })
	}
}

// findCase is one model-argument resolution case: the argument and what it must
// resolve to ("" means not found).
type findCase struct {
	name  string
	model string
	want  string
}

// assertResolution runs one case against a set.
func (tc findCase) assertResolution(t *testing.T, set ModelSet) {
	t.Helper()
	ref, ok, err := set.Find(tc.model)
	if err != nil {
		t.Fatalf("Find(%q) error = %v, want none", tc.model, err)
	}
	if tc.want == "" {
		if ok {
			t.Fatalf("Find(%q) = %q, want not found", tc.model, refNames(ref))
		}
		return
	}
	if !ok || refNames(ref) != tc.want {
		t.Fatalf("Find(%q) = %q, %v, want %q", tc.model, refNames(ref), ok, tc.want)
	}
}

// TestModelSetFindRefusesAmbiguity: two providers serving one bare model id is a
// question only the caller can answer, and the error names both candidates.
func TestModelSetFindRefusesAmbiguity(t *testing.T) {
	_, _, err := modelSetFixture().Find("gpt-image-1")
	if err == nil {
		t.Fatal("Find(ambiguous bare id) = nil error, want an ambiguity error")
	}
	for _, want := range []string{"openai/gpt-image-1", "openrouter/gpt-image-1"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("ambiguity error = %q, want it to name %q", err, want)
		}
	}
}

// modelSetFixture is a set with a clean default, a unique bare id, one ambiguous bare
// id, and a provider-qualified model id that itself contains a slash.
func modelSetFixture() ModelSet {
	return ModelSet{Refs: []schema.ImageModelRef{
		{Provider: "openai", Model: "gpt-image-1"},
		{Provider: "openrouter", Model: "google/gemini-3-pro-image"},
		{Provider: "openrouter", Model: "gpt-image-1"},
		{Provider: "google", Model: "imagen-4"},
	}}
}

// TestValidateShapeTable covers the geometry rules that must be decided before the
// first network byte, since each rejected combination is a request not paid for.
func TestValidateShapeTable(t *testing.T) {
	cases := []struct {
		name string
		p    params
		want string
	}{
		{"size with aspect", params{Size: "1024x1024", Aspect: "1:1"}, "size cannot be combined"},
		{"size with resolution", params{Size: "1024x1024", Resolution: "2K"}, "size cannot be combined"},
		{"bad aspect", params{Aspect: "5:4"}, "aspect"},
		{"bad resolution", params{Resolution: "8K"}, "resolution"},
		{"bad output format", params{OutputFormat: "gif"}, "output_format"},
		{"valid shape", params{Aspect: "16:9", Resolution: "2K", OutputFormat: "webp"}, ""},
		{"valid size", params{Size: "512x512"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.p.validateShape()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("validateShape() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("validateShape() = nil, want an error mentioning %q", tc.want)
			}
			if !strings.Contains(err.Detail, tc.want) {
				t.Fatalf("validateShape().Detail = %q, want it to mention %q", err.Detail, tc.want)
			}
		})
	}
}

// TestValidateBackground covers the background enum: an unknown mode is refused rather
// than silently dropped.
func TestValidateBackground(t *testing.T) {
	if err := (params{Background: ""}).validateBackground(); err != nil {
		t.Fatalf("validateBackground(empty) = %v, want nil", err)
	}
	if err := (params{Background: "transparent"}).validateBackground(); err != nil {
		t.Fatalf("validateBackground(transparent) = %v, want nil", err)
	}
	err := (params{Background: "glitter"}).validateBackground()
	if err == nil {
		t.Fatal("validateBackground(glitter) = nil, want an error")
	}
	if !strings.Contains(err.Detail, "glitter") {
		t.Fatalf("Detail = %q, want it to name the rejected value", err.Detail)
	}
}

// TestCheckResponse covers the post-conditions the host is not trusted to keep.
func TestCheckResponse(t *testing.T) {
	request := schema.ImageRequest{N: 1}
	cases := []struct {
		name     string
		request  schema.ImageRequest
		response *schema.ImageResponse
		want     string
	}{
		{"nil response", request, nil, "no_image"},
		{"no images", request, &schema.ImageResponse{}, "no_image"},
		{"short count", schema.ImageRequest{N: 2}, &schema.ImageResponse{
			Images: []schema.ImageAsset{{Data: mustDecodePNG(t), MimeType: "image/png"}},
		}, "no_image"},
		{"empty data", request, &schema.ImageResponse{
			Images: []schema.ImageAsset{{MimeType: "image/png"}},
		}, "server"},
		{"unsaveable format", request, &schema.ImageResponse{
			Images: []schema.ImageAsset{{Data: mustDecodePNG(t), MimeType: "image/gif"}},
		}, "server"},
		{"good", request, &schema.ImageResponse{
			Images: []schema.ImageAsset{{Data: mustDecodePNG(t), MimeType: "image/png"}},
		}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkResponse(tc.request, tc.response)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("checkResponse() = %v, want nil", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("checkResponse() = nil, want a %q error", tc.want)
			}
			if err.Type != tc.want {
				t.Fatalf("Type = %q, want %q", err.Type, tc.want)
			}
		})
	}
}

// TestCheckResponseSurfacesHostText: a refusal-explaining sentence from the host must
// reach the model, on one line.
func TestCheckResponseSurfacesHostText(t *testing.T) {
	err := checkResponse(schema.ImageRequest{}, &schema.ImageResponse{
		Text: "I can't help with that image.\nSecond line.",
	})
	if err == nil {
		t.Fatal("checkResponse() = nil, want a no_image error")
	}
	if !strings.Contains(err.Detail, "I can't help with that image.") {
		t.Fatalf("Detail = %q, want the host's own sentence", err.Detail)
	}
	if strings.Contains(err.Detail, "Second line") {
		t.Fatalf("Detail = %q, want only the first line", err.Detail)
	}
}

// TestResolveInputSpecs covers the empty case and the local-file case: an empty list
// spends nothing, and a path is absolutised so the codec needs no working directory.
func TestResolveInputSpecs(t *testing.T) {
	if specs, err := resolveInputSpecs(nil, layout{}); err != nil || specs != nil {
		t.Fatalf("resolveInputSpecs(nil) = %v, %v, want nil, nil", specs, err)
	}
	dir := t.TempDir()
	specs, err := resolveInputSpecs([]string{"ref.png", "https://example.test/a.png"}, layout{projectDir: dir})
	if err != nil {
		t.Fatalf("resolveInputSpecs() error = %v", err)
	}
	if len(specs) != 2 {
		t.Fatalf("resolveInputSpecs() = %d specs, want 2", len(specs))
	}
	if specs[0].Path != filepath.Join(dir, "ref.png") {
		t.Errorf("spec 0 path = %q, want it absolutised under the project", specs[0].Path)
	}
	if specs[0].URL != "" {
		t.Errorf("spec 0 url = %q, want empty for a local file", specs[0].URL)
	}
	if specs[1].URL != "https://example.test/a.png" || specs[1].Path != "" {
		t.Errorf("spec 1 = %+v, want the URL kept as a reference", specs[1])
	}
}

// TestGoaHomeDirResolvesAndFallsBack: the documented home is <home>/.goa, and when no
// home can be resolved at all the working directory is a better landing spot than "/".
func TestGoaHomeDirResolvesAndFallsBack(t *testing.T) {
	home := t.TempDir()
	internal.SetGoaHome(home)
	t.Cleanup(func() { internal.SetGoaHome("") })
	if got, want := goaHomeDir(), filepath.Join(home, ".goa"); got != want {
		t.Fatalf("goaHomeDir() = %q, want %q", got, want)
	}

	// Both home sources emptied: os.UserHomeDir fails, so GoaHomeDir returns "" and
	// the fallback must be a real, writable directory rather than an empty string.
	internal.SetGoaHome("")
	t.Setenv("GOA_HOME", "")
	testenv.Home(t, "")
	if got := goaHomeDir(); got == "" {
		t.Fatal("goaHomeDir() = \"\", want the working directory fallback")
	}
}

// TestImageSessionRootIsEmptyWithoutASessionID: a session root with no session id would
// write under images/ itself, which is a shared directory no single call owns.
func TestImageSessionRootIsEmptyWithoutASessionID(t *testing.T) {
	if got := imageSessionRoot(""); got != "" {
		t.Fatalf("imageSessionRoot(\"\") = %q, want empty", got)
	}
	internal.SetGoaHome(t.TempDir())
	t.Cleanup(func() { internal.SetGoaHome("") })
	got := imageSessionRoot("session-1")
	if !strings.HasSuffix(got, filepath.Join("images", "session-1")) {
		t.Fatalf("imageSessionRoot() = %q, want it under <home>/images/<session>", got)
	}
}

// TestDecodeBase64Fixture documents that the fixture the other cases feed to checkResponse
// is real image data, so a savable-format assertion is not passing on a stub string.
func TestDecodeBase64Fixture(t *testing.T) {
	raw, err := base64.StdEncoding.DecodeString(onePixelPNG)
	if err != nil {
		t.Fatalf("decoding the fixture: %v", err)
	}
	if len(raw) < 8 || string(raw[1:4]) != "PNG" {
		t.Fatalf("fixture = %q, want real PNG bytes", raw[:8])
	}
	if !savableFormat("image/png") {
		t.Fatal("savableFormat(\"image/png\") = false, want true for the fixture's type")
	}
}
