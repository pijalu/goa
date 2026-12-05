// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openai

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// imageCallEvent renders one `response.output_item.done` SSE event carrying an
// image_generation_call item, in the shape the Codex transport was measured to
// produce (§7.5).
func imageCallEvent(t *testing.T, status string) string {
	t.Helper()
	item := map[string]any{
		"type":           "image_generation_call",
		"id":             "ig_abc",
		"status":         status,
		"result":         onePixelPNG,
		"output_format":  "png",
		"size":           "1254x1254",
		"quality":        "low",
		"background":     "opaque",
		"action":         "generate",
		"revised_prompt": "a lighthouse, revised",
	}
	payload, err := json.Marshal(map[string]any{"type": "response.output_item.done", "item": item})
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return "event: response.output_item.done\ndata: " + string(payload) + "\n\n"
}

// reasoningEvent is the decoy that must never be mistaken for the image: it carries
// base64 too (`encrypted_content`), which is why selection is by item type.
func reasoningEvent(t *testing.T) string {
	t.Helper()
	item := map[string]any{
		"type":              "reasoning",
		"id":                "rs_abc",
		"encrypted_content": strings.Repeat("QUJD", 500),
		"summary":           []any{},
	}
	payload, err := json.Marshal(map[string]any{"type": "response.output_item.done", "item": item})
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return "event: response.output_item.done\ndata: " + string(payload) + "\n\n"
}

// completedEvent is the snapshot copy of the same item, so deduplication by id is
// exercised rather than assumed.
func completedEvent(t *testing.T, status string) string {
	t.Helper()
	item := map[string]any{
		"type":          "image_generation_call",
		"id":            "ig_abc",
		"status":        status,
		"result":        onePixelPNG,
		"output_format": "png",
		"size":          "1254x1254",
	}
	payload, err := json.Marshal(map[string]any{
		"type":     "response.completed",
		"response": map[string]any{"output": []any{item}},
	})
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return "event: response.completed\ndata: " + string(payload) + "\n\n"
}

func TestResponsesImageGenerate(t *testing.T) {
	server, record := newServer(t, http.StatusOK,
		reasoningEvent(t)+imageCallEvent(t, "completed")+completedEvent(t, "completed"))
	resp, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{Model: "gpt-5.6-luna", Prompt: "a lighthouse at dusk", Size: "1024x1024"})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if record.path != "/responses" {
		t.Fatalf("path = %q, want /responses", record.path)
	}
	assertResponsesRequest(t, jsonBody(t, record.body))
	assertResponsesResponse(t, resp)
}

// assertResponsesRequest pins the request: one turn carrying the prompt, the hosted
// tool with the render options inside it, and no store.
func assertResponsesRequest(t *testing.T, body map[string]any) {
	t.Helper()
	if body["model"] != "gpt-5.6-luna" || body["stream"] != true || body["store"] != false {
		t.Fatalf("body = %+v", body)
	}
	assertPromptPart(t, body["input"])
	tools, ok := body["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools = %v", body["tools"])
	}
	tool, _ := tools[0].(map[string]any)
	if tool["type"] != "image_generation" || tool["action"] != "generate" || tool["size"] != "1024x1024" {
		t.Fatalf("tool = %+v", tool)
	}
}

// assertPromptPart pins the single user turn the hosted tool reads the prompt from.
func assertPromptPart(t *testing.T, raw any) {
	t.Helper()
	input, ok := raw.([]any)
	if !ok || len(input) != 1 {
		t.Fatalf("input = %v", raw)
	}
	turn, _ := input[0].(map[string]any)
	content, _ := turn["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("content = %v", turn["content"])
	}
	part, _ := content[0].(map[string]any)
	if part["type"] != "input_text" || part["text"] != "a lighthouse at dusk" {
		t.Fatalf("content part = %+v", part)
	}
}

// assertResponsesResponse pins the decode: one image (the duplicate snapshot item is
// deduplicated by id) with the host's echo and revised prompt.
func assertResponsesResponse(t *testing.T, resp *schema.ImageResponse) {
	t.Helper()
	if len(resp.Images) != 1 {
		t.Fatalf("images = %d, want 1 (dedup by item id)", len(resp.Images))
	}
	asset := resp.Images[0]
	if asset.MimeType != "image/png" || len(asset.Data) == 0 || asset.Height != 1 {
		t.Fatalf("image = %+v", asset)
	}
	if asset.RevisedPrompt != "a lighthouse, revised" {
		t.Fatalf("revised prompt = %q", asset.RevisedPrompt)
	}
	if resp.Rendered.Format != "png" || resp.Rendered.Size != "1254x1254" || resp.Rendered.Quality != "low" {
		t.Fatalf("rendered = %+v", resp.Rendered)
	}
}

func TestResponsesImageDocument(t *testing.T) {
	document := `{"output":[{"type":"image_generation_call","id":"ig_1","status":"completed","result":"` +
		onePixelPNG + `","output_format":"png"}]}`
	server, _ := newServer(t, http.StatusOK, document)
	resp, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{Model: "gpt-image-1", Prompt: "p"})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if len(resp.Images) != 1 {
		t.Fatalf("images = %d, want 1", len(resp.Images))
	}
}

func TestResponsesImageEditAction(t *testing.T) {
	server, record := newServer(t, http.StatusOK, imageCallEvent(t, "completed"))
	_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{Model: "m", Prompt: "make it blue", Images: []schema.ImageAssetSpec{{Data: pngBytes(t)}}})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	body := jsonBody(t, record.body)
	tools, _ := body["tools"].([]any)
	tool, _ := tools[0].(map[string]any)
	if tool["action"] != "edit" {
		t.Fatalf("action = %v, want edit when inputs are supplied", tool["action"])
	}
	input, _ := body["input"].([]any)
	turn, _ := input[0].(map[string]any)
	content, _ := turn["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("content = %v, want prompt plus one image", content)
	}
	imagePart, _ := content[1].(map[string]any)
	if imagePart["type"] != "input_image" || !strings.HasPrefix(imagePart["image_url"].(string), "data:image/png;base64,") {
		t.Fatalf("image part = %+v", imagePart)
	}
}

func TestResponsesImageToolOptions(t *testing.T) {
	server, record := newServer(t, http.StatusOK, imageCallEvent(t, "completed"))
	_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{
			Model:        "m",
			Prompt:       "p",
			OutputFormat: "webp",
			Background:   "transparent",
			Native:       map[string]any{"quality": "high", "moderation": "low", "output_compression": float64(80)},
		})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	body := jsonBody(t, record.body)
	tools, _ := body["tools"].([]any)
	tool, _ := tools[0].(map[string]any)
	if tool["output_format"] != "webp" || tool["background"] != "transparent" {
		t.Fatalf("tool = %+v", tool)
	}
	if tool["quality"] != "high" || tool["moderation"] != "low" || tool["output_compression"] != float64(80) {
		t.Fatalf("native options did not land in the tool item: %+v", tool)
	}
	if _, leaked := body["quality"]; leaked {
		t.Fatalf("options must not leak to the top level: %+v", body)
	}
}

func TestResponsesImageRejections(t *testing.T) {
	cases := []struct {
		name   string
		req    schema.ImageRequest
		option string
	}{
		{"aspect", schema.ImageRequest{Model: "m", Prompt: "p", Aspect: "16:9"}, "aspect"},
		{"resolution", schema.ImageRequest{Model: "m", Prompt: "p", Resolution: "2K"}, "aspect"},
		{"several images", schema.ImageRequest{Model: "m", Prompt: "p", N: 3}, "n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newServer(t, http.StatusOK, imageCallEvent(t, "completed"))
			_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), tc.req)
			imgErr := mustImageError(t, genErr)
			if imgErr.Kind != schema.ImageErrorUnsupportedOption || imgErr.Option != tc.option {
				t.Fatalf("error = %q on %q, want unsupported_option on %q", imgErr.Kind, imgErr.Option, tc.option)
			}
		})
	}
}

func TestResponsesImageReservedNative(t *testing.T) {
	server, _ := newServer(t, http.StatusOK, imageCallEvent(t, "completed"))
	_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{Model: "m", Prompt: "p", Native: map[string]any{"action": "generate"}})
	if imgErr := mustImageError(t, genErr); imgErr.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("kind = %q, want invalid_request", imgErr.Kind)
	}
}

func TestResponsesImageStreamErrors(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"response failed", `data: {"type":"response.failed","response":{"error":{"code":"server_error","message":"boom"}}}` + "\n\n"},
		{"error event", `data: {"type":"error","message":"overloaded"}` + "\n\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newServer(t, http.StatusOK, tc.body)
			_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
				schema.ImageRequest{Model: "m", Prompt: "p"})
			if imgErr := mustImageError(t, genErr); imgErr.Kind != schema.ImageErrorServer {
				t.Fatalf("kind = %q, want server (%s)", imgErr.Kind, imgErr.Detail)
			}
		})
	}
}

func TestResponsesImageNoPayload(t *testing.T) {
	cases := []struct {
		name string
		body string
		want schema.ImageErrorKind
	}{
		{"no image item", reasoningEvent(t), schema.ImageErrorNoImage},
		{"unfinished status", imageCallEvent(t, "generating"), schema.ImageErrorNoImage},
		{"failed status", imageCallEvent(t, "failed"), schema.ImageErrorServer},
		{"empty stream", "", schema.ImageErrorNoImage},
		{"item without bytes", `{"output":[{"type":"image_generation_call","status":"completed"}]}`, schema.ImageErrorNoImage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newServer(t, http.StatusOK, tc.body)
			_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
				schema.ImageRequest{Model: "m", Prompt: "p"})
			if imgErr := mustImageError(t, genErr); imgErr.Kind != tc.want {
				t.Fatalf("kind = %q, want %q (%s)", imgErr.Kind, tc.want, imgErr.Detail)
			}
		})
	}
}

func TestResponsesImageEntitlementRefinement(t *testing.T) {
	server, _ := newServer(t, http.StatusBadRequest, `{"error":{"code":"invalid_request_error","message":"tool not enabled"}}`)
	_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{Model: "m", Prompt: "p"})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorUnsupportedOption || imgErr.Option != hostedTool {
		t.Fatalf("error = %q on %q, want the entitlement reading", imgErr.Kind, imgErr.Option)
	}
	if !strings.Contains(imgErr.Detail, "tool not enabled") {
		t.Fatalf("detail = %q, want the host message kept", imgErr.Detail)
	}
}

func TestResponsesImageServerFailureUntouched(t *testing.T) {
	server, _ := newServer(t, http.StatusInternalServerError, `{"error":{"message":"boom"}}`)
	_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{Model: "m", Prompt: "p"})
	if imgErr := mustImageError(t, genErr); imgErr.Kind != schema.ImageErrorServer {
		t.Fatalf("kind = %q, want server untouched by the entitlement refinement", imgErr.Kind)
	}
}

func TestResponsesImageDocumentError(t *testing.T) {
	server, _ := newServer(t, http.StatusOK, `{"error":{"code":"server_error","message":"no image today"}}`)
	_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{Model: "m", Prompt: "p"})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorServer || imgErr.Code != "server_error" {
		t.Fatalf("error = %q/%q", imgErr.Kind, imgErr.Code)
	}
}

// TestResponsesImageMalformedBody pins the two decode dead ends: a document that is
// not JSON at all fails the call, while a stream line that is not JSON is skipped —
// hosts interleave keep-alives and vendor events, so one bad line must not discard an
// answer that arrives right after it.
func TestResponsesImageMalformedBody(t *testing.T) {
	t.Run("broken document", func(t *testing.T) {
		server, _ := newServer(t, http.StatusOK, `{"output": [`)
		_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
			schema.ImageRequest{Model: "m", Prompt: "p"})
		if imgErr := mustImageError(t, genErr); imgErr.Kind != schema.ImageErrorServer {
			t.Fatalf("kind = %q, want server", imgErr.Kind)
		}
	})
	t.Run("broken stream line", func(t *testing.T) {
		server, _ := newServer(t, http.StatusOK, "data: {not json\n\n"+imageCallEvent(t, "completed"))
		resp, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
			schema.ImageRequest{Model: "m", Prompt: "p"})
		if genErr != nil {
			t.Fatalf("Generate() error: %v", genErr)
		}
		if len(resp.Images) != 1 {
			t.Fatalf("images = %d, want the good event kept", len(resp.Images))
		}
	})
}

// TestResponsesImageUndecodablePayload keeps a corrupt payload an error: the bytes are
// billed whether or not they decode, so a silent skip would look like a free retry.
func TestResponsesImageUndecodablePayload(t *testing.T) {
	event := `data: {"type":"response.output_item.done","item":{"type":"image_generation_call","id":"ig_1","status":"completed","result":"!!!not base64!!!"}}` + "\n\n"
	server, _ := newServer(t, http.StatusOK, event)
	_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{Model: "m", Prompt: "p"})
	if imgErr := mustImageError(t, genErr); imgErr.Kind != schema.ImageErrorServer {
		t.Fatalf("kind = %q, want server", imgErr.Kind)
	}
}

// TestDataURLDefaultMime pins the fallback: the hosted tool rejects a data URL without a
// media type, so a caller-supplied image with no MIME is still labelled.
func TestDataURLDefaultMime(t *testing.T) {
	got := dataURL(images.InputImage{Data: []byte("abc")})
	if !strings.HasPrefix(got, "data:image/png;base64,") {
		t.Fatalf("data URL = %q", got)
	}
}

// TestResponsesImageInputFailure keeps a bad input a hard error before the request is
// posted: the call is billed on arrival, so an unreadable reference must never become a
// render on the account.
func TestResponsesImageInputFailure(t *testing.T) {
	server, record := newServer(t, http.StatusOK, imageCallEvent(t, "completed"))
	_, genErr := (&ResponsesImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{Model: "m", Prompt: "p", Images: []schema.ImageAssetSpec{{Path: "/nonexistent/input.png"}}})
	if imgErr := mustImageError(t, genErr); imgErr.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("kind = %q, want invalid_request", imgErr.Kind)
	}
	if record.path != "" {
		t.Fatalf("the request must not be posted, got %q", record.path)
	}
}

// TestErrorOfPrecedence pins which error envelope wins: the event's own error object is
// preferred, but an empty one must not erase the nested response error.
func TestErrorOfPrecedence(t *testing.T) {
	cases := []struct {
		name   string
		top    *apiError
		nested *apiError
		want   streamFailure
	}{
		{"nested only", nil, &apiError{Code: "server_error", Message: "nested"}, streamFailure{code: "server_error", message: "nested"}},
		{"top wins", &apiError{Code: "overloaded", Message: "top"}, &apiError{Code: "server_error", Message: "nested"}, streamFailure{code: "overloaded", message: "top"}},
		{"empty top keeps nested", &apiError{}, &apiError{Code: "server_error", Message: "nested"}, streamFailure{code: "server_error", message: "nested"}},
		{"neither", nil, nil, streamFailure{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := errorOf(tc.top, tc.nested); got != tc.want {
				t.Fatalf("errorOf() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestResponsesImageCapabilities(t *testing.T) {
	caps := (&ResponsesImagesProvider{}).Capabilities()
	if (&ResponsesImagesProvider{}).API() != schema.ApiOpenAIResponsesImages {
		t.Fatalf("API() = %q", (&ResponsesImagesProvider{}).API())
	}
	if !caps.Edits || !caps.Size || !caps.Background || caps.Multi || caps.Aspect || caps.Resolution {
		t.Fatalf("capabilities = %+v", caps)
	}
	if got := images.AuthSchemeFor(schema.ApiOpenAIResponsesImages); got != images.AuthBearer {
		t.Fatalf("auth scheme = %q, want bearer", got)
	}
}
