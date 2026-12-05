// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package perms

import "testing"

// TestPathPolicy_GenerateImage pins the three seam behaviours generate_image needs:
// it is confirmed in ask modes even without a path (it writes and it spends), its
// named output path is policed in solo mode, and a call with no path is not denied
// there — the tool's own jail decides where an unnamed output may land.
func TestPathPolicy_GenerateImage(t *testing.T) {
	project := t.TempDir()
	cases := []struct {
		name     string
		autonomy string
		input    string
		want     PathDecision
	}{
		{"ask without path", "confirm", `{"prompt":"a red fox"}`, PathAsk},
		{"ask inside project", "confirm", `{"prompt":"a red fox","path":"images/fox.png"}`, PathAsk},
		{"solo inside project", "solo", `{"prompt":"a red fox","path":"images/fox.png"}`, PathAllow},
		{"solo outside project", "solo", `{"prompt":"a red fox","path":"/tmp/fox.png"}`, PathDeny},
		{"solo protected .goa", "solo", `{"prompt":"a red fox","path":".goa/images/fox.png"}`, PathDeny},
		{"solo without path", "solo", `{"prompt":"a red fox"}`, PathAllow},
		{"yolo anywhere", "yolo", `{"prompt":"a red fox","path":"/tmp/fox.png"}`, PathAllow},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			policy := PathPolicy{ProjectDir: project, Autonomy: tc.autonomy}
			if got := policy.Decide("generate_image", tc.input); got != tc.want {
				t.Fatalf("Decide(generate_image, %s) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

// TestExtractToolPaths_GenerateImage documents which argument the policy reads: the
// destination only. Input images are reads of files the caller already holds, and a
// URL names no path at all, so neither belongs in the write decision.
func TestExtractToolPaths_GenerateImage(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  []string
	}{
		{"path", `{"prompt":"fox","path":"images/fox.png"}`, []string{"images/fox.png"}},
		{"no path", `{"prompt":"fox"}`, nil},
		{"inputs ignored", `{"prompt":"fox","images":["refs/cat.png"]}`, nil},
		{"invalid json", `{`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractToolPaths("generate_image", tc.input)
			if len(got) != len(tc.want) {
				t.Fatalf("extractToolPaths() = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("extractToolPaths()[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}
