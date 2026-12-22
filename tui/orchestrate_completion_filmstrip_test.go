// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import (
	"strings"
	"testing"
)

func b1FilmstripCompleter() *CommandCompleter {
	cc := NewCommandCompleter([]string{"/orchestrate"}, map[string]string{"/orchestrate": "Run a multi-agent orchestration"})
	cc.SetArgCompleter(func(cmdName, argPrefix string) []Completion {
		if cmdName != "/orchestrate" {
			return nil
		}
		clean := strings.ToLower(strings.TrimLeft(strings.TrimSpace(argPrefix), ":"))
		if clean != "template" && !strings.HasPrefix(clean, "template:") {
			return nil
		}
		var out []Completion
		for _, id := range []string{"build", "normal"} {
			v := "template:" + id
			if strings.HasPrefix(v, clean) {
				out = append(out, Completion{Value: v, Description: "run with orchestration template " + id})
			}
		}
		return out
	})
	return cc
}

// TestB1_OrchestrateTemplateCompletionFilmstrip replays real TUI frame bytes
// through a terminal emulator for `/orchestrate:template` and legacy
// `/orchestrate::template:` and verifies popup rows show single-colon
// `/orchestrate:template:<id>` template names only (no `::`, no placeholder row),
// and Tab replaces the buffer with a clean single-colon value.
func TestB1_OrchestrateTemplateCompletionFilmstrip(t *testing.T) {
	t.Run("typing /orchestrate:template renders clean screen without double colons", func(t *testing.T) {
		s := newPopupScene(t, 3)
		s.ed.SetCompleter(b1FilmstripCompleter())
		for _, r := range "/orchestrate:template" {
			s.ed.HandleInput(string(r))
		}
		s.engine.RenderNow()
		screen := screenText(s.replay(), s.h)
		t.Logf("replayed terminal screen after /orchestrate:template:\n%s", screen)
		if strings.Contains(screen, "::") {
			t.Errorf("replayed terminal screen contains double-colon separator:\n%s", screen)
		}
		if strings.Contains(screen, "select an orchestration template") {
			t.Errorf("replayed terminal screen contains placeholder row:\n%s", screen)
		}
		for _, want := range []string{"/orchestrate:template:build", "/orchestrate:template:normal"} {
			if !strings.Contains(screen, want) {
				t.Errorf("replayed terminal screen missing %q:\n%s", want, screen)
			}
		}
	})

	t.Run("legacy /orchestrate::template: proposes clean rows and Tab cleans input buffer", func(t *testing.T) {
		s := newPopupScene(t, 3)
		s.ed.SetCompleter(b1FilmstripCompleter())
		for _, r := range "/orchestrate::template:" {
			s.ed.HandleInput(string(r))
		}
		s.engine.RenderNow()
		screen := screenText(s.replay(), s.h)
		for _, line := range strings.Split(screen, "\n") {
			if strings.Contains(line, "Modifiers") || strings.Contains(line, "orchestration template ") {
				if strings.Contains(line, "::") || strings.Contains(line, "select an orchestration template") {
					t.Errorf("popup row unclean: %q", line)
				}
			}
		}
		// Tab selects first candidate /orchestrate:template:build and replaces buffer.
		s.ed.HandleInput(KeyTab)
		s.engine.RenderNow()
		after := screenText(s.replay(), s.h)
		t.Logf("replayed terminal screen after Tab acceptance:\n%s", after)
		if got := s.ed.Text(); got != "/orchestrate:template:build" {
			t.Fatalf("buffer after Tab = %q, want /orchestrate:template:build", got)
		}
		if strings.Contains(after, "::") {
			t.Errorf("screen after Tab still contains double colon:\n%s", after)
		}
	})
}
