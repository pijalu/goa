// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tui"
)

func TestConfigureChatAppliesMaxScrollbackLines(t *testing.T) {
	zero := 0
	custom := 12345
	neg := -5
	cases := []struct {
		name string
		cfg  *config.Config
		want int
	}{
		{name: "default when unset", cfg: &config.Config{}, want: config.DefaultMaxScrollbackLines},
		{name: "explicit zero is unlimited", cfg: cfgWithMaxScrollback(&zero), want: 0},
		{name: "custom cap", cfg: cfgWithMaxScrollback(&custom), want: custom},
		{name: "negative falls back to default", cfg: cfgWithMaxScrollback(&neg), want: config.DefaultMaxScrollbackLines},
		{name: "nil config leaves viewport default unlimited", cfg: nil, want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := &App{subs: &subsystems{cfg: tc.cfg}}
			chat := tui.NewChatViewport()
			a.configureChat(chat)
			if got := chat.MaxScrollbackLines(); got != tc.want {
				t.Fatalf("MaxScrollbackLines() = %d, want %d", got, tc.want)
			}
		})
	}
}

func cfgWithMaxScrollback(v *int) *config.Config {
	cfg := &config.Config{}
	cfg.TUI.MaxScrollbackLines = v
	return cfg
}
