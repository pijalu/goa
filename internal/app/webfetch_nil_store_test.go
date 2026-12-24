// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tools"
)

func TestMakeWebFetchToolNilSessionStoreDoesNotPanic(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("makeWebFetchTool with nil sessionStore panicked during cache cleanup: %v", r)
		}
	}()
	dir := t.TempDir()
	cfg := &config.Config{}
	cfg.Tools.WebFetch.Enabled = true
	cfg.Tools.WebFetch.Cache.Dir = filepath.Join(dir, ".goa", "cache", "webfetch")

	tool, ok := makeWebFetchTool(nil, cfg, dir)
	if !ok || tool == nil {
		t.Fatalf("makeWebFetchTool(nil sessionStore) returned ok=%v tool=%v", ok, tool)
	}
	wf, isWF := tool.(*tools.WebFetchTool)
	if !isWF || wf.Cache == nil {
		t.Fatalf("expected *tools.WebFetchTool with non-nil cache, got %T", tool)
	}
	t.Cleanup(func() { _ = wf.Cache.Close() })

	// Synchronous cleanup must handle a nil/absent session store gracefully.
	if err := wf.Cache.Cleanup(context.Background()); err != nil {
		t.Fatalf("cache cleanup with nil sessionStore returned error: %v", err)
	}
}
