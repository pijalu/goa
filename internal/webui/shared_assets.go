// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"net/http"
	"strings"
)

// sharedAssetPage is the singleton HTMLPage backing SharedAssetHandler; its
// embedded FS and parsed template are read-only after construction.
var sharedAssetPage = NewHTMLPage()

// sharedChatPage backs chat static assets in SharedAssetHandler; chat.html is
// not in its asset filesystem and never passes the allowlist below.
var sharedChatPage = NewChatHTMLPage()

// sharedAssetAllowlist enumerates static assets served without a session ID.
// HTML templates (index.html and chat.html) are deliberately excluded so they
// are never served as raw templates.
var sharedAssetAllowlist = map[string]bool{
	"app.css":       true,
	"app.js":        true,
	"chat.css":      true,
	"chat-md.js":    true,
	"chat-modal.js": true,
	"chat-ui.js":    true,
	"chat.js":       true,
}

// SharedAssetHandler serves the shared embedded static assets under /assets/
// with the same Content-Type and immutable cache headers as Server's
// handleAsset. It is safe to mount on any surface (including the multi-project
// supervisor) that needs app or chat static assets without a session ID query.
func SharedAssetHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if name == "" {
			name = strings.TrimPrefix(r.URL.Path, "/assets/")
		}
		if !sharedAssetAllowlist[name] || strings.ContainsAny(name, `/\`) {
			http.NotFound(w, r)
			return
		}
		data, ctype, ok := sharedAssetPage.Asset(name)
		if !ok {
			data, ctype, ok = sharedChatPage.Asset(name)
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(data)
	})
}
