// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openai

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// imagesResponse is the `/images/*` envelope. `size`, `output_format`, `quality`
// and `background` are the host's echo of what it rendered — never what was asked
// for (§7.1 ImageSettings).
type imagesResponse struct {
	Created int64 `json:"created"`
	Data    []struct {
		B64JSON       string `json:"b64_json"`
		URL           string `json:"url"`
		RevisedPrompt string `json:"revised_prompt"`
	} `json:"data"`
	OutputFormat string         `json:"output_format"`
	Size         string         `json:"size"`
	Quality      string         `json:"quality"`
	Background   string         `json:"background"`
	Usage        map[string]any `json:"usage"`
}

// decodeImagesResponse turns the envelope into an ImageResponse, fetching `url`
// payloads when the host did not inline bytes.
func decodeImagesResponse(ctx context.Context, endpoint images.ImageEndpoint, raw []byte) (*schema.ImageResponse, *schema.ImageError) {
	var envelope imagesResponse
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, schema.NewImageError(schema.ImageErrorServer, endpoint.Provider,
			fmt.Errorf("decoding /images response: %w", err))
	}
	response := &schema.ImageResponse{
		Usage: envelope.Usage,
		Rendered: schema.ImageSettings{
			Format:  images.MimeToFormat(envelope.OutputFormat),
			Size:    envelope.Size,
			Quality: envelope.Quality,
		},
	}
	for index, item := range envelope.Data {
		asset, imgErr := responseAsset(ctx, endpoint, index, item.B64JSON, item.URL)
		if imgErr != nil {
			return nil, imgErr
		}
		asset.RevisedPrompt = item.RevisedPrompt
		response.Images = append(response.Images, asset)
	}
	if len(response.Images) == 0 {
		return nil, &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: endpoint.Provider,
			Detail:   "the host returned an empty data array",
		}
	}
	return response, nil
}

// responseAsset resolves one `data[]` entry: inline bytes win (they cannot expire
// between the answer and the save), a url is fetched once, and an entry with
// neither means the host produced no image.
func responseAsset(ctx context.Context, endpoint images.ImageEndpoint, index int, b64, rawURL string) (schema.ImageAsset, *schema.ImageError) {
	switch {
	case b64 != "":
		return images.DecodeBase64Image(endpoint.Provider, b64, "")
	case rawURL != "":
		return images.FetchImageURL(ctx, endpoint, rawURL)
	default:
		return schema.ImageAsset{}, &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: endpoint.Provider,
			Detail:   fmt.Sprintf("data entry %d carried neither b64_json nor url", index+1),
		}
	}
}
