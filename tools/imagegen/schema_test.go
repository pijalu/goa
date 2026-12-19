// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// schemaTestConfig builds a config whose explicit image model list selects the
// named provider routes, so a test can control which protocols are allowed.
func schemaTestConfig(t *testing.T, providers []config.ProviderConfig, models []string) *config.Config {
	t.Helper()
	enabled := true
	return &config.Config{
		Providers: providers,
		Tools: config.ToolsConfig{ImageGeneration: config.ImageGenConfig{
			Enabled: &enabled,
			Models:  models,
		}},
	}
}

// schemaPropertiesFor runs Schema over cfg and returns its property map.
func schemaPropertiesFor(t *testing.T, cfg *config.Config) map[string]any {
	t.Helper()
	tool := NewTool(testEnv(cfg, t.TempDir()))
	return tool.Schema().Schema["properties"].(map[string]any)
}

// propertyDescription is the description string of one schema property.
func propertyDescription(t *testing.T, props map[string]any, key string) string {
	t.Helper()
	prop, ok := props[key].(map[string]any)
	if !ok {
		t.Fatalf("property %q is missing from the schema", key)
	}
	desc, _ := prop["description"].(string)
	return desc
}

// TestSchemaOmitsOptionsNoAllowedModelAccepts pins the first sufficiency rule:
// a knob every allowed model refuses is not offered to the model at all.
func TestSchemaOmitsOptionsNoAllowedModelAccepts(t *testing.T) {
	// Gemini image output: no pixel size, no background, one image per call.
	cfg := schemaTestConfig(t,
		[]config.ProviderConfig{{ID: "google", API: "google", BaseURL: "https://generativelanguage.googleapis.com"}},
		[]string{"google/gemini-2.5-flash-image"})
	props := schemaPropertiesFor(t, cfg)
	for _, omitted := range []string{"size", "background", "n"} {
		if _, ok := props[omitted]; ok {
			t.Errorf("schema offers %q, but no allowed model accepts it", omitted)
		}
	}
	for _, kept := range []string{"prompt", "path", "model", "images", "aspect", "resolution", "output_format"} {
		if _, ok := props[kept]; !ok {
			t.Errorf("schema omits %q, which an allowed model accepts", kept)
		}
	}
}

// TestSchemaOmitsAspectAndResolutionOnHostedTool covers the other omission
// direction: the hosted Responses tool takes a pixel size but no ratio/tier.
func TestSchemaOmitsAspectAndResolutionOnHostedTool(t *testing.T) {
	cfg := schemaTestConfig(t,
		[]config.ProviderConfig{{ID: "openai-codex", API: "openai-codex", Endpoint: "https://chatgpt.com/backend-api"}},
		[]string{"openai-codex/gpt-6-luna"})
	props := schemaPropertiesFor(t, cfg)
	for _, omitted := range []string{"aspect", "resolution", "n"} {
		if _, ok := props[omitted]; ok {
			t.Errorf("schema offers %q, but the hosted model refuses it", omitted)
		}
	}
	for _, kept := range []string{"size", "background", "output_format", "images"} {
		if _, ok := props[kept]; !ok {
			t.Errorf("schema omits %q, which the hosted model accepts", kept)
		}
	}
}

// TestSchemaMarksWhichModelsAcceptAndRefuseEachOption pins the per-option
// model marking: with two allowed models whose protocols differ, every option
// names the models that accept it and the ones that refuse it.
func TestSchemaMarksWhichModelsAcceptAndRefuseEachOption(t *testing.T) {
	cfg := schemaTestConfig(t,
		[]config.ProviderConfig{
			{ID: "openai", API: "openai", BaseURL: "https://api.openai.com/v1"},
			{ID: "openai-codex", API: "openai-codex", Endpoint: "https://chatgpt.com/backend-api"},
		},
		[]string{"openai/gpt-image-1", "openai-codex/gpt-6-luna"})
	props := schemaPropertiesFor(t, cfg)

	aspect := propertyDescription(t, props, "aspect")
	if !strings.Contains(aspect, "accepted by: openai/gpt-image-1") ||
		!strings.Contains(aspect, "refused by: openai-codex/gpt-6-luna") {
		t.Errorf("aspect description = %q, want it to name who accepts and who refuses it", aspect)
	}
	size := propertyDescription(t, props, "size")
	if !strings.Contains(size, "accepted by: openai/gpt-image-1, openai-codex/gpt-6-luna") ||
		!strings.Contains(size, "refused by: none") {
		t.Errorf("size description = %q, want both models listed as accepting", size)
	}
	n := propertyDescription(t, props, "n")
	if !strings.Contains(n, "accepted by: openai/gpt-image-1") ||
		!strings.Contains(n, "refused by: openai-codex/gpt-6-luna") {
		t.Errorf("n description = %q, want acceptance and refusal named", n)
	}
}

// TestSchemaNarrowsEnumsToWhatAllowedModelsHonour pins the vocabulary side of
// sufficiency: a value a model refuses is dropped from the union the schema
// advertises, including values narrowed by a model's published descriptor.
func TestSchemaNarrowsEnumsToWhatAllowedModelsHonour(t *testing.T) {
	imagen := []schema.ImageModelRef{{Provider: "google", Model: "imagen-4", API: schema.ApiGoogleImagen}}
	formats := optionProbes["output_format"].support(imagen)
	if strings.Join(formats.values, ",") != "png,jpeg" {
		t.Errorf("output_format values = %v, want png,jpeg (webp is refused)", formats.values)
	}

	descriptor := []schema.ImageModelRef{{
		Provider: "openrouter",
		Model:    "recraft/v3",
		API:      schema.ApiOpenRouterImages,
		Params: map[string]schema.ParamSpec{
			"aspect_ratio": schema.EnumParam("1:1", "16:9"),
		},
	}}
	aspects := optionProbes["aspect"].support(descriptor)
	if strings.Join(aspects.values, ",") != "1:1,16:9" {
		t.Errorf("aspect values = %v, want the published descriptor enum", aspects.values)
	}
	if !aspects.supported() || len(aspects.refused) != 0 {
		t.Errorf("aspect support = %+v, want the model accepted with its published values", aspects)
	}
}

// TestImagesOmittedWhenNoAllowedModelEdits covers the reference array when the
// only allowed model cannot accept input images.
func TestImagesOmittedWhenNoAllowedModelEdits(t *testing.T) {
	refs := []schema.ImageModelRef{{Provider: "google", Model: "imagen-4", API: schema.ApiGoogleImagen}}
	props := capabilityProperties(&config.Config{}, refs, refNamesList(refs))
	if _, ok := props["images"]; ok {
		t.Fatal("images advertised even though the allowed model refuses input images")
	}
}

// TestImagesMaxItemsHonoursModelDescriptorCap pins that the advertised maximum
// is narrowed to the reference count the model publishes.
func TestImagesMaxItemsHonoursModelDescriptorCap(t *testing.T) {
	cfg := &config.Config{Tools: config.ToolsConfig{ImageGeneration: config.ImageGenConfig{MaxInputImages: 4}}}
	refs := []schema.ImageModelRef{{
		Provider: "openrouter",
		Model:    "recraft/v3",
		API:      schema.ApiOpenRouterImages,
		Params: map[string]schema.ParamSpec{
			"input_references": schema.RangeParam(0, 2),
		},
	}}
	props := capabilityProperties(cfg, refs, refNamesList(refs))
	maxItems, ok := props["images"].(map[string]any)["maxItems"].(int)
	if !ok || maxItems != 2 {
		t.Fatalf("images maxItems = %v, want 2 from the model descriptor", props["images"])
	}
}

// TestPreflightUnsupportedOptionCarriesDetail pins the model-facing error: a
// pre-flight refusal has no host message, so Detail must still say what was
// refused and which model refused it.
func TestPreflightUnsupportedOptionCarriesDetail(t *testing.T) {
	cfg := schemaTestConfig(t,
		[]config.ProviderConfig{{ID: "openai-codex", API: "openai-codex", Endpoint: "https://chatgpt.com/backend-api"}},
		[]string{"openai-codex/gpt-6-luna"})
	tool := NewTool(testEnv(cfg, t.TempDir()))
	result, err := tool.ExecuteContextWithResult(context.Background(),
		`{"prompt":"a red fox","aspect":"16:9"}`)
	if err == nil {
		t.Fatal("an option the allowed model refuses must fail pre-flight")
	}
	var toolErr *internal.ToolError
	if !errors.As(result.Error, &toolErr) {
		t.Fatalf("error %v is not a *internal.ToolError", result.Error)
	}
	if toolErr.Type != "unsupported_option" {
		t.Fatalf("Type = %q, want unsupported_option", toolErr.Type)
	}
	if strings.TrimSpace(toolErr.Detail) == "" {
		t.Fatal("Detail is empty; a pre-flight unsupported_option needs a usable explanation")
	}
	if !strings.Contains(toolErr.Detail, "aspect") {
		t.Errorf("Detail = %q, want it to name the refused option", toolErr.Detail)
	}
}
