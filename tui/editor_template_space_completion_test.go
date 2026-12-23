// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import (
	"strings"
	"testing"
)

// spacedTemplateArgCompleter mirrors the orchestrate argument completer's
// relative completion contract (returns relative values filtered by prefix).
func spacedTemplateArgCompleter(ids []string) ArgCompletionsFunc {
	return func(cmdName, argPrefix string) []Completion {
		if cmdName != "/orchestrate" {
			return nil
		}
		clean := strings.TrimLeft(strings.TrimSpace(argPrefix), ":")
		low := strings.ToLower(clean)
		scope := ""
		switch {
		case strings.HasPrefix(low, "new:template:"):
			scope = "new:"
			low = strings.TrimPrefix(low, "new:")
		case strings.HasPrefix(low, "template:"):
		default:
			return nil
		}
		var out []Completion
		for _, id := range ids {
			v := scope + "template:" + id
			if strings.HasPrefix(strings.ToLower(v), low) {
				out = append(out, Completion{Value: v, Description: "run with " + id})
			}
		}
		return out
	}
}

func newSpacedTemplateEditor(ids []string) *Editor {
	ed := NewEditor()
	ed.SetFocused(true)
	cc := NewCommandCompleter([]string{"/orchestrate"}, map[string]string{"/orchestrate": "orchestrate"})
	cc.SetArgCompleter(spacedTemplateArgCompleter(ids))
	ed.SetCompleter(NewCombinedCompleter(cc, NewFileCompleter("")))
	return ed
}

func TestCompletionPrefix_AdoptsOnlyConfirmedSpacedSlashLines(t *testing.T) {
	ed := newSpacedTemplateEditor([]string{"My orchestrator", "Refactor v2"})

	ed.SetText("/orchestrate:template:My orchestr")
	if got := ed.completionPrefix(); got != "/orchestrate:template:My orchestr" {
		t.Errorf("completionPrefix() = %q, want full slash line", got)
	}
	// Cursor before the end: prefix only covers text before the cursor.
	ed.pos = len([]rune("/orchestrate:template:My orch"))
	if got := ed.completionPrefix(); got != "/orchestrate:template:My orch" {
		t.Errorf("completionPrefix() at cursor = %q", got)
	}

	// Objective with spaces must NOT be hijacked by full-line completion.
	ed.SetText("/orchestrate:new:objective=Fix race condition")
	if got := ed.completionPrefix(); got != "condition" {
		t.Errorf("objective completionPrefix() = %q, want last word %q", got, "condition")
	}
	if got := ed.resolveAutoCompPrefix(); got != "condition" {
		t.Errorf("objective resolveAutoCompPrefix() = %q, want %q", got, "condition")
	}

	// Non-matching template text falls back to last-word prefix.
	ed.SetText("/orchestrate:template:Unknown thing here")
	if got := ed.completionPrefix(); got != "here" {
		t.Errorf("non-matching completionPrefix() = %q, want %q", got, "here")
	}

	// Slash mid-text must not be treated as a full slash-command line.
	ed.SetText("explain /orchestrate:template:My orch")
	if got := ed.completionPrefix(); strings.HasPrefix(got, "/") {
		t.Errorf("mid-text slash completionPrefix() = %q, want non-slash prefix", got)
	}

	// Nil completer never panics and falls back to currentPrefix.
	ed2 := NewEditor()
	ed2.SetText("/orchestrate:template:My orch")
	if got := ed2.completionPrefix(); got != "orch" {
		t.Errorf("nil completer completionPrefix() = %q, want %q", got, "orch")
	}
}

func TestEditor_SpacedTemplate_AutoPopupTabEnterEndToEnd(t *testing.T) {
	ed := newSpacedTemplateEditor([]string{"My orchestrator", "Refactor v2"})
	var submitted string
	ed.SetOnSubmit(func(text string) { submitted = text })

	for _, r := range "/orchestrate:template:My " {
		ed.HandleInput(string(r))
	}
	if !ed.AutoCompActive() {
		t.Fatalf("expected completion popup active after typing space in template ID, buffer=%q", ed.Text())
	}
	if got := ed.compState.Prefix; got != "/orchestrate:template:My " {
		t.Fatalf("compState.Prefix after space = %q, want whole slash line", got)
	}

	for _, r := range "orche" {
		ed.HandleInput(string(r))
	}
	if ed.Text() != "/orchestrate:template:My orche" {
		t.Fatalf("buffer while typing = %q", ed.Text())
	}
	ed.HandleInput(KeyTab)
	want := "/orchestrate:template:My orchestrator"
	if ed.Text() != want {
		t.Fatalf("buffer after Tab = %q, want %q (no leftover prefix or duplication)", ed.Text(), want)
	}
	if ed.AutoCompActive() {
		t.Fatal("popup should close once buffer exactly matches the completed template command")
	}

	ed.HandleInput(KeyEnter)
	if submitted != want {
		t.Fatalf("submitted on Enter = %q, want %q", submitted, want)
	}
}

func TestEditor_SpacedTemplate_MultiCandidateAndManualTabNoDuplication(t *testing.T) {
	// Two candidates share the "My orchestrator" prefix so Tab cycles/replaces cleanly.
	ed := newSpacedTemplateEditor([]string{"My orchestrator", "My orchestrator v2"})
	ed.SetText("/orchestrate:template:My orche")
	ed.updateAutoComp()
	if !ed.AutoCompActive() || len(ed.compState.Items) != 2 {
		t.Fatalf("expected 2-item popup, active=%v items=%d", ed.AutoCompActive(), len(ed.compState.Items))
	}
	ed.HandleInput(KeyTab)
	if ed.Text() != "/orchestrate:template:My orchestrator" {
		t.Fatalf("multi-candidate Tab buffer = %q, want %q", ed.Text(), "/orchestrate:template:My orchestrator")
	}

	// Manual Tab with popup closed (after Escape dismisses popup).
	ed2 := newSpacedTemplateEditor([]string{"My orchestrator"})
	ed2.SetText("/orchestrate:template:My ")
	ed2.updateAutoComp()
	ed2.HandleInput(KeyEscape)
	if ed2.AutoCompActive() {
		t.Fatal("Escape should close popup")
	}
	ed2.HandleInput(KeyTab)
	if ed2.Text() != "/orchestrate:template:My orchestrator" {
		t.Fatalf("manual Tab after space = %q, want %q", ed2.Text(), "/orchestrate:template:My orchestrator")
	}
}
