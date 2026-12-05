// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// Size caps for one image round trip (§7.7). Inputs are bounded because they
// come from the caller (a path or a URL); outputs are bounded because a single
// image beyond that size means the host is broken, not the request.
const (
	// MaxInputBytes bounds one decoded input image (20 MiB, matching webfetch).
	MaxInputBytes = 20 << 20
	// MaxOutputBytes bounds one decoded output image (32 MiB). Over it is a
	// `server` error: the request was fine.
	MaxOutputBytes = 32 << 20
)

// PostJSON sends one JSON body to endpoint+path and returns the response body.
// Failures are classified with the shared taxonomy, and the host's own message
// is preserved verbatim in Detail (§7.8).
//
// It never retries: an image render is billed per completed image, so a retry can
// double-bill work the host already did (§7.7).
func PostJSON(ctx context.Context, endpoint ImageEndpoint, path string, body any) ([]byte, *schema.ImageError) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, schema.NewImageError(schema.ImageErrorInvalidRequest, endpoint.Provider, err)
	}
	return Post(ctx, endpoint, path, "application/json", payload)
}

// Post sends one request body and returns the response body.
func Post(ctx context.Context, endpoint ImageEndpoint, path, contentType string, payload []byte) ([]byte, *schema.ImageError) {
	requestURL := strings.TrimRight(endpoint.BaseURL, "/") + "/" + strings.TrimLeft(path, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, bytes.NewReader(payload))
	if err != nil {
		return nil, schema.NewImageError(schema.ImageErrorInvalidRequest, endpoint.Provider, err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	applyAuth(req, endpoint)

	resp, err := endpoint.HTTPClient().Do(req)
	if err != nil {
		return nil, schema.NewImageError(schema.ImageErrorNetwork, endpoint.Provider, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxOutputBytes))
	if err != nil {
		return nil, schema.NewImageError(schema.ImageErrorNetwork, endpoint.Provider, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		imgErr := httpError(endpoint.Provider, resp.StatusCode, body)
		imgErr.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
		return nil, imgErr
	}
	return body, nil
}

// applyAuth sets the credential headers. A configured Authorization header (an
// OAuth bearer or a host-specific scheme) wins over the plain API key, and the
// host's scheme decides the header name: Google's API key must not ride in a URL,
// because URLs land in logs and in error text.
func applyAuth(req *http.Request, endpoint ImageEndpoint) {
	for key, value := range endpoint.Headers {
		req.Header.Set(key, value)
	}
	if endpoint.APIKey == "" {
		return
	}
	switch endpoint.Auth {
	case AuthNone:
		return
	case AuthGoogleKey:
		if req.Header.Get("x-goog-api-key") == "" {
			req.Header.Set("x-goog-api-key", endpoint.APIKey)
		}
	default:
		if req.Header.Get("Authorization") == "" {
			req.Header.Set("Authorization", "Bearer "+endpoint.APIKey)
		}
	}
}

// parseRetryAfter reads a Retry-After header in seconds or as an HTTP date. An
// absent or unparsable value yields 0, which the error advice reports as "wait".
func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		if delta := time.Until(when); delta > 0 {
			return delta
		}
	}
	return 0
}

// ErrorCode extracts the host's machine-readable error code from the same
// envelopes ErrorMessage reads. Hosts put it in `error.code` (OpenAI), `error.type`
// (Anthropic-shaped), `error.status` (Google) or a top-level `code` (gateways), so
// all four are tried; an empty result means the host published no code and the
// status alone must classify the failure. Values are read as raw JSON because the
// same key is a string on one host and a number on another (Google spells the
// numeric `code` and the string `status` side by side).
func ErrorCode(body []byte) string {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return ""
	}
	if nested, ok := envelope["error"]; ok {
		if code := objectCode(nested); code != "" {
			return code
		}
	}
	return rawString(envelope["code"])
}

// objectCode reads a code out of the nested error value, which may be a string or
// an object.
func objectCode(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	if text := rawString(raw); text != "" {
		return text
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return ""
	}
	for _, key := range []string{"code", "status", "type"} {
		if text := rawString(fields[key]); text != "" {
			return text
		}
	}
	return ""
}

// rawString decodes a JSON string value, ignoring numbers and objects: a numeric
// `code` is the HTTP status restated, not a machine-readable reason.
func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return ""
	}
	return text
}

// ErrorMessage extracts the human-readable message from a host error envelope,
// falling back to the raw body. Envelopes across hosts differ
// (`{"error":{"message":…}}`, `{"error":{"status":…}}`, `{"message":…}`), so the
// shapes are tried in order rather than guessed per host.
func ErrorMessage(body []byte) string {
	var envelope struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil {
		if nested := objectMessage(envelope.Error); nested != "" {
			return nested
		}
		if envelope.Message != "" {
			return envelope.Message
		}
	}
	return truncateDetail(string(body))
}

// objectMessage reads the message out of an `error` value that may be a string,
// an object, or absent.
func objectMessage(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var asString string
	if err := json.Unmarshal(raw, &asString); err == nil {
		return asString
	}
	var asObject struct {
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &asObject); err == nil {
		if asObject.Message != "" {
			return asObject.Message
		}
		return asObject.Detail
	}
	return ""
}

// DecodeBase64Image turns a base64 payload into an ImageAsset. The MIME type is
// sniffed from the bytes, never taken from the declared value: a host that says
// image/png and sends JPEG must not poison the saved file extension (§7.10). A
// payload that sniffs as an image but disagrees with a declared MIME is a
// `server` fault; one that sniffs as nothing at all is `no_image`.
func DecodeBase64Image(provider, b64, declaredMIME string) (schema.ImageAsset, *schema.ImageError) {
	cleaned := stripBase64Whitespace(b64)
	data, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		if data, err = base64.RawStdEncoding.DecodeString(cleaned); err != nil {
			return schema.ImageAsset{}, &schema.ImageError{
				Kind:     schema.ImageErrorServer,
				Provider: provider,
				Detail:   "the host returned image data that is not valid base64",
				Err:      err,
			}
		}
	}
	return ImageAssetFromBytes(provider, data, declaredMIME)
}

// stripBase64Whitespace removes line breaks some hosts wrap base64 in.
func stripBase64Whitespace(s string) string {
	if !strings.ContainsAny(s, "\r\n\t ") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case '\r', '\n', '\t', ' ':
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ImageAssetFromBytes builds an ImageAsset from raw bytes, sniffing the MIME type
// and reading the dimensions so the tool can report them without decoding twice.
func ImageAssetFromBytes(provider string, data []byte, declaredMIME string) (schema.ImageAsset, *schema.ImageError) {
	if len(data) == 0 {
		return schema.ImageAsset{}, &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: provider,
			Detail:   "the host returned an empty image payload",
		}
	}
	if len(data) > MaxOutputBytes {
		return schema.ImageAsset{}, &schema.ImageError{
			Kind:     schema.ImageErrorServer,
			Provider: provider,
			Detail:   fmt.Sprintf("the host returned a %d-byte image, over the %d-byte cap", len(data), MaxOutputBytes),
		}
	}
	mime := schema.SniffImageMime(data)
	if mime == "" {
		return schema.ImageAsset{}, &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: provider,
			Detail:   "the host returned data that is not a recognisable image",
		}
	}
	asset := schema.ImageAsset{Data: data, MimeType: mime}
	if config, _, err := image.DecodeConfig(bufio.NewReader(bytes.NewReader(data))); err == nil {
		asset.Width, asset.Height = config.Width, config.Height
	}
	return asset, nil
}

// DecodeDataURL parses a `data:<mime>;base64,<payload>` URL into an ImageAsset.
// ok is false when the value is not a base64 data URL.
func DecodeDataURL(provider, dataURL string) (schema.ImageAsset, bool, *schema.ImageError) {
	if !strings.HasPrefix(dataURL, "data:") {
		return schema.ImageAsset{}, false, nil
	}
	rest := strings.TrimPrefix(dataURL, "data:")
	comma := strings.IndexByte(rest, ',')
	if comma < 0 {
		return schema.ImageAsset{}, false, nil
	}
	meta, payload := rest[:comma], rest[comma+1:]
	if !strings.HasSuffix(meta, ";base64") {
		return schema.ImageAsset{}, false, nil
	}
	declaredMIME := strings.TrimSuffix(meta, ";base64")
	asset, imgErr := DecodeBase64Image(provider, payload, declaredMIME)
	return asset, true, imgErr
}

// maxErrorBytes bounds the error body read from a failed download. The host's
// message is all that matters and it fits in a few lines; a multi-megabyte error
// page must not be buffered to find it.
const maxErrorBytes = 8 << 10

// InputCap is the byte cap for one decoded input image. Config may lower or raise
// it per call; the package default applies when no endpoint is in play.
func (e ImageEndpoint) InputCap() int {
	if e.MaxInputBytes > 0 {
		return e.MaxInputBytes
	}
	return MaxInputBytes
}

// FetchImageURL downloads an http(s) image reference through the endpoint's
// client, bounded twice: on Content-Length when the host sends one, and on the
// read. Remote URLs expire (OpenRouter's last 24 h), so the bytes are always
// materialised rather than referenced.
func FetchImageURL(ctx context.Context, endpoint ImageEndpoint, rawURL string) (schema.ImageAsset, *schema.ImageError) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return schema.ImageAsset{}, schema.NewImageError(schema.ImageErrorInvalidRequest, endpoint.Provider, err)
	}
	resp, err := endpoint.HTTPClient().Do(req)
	if err != nil {
		return schema.ImageAsset{}, schema.NewImageError(schema.ImageErrorNetwork, endpoint.Provider, err)
	}
	defer func() { _ = resp.Body.Close() }()

	cap := endpoint.InputCap()
	if resp.ContentLength > int64(cap) {
		return schema.ImageAsset{}, &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: endpoint.Provider,
			Detail:   fmt.Sprintf("the image at %s declares %d bytes, over the %d-byte cap", rawURL, resp.ContentLength, cap),
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
		imgErr := httpError(endpoint.Provider, resp.StatusCode, body)
		imgErr.Detail = fmt.Sprintf("downloading %s: %s", rawURL, imgErr.Detail)
		return schema.ImageAsset{}, imgErr
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(cap)))
	if err != nil {
		return schema.ImageAsset{}, schema.NewImageError(schema.ImageErrorNetwork, endpoint.Provider, err)
	}
	return ImageAssetFromBytes(endpoint.Provider, data, resp.Header.Get("Content-Type"))
}

// MimeToFormat maps a sniffed MIME type onto the format token hosts echo and a
// filename extension ("png", "jpeg", "webp").
func MimeToFormat(mime string) string {
	return normalizeFormat(mime)
}

// SameImageFormat reports whether two image type spellings denote the same
// format. Hosts are loose here (`image/jpg` for JPEG, `image/gif` for a GIF87a),
// so a byte-level contradiction is only reported for genuinely different formats.
func SameImageFormat(a, b string) bool {
	return normalizeFormat(a) == normalizeFormat(b)
}

// normalizeFormat collapses MIME types and bare format tokens onto one token.
func normalizeFormat(value string) string {
	format := strings.ToLower(strings.TrimSpace(value))
	format = strings.TrimPrefix(format, "image/")
	switch format {
	case "jpg", "jpe", "pjpeg":
		return "jpeg"
	}
	return format
}

// OutputFormats are the formats a caller may request, in schema order. It is the
// closed set the tool enum publishes and the config validator checks; GIF is
// accepted as an *input* but never produced, because no host here emits it.
var OutputFormats = []string{"png", "jpeg", "webp"}

// ValidFormat reports whether format is one of OutputFormats. Common spellings
// ("jpg", "image/png") are not accepted from a caller: the tool schema has an
// enum, so a variant spelling means the model invented an argument.
func ValidFormat(format string) bool {
	trimmed := strings.TrimSpace(format)
	for _, candidate := range OutputFormats {
		if candidate == trimmed {
			return true
		}
	}
	return false
}

// Backgrounds are the background modes a caller may request, in schema order.
var Backgrounds = []string{"auto", "opaque", "transparent"}

// ValidBackground reports whether background is one of Backgrounds.
func ValidBackground(background string) bool {
	trimmed := strings.TrimSpace(background)
	for _, candidate := range Backgrounds {
		if candidate == trimmed {
			return true
		}
	}
	return false
}

// InputImage is one input image resolved to the bytes a host must receive. Hosts
// that take file payloads (multipart edits) need the bytes and the MIME type the
// bytes actually are; the caller's MimeType is a hint, never the authority.
type InputImage struct {
	Data     []byte
	MimeType string
}

// Format returns the file extension the bytes warrant (`png`, `jpeg`, `webp`), or
// an empty string when the bytes are not a recognisable image format.
func (i InputImage) Format() string {
	return MimeToFormat(i.MimeType)
}

// ResolveInputs loads every request input image into memory: a local path is read
// once, a data: URL is decoded, and an http(s) URL is downloaded through the
// endpoint so redirect and byte-cap policy stay in one place. Hosts that upload
// bytes cannot be handed a reference instead.
func ResolveInputs(ctx context.Context, endpoint ImageEndpoint, specs []schema.ImageAssetSpec) ([]InputImage, *schema.ImageError) {
	if len(specs) == 0 {
		return nil, nil
	}
	inputs := make([]InputImage, 0, len(specs))
	for i, spec := range specs {
		input, imgErr := resolveInput(ctx, endpoint, i, spec)
		if imgErr != nil {
			return nil, imgErr
		}
		inputs = append(inputs, input)
	}
	return inputs, nil
}

// resolveInput handles one input image for hosts that must receive the bytes
// themselves: a remote URL is downloaded through the endpoint, everything else is
// materialised by inputFromSpec.
func resolveInput(ctx context.Context, endpoint ImageEndpoint, index int, spec schema.ImageAssetSpec) (InputImage, *schema.ImageError) {
	if isRemoteURL(spec.URL) {
		asset, imgErr := FetchImageURL(ctx, endpoint, spec.URL)
		if imgErr != nil {
			return InputImage{}, imgErr
		}
		return InputImage{Data: asset.Data, MimeType: asset.MimeType}, nil
	}
	return inputFromSpec(endpoint, index, spec)
}

// inputFromSpec materialises an input image whose bytes this side must hold: a
// data: URL, inline bytes or a local file. All three go through the same byte cap
// and the same sniffer, so one source can never accept what another refuses, and
// the sniffed type always wins over the caller's hint.
func inputFromSpec(endpoint ImageEndpoint, index int, spec schema.ImageAssetSpec) (InputImage, *schema.ImageError) {
	switch {
	case spec.URL != "":
		data, found, imgErr := decodeInputDataURL(endpoint, index, spec.URL)
		if imgErr != nil {
			return InputImage{}, imgErr
		}
		if !found {
			return InputImage{}, unusableURL(endpoint.Provider, index, spec.URL)
		}
		return inputFromBytes(endpoint.Provider, index, data, endpoint.InputCap())
	case spec.Data != nil:
		return inputFromBytes(endpoint.Provider, index, spec.Data, endpoint.InputCap())
	case spec.Path != "":
		return loadInputFile(endpoint, index, spec.Path)
	default:
		return InputImage{}, &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: endpoint.Provider,
			Detail:   fmt.Sprintf("input image %d has no path, URL or bytes", index+1),
		}
	}
}

// decodeInputDataURL decodes the payload of a `data:<mime>;base64,<payload>` URL.
// It is deliberately not DecodeDataURL: a malformed input is the caller's mistake
// (invalid_request) rather than a host fault, and the declared type is irrelevant
// because inputFromBytes sniffs the bytes anyway.
func decodeInputDataURL(endpoint ImageEndpoint, index int, rawURL string) ([]byte, bool, *schema.ImageError) {
	rest := strings.TrimPrefix(rawURL, "data:")
	comma := strings.IndexByte(rest, ',')
	if comma < 0 || !strings.HasSuffix(rest[:comma], ";base64") {
		return nil, false, nil
	}
	payload := stripBase64Whitespace(rest[comma+1:])
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		if data, err = base64.RawStdEncoding.DecodeString(payload); err != nil {
			return nil, true, &schema.ImageError{
				Kind:     schema.ImageErrorInvalidRequest,
				Provider: endpoint.Provider,
				Detail:   fmt.Sprintf("input image %d is not valid base64", index+1),
				Err:      err,
			}
		}
	}
	return data, true, nil
}

// isRemoteURL reports whether the spec's URL is a reference the host fetches
// itself, rather than bytes this side must materialise.
func isRemoteURL(rawURL string) bool {
	return strings.HasPrefix(rawURL, "http://") || strings.HasPrefix(rawURL, "https://")
}

// unusableURL reports a URL the codecs cannot read: either another scheme or a
// data: URL that is not base64 (a percent-encoded data URL is legal but no host
// here accepts one, and decoding it would mean inventing a MIME type).
func unusableURL(provider string, index int, rawURL string) *schema.ImageError {
	if strings.HasPrefix(rawURL, "data:") {
		return &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: provider,
			Detail:   fmt.Sprintf("input image %d is not a base64 data: URL", index+1),
		}
	}
	return &schema.ImageError{
		Kind:     schema.ImageErrorInvalidRequest,
		Provider: provider,
		Detail:   fmt.Sprintf("input image %d uses an unsupported URL scheme (only http, https and data: are accepted)", index+1),
	}
}

// inputFromBytes validates caller-supplied bytes: uploadable means a real image
// inside the input cap, so a mistyped path cannot reach the host as a malformed
// part. The MIME type is sniffed from the bytes, never taken from the caller: a
// wrong hint would upload a PNG part declared as JPEG.
func inputFromBytes(provider string, index int, data []byte, cap int) (InputImage, *schema.ImageError) {
	if len(data) > cap {
		return InputImage{}, &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: provider,
			Detail:   fmt.Sprintf("input image %d is %d bytes, over the %d-byte cap", index+1, len(data), cap),
		}
	}
	mime := schema.SniffImageMime(data)
	if mime == "" {
		return InputImage{}, &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: provider,
			Detail:   fmt.Sprintf("input image %d is not a recognisable image", index+1),
		}
	}
	return InputImage{Data: data, MimeType: mime}, nil
}

// WithoutKeys returns a copy of native without the given keys, for options the
// codec has already interpreted: a consumed key must not reach the body twice.
func WithoutKeys(native map[string]any, keys ...string) map[string]any {
	if len(native) == 0 {
		return native
	}
	dropped := make(map[string]bool, len(keys))
	for _, key := range keys {
		dropped[key] = true
	}
	out := make(map[string]any, len(native))
	for key, value := range native {
		if !dropped[key] {
			out[key] = value
		}
	}
	return out
}

// ResolveReferences turns request input images into `input_references` values:
// a remote http(s) URL is passed through, everything else becomes a base64 data
// URL that the host can read in the same round trip. Bytes are read here, once,
// so hosts never re-download a local file, and every source is held to the
// endpoint's input cap.
func ResolveReferences(endpoint ImageEndpoint, specs []schema.ImageAssetSpec) ([]string, *schema.ImageError) {
	if len(specs) == 0 {
		return nil, nil
	}
	refs := make([]string, 0, len(specs))
	for i, spec := range specs {
		ref, imgErr := resolveReference(endpoint, i, spec)
		if imgErr != nil {
			return nil, imgErr
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// resolveReference handles one input image. A remote URL stays a reference; every
// other source is materialised, so a data: URL is decoded and re-encoded from its
// sniffed type rather than forwarded on the caller's word.
func resolveReference(endpoint ImageEndpoint, index int, spec schema.ImageAssetSpec) (string, *schema.ImageError) {
	if isRemoteURL(spec.URL) {
		return spec.URL, nil
	}
	input, imgErr := inputFromSpec(endpoint, index, spec)
	if imgErr != nil {
		return "", imgErr
	}
	return "data:" + input.MimeType + ";base64," + base64.StdEncoding.EncodeToString(input.Data), nil
}

// loadInputFile reads one input image from disk, enforcing the byte cap before the
// bytes are in memory, then validates it through the same sniffer as inline bytes:
// a file that is not a recognisable image is refused rather than uploaded as
// octet-stream under the caller's MIME hint.
func loadInputFile(endpoint ImageEndpoint, index int, path string) (InputImage, *schema.ImageError) {
	info, err := os.Stat(path)
	if err != nil {
		return InputImage{}, &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: endpoint.Provider,
			Detail:   fmt.Sprintf("input image %d cannot be read: %v", index+1, err),
		}
	}
	if limit := endpoint.InputCap(); info.Size() > int64(limit) {
		return InputImage{}, &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: endpoint.Provider,
			Detail:   fmt.Sprintf("input image %d is %d bytes, over the %d-byte cap", index+1, info.Size(), limit),
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return InputImage{}, &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: endpoint.Provider,
			Detail:   fmt.Sprintf("input image %d cannot be read: %v", index+1, err),
		}
	}
	return inputFromBytes(endpoint.Provider, index, data, endpoint.InputCap())
}

// ValidateNative checks the pass-through options against the fields the codec
// owns. It exists separately from MergeNative because a host that takes its
// options as form fields cannot be overlaid with a map at all, but still needs
// the same guarantee: an owned field is never silently replaced.
func ValidateNative(provider string, native map[string]any, reserved ...string) *schema.ImageError {
	if len(native) == 0 {
		return nil
	}
	blocked := make(map[string]bool, len(reserved))
	for _, key := range reserved {
		blocked[key] = true
	}
	for key := range native {
		if blocked[key] {
			return &schema.ImageError{
				Kind:     schema.ImageErrorInvalidRequest,
				Provider: provider,
				Detail:   fmt.Sprintf("option %q is reserved and cannot be overridden", key),
			}
		}
	}
	return nil
}

// MergeNative copies pass-through options into body, refusing to overwrite the
// fields the codec owns. A reserved collision is an invalid_request rather than a
// silent override: the caller would otherwise believe its value reached the wire.
func MergeNative(provider string, body map[string]any, native map[string]any, reserved ...string) *schema.ImageError {
	if err := ValidateNative(provider, native, reserved...); err != nil {
		return err
	}
	for key, value := range native {
		body[key] = value
	}
	return nil
}
