// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openai

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// imageCallItem is one `image_generation_call` output item: what the hosted tool
// produced. Measured on this machine's Codex OAuth account (§7.5): `result` holds
// the base64 image, and the echoed `size`/`quality` disagree with the request, so
// the item is the only authority for what was rendered.
type imageCallItem struct {
	Type          string `json:"type"`
	ID            string `json:"id"`
	Status        string `json:"status"`
	Result        string `json:"result"`
	OutputFormat  string `json:"output_format"`
	Size          string `json:"size"`
	Quality       string `json:"quality"`
	Background    string `json:"background"`
	RevisedPrompt string `json:"revised_prompt"`
}

// isImageCall reports whether this output item is the image payload. Selection is
// by type, never by "longest base64 string": the same body carries reasoning items
// whose `encrypted_content` is base64 (measured: two of them), so a scanner picks
// the wrong blob (§7.5).
func (i imageCallItem) isImageCall() bool { return i.Type == "image_generation_call" }

// decodeResponsesImage extracts the image from a Responses answer. The answer is a
// stream in practice, but a non-streamed document is accepted too, because the same
// codec serves a plain OpenAI key whose host may answer in one piece.
func decodeResponsesImage(provider string, raw []byte) (*schema.ImageResponse, *schema.ImageError) {
	if item, found, imgErr := imageFromDocument(provider, raw); imgErr != nil {
		return nil, imgErr
	} else if found {
		return responseFromItems(provider, item)
	}
	items, streamErr := imageItemsFromStream(provider, raw)
	if streamErr != nil {
		return nil, streamErr
	}
	return responseFromItems(provider, items)
}

// imageFromDocument reads a whole-body JSON answer. The second return value is
// false when the body is not a document at all (it is a stream).
func imageFromDocument(provider string, raw []byte) ([]imageCallItem, bool, *schema.ImageError) {
	trimmed := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(trimmed, "{") {
		return nil, false, nil
	}
	var document struct {
		Output []imageCallItem `json:"output"`
		Error  *apiError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, false, schema.NewImageError(schema.ImageErrorServer, provider,
			fmt.Errorf("decoding responses body: %w", err))
	}
	if document.Error != nil {
		return nil, true, &schema.ImageError{
			Kind:     schema.ImageErrorServer,
			Provider: provider,
			Code:     document.Error.Code,
			Detail:   document.Error.Message,
		}
	}
	return document.Output, true, nil
}

// imageItemsFromStream walks the SSE bodies and collects every image item, keeping
// the terminal `response.output_item.done` copy and the `response.completed`
// snapshot from yielding the same payload twice: they are deduplicated by item id.
func imageItemsFromStream(provider string, raw []byte) ([]imageCallItem, *schema.ImageError) {
	seen := map[string]bool{}
	var items []imageCallItem
	for _, event := range streamEvents(raw) {
		switch event.Kind {
		case "response.output_item.done":
			items = appendItem(items, seen, event.Item)
		case "response.completed":
			for _, item := range event.Items {
				items = appendItem(items, seen, item)
			}
		case "response.failed", "error":
			return nil, &schema.ImageError{
				Kind:     schema.ImageErrorServer,
				Provider: provider,
				Code:     event.Code,
				Detail:   event.Message,
			}
		}
	}
	return items, nil
}

// appendItem keeps one copy of each image item.
func appendItem(items []imageCallItem, seen map[string]bool, item imageCallItem) []imageCallItem {
	if !item.isImageCall() {
		return items
	}
	if item.ID != "" {
		if seen[item.ID] {
			return items
		}
		seen[item.ID] = true
	}
	return append(items, item)
}

// streamEvent is the reduced shape of one SSE event.
type streamEvent struct {
	Kind    string
	Item    imageCallItem
	Items   []imageCallItem
	Code    string
	Message string
}

// streamEvents parses the SSE payloads. Only the event kinds that can carry an
// image (or fail the call) are decoded; everything else — reasoning deltas, text
// deltas — is skipped without being unmarshalled into a struct, which is what keeps
// a long stream cheap.
func streamEvents(raw []byte) []streamEvent {
	var events []streamEvent
	for _, line := range strings.Split(string(raw), "\n") {
		payload := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "data:"))
		if payload == "" || payload == "[DONE]" || payload[0] != '{' {
			continue
		}
		var envelope struct {
			Type     string          `json:"type"`
			Item     json.RawMessage `json:"item"`
			Response struct {
				Output []imageCallItem `json:"output"`
				Error  *apiError       `json:"error"`
			} `json:"response"`
			Error   *apiError `json:"error"`
			Message string    `json:"message"`
		}
		if err := json.Unmarshal([]byte(payload), &envelope); err != nil {
			continue
		}
		events = append(events, buildStreamEvent(envelope.Type, envelope.Item, envelope.Response.Output, errorOf(envelope.Error, envelope.Response.Error), envelope.Message))
	}
	return events
}

// apiError is the error object both the document and the stream envelopes carry.
type apiError struct {
	Message string `json:"message"`
	Code    string `json:"code"`
}

// streamFailure is one terminal error, whichever envelope carried it.
type streamFailure struct {
	code    string
	message string
}

// errorOf prefers the envelope's own error, then the nested response error.
func errorOf(top, nested *apiError) streamFailure {
	failure := streamFailure{}
	if nested != nil {
		failure = streamFailure{code: nested.Code, message: nested.Message}
	}
	if top != nil && (top.Message != "" || top.Code != "") {
		failure = streamFailure{code: top.Code, message: top.Message}
	}
	return failure
}

// buildStreamEvent reduces one parsed envelope to what the decoder reads.
func buildStreamEvent(kind string, item json.RawMessage, output []imageCallItem, failure streamFailure, message string) streamEvent {
	event := streamEvent{Kind: kind, Code: failure.code, Message: failure.message}
	if len(item) > 0 {
		var decoded imageCallItem
		if err := json.Unmarshal(item, &decoded); err == nil {
			event.Item = decoded
		}
	}
	event.Items = output
	if event.Message == "" {
		event.Message = message
	}
	return event
}

// responseFromItems turns the collected items into an ImageResponse. A single
// item is the norm; more than one is accepted (the API can split a request) and
// every render is kept.
func responseFromItems(provider string, items []imageCallItem) (*schema.ImageResponse, *schema.ImageError) {
	if len(items) == 0 {
		return nil, &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: provider,
			Detail:   "the host returned no image_generation_call item",
		}
	}
	response := &schema.ImageResponse{}
	for _, item := range items {
		if imgErr := appendItemImage(provider, item, response); imgErr != nil {
			return nil, imgErr
		}
	}
	if len(response.Images) == 0 {
		return nil, noRenderDetail(provider)
	}
	return response, nil
}

// appendItemImage decodes one item's payload into the response, keeping the host's
// own account of what it rendered. The status is checked first: an item that the host
// reports as failed, cancelled or still running must never contribute bytes, because a
// half-rendered blob is indistinguishable from a good one once it is on disk.
func appendItemImage(provider string, item imageCallItem, response *schema.ImageResponse) *schema.ImageError {
	if imgErr := itemStatusError(provider, item); imgErr != nil {
		return imgErr
	}
	if item.Result == "" {
		return nil
	}
	asset, imgErr := images.DecodeBase64Image(provider, item.Result, "")
	if imgErr != nil {
		return imgErr
	}
	asset.RevisedPrompt = item.RevisedPrompt
	response.Images = append(response.Images, asset)
	if response.Rendered.Format == "" {
		response.Rendered = schema.ImageSettings{
			Format:  images.MimeToFormat(item.OutputFormat),
			Size:    item.Size,
			Quality: item.Quality,
		}
	}
	return nil
}

// itemStatusError classifies an item that did not finish: a terminal failure is a host
// error, anything else means no image was produced.
func itemStatusError(provider string, item imageCallItem) *schema.ImageError {
	switch item.Status {
	case "", "completed":
		return nil
	case "failed", "cancelled", "incomplete":
		return &schema.ImageError{
			Kind:     schema.ImageErrorServer,
			Provider: provider,
			Detail:   "the hosted image tool finished with status " + item.Status,
		}
	default:
		return &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: provider,
			Detail:   "the hosted image tool returned no payload (status: " + item.Status + ")",
		}
	}
}

// noRenderDetail explains the case that is left once every item is accounted for: the
// host completed an image item without any bytes.
func noRenderDetail(provider string) *schema.ImageError {
	return &schema.ImageError{
		Kind:     schema.ImageErrorNoImage,
		Provider: provider,
		Detail:   "the hosted image tool returned an item without image bytes",
	}
}
