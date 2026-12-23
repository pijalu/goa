// SPDX-License-Identifier: GPL-3.0-or-later

package prompts

import (
	"strings"
	"testing"
)

func TestLoadModeBody_EmbeddedBodiesWithoutFrontmatter(t *testing.T) {
	for _, tc := range []struct {
		major, wantSubstr, notWant string
	}{
		{"coding-posture", "gather context → localize", "major: coding-posture"},
		{"reviewer", "Check correctness and edge cases", "major: reviewer"},
	} {
		body, err := LoadModeBody(tc.major)
		if err != nil {
			t.Fatalf("LoadModeBody(%q): %v", tc.major, err)
		}
		if !strings.Contains(body, tc.wantSubstr) || strings.Contains(body, tc.notWant) || strings.Contains(body, "SPDX-License-Identifier") {
			t.Errorf("LoadModeBody(%q) unexpected body: %q", tc.major, body[:min(len(body), 200)])
		}
	}
	if _, err := LoadModeBody("does-not-exist-mode"); err == nil {
		t.Fatal("LoadModeBody for unknown mode should fail")
	}
}
