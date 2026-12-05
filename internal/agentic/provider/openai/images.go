// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package openai implements OpenAI's image wire protocols.
//
// `openai-images` (specs/image-generation-plan.md §7.2) is the protocol OpenAI
// serves directly and every OpenAI-compatible gateway copies: `POST
// /images/generations` to create, `POST /images/edits` to edit. Hosts disagree on
// two things only — where input images travel and what sizes are legal — so both
// are policies rather than branches: `imageInput` (multipart upload, JSON data
// URLs, or `input_references` on the create path) and the size table in
// provider/images/sizing.go.
package openai

import (
	"context"
	"fmt"
	"strings"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

func init() {
	images.RegisterImageProvider(&ImagesProvider{})
}

// Paths of the OpenAI image API, relative to the provider base URL.
const (
	// pathGenerations creates an image from a prompt.
	pathGenerations = "/images/generations"
	// pathEdits edits supplied images.
	pathEdits = "/images/edits"
)

// ImagesProvider is the `openai-images` codec.
type ImagesProvider struct{}

// API implements images.ImageProvider.
func (*ImagesProvider) API() schema.Api { return schema.ApiOpenAIImages }

// Capabilities implements images.ImageProvider. Size and Aspect are both true:
// the protocol takes a pixel size, and the codec derives one from
// aspect/resolution for hosts (and models) whose size list is fixed.
func (*ImagesProvider) Capabilities() schema.ImageCapabilities {
	return schema.ImageCapabilities{
		Edits:      true,
		Multi:      true,
		Size:       true,
		Aspect:     true,
		Resolution: true,
		Background: true,
		Formats:    []string{"png", "jpeg", "webp"},
	}
}

// Generate implements images.ImageProvider.
func (p *ImagesProvider) Generate(ctx context.Context, endpoint images.ImageEndpoint, req schema.ImageRequest) (*schema.ImageResponse, error) {
	if err := images.ValidateRequest(endpoint.Provider, req, p.Capabilities()); err != nil {
		return nil, err
	}
	mode, imgErr := resolveInputMode(endpoint)
	if imgErr != nil {
		return nil, imgErr
	}
	wire, imgErr := buildWireRequest(ctx, endpoint, req, mode)
	if imgErr != nil {
		return nil, imgErr
	}
	raw, postErr := images.Post(ctx, endpoint, wire.Path, wire.ContentType, wire.Payload)
	if postErr != nil {
		return nil, refineSizeRejection(refineQuota(postErr), wire)
	}
	// Unwrap explicitly: a nil *schema.ImageError in an error interface is not
	// nil, and returning it would report a failure for a good response.
	resp, decodeErr := decodeImagesResponse(ctx, endpoint, raw)
	if decodeErr != nil {
		return nil, decodeErr
	}
	return resp, nil
}

// imageInputMode is where this host's input images travel. The three modes are
// the three host families the protocol meets in practice, and each is one small
// builder rather than a flag inside a single body function.
type imageInputMode string

const (
	// modeMultipart uploads owned bytes to `/images/edits` as `multipart/form-data`
	// — OpenAI's documented shape.
	modeMultipart imageInputMode = "edits"
	// modeJSONEdits posts the same edit as JSON with data URLs, for hosts that
	// serve `/images/edits` but reject multipart (the ChatGPT backend).
	modeJSONEdits imageInputMode = "json-edits"
	// modeReferences keeps every request on `/images/generations` and lists the
	// inputs as `input_references`, for gateways with no edits endpoint.
	modeReferences imageInputMode = "references"
)

// optionImageInput is the provider `extra` key that selects the mode.
const optionImageInput = "image_input"

// resolveInputMode reads the host's configured mode. The default is OpenAI's own
// shape; anything else must be asked for by name, so a host is never silently
// probed with a request shape it does not serve.
func resolveInputMode(endpoint images.ImageEndpoint) (imageInputMode, *schema.ImageError) {
	raw := strings.TrimSpace(endpoint.Options[optionImageInput])
	switch mode := imageInputMode(raw); mode {
	case "":
		return modeMultipart, nil
	case modeMultipart, modeJSONEdits, modeReferences:
		return mode, nil
	default:
		return "", &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: endpoint.Provider,
			Detail:   fmt.Sprintf("%s: %q is not an input mode (use edits, json-edits or references)", optionImageInput, raw),
		}
	}
}

// wireRequest is one fully encoded request: where it goes, how it is framed, and
// whether its pixel size was derived from aspect/resolution rather than given.
// The origin of the size decides how a rejection is reported (§7.2).
type wireRequest struct {
	Path        string
	ContentType string
	Payload     []byte
	// Size is the pixel size a `size` field carried, empty when none was sent.
	Size string
	// Derived marks a Size the codec computed from aspect/resolution.
	Derived bool
}

// quotaCodes are the machine-readable codes OpenAI-compatible hosts publish when
// the credential is fine but the balance is not. A spent balance arrives as 429 or
// 403 — the same statuses as a rate limit and a bad key — so the code, not the
// status and not the prose, decides.
var quotaCodes = map[string]bool{
	"insufficient_quota":          true,
	"billing_hard_limit_reached":  true,
	"billing_not_active":          true,
	"organization_quota_exceeded": true,
}

// refineQuota reclassifies a balance failure as insufficient_quota, whose advice
// is a config fix rather than a wait.
func refineQuota(err *schema.ImageError) *schema.ImageError {
	if !quotaCodes[err.Code] {
		return err
	}
	refined := *err
	refined.Kind = schema.ImageErrorInsufficientQuota
	return &refined
}

// refineSizeRejection turns a rejection of a size the codec computed into an
// actionable error: the model asked for a shape, the codec picked the nearest
// legal size, and the host refused it. Reporting that as a generic invalid
// request hides the one fact the model can act on (the pixel size to send
// explicitly). A size the caller sent is left alone — it was their choice.
func refineSizeRejection(err *schema.ImageError, wire *wireRequest) *schema.ImageError {
	if !wire.Derived || err.Kind != schema.ImageErrorInvalidRequest {
		return err
	}
	refined := *err
	refined.Kind = schema.ImageErrorUnsupportedOption
	refined.Option = "size"
	refined.Accepted = "aspect/resolution, or a size this host accepts"
	refined.Detail = fmt.Sprintf("the host rejected the derived size %s: %s", wire.Size, err.Diagnostic())
	return &refined
}

// pixelSize resolves the `size` field for a request: an explicit size wins (the
// type layer already rejected it combined with aspect/resolution); otherwise the
// model's size policy lowers the requested shape. Every policy in
// images.OpenAISizePolicy yields a positive size, which is what lets the codec
// validate the guard once (above) rather than at each use.
func pixelSize(req schema.ImageRequest) (string, bool) {
	if req.Size != "" {
		return req.Size, false
	}
	size, ok := images.OpenAISizePolicy(req.Model).Resolve(images.ShapeOf(req))
	if !ok {
		return "", false
	}
	return size.String(), true
}
