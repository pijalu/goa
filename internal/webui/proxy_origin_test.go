// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestChildProxyHostConst(t *testing.T) {
	if ChildProxyHost != "goa-child" {
		t.Fatalf("ChildProxyHost = %q, want %q", ChildProxyHost, "goa-child")
	}
}

func TestSameOriginChildProxyHost(t *testing.T) {
	cases := []struct {
		name string
		host string
		xfh  string
		orig string
		want bool
	}{
		{"child host matching XFH origin", "goa-child", "127.0.0.1:8080", "http://127.0.0.1:8080", true},
		{"child host evil origin rejected despite XFH", "goa-child", "127.0.0.1:8080", "http://evil.example", false},
		{"child host port normalised", "goa-child:8080", "goa.local:9000", "http://goa.local:9000", true},
		{"child host case-insensitive", "GOA-CHILD", "GoA.Local:9000", "http://goa.local:9000", true},
		{"child host no XFH falls back to Host", "goa-child", "", "http://goa-child", true},
		{"child host no XFH external origin rejected", "goa-child", "", "http://127.0.0.1:8080", false},
		{"child host null origin rejected", "goa-child", "127.0.0.1:8080", "null", false},
		{"non-child host ignores spoofed XFH", "127.0.0.1:8080", "evil.example", "http://evil.example", false},
		{"non-child host normal origin ignores XFH", "127.0.0.1:8080", "evil.example", "http://127.0.0.1:8080", true},
		{"child host comma XFH uses first hop", "goa-child", "127.0.0.1:8080, proxy.internal", "http://127.0.0.1:8080", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/ws", nil)
			r.Host = tc.host
			if tc.xfh != "" {
				r.Header.Set("X-Forwarded-Host", tc.xfh)
			}
			if tc.orig != "" {
				r.Header.Set("Origin", tc.orig)
			}
			if got := sameOrigin(r); got != tc.want {
				t.Fatalf("sameOrigin = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGuardOriginGuardChildProxyHost(t *testing.T) {
	g, err := NewGuard(AuthConfig{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	h := g.originGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Child side receiving proxied POST: Host goa-child, XFH supervisor host, Origin supervisor host -> 200.
	r := httptest.NewRequest(http.MethodPost, "/input?s=x", nil)
	r.Host = "goa-child"
	r.Header.Set("X-Forwarded-Host", "127.0.0.1:9999")
	r.Header.Set("Origin", "http://127.0.0.1:9999")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxied browser POST status = %d, want 200", rec.Code)
	}

	// Evil cross-origin POST through proxy still refused.
	r = httptest.NewRequest(http.MethodPost, "/input?s=x", nil)
	r.Host = "goa-child"
	r.Header.Set("X-Forwarded-Host", "127.0.0.1:9999")
	r.Header.Set("Origin", "http://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("evil cross-origin proxied POST status = %d, want 403", rec.Code)
	}
}

func TestSharedAssetHandler(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("GET /assets/{name}", SharedAssetHandler())

	for _, name := range []string{"app.js", "app.css"} {
		req := httptest.NewRequest(http.MethodGet, "/assets/"+name, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /assets/%s status = %d, want 200", name, rec.Code)
		}
		wantBytes, wantType, ok := NewHTMLPage().Asset(name)
		if !ok {
			t.Fatalf("HTMLPage.Asset(%s) missing", name)
		}
		if !bytes.Equal(rec.Body.Bytes(), wantBytes) {
			t.Fatalf("asset %s body differs from embedded HTMLPage asset", name)
		}
		if got := rec.Header().Get("Content-Type"); got != wantType {
			t.Errorf("asset %s Content-Type = %q, want %q", name, got, wantType)
		}
		if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
			t.Errorf("asset %s Cache-Control = %q", name, got)
		}
	}

	for _, bad := range []string{"/assets/index.html", "/assets/chat.html", "/assets/missing.js", "/assets/"} {
		req := httptest.NewRequest(http.MethodGet, bad, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", bad, rec.Code)
		}
	}

	// Direct handler call (no ServeMux PathValue) also resolves /assets/<name>.
	req := httptest.NewRequest(http.MethodGet, "/assets/app.css", nil)
	rec := httptest.NewRecorder()
	SharedAssetHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("direct SharedAssetHandler call status = %d, want 200", rec.Code)
	}
}
