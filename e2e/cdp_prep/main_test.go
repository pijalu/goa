package main

import "testing"

func TestOriginOf(t *testing.T) {
	cases := map[string]string{
		"http://127.0.0.1:8123/s/abc?token=xyz": "http://127.0.0.1:8123",
		"http://localhost:9000/?t=1":            "http://localhost:9000",
		"not-a-url":                             "",
	}
	for in, want := range cases {
		if got := originOf(in); got != want {
			t.Errorf("originOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPickPageTarget(t *testing.T) {
	infos := []targetInfo{
		{Type: "service_worker", URL: "http://127.0.0.1:8123/sw.js", TargetID: "sw"},
		{Type: "page", URL: "https://other.example/", TargetID: "other"},
		{Type: "page", URL: "http://127.0.0.1:8123/s/abc?token=xyz", TargetID: "exact"},
	}
	if got := pickPageTarget(infos, "http://127.0.0.1:8123/s/abc?token=xyz"); got != "exact" {
		t.Fatalf("exact match = %q, want exact", got)
	}
	if got := pickPageTarget(infos, "http://127.0.0.1:8123/?token=redirected"); got != "exact" {
		t.Fatalf("same-origin fallback = %q, want exact", got)
	}
	if got := pickPageTarget(infos, "http://127.0.0.1:9999/"); got != "" {
		t.Fatalf("foreign origin must not match, got %q", got)
	}
}

func TestParsePermissions(t *testing.T) {
	got := parsePermissions(" clipboardReadWrite , , notifications ")
	if len(got) != 2 || got[0] != "clipboardReadWrite" || got[1] != "notifications" {
		t.Fatalf("parsePermissions = %#v", got)
	}
	if got := parsePermissions(""); len(got) != 0 {
		t.Fatalf("empty permissions must yield empty slice, got %#v", got)
	}
}
