// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"
)

func assertAttachHelpText(t *testing.T, label, text string) {
	t.Helper()
	if strings.Contains(text, "belongs to the session") {
		t.Errorf("%s still claims Ctrl+C belongs to the session:\n%s", label, text)
	}
	for _, want := range []string{"Ctrl+C", "Ctrl+]", "/quit", "goa server stop"} {
		if !strings.Contains(text, want) {
			t.Errorf("%s missing %q; got:\n%s", label, want, text)
		}
	}
}

func attachTopicHelpBody(t *testing.T) string {
	t.Helper()
	for _, topic := range cliUnits {
		if topic.Name == "attach" {
			return topic.Body()
		}
	}
	t.Fatal("cli help has no attach topic")
	return ""
}

// User-facing attach help (goa attach --help, goa help attach, goa server
// help, and --help short synopsis) documents Ctrl+C and Ctrl+] as local
// detach/exit chords leaving session and server running, and explicit
// actions (/quit inside session, `goa server stop`) for stopping.
func TestAttachHelpDocumentsCtrlCAndCtrlBracketDetach(t *testing.T) {
	assertAttachHelpText(t, "attachUsage", attachUsage)
	keysIdx := strings.Index(attachUsage, "Keys:")
	if keysIdx < 0 {
		t.Fatal("attachUsage has no Keys: section")
	}
	keysSection := attachUsage[keysIdx:]
	if !strings.Contains(keysSection, "Ctrl+C") || !strings.Contains(keysSection, "Ctrl+]") {
		t.Errorf("Keys section must list both Ctrl+C and Ctrl+] as detach keys:\n%s", keysSection)
	}
	if !strings.Contains(webServerUsage, "Ctrl+C") || !strings.Contains(webServerUsage, "Ctrl+]") {
		t.Errorf("webServerUsage attach summary must mention Ctrl+C and Ctrl+] detach:\n%s", webServerUsage)
	}
	assertAttachHelpText(t, "goa help attach body", attachTopicHelpBody(t))
	if !strings.Contains(cliShortUsage, "Ctrl+C/Ctrl+]") {
		t.Errorf("cliShortUsage attach line missing detach hint:\n%s", cliShortUsage)
	}
}
