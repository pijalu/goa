// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/textproto"
	"sort"
	"strconv"
	"strings"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// buildWireRequest encodes one request for the host's input mode. A request
// without input images never leaves the create path, which is why the modes only
// matter once the caller supplies references (§7.2).
func buildWireRequest(ctx context.Context, endpoint images.ImageEndpoint, req schema.ImageRequest, mode imageInputMode) (*wireRequest, *schema.ImageError) {
	if imgErr := maskRequiresImages(endpoint.Provider, req); imgErr != nil {
		return nil, imgErr
	}
	switch {
	case !req.HasEdits():
		return buildGenerations(endpoint, req, false)
	case mode == modeMultipart:
		return buildMultipartEdit(ctx, endpoint, req)
	case mode == modeJSONEdits:
		return buildJSONEdit(endpoint, req)
	default:
		return buildGenerations(endpoint, req, true)
	}
}

// maskRequiresImages refuses a mask on a request with nothing to inpaint. The
// create path has no mask field, so without this check the option would be
// silently dropped and the caller would believe it was applied.
func maskRequiresImages(provider string, req schema.ImageRequest) *schema.ImageError {
	if req.HasEdits() {
		return nil
	}
	spec, imgErr := maskSpec(provider, req.Native)
	if imgErr != nil {
		return imgErr
	}
	if spec == nil {
		return nil
	}
	return &schema.ImageError{
		Kind:     schema.ImageErrorInvalidRequest,
		Provider: provider,
		Detail:   "mask requires at least one input image to inpaint",
	}
}

// reservedBodyKeys are the JSON fields the codec owns; Native may not override
// them. `response_format` is absent on purpose: it is model-family aware
// (responseFormat) and an explicit `response_format: null` is the documented way
// to drop the field for a host that rejects it.
var reservedBodyKeys = []string{
	"model", "prompt", "n", "size", "images", "image", "input_references",
}

// reservedFormKeys are the multipart field names the codec owns. opencode guards
// the same set (its RESERVED_FORM_FIELDS): an overlay must not be able to replace
// the uploaded pixels.
var reservedFormKeys = []string{"model", "prompt", "n", "size", "image", "image[]", "images", "mask"}

// field is one scalar body field. Both body shapes (a JSON object and a multipart
// form) are built from the same ordered list, so they cannot disagree about which
// option was asked for or how it is spelled. The value stays untyped on purpose:
// `n` is a JSON number on one shape and a form string on the other.
type field struct {
	name  string
	value any
}

// optionFields is the ordered scalar surface: what the caller asked for, with
// aspect/resolution already lowered to a pixel size.
func optionFields(req schema.ImageRequest, size string) []field {
	fields := []field{{"model", req.Model}, {"prompt", req.Prompt}}
	if n := req.Count(); n > 1 {
		fields = append(fields, field{"n", n})
	}
	if size != "" {
		fields = append(fields, field{"size", size})
	}
	if req.OutputFormat != "" {
		fields = append(fields, field{"output_format", req.OutputFormat})
	}
	if req.Background != "" {
		fields = append(fields, field{"background", req.Background})
	}
	return fields
}

// scalarBody renders the scalar fields plus the model-family `response_format`
// into a JSON object.
func scalarBody(req schema.ImageRequest, fields []field) map[string]any {
	body := make(map[string]any, len(fields)+1)
	for _, item := range fields {
		body[item.name] = item.value
	}
	if value, send := responseFormat(req); send {
		body["response_format"] = value
	}
	return body
}

// buildGenerations encodes `POST /images/generations`, with `input_references`
// when the host has no edits endpoint.
func buildGenerations(endpoint images.ImageEndpoint, req schema.ImageRequest, references bool) (*wireRequest, *schema.ImageError) {
	provider := endpoint.Provider
	size, derived := pixelSize(req)
	body := scalarBody(req, optionFields(req, size))
	if references {
		refs, imgErr := inputReferences(endpoint, req.Images)
		if imgErr != nil {
			return nil, imgErr
		}
		if len(refs) > 0 {
			body["input_references"] = refs
		}
	}
	native := images.WithoutKeys(req.Native, "response_format")
	if imgErr := images.MergeNative(provider, body, native, reservedBodyKeys...); imgErr != nil {
		return nil, imgErr
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, schema.NewImageError(schema.ImageErrorInvalidRequest, provider, err)
	}
	return &wireRequest{
		Path:        pathGenerations,
		ContentType: "application/json",
		Payload:     payload,
		Size:        size,
		Derived:     derived,
	}, nil
}

// buildJSONEdit encodes `POST /images/edits` as JSON with data URLs, for hosts
// that serve the path but reject multipart bodies.
func buildJSONEdit(endpoint images.ImageEndpoint, req schema.ImageRequest) (*wireRequest, *schema.ImageError) {
	provider := endpoint.Provider
	size, derived := pixelSize(req)
	body := scalarBody(req, optionFields(req, size))
	refs, imgErr := images.ResolveReferences(endpoint, req.Images)
	if imgErr != nil {
		return nil, imgErr
	}
	entries := make([]any, 0, len(refs))
	for _, ref := range refs {
		entries = append(entries, map[string]any{"image_url": ref})
	}
	body["images"] = entries
	if mask, imgErr := nativeMaskRef(endpoint, req.Native); imgErr != nil {
		return nil, imgErr
	} else if mask != "" {
		body["mask"] = map[string]any{"image_url": mask}
	}
	native := images.WithoutKeys(req.Native, "response_format", nativeMask)
	if imgErr := images.MergeNative(provider, body, native, reservedBodyKeys...); imgErr != nil {
		return nil, imgErr
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, schema.NewImageError(schema.ImageErrorInvalidRequest, provider, err)
	}
	return &wireRequest{
		Path:        pathEdits,
		ContentType: "application/json",
		Payload:     payload,
		Size:        size,
		Derived:     derived,
	}, nil
}

// buildMultipartEdit encodes `POST /images/edits` as `multipart/form-data`,
// OpenAI's documented edit shape: owned bytes only, one `image[]` part per input,
// and an optional `mask`.
func buildMultipartEdit(ctx context.Context, endpoint images.ImageEndpoint, req schema.ImageRequest) (*wireRequest, *schema.ImageError) {
	provider := endpoint.Provider
	inputs, imgErr := images.ResolveInputs(ctx, endpoint, req.Images)
	if imgErr != nil {
		return nil, imgErr
	}
	mask, imgErr := resolveMask(ctx, endpoint, req.Native)
	if imgErr != nil {
		return nil, imgErr
	}
	size, derived := pixelSize(req)
	payload, contentType, imgErr := encodeMultipart(provider, req, size, inputs, mask)
	if imgErr != nil {
		return nil, imgErr
	}
	return &wireRequest{
		Path:        pathEdits,
		ContentType: contentType,
		Payload:     payload,
		Size:        size,
		Derived:     derived,
	}, nil
}

// encodeMultipart writes the multipart body: the scalar options, the pass-through
// options, one part per input image and the optional mask.
func encodeMultipart(provider string, req schema.ImageRequest, size string, inputs []images.InputImage, mask *images.InputImage) ([]byte, string, *schema.ImageError) {
	native := images.WithoutKeys(req.Native, "response_format", nativeMask)
	if imgErr := images.ValidateNative(provider, native, reservedFormKeys...); imgErr != nil {
		return nil, "", imgErr
	}
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	if imgErr := writeFormFields(form, provider, req, size, native); imgErr != nil {
		return nil, "", imgErr
	}
	for i, input := range inputs {
		if imgErr := writePart(form, provider, "image[]", fmt.Sprintf("image-%d", i), input); imgErr != nil {
			return nil, "", imgErr
		}
	}
	if mask != nil {
		if imgErr := writePart(form, provider, nativeMask, nativeMask, *mask); imgErr != nil {
			return nil, "", imgErr
		}
	}
	if err := form.Close(); err != nil {
		return nil, "", schema.NewImageError(schema.ImageErrorInvalidRequest, provider, err)
	}
	return buf.Bytes(), form.FormDataContentType(), nil
}

// writeFormFields writes the scalar options first and then the pass-through
// options, both in a stable order, so the encoded body is byte-identical across
// runs and a golden test can pin it.
func writeFormFields(form *multipart.Writer, provider string, req schema.ImageRequest, size string, native map[string]any) *schema.ImageError {
	fields := optionFields(req, size)
	fields = append(fields, sortedFields(nativeFormValues(native))...)
	for _, item := range fields {
		if err := form.WriteField(item.name, formValue(item.value)); err != nil {
			return schema.NewImageError(schema.ImageErrorInvalidRequest, provider, err)
		}
	}
	return nil
}

// writePart appends one file part. The filename carries the real extension derived
// from the sniffed MIME type: OpenAI refuses an upload whose name has no image
// extension, so `image-0` alone would be rejected while `image-0.png` is accepted.
func writePart(form *multipart.Writer, provider, name, stem string, input images.InputImage) *schema.ImageError {
	format := input.Format()
	if format == "" {
		format = "png"
	}
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", fmt.Sprintf(`form-data; name=%q; filename=%q`, name, stem+"."+format))
	header.Set("Content-Type", input.MimeType)
	part, err := form.CreatePart(header)
	if err != nil {
		return schema.NewImageError(schema.ImageErrorInvalidRequest, provider, err)
	}
	if _, err := part.Write(input.Data); err != nil {
		return schema.NewImageError(schema.ImageErrorInvalidRequest, provider, err)
	}
	return nil
}

// nativeMask is the inpainting mask, supplied through Native as a path or a URL.
const nativeMask = "mask"

// resolveMask loads the optional mask. A mask without an input image is an
// invalid request (there is nothing to inpaint), matching the reference
// implementation.
func resolveMask(ctx context.Context, endpoint images.ImageEndpoint, native map[string]any) (*images.InputImage, *schema.ImageError) {
	spec, imgErr := maskSpec(endpoint.Provider, native)
	if imgErr != nil || spec == nil {
		return nil, imgErr
	}
	inputs, imgErr := images.ResolveInputs(ctx, endpoint, []schema.ImageAssetSpec{*spec})
	if imgErr != nil {
		return nil, imgErr
	}
	return &inputs[0], nil
}

// maskSpec reads the mask option into an asset spec.
func maskSpec(provider string, native map[string]any) (*schema.ImageAssetSpec, *schema.ImageError) {
	value, ok := native[nativeMask]
	if !ok || value == nil {
		return nil, nil
	}
	text, ok := value.(string)
	if !ok || text == "" {
		return nil, &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: provider,
			Detail:   "mask must be a path, an http(s) URL or a data: URL",
		}
	}
	if strings.HasPrefix(text, "data:") || strings.HasPrefix(text, "http://") || strings.HasPrefix(text, "https://") {
		return &schema.ImageAssetSpec{URL: text}, nil
	}
	return &schema.ImageAssetSpec{Path: text}, nil
}

// nativeMaskRef resolves the mask for the JSON edit body, where it travels as a
// data URL alongside the images.
func nativeMaskRef(endpoint images.ImageEndpoint, native map[string]any) (string, *schema.ImageError) {
	spec, imgErr := maskSpec(endpoint.Provider, native)
	if imgErr != nil || spec == nil {
		return "", imgErr
	}
	refs, imgErr := images.ResolveReferences(endpoint, []schema.ImageAssetSpec{*spec})
	if imgErr != nil {
		return "", imgErr
	}
	return refs[0], nil
}

// inputReferences renders inputs as OpenAI's `input_references` objects. Unlike
// OpenRouter's flat string array, an OpenAI-compatible gateway expects a typed
// image reference per entry.
func inputReferences(endpoint images.ImageEndpoint, specs []schema.ImageAssetSpec) ([]any, *schema.ImageError) {
	refs, imgErr := images.ResolveReferences(endpoint, specs)
	if imgErr != nil {
		return nil, imgErr
	}
	out := make([]any, 0, len(refs))
	for _, ref := range refs {
		out = append(out, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": ref},
		})
	}
	return out, nil
}

// responseFormat decides the `response_format` field from the model family, never
// the host (§7.2). DALL·E answers with expiring URLs unless asked for base64;
// `gpt-image-*` and `chatgpt-image*` always answer with base64 and reject the
// field. An explicit `response_format` wins over both rules, and an explicit null
// drops the field — that is how a gateway that dislikes it is served.
func responseFormat(req schema.ImageRequest) (any, bool) {
	if value, ok := req.Native["response_format"]; ok {
		return value, value != nil
	}
	if alwaysBase64(req.Model) {
		return nil, false
	}
	return "b64_json", true
}

// alwaysBase64 reports whether the model family returns base64 unconditionally.
func alwaysBase64(model string) bool {
	id := model
	if slash := strings.LastIndexByte(id, '/'); slash >= 0 {
		id = id[slash+1:]
	}
	return strings.HasPrefix(id, "gpt-image-1") || strings.HasPrefix(id, "chatgpt-image")
}

// nativeFormValues renders the pass-through options as form field values. A
// composite value keeps its JSON spelling, which is what such an option means as
// a single form field.
func nativeFormValues(native map[string]any) map[string]string {
	if len(native) == 0 {
		return nil
	}
	values := make(map[string]string, len(native))
	for key, value := range native {
		values[key] = formValue(value)
	}
	return values
}

// formValue renders one option as a form field value.
func formValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case json.Number:
		return typed.String()
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return fmt.Sprint(typed)
		}
		return string(encoded)
	}
}

// sortedFields orders the pass-through fields so a multipart body is
// byte-identical across runs (map iteration order is not).
func sortedFields(values map[string]string) []field {
	fields := make([]field, 0, len(values))
	for name, value := range values {
		fields = append(fields, field{name, value})
	}
	sort.Slice(fields, func(i, j int) bool { return fields[i].name < fields[j].name })
	return fields
}
