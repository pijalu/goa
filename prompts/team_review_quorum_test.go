// SPDX-License-Identifier: GPL-3.0-or-later

package prompts

import (
	"strings"
	"testing"
)

func TestLoadTeamReviewQuorumPromptEmbeddedAndClean(t *testing.T) {
	body, err := LoadTeamReviewQuorumPrompt()
	if err != nil {
		t.Fatalf("LoadTeamReviewQuorumPrompt: %v", err)
	}
	if strings.TrimSpace(body) == "" {
		t.Fatal("quorum prompt body is empty")
	}
	if !strings.Contains(body, "VERDICT: APPROVE") || !strings.Contains(body, "VERDICT: REQUEST_CHANGES") {
		t.Fatalf("prompt missing exact verdict markers: %q", body)
	}
	if strings.Contains(body, "SPDX-License-Identifier") || strings.Contains(body, "Copyright") {
		t.Fatalf("license header not stripped from embedded prompt: %q", body)
	}
}
