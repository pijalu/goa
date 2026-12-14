// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/provider"
)

// modelRowDescription builds the description column of a model picker row: the
// provider serving the model, the underlying model name when the row id differs
// from it (a configured model's id is derived from the name), and the
// catalog's display details when the catalog knows the model.
//
// Detail order is drop-on-truncate order: the selector clips the row to its
// width, so the display name (most informative) comes first and the
// capability flags (least) last. The underlying model name is only spelled out
// when the catalog knows nothing about the model: otherwise the display name
// already identifies it and the extra "model=" part would cost the row its
// price and capability details.
func modelRowDescription(cfg *config.Config, providerID, modelID, rowID string) string {
	parts := []string{providerID}
	details := modelDetailParts(cfg, providerID, modelID)
	if len(details) > 0 {
		parts = append(parts, details...)
	} else if rowID != "" && modelID != rowID {
		parts = append(parts, "model="+modelID)
	}
	return strings.Join(parts, " · ")
}

// modelDetailParts returns the catalog's details for a model as display
// fragments, or nil when the catalog does not know the model.
func modelDetailParts(cfg *config.Config, providerID, modelID string) []string {
	return formatModelDetails(catalogDetails(cfg, providerID, modelID))
}

// catalogDetails resolves the catalog's metadata for a model served by a
// configured provider. Returns nil when the config has no such provider or the
// catalog does not know the model (custom/local endpoints).
func catalogDetails(cfg *config.Config, providerID, modelID string) *provider.ModelDetails {
	if cfg == nil {
		return nil
	}
	pCfg := cfg.GetProviderByID(providerID)
	if pCfg == nil {
		return nil
	}
	return provider.CatalogModelDetails(*pCfg, modelID)
}

// catalogDisplayName returns the catalog's display name for a model, or ""
// when the catalog knows nothing better than the id.
func catalogDisplayName(cfg *config.Config, providerID, modelID string) string {
	d := catalogDetails(cfg, providerID, modelID)
	if d == nil || d.Name == modelID {
		return ""
	}
	return d.Name
}

// formatModelDetails renders catalog metadata as display fragments: display
// name, context window, price, then capability flags. Fragments the catalog
// leaves unset are omitted, so a partially known model still reads cleanly.
func formatModelDetails(d *provider.ModelDetails) []string {
	if d == nil {
		return nil
	}
	var parts []string
	if d.Name != "" && d.Name != d.ID {
		parts = append(parts, d.Name)
	}
	if s := formatContextWindow(d.ContextWindow); s != "" {
		parts = append(parts, s+" ctx")
	}
	if s := formatPrice(d.InputCost, d.OutputCost); s != "" {
		parts = append(parts, s)
	}
	if d.Reasoning {
		parts = append(parts, "reasoning")
	}
	if d.Vision {
		parts = append(parts, "vision")
	}
	return parts
}

// formatContextWindow renders a token count in the compact form model lists
// use ("1M", "200k"), preferring exact-unit forms and falling back to the raw
// count for values that would lose precision.
func formatContextWindow(n int) string {
	if n <= 0 {
		return ""
	}
	if n%1_000_000 == 0 {
		return strconv.Itoa(n/1_000_000) + "M"
	}
	if n%1_000 == 0 {
		return strconv.Itoa(n/1_000) + "k"
	}
	return strconv.Itoa(n)
}

// formatPrice renders the input/output price per million tokens ("$0.15/0.6").
// Free models (both prices zero) return "" — there is nothing to show.
func formatPrice(input, output float64) string {
	if input == 0 && output == 0 {
		return ""
	}
	return fmt.Sprintf("$%s/%s", formatPriceValue(input), formatPriceValue(output))
}

// formatPriceValue trims a price to its shortest exact decimal form so
// "$0.15/0.6" stays readable instead of printing padding zeros. Catalog prices
// round-trip through per-token rates, so 1.98 can come back as
// 1.9800000000000002: round to six decimals (far below any price unit) before
// printing.
func formatPriceValue(v float64) string {
	const pricePrecision = 1e6
	return strconv.FormatFloat(math.Round(v*pricePrecision)/pricePrecision, 'f', -1, 64)
}
