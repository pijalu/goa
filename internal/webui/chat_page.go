// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"html/template"
	"io/fs"
	"net/http"
	"sort"
	"strings"
)

// Chat shell template and static asset FS are embedded separately so chat.html
// is never reachable from the static asset filesystem or Asset().

//go:embed assets/chat.html
var chatHTMLTemplateText string

//go:embed assets/chat.css assets/chat-md.js assets/chat-modal.js assets/chat-ui.js assets/chat.js assets/goa-icon.png
var chatStaticAssets embed.FS

// chatStaticAssetNames is the closed 6-file allowlist served as chat static
// assets. chat.html is deliberately absent: only ChatHTMLPage.Render serves it.
var chatStaticAssetNames = []string{
	"chat.css",
	"chat-md.js",
	"chat-modal.js",
	"chat-ui.js",
	"chat.js",
	"goa-icon.png",
}

var chatStaticAllowlist = func() map[string]bool {
	m := make(map[string]bool, len(chatStaticAssetNames))
	for _, n := range chatStaticAssetNames {
		m[n] = true
	}
	return m
}()

// ChatPageData is the per-session template payload for assets/chat.html.
type ChatPageData struct {
	SessionID      string
	Theme          string // "dark" | "light"
	ThemeCSS       template.CSS
	ThemeVars      []CSSVar // optional fallback used when ThemeCSS is empty
	DefaultUI      string
	ServerReadOnly bool
	ChatAssetV     string
	Nonce          string
}

// ChatHTMLPage renders the embedded native chat shell and serves its five
// static assets (never chat.html itself).
type ChatHTMLPage struct {
	tpl    *template.Template
	data   fs.FS
	assetV string
}

// NewChatHTMLPage parses the embedded chat shell once and hashes its five
// static assets into the immutable-cache ?v= token.
func NewChatHTMLPage() *ChatHTMLPage {
	tpl := template.Must(template.New("chat.html").Parse(chatHTMLTemplateText))
	sub, err := fs.Sub(chatStaticAssets, "assets")
	if err != nil {
		panic(err)
	}
	return &ChatHTMLPage{tpl: tpl, data: sub, assetV: chatAssetVersion(sub)}
}

func chatAssetVersion(sub fs.FS) string {
	h := sha256.New()
	for _, name := range chatStaticAssetNames {
		data, err := fs.ReadFile(sub, name)
		if err != nil {
			continue
		}
		_, _ = h.Write([]byte(name))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// AssetV returns the 12-hex-char content hash stamped into asset URLs.
func (p *ChatHTMLPage) AssetV() string { return p.assetV }

// Render executes the chat shell template with its CSP nonce and palette block.
func (p *ChatHTMLPage) Render(w http.ResponseWriter, d ChatPageData) error {
	if d.Theme != "light" {
		d.Theme = "dark"
	}
	if d.ThemeCSS == "" && len(d.ThemeVars) > 0 {
		d.ThemeCSS = cssVarsText(d.ThemeVars)
	}
	if d.DefaultUI == "" {
		d.DefaultUI = "chat"
	}
	d.ChatAssetV = p.assetV
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	return p.tpl.Execute(w, d)
}

// Asset returns one of the five static chat assets by exact file name.
// Names not on the allowlist (including chat.html and any path with separators)
// are refused outright without path normalization.
func (p *ChatHTMLPage) Asset(name string) ([]byte, string, bool) {
	if p == nil || !chatStaticAllowlist[name] || strings.ContainsAny(name, `/\`) {
		return nil, "", false
	}
	data, err := fs.ReadFile(p.data, name)
	if err != nil {
		return nil, "", false
	}
	return data, chatAssetContentType(name), true
}

func chatAssetContentType(name string) string {
	switch {
	case strings.HasSuffix(name, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".js"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".png"):
		return "image/png"
	default:
		return "application/octet-stream"
	}
}

// sortedChatThemeVars converts a theme var map into deterministic CSSVar slice.
func sortedChatThemeVars(vars map[string]string) []CSSVar {
	keys := make([]string, 0, len(vars))
	for k, v := range vars {
		if normalizeHex(v) != "" && strings.HasPrefix(k, "--gchat-") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	out := make([]CSSVar, 0, len(keys))
	for _, k := range keys {
		out = append(out, CSSVar{Name: k, Value: normalizeHex(vars[k])})
	}
	return out
}
