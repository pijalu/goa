// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
)

// The model selector <select id="gchat-model-select"> was replaced by the
// status-bar model summary button (#gchat-model-summary) and its model picker
// dialog. Neither chat-ui.js nor chat-modal.js may still reference the removed
// element id (for example as a focus-restore opener fallback).
func TestChatScriptsDoNotReferenceRemovedModelSelect(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"assets/chat-ui.js", "assets/chat-modal.js"} {
		src, err := chatStaticAssets.ReadFile(name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		if strings.Contains(string(src), "gchat-model-select") {
			t.Errorf("%s still references removed #gchat-model-select; model opener is #gchat-model-summary", name)
		}
	}
}
