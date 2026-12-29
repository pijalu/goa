// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package schema

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// This file is the type layer for image *generation* (specs/image-generation-plan.md
// §7.1). It is deliberately protocol-free: every image wire protocol translates
// a single ImageRequest into its own body shape and its own response into
// ImageResponse, so the tool layer never switches on provider or API names.
// Image *input* encoding (vision attachments) lives in image.go.

// ImageAssetSpec is one input image for an edit/reference request. Exactly one
// of Path / URL / Data is set, and ImageRequest resolution enforces that.
type ImageAssetSpec struct {
	// Path is a filesystem path read by the codec at request-build time, so the
	// provider layer never depends on the tool's jail bookkeeping.
	Path string `json:"path,omitempty"`
	// URL is an http(s) URL or a data: URL, passed to hosts that accept remote
	// references (OpenRouter's `input_references`).
	URL string `json:"url,omitempty"`
	// MimeType is a hint for hosts that require it alongside raw bytes; it is
	// never trusted over the bytes themselves.
	MimeType string `json:"mime_type,omitempty"`
	// Data is the raw image bytes when the caller already resolved them.
	Data []byte `json:"-"`
}

// Empty reports whether the spec carries no source at all.
func (s ImageAssetSpec) Empty() bool {
	return s.Path == "" && s.URL == "" && len(s.Data) == 0
}

// ImageRequest is the protocol-neutral description of one render. Each codec
// maps it onto its host's vocabulary; a field the host has no equivalent for is
// rejected before a byte goes out (§7.8 unsupported_option), never silently
// dropped.
type ImageRequest struct {
	// Model is the wire model id the route serves; empty means "the route's
	// default", resolved by the caller (§10.3).
	Model  string `json:"model,omitempty"`
	Prompt string `json:"prompt"`
	// Images are edit/reference inputs, in caller order.
	Images []ImageAssetSpec `json:"images,omitempty"`
	// N is the requested image count; 1 unless the route allows more
	// (ImageCapabilities.Multi).
	N int `json:"n,omitempty"`
	// Aspect is an aspect-ratio token: "1:1", "16:9", "9:16", "4:3", …
	Aspect string `json:"aspect,omitempty"`
	// Resolution is a quality tier: "1K", "2K", "4K", "0.5K". Tier vocabularies
	// are host-specific and read from the model descriptor (§7.9).
	Resolution string `json:"resolution,omitempty"`
	// Size is a native "WIDTHxHEIGHT" pixel size or "auto". It is mutually
	// exclusive with Aspect/Resolution: hosts that take a size do not also take
	// tiers, and sending both is an invalid_request.
	Size string `json:"size,omitempty"`
	// OutputFormat is "png" | "jpeg" | "webp"; empty means the host default.
	OutputFormat string `json:"output_format,omitempty"`
	// Background is "auto" | "opaque" | "transparent"; empty means host default.
	Background string `json:"background,omitempty"`
	// Native carries pass-through provider options the caller asked for by
	// name (e.g. `seed`, `quality`, `provider`). Codecs merge it last, so an
	// explicit per-model knob always reaches the wire; unknown keys are the
	// route's responsibility to reject (§7.8).
	Native map[string]any `json:"native,omitempty"`
}

// Count returns the effective render count, defaulting to one.
func (r ImageRequest) Count() int {
	if r.N > 1 {
		return r.N
	}
	return 1
}

// HasEdits reports whether the request carries input images.
func (r ImageRequest) HasEdits() bool { return len(r.Images) > 0 }

// ImageSettings is the provider-echoed render configuration: what the host says
// it produced, not what was asked for. Echoes disagree with requests (a JPEG for
// `output_format: png`), so both are kept.
type ImageSettings struct {
	Format  string `json:"format,omitempty"`
	Size    string `json:"size,omitempty"`
	Quality string `json:"quality,omitempty"`
}

// ImageAsset is one produced image.
type ImageAsset struct {
	Data     []byte `json:"-"`
	MimeType string `json:"mime_type,omitempty"`
	// Width and Height are 0 when the host and the decoder both leave them
	// unknown (e.g. WebP without a registered decoder).
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`
	// RevisedPrompt is the host's rewrite of the prompt for this image.
	RevisedPrompt string `json:"revised_prompt,omitempty"`
}

// ImageResponse is the protocol-neutral result of one render.
type ImageResponse struct {
	Images []ImageAsset `json:"images"`
	// Text is prose the host returned alongside the images (every chat-served
	// Gemini image model writes a sentence first, §7.10). It is surfaced in the
	// tool result so an explanatory model is not silently truncated.
	Text string `json:"text,omitempty"`
	// Usage is the host's usage block, surfaced in the cost line (§14).
	Usage map[string]any `json:"usage,omitempty"`
	// Rendered is the host's echo of format/size/quality, when reported.
	Rendered ImageSettings `json:"rendered,omitempty"`
}

// ParamKind discriminates a parameter's accepted domain.
type ParamKind int

const (
	// ParamEnum accepts one of ParamSpec.Values.
	ParamEnum ParamKind = iota
	// ParamRange accepts an integer within [Min, Max]; 0 means unbounded.
	ParamRange
	// ParamBool accepts true/false.
	ParamBool
	// ParamOpen accepts any non-empty value: the host published that the
	// parameter exists but no domain for it. OpenRouter's descriptor uses
	// `type: "boolean"` for exactly this — measured, `seed` is an integer and
	// `size` a `WIDTHxHEIGHT` string behind that flag (§7.9) — so mapping it to
	// ParamBool would reject the values the host accepts.
	ParamOpen
)

// ParamSpec is one parameter's accepted domain, normalized from a provider's own
// descriptor syntax (OpenRouter's `supported_parameters`, §7.9). Keeping the
// descriptor as data — never a switch — is what lets a new host publish its
// domain without touching Goa.
type ParamSpec struct {
	Kind   ParamKind `json:"kind"`
	Values []string  `json:"values,omitempty"`
	Min    int       `json:"min,omitempty"`
	Max    int       `json:"max,omitempty"`
}

// EnumParam is a convenience constructor for a kind-less enum descriptor.
func EnumParam(values ...string) ParamSpec {
	return ParamSpec{Kind: ParamEnum, Values: values}
}

// RangeParam is a convenience constructor for an integer range descriptor.
func RangeParam(min, max int) ParamSpec {
	return ParamSpec{Kind: ParamRange, Min: min, Max: max}
}

// BoolParam is a convenience constructor for a boolean descriptor.
func BoolParam() ParamSpec { return ParamSpec{Kind: ParamBool} }

// OpenParam is a convenience constructor for a "supported, domain unpublished"
// descriptor.
func OpenParam() ParamSpec { return ParamSpec{Kind: ParamOpen} }

// Accepts reports whether value is inside the declared domain. Values arrive as
// strings because that is what CLI/TUI input and JSON tool arguments produce;
// the conversion happens here, once.
func (p ParamSpec) Accepts(value string) bool {
	switch p.Kind {
	case ParamBool:
		return acceptsBool(value)
	case ParamOpen:
		return strings.TrimSpace(value) != ""
	case ParamRange:
		return p.acceptsRange(value)
	default:
		return p.acceptsEnum(value)
	}
}

// boolWords are the spellings a boolean option accepts. JSON args produce
// "true"/"false"; a human typing into a config file or the TUI may use the
// rest.
var boolWords = map[string]bool{
	"true": true, "false": true,
	"1": true, "0": true,
	"yes": true, "no": true,
}

func acceptsBool(value string) bool {
	return boolWords[strings.ToLower(strings.TrimSpace(value))]
}

// acceptsRange treats a zero bound as open, so a descriptor can say "at least
// one" or "at most four" without inventing a sentinel.
func (p ParamSpec) acceptsRange(value string) bool {
	n, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return false
	}
	if p.Min != 0 && n < p.Min {
		return false
	}
	if p.Max != 0 && n > p.Max {
		return false
	}
	return true
}

// AdmitsAny reports whether the described domain accepts at least one value.
// It is the presence question a schema asks before advertising a knob: a
// descriptor with an empty enum or an inverted range publishes no usable value.
func (p ParamSpec) AdmitsAny() bool {
	switch p.Kind {
	case ParamEnum:
		return len(p.Values) > 0
	case ParamRange:
		return p.Max == 0 || p.Min == 0 || p.Min <= p.Max
	default:
		return true
	}
}

func (p ParamSpec) acceptsEnum(value string) bool {
	for _, allowed := range p.Values {
		if allowed == value {
			return true
		}
	}
	return false
}

// Domain renders the accepted values for an error message, e.g.
// "one of {1K, 2K, 4K}", "1–4", "true/false". It is the contract §7.8 requires
// every `unsupported_option` error to name.
func (p ParamSpec) Domain() string {
	switch p.Kind {
	case ParamBool:
		return "true/false"
	case ParamOpen:
		return "any value"
	case ParamRange:
		switch {
		case p.Min != 0 && p.Max != 0:
			return fmt.Sprintf("%d–%d", p.Min, p.Max)
		case p.Max != 0:
			return fmt.Sprintf("≤%d", p.Max)
		case p.Min != 0:
			return fmt.Sprintf("≥%d", p.Min)
		}
		return "any integer"
	default:
		if len(p.Values) == 0 {
			return "no accepted values"
		}
		return "one of {" + strings.Join(p.Values, ", ") + "}"
	}
}

// ImageCapabilities declares what one image wire protocol supports, so the tool
// can validate before spending and describe itself accurately. It is a property
// of the protocol (or of a model's descriptor, for Params), never of a provider
// name — a new host declares its own capabilities and the tool layer is
// unchanged.
type ImageCapabilities struct {
	// Edits accepts input images (edit/reference).
	Edits bool `json:"edits,omitempty"`
	// Multi accepts N > 1.
	Multi bool `json:"multi,omitempty"`
	// Size accepts native WIDTHxHEIGHT.
	Size bool `json:"size,omitempty"`
	// Aspect accepts an aspect ratio ("1:1", "16:9").
	Aspect bool `json:"aspect,omitempty"`
	// Resolution accepts a resolution tier ("1K", "2K", "0.5K"), natively or by
	// lowering it onto a pixel size. It is a separate flag from Aspect because a
	// host can take one without the other: Imagen takes `aspectRatio` and has no
	// tier vocabulary at all, Gemini takes both, and OpenAI takes neither
	// natively (its codec lowers both onto `size`).
	Resolution bool `json:"resolution,omitempty"`
	// Background honors Background.
	Background bool `json:"background,omitempty"`
	// Formats are the accepted OutputFormat values; empty means "host default
	// only", which rejects any explicit format.
	Formats []string `json:"formats,omitempty"`
	// MaxN is the upper bound for N when Multi; 0 means unbounded.
	MaxN int `json:"max_n,omitempty"`
	// MaxReferences is the accepted input-image count when Edits; 0 means
	// "derive from Params" and then unbounded.
	MaxReferences int `json:"max_references,omitempty"`
	// Params is the per-model parameter domain as the host publishes it (§7.9).
	// A key MISSING here is unsupported for this model, so sending it is
	// `unsupported_option` before a byte goes out. nil means unknown, and
	// unknown fails closed for options the caller set explicitly.
	Params map[string]ParamSpec `json:"params,omitempty"`
}

// HasParam reports whether the host published a descriptor for key.
func (c ImageCapabilities) HasParam(key string) bool {
	_, ok := c.Params[key]
	return ok
}

// Param returns the descriptor for key and whether it is known.
func (c ImageCapabilities) Param(key string) (ParamSpec, bool) {
	spec, ok := c.Params[key]
	return spec, ok
}

// ParamSupports reports whether this model publishes a usable domain for key.
// An unpublished descriptor (nil Params) is unknown and accepts everything,
// matching ValidateOptions' fail-closed contract.
func (c ImageCapabilities) ParamSupports(key string) bool {
	if c.Params == nil {
		return true
	}
	spec, ok := c.Params[key]
	return ok && spec.AdmitsAny()
}

// ParamAccepts reports whether the model's published domain for key admits
// value. Unknown descriptors accept every value.
func (c ImageCapabilities) ParamAccepts(key, value string) bool {
	if c.Params == nil {
		return true
	}
	spec, ok := c.Params[key]
	return ok && spec.Accepts(value)
}

// SupportsFormat reports whether an explicit output format is acceptable. An
// empty format is always acceptable: it means "host default".
func (c ImageCapabilities) SupportsFormat(format string) bool {
	if format == "" {
		return true
	}
	for _, allowed := range c.Formats {
		if strings.EqualFold(allowed, format) {
			return true
		}
	}
	return false
}

// ImageModelRef identifies one selectable image model: the configured provider
// it belongs to, the wire model id, the route that answers it, and the
// parameter domain for that model. The tool layer builds these from config and
// discovery; the provider layer never sees a config type.
type ImageModelRef struct {
	// Provider is the configured provider id, e.g. "openrouter".
	Provider string `json:"provider"`
	// Model is the wire model id, e.g. "google/gemini-3-pro-image".
	Model string `json:"model"`
	// API is the route: which codec answers.
	API Api `json:"api"`
	// Params is the model's published parameter domain; nil means unknown.
	Params map[string]ParamSpec `json:"params,omitempty"`
	// Default marks the route's default model, used when nothing is configured
	// or everything is disabled (§10.3).
	Default bool `json:"default,omitempty"`
}

// String renders the ref as "<provider>/<model> [<api>]" for logs and errors.
func (r ImageModelRef) String() string {
	if r.Provider == "" {
		return fmt.Sprintf("%s [%s]", r.Model, r.API)
	}
	return fmt.Sprintf("%s/%s [%s]", r.Provider, r.Model, r.API)
}

// ImageErrorKind is the closed taxonomy of image-generation failures. The tool
// renders text and chooses retry policy from the kind, never from string
// matching on provider messages.
type ImageErrorKind string

const (
	// ImageErrorAuth is a credential the host refused (401, or 403 on an
	// authenticating key).
	ImageErrorAuth ImageErrorKind = "auth"
	// ImageErrorRateLimit is a throttled call; RetryAfter carries the hint.
	ImageErrorRateLimit ImageErrorKind = "rate_limit"
	// ImageErrorContentPolicy is a prompt the host's moderation rejected.
	ImageErrorContentPolicy ImageErrorKind = "content_policy"
	// ImageErrorInvalidRequest is a malformed or impossible request (unknown
	// model, unsupported combination, oversized output).
	ImageErrorInvalidRequest ImageErrorKind = "invalid_request"
	// ImageErrorUnsupportedOption is a parameter the host or the model does not
	// accept, or an image path the host does not serve at all (404
	// resource_not_found_error). The fix is a config/argument change, never a
	// retry.
	ImageErrorUnsupportedOption ImageErrorKind = "unsupported_option"
	// ImageErrorInsufficientQuota is a refused call whose key authenticates but
	// whose spend cap or balance blocks it. Never retryable.
	ImageErrorInsufficientQuota ImageErrorKind = "insufficient_quota"
	// ImageErrorServer is a host-side failure (5xx, malformed envelope, bytes
	// that contradict their declared type).
	ImageErrorServer ImageErrorKind = "server"
	// ImageErrorNetwork is a transport failure: no HTTP response was produced.
	ImageErrorNetwork ImageErrorKind = "network"
	// ImageErrorNoImage is a successful call that produced no image.
	ImageErrorNoImage ImageErrorKind = "no_image"
)

// Retryable reports whether repeating the identical call could plausibly
// succeed. generate_image is at-most-once (§7.7), so this only shapes the
// advice text: the tool itself never retries.
func (k ImageErrorKind) Retryable() bool {
	switch k {
	case ImageErrorRateLimit, ImageErrorServer, ImageErrorNetwork:
		return true
	}
	return false
}

// FallbackEligible reports whether the host refused the call BEFORE any
// billable work happened, which is the one case where asking a DIFFERENT model
// is not a second charge (§7.7). A spent key, a refused credential and a
// throttle all refuse the request, so the tool may hand the same prompt to the
// next model in the user's allowed set instead of reporting a dead end.
//
// Everything else stays put: a content-policy refusal, a bad option and a
// malformed request are about the prompt or the request itself, so another
// host would answer the same way; and server/network/no-image failures may
// already have been served, where a second model would bill the same image
// twice.
func (k ImageErrorKind) FallbackEligible() bool {
	switch k {
	case ImageErrorInsufficientQuota, ImageErrorAuth, ImageErrorRateLimit:
		return true
	}
	return false
}

// ImageError is a classified image-generation failure.
type ImageError struct {
	Kind ImageErrorKind
	// Provider is the configured provider id, for the message.
	Provider string
	// Status is the HTTP status, or 0 when no response was produced.
	Status int
	// Detail is the host's own message, verbatim and untruncated.
	Detail string
	// Code is the host's machine-readable error code, verbatim (`insufficient_quota`,
	// `content_policy_violation`, `INVALID_ARGUMENT`, …). Codecs classify with it
	// instead of matching prose, which is the only stable way to tell a spent
	// balance from a bad key on a shared status code.
	Code string
	// Option is the offending parameter name, for ImageErrorUnsupportedOption.
	Option string
	// Accepted is the accepted domain for Option, when known.
	Accepted string
	// RetryAfter is the host's hint, for ImageErrorRateLimit.
	RetryAfter time.Duration
	// Err is the underlying cause, when there is one.
	Err error
}

// NewImageError classifies cause under kind for provider.
func NewImageError(kind ImageErrorKind, provider string, cause error) *ImageError {
	e := &ImageError{Kind: kind, Provider: provider, Err: cause}
	if cause != nil {
		e.Detail = cause.Error()
	}
	return e
}

// Unwrap exposes the cause to errors.Is / errors.As.
func (e *ImageError) Unwrap() error { return e.Err }

// detail returns the host's own words. A codec that only wrapped a cause must
// never lose its message, so Detail wins and Err is the fallback.
func (e *ImageError) detail() string {
	return e.Diagnostic()
}

// Diagnostic is the host's own words for the failure: the recorded Detail when
// there is one, else the wrapped cause. Codecs that re-classify an error keep it
// so the host message is never lost.
func (e *ImageError) Diagnostic() string {
	if e.Detail != "" {
		return e.Detail
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return ""
}

// Error renders the diagnostic half of the message: what failed, where, and the
// host's own words. It deliberately carries no next action — callers compose
// that from Advice so the advice speaks in their voice.
func (e *ImageError) Error() string {
	var b strings.Builder
	b.WriteString("image generation")
	if e.Provider != "" {
		b.WriteString(" via ")
		b.WriteString(e.Provider)
	}
	b.WriteString(" failed")
	if e.Status != 0 {
		fmt.Fprintf(&b, " (HTTP %d", e.Status)
		if e.Kind != "" {
			fmt.Fprintf(&b, ", %s", e.Kind)
		}
		b.WriteString(")")
	} else if e.Kind != "" {
		fmt.Fprintf(&b, " (%s)", e.Kind)
	}
	if e.Option != "" {
		fmt.Fprintf(&b, ": option %q is not supported", e.Option)
		if e.Accepted != "" {
			fmt.Fprintf(&b, " (accepted: %s)", e.Accepted)
		}
	}
	if detail := e.detail(); detail != "" {
		b.WriteString(": ")
		b.WriteString(detail)
	}
	return b.String()
}

// adviceFunc renders the next-action sentence for one kind. Splitting the kinds
// into their own small functions keeps each one readable and lets a future kind
// be added by registering an entry, not by growing a switch.
type adviceFunc func(e *ImageError, tool string) string

// imageAdvice is the per-kind advice table. A kind missing here falls back to
// the generic "failed while generating" sentence, which still names a next
// action.
var imageAdvice = map[ImageErrorKind]adviceFunc{
	ImageErrorAuth:              adviceAuth,
	ImageErrorRateLimit:         adviceRateLimit,
	ImageErrorContentPolicy:     adviceContentPolicy,
	ImageErrorUnsupportedOption: adviceUnsupportedOption,
	ImageErrorInsufficientQuota: adviceInsufficientQuota,
	ImageErrorInvalidRequest:    adviceInvalidRequest,
	ImageErrorNoImage:           adviceNoImage,
	ImageErrorNetwork:           adviceNetwork,
}

// Advice returns the next action for the model or user, phrased in the voice of
// the calling tool. Every kind ends with something to do, because the tool is
// at-most-once: a transient failure never retries itself, so the reader has to
// be told it may.
func (e *ImageError) Advice(tool string) string {
	name := tool
	if name == "" {
		name = "the image tool"
	}
	if advice, ok := imageAdvice[e.Kind]; ok {
		return advice(e, name)
	}
	return fmt.Sprintf("%s failed while generating. The request may or may not have been billed; call %s again if you want another attempt.", e.Provider, name)
}

func adviceAuth(e *ImageError, tool string) string {
	return fmt.Sprintf("Provider %s rejected the credential. Fix providers[].api_key (or the provider's environment variable) and run %s again.", e.Provider, tool)
}

func adviceRateLimit(e *ImageError, tool string) string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("Rate limited by %s; retry after %s. Wait, then call %s again.", e.Provider, e.RetryAfter, tool)
	}
	return fmt.Sprintf("Rate limited by %s. Wait, then call %s again.", e.Provider, tool)
}

func adviceContentPolicy(_ *ImageError, _ string) string {
	return "The provider's content policy rejected the prompt. You may retry once with a reworded prompt."
}

// adviceUnsupportedOption has three shapes: a known option with a known domain
// (the most useful), a known option without one, and no option at all — which
// means the host serves no image API here (§7.8, measured on api.kimi.com).
func adviceUnsupportedOption(e *ImageError, _ string) string {
	switch {
	case e.Option != "" && e.Accepted != "":
		return fmt.Sprintf("%s does not accept %q here; accepted values are %s. Pick one of those, or configure a model that supports it.", e.Provider, e.Option, e.Accepted)
	case e.Option != "":
		return fmt.Sprintf("%s does not accept %q here. Drop it, or configure a provider/model that supports it.", e.Provider, e.Option)
	default:
		return fmt.Sprintf("%s serves no image API at this endpoint. Declare a supported image protocol for it in config (see tools.image_generation), or add a provider that serves images.", e.Provider)
	}
}

func adviceInsufficientQuota(e *ImageError, tool string) string {
	return fmt.Sprintf("%s refused the call: raise the key's spend limit or use another key, then call %s again.", e.Provider, tool)
}

func adviceInvalidRequest(_ *ImageError, tool string) string {
	return fmt.Sprintf("Correct the request and call %s again.", tool)
}

func adviceNoImage(_ *ImageError, _ string) string {
	return "The provider returned no image for this prompt. You may retry with a different model or a plainer prompt."
}

func adviceNetwork(e *ImageError, tool string) string {
	return fmt.Sprintf("%s could not be reached. The request may or may not have been billed; call %s again if you want another attempt.", e.Provider, tool)
}

// KindForStatus maps an HTTP status onto the taxonomy, as the common starting
// point for every codec. Codecs refine it with host-specific evidence (a 403
// whose message mentions a spend limit is insufficient_quota, not auth), which
// is why this is a default and not a closed switch.
func KindForStatus(status int) ImageErrorKind {
	return KindForCode(status, "")
}

// policyCodes are the machine-readable codes a host uses for "the prompt was
// refused by moderation". They are codes, not prose: sniffing a refusal out of a
// message is how a rate limit gets mistaken for censorship.
var policyCodes = map[string]bool{
	"content_policy_violation":  true,
	"moderation_blocked":        true,
	"moderation_blocked_prompt": true,
	"safety_system":             true,
	"content_filter":            true,
	"safety":                    true,
}

// quotaCodes are the machine-readable codes hosts use for a spent balance or a
// spent spend cap. They override the HTTP status: a 429 with one of these codes
// is a hard quota refusal, not a transient RPM throttle. Bare "resource_exhausted"
// is deliberately absent so throttles never look like an empty wallet.
var quotaCodes = map[string]bool{
	"insufficient_quota":         true,
	"billing_hard_limit_reached": true,
	"insufficient_credits":       true,
	"spend_limit_exceeded":       true,
	"credit_limit_exceeded":      true,
	"key_limit_exceeded":         true,
}

// KindForCode maps a status plus the host's own error code onto the taxonomy. The
// code wins where it is decisive: a 400 is the status of half the failures in this
// API, and only the code distinguishes a refused prompt (retry once, reworded) from
// a malformed request (fix the argument) or an exhausted spend cap.
func KindForCode(status int, code string) ImageErrorKind {
	normalized := strings.ToLower(strings.TrimSpace(code))
	if policyCodes[normalized] {
		return ImageErrorContentPolicy
	}
	if quotaCodes[normalized] {
		return ImageErrorInsufficientQuota
	}
	return kindForStatus(status)
}

// kindForStatus is the status-only default.
func kindForStatus(status int) ImageErrorKind {
	switch {
	case status == 0:
		return ImageErrorNetwork
	case status == 401:
		return ImageErrorAuth
	case status == 403:
		return ImageErrorAuth
	case status == 402:
		return ImageErrorInsufficientQuota
	case status == 404:
		return ImageErrorUnsupportedOption
	case status == 408:
		return ImageErrorNetwork
	case status == 429:
		return ImageErrorRateLimit
	case status >= 500:
		return ImageErrorServer
	case status >= 400:
		return ImageErrorInvalidRequest
	}
	return ImageErrorServer
}

// AsImageError extracts a classified error from err, if err wraps one.
func AsImageError(err error) (*ImageError, bool) {
	var imgErr *ImageError
	if errors.As(err, &imgErr) {
		return imgErr, true
	}
	return nil, false
}

// SortedParamKeys returns the descriptor keys in a stable order, so generated
// schemas and error messages do not depend on Go's map iteration order.
func SortedParamKeys(params map[string]ParamSpec) []string {
	keys := make([]string, 0, len(params))
	for key := range params {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
