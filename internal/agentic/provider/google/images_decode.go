// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package google

import (
	"encoding/json"
	"fmt"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// generateResponse is the `:generateContent` envelope, reduced to what an image
// request cares about. `text` parts and the usage block are kept because every
// chat-served image model writes prose first and bills tokens for it.
type generateResponse struct {
	Candidates []struct {
		Content struct {
			Parts []part `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
		// FinishMessage is the host's explanation for a blocked candidate.
		FinishMessage string `json:"finishMessage"`
	} `json:"candidates"`
	PromptFeedback struct {
		BlockReason        string `json:"blockReason"`
		BlockReasonMessage string `json:"blockReasonMessage"`
	} `json:"promptFeedback"`
	UsageMetadata map[string]any `json:"usageMetadata"`
}

// decodeGenerateResponse turns the envelope into an ImageResponse: image parts
// become assets, text parts become Text, and a candidate that produced no image
// says why.
func decodeGenerateResponse(provider string, raw []byte) (*schema.ImageResponse, *schema.ImageError) {
	var envelope generateResponse
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, schema.NewImageError(schema.ImageErrorServer, provider,
			fmt.Errorf("decoding :generateContent response: %w", err))
	}
	if blocked := envelope.PromptFeedback.BlockReason; blocked != "" {
		return nil, &schema.ImageError{
			Kind:     schema.ImageErrorContentPolicy,
			Provider: provider,
			Detail:   blockedMessage(blocked, envelope.PromptFeedback.BlockReasonMessage),
		}
	}
	response := &schema.ImageResponse{Usage: envelope.UsageMetadata}
	for _, candidate := range envelope.Candidates {
		if imgErr := collectParts(provider, candidate.Content.Parts, candidate.FinishReason, response); imgErr != nil {
			return nil, imgErr
		}
	}
	if len(response.Images) == 0 {
		return nil, &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: provider,
			Detail:   noImageDetail(envelope),
		}
	}
	return response, nil
}

// collectParts moves one candidate's parts into the response.
func collectParts(provider string, parts []part, finishReason string, response *schema.ImageResponse) *schema.ImageError {
	for _, item := range parts {
		if item.Text != "" {
			response.Text = appendText(response.Text, item.Text)
		}
		if item.InlineData == nil || item.InlineData.Data == "" {
			continue
		}
		asset, imgErr := images.DecodeBase64Image(provider, item.InlineData.Data, item.InlineData.MimeType)
		if imgErr != nil {
			return imgErr
		}
		response.Images = append(response.Images, asset)
	}
	// A candidate that stopped for any reason other than STOP and carries no
	// image was filtered, not truncated.
	if len(response.Images) == 0 && finishReason != "" && finishReason != "STOP" {
		return &schema.ImageError{
			Kind:     schema.ImageErrorContentPolicy,
			Provider: provider,
			Detail:   "the candidate stopped with " + finishReason,
		}
	}
	return nil
}

// appendText joins prose parts with a newline, so two sentences from one answer do
// not run together.
func appendText(existing, text string) string {
	if existing == "" {
		return text
	}
	return existing + "\n" + text
}

// blockedMessage renders the host's prompt-block reason.
func blockedMessage(reason, message string) string {
	if message != "" {
		return reason + ": " + message
	}
	return "the prompt was blocked (" + reason + ")"
}

// noImageDetail explains an empty answer: a filtered candidate is the common case
// and the host usually says why.
func noImageDetail(envelope generateResponse) string {
	for _, candidate := range envelope.Candidates {
		if candidate.FinishReason != "" {
			return "the host returned no image part (finishReason: " + candidate.FinishReason + ")"
		}
	}
	return "the host returned no candidate carrying an image"
}

// predictResponse is the Imagen `:predict` envelope.
type predictResponse struct {
	Predictions []struct {
		BytesBase64Encoded string `json:"bytesBase64Encoded"`
		MimeType           string `json:"mimeType"`
		RAIFilteredReason  string `json:"raiFilteredReason"`
	} `json:"predictions"`
	// RAI filters also appear as a top-level block in some revisions.
	FilteredReason string `json:"raiFilteredReason"`
}

// decodePredictResponse turns `predictions[]` into assets. A filtered prediction
// names the reason, which is the difference between "reword it" and "the host is
// broken".
func decodePredictResponse(provider string, raw []byte) (*schema.ImageResponse, *schema.ImageError) {
	var envelope predictResponse
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, schema.NewImageError(schema.ImageErrorServer, provider,
			fmt.Errorf("decoding :predict response: %w", err))
	}
	filtered := envelope.FilteredReason
	response := &schema.ImageResponse{}
	for _, prediction := range envelope.Predictions {
		if prediction.RAIFilteredReason != "" {
			filtered = prediction.RAIFilteredReason
			continue
		}
		if prediction.BytesBase64Encoded == "" {
			continue
		}
		asset, imgErr := images.DecodeBase64Image(provider, prediction.BytesBase64Encoded, prediction.MimeType)
		if imgErr != nil {
			return nil, imgErr
		}
		response.Images = append(response.Images, asset)
	}
	if len(response.Images) > 0 {
		return response, nil
	}
	if filtered != "" {
		return nil, &schema.ImageError{
			Kind:     schema.ImageErrorContentPolicy,
			Provider: provider,
			Detail:   "the host filtered the render (" + filtered + ")",
		}
	}
	return nil, &schema.ImageError{
		Kind:     schema.ImageErrorNoImage,
		Provider: provider,
		Detail:   "the host returned no prediction carrying image bytes",
	}
}
