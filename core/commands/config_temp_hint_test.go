// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/event"
)

type tempHintCase struct {
	setting    string
	value      string
	kind       string
	wantDis    bool
	persistKey string
}

func assertTempHintCase(t *testing.T, tc tempHintCase) {
	t.Helper()
	ld := &core.LoopDetector{}
	bus := event.MakeBus(32, 32, 32, 32)
	ctx := core.Context{
		LoopDetector: ld,
		EventBus:     bus,
	}
	if err := handleConfigTemp(ctx, []string{tc.setting, tc.value}); err != nil {
		t.Fatalf("handleConfigTemp(%s, %s) error: %v", tc.setting, tc.value, err)
	}
	if got := ld.TempOverride(tc.kind); got != tc.wantDis {
		t.Errorf("%s: TempOverride(%q) = %v, want %v", tc.setting, tc.kind, got, tc.wantDis)
	}
	var flashText string
	select {
	case ev := <-bus.Chat:
		if ev.Flash != nil {
			flashText = ev.Flash.Text
		}
	default:
	}
	if flashText == "" {
		t.Fatalf("%s: expected a flash message on EventBus.Chat", tc.setting)
	}
	wantCmd := "/config:set " + tc.persistKey + " "
	if !strings.Contains(flashText, wantCmd) {
		t.Errorf("%s %s flash %q missing persistent hint %q", tc.setting, tc.value, flashText, wantCmd)
	}
	if strings.Contains(flashText, "/config set ") {
		t.Errorf("%s %s flash %q suggests non-routable space form '/config set '", tc.setting, tc.value, flashText)
	}
}

func TestConfigTempFlashSuggestsExactColonPersistentKey(t *testing.T) {
	cases := []tempHintCase{
		{"think_loop_detection", "off", "think", true, "execution.disable_thinking_loop_detection"},
		{"think_loop_detection", "on", "think", false, "execution.disable_thinking_loop_detection"},
		{"tool_loop_detection", "off", "tool", true, "execution.disable_tool_loop_detection"},
		{"tool_loop_detection", "on", "tool", false, "execution.disable_tool_loop_detection"},
		{"stream_loop_detection", "off", "stream", true, "execution.disable_stream_loop_detection"},
		{"stream_loop_detection", "on", "stream", false, "execution.disable_stream_loop_detection"},
		{"thinking_stall_detection", "off", "stall", true, "execution.disable_thinking_stall_detection"},
		{"thinking_stall_detection", "on", "stall", false, "execution.disable_thinking_stall_detection"},
	}
	for _, tc := range cases {
		assertTempHintCase(t, tc)
	}
}
