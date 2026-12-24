// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/tools"
)

func TestWebFetchCacheTypedNilSessionStoreCleanup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), ".goa", "cache", "webfetch")
	var ss *core.SessionStore // typed-nil concrete pointer inside non-nil interface
	c := tools.NewWebFetchCache(dir, time.Hour, 16, 1<<20, time.Hour, ss)
	t.Cleanup(func() { _ = c.Close() })

	if err := c.Cleanup(context.Background()); err != nil {
		t.Fatalf("cleanup with typed-nil SessionStore failed: %v", err)
	}
}
