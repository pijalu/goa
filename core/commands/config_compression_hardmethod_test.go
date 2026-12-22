// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"testing"

	"github.com/pijalu/goa/config"
)

// TestCompressionItems_HardMethodUsesSharedResolver pins the global
// "Hard ceiling method" row to the shared EffectiveCompressionForModel hard
// strategy fold (strategies.hard → strategy → summarize), so global display
// matches runtime and per-model inherited hints even when legacy strategy is
// the only hard-method source.
func TestCompressionItems_HardMethodUsesSharedResolver(t *testing.T) {
	for _, tc := range []struct {
		name string
		cc   config.ContextCompressionConfig
		want string
	}{
		{
			name: "unset both defaults to summarize (default)",
			cc:   config.ContextCompressionConfig{},
			want: "summarize (default)",
		},
		{
			name: "legacy strategy selective shown instead of summarize (default)",
			cc:   config.ContextCompressionConfig{Strategy: "selective"},
			want: "selective",
		},
		{
			name: "legacy strategy micro shown instead of summarize (default)",
			cc:   config.ContextCompressionConfig{Strategy: "micro"},
			want: "micro",
		},
		{
			name: "explicit strategies.hard wins over legacy strategy",
			cc: config.ContextCompressionConfig{
				Strategy:   "selective",
				Strategies: config.CompressionLayerStrategiesConfig{Hard: "hybrid"},
			},
			want: "hybrid",
		},
		{
			name: "explicit strategies.hard fresh_window",
			cc: config.ContextCompressionConfig{
				Strategies: config.CompressionLayerStrategiesConfig{Hard: "fresh_window"},
			},
			want: "fresh_window",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &config.Config{ContextCompression: tc.cc}
			ctx, _, _, _ := newMenuTestContext(t, cfg)
			menu := newConfigMenu(*ctx)
			item := findOption(menu.compressionItems(), "hard_method")
			if item == nil {
				t.Fatal("compressionItems missing hard_method row")
			}
			if item.Description != tc.want {
				t.Errorf("Hard ceiling method description = %q, want %q", item.Description, tc.want)
			}
		})
	}
}
