// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/tui"
)

func setupOrchCompletionEditor(t *testing.T) (*OrchestrateCommand, *tui.CommandCompleter, func(string) *tui.Editor) {
	t.Helper()
	cfg := &config.Config{Orchestrator: config.OrchestratorConfig{
		Templates: map[string]config.OrchestratorTemplate{
			"normal": {Topology: "hub"},
			"build":  {Topology: "fanout"},
		},
	}}
	cmd := &OrchestrateCommand{}
	ctx := core.Context{Config: cfg}

	cc := tui.NewCommandCompleter([]string{"/orchestrate"}, map[string]string{"/orchestrate": "Run orchestration"})
	cc.SetArgCompleter(func(cmdName, argPrefix string) []tui.Completion {
		comps := cmd.CompleteArgs(ctx, argPrefix)
		out := make([]tui.Completion, 0, len(comps))
		for _, c := range comps {
			out = append(out, tui.Completion{Value: c.Value, Description: c.Description})
		}
		return out
	})

	newEditor := func(input string) *tui.Editor {
		ed := tui.NewEditor()
		ed.SetFocused(true)
		ed.SetCompleter(cc)
		for _, r := range input {
			ed.HandleInput(string(r))
		}
		return ed
	}
	return cmd, cc, newEditor
}

func renderOrchEditorPopup(ed *tui.Editor) string {
	lines := append(append([]string{}, ed.Render(120)...), ed.PopupLines(120)...)
	parts := make([]string, 0, len(lines))
	for _, l := range lines {
		parts = append(parts, ansi.Strip(strings.ReplaceAll(l, tui.CURSOR_MARKER, "")))
	}
	return strings.Join(parts, "\n")
}

func pressDownToCompletion(t *testing.T, ed *tui.Editor, cc *tui.CommandCompleter, input, want string) {
	t.Helper()
	idx := -1
	for i, c := range cc.Complete(input) {
		if c.Value == want {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatalf("no completion %q for input %q", want, input)
	}
	for i := 0; i < idx; i++ {
		ed.HandleInput(tui.KeyDown)
	}
}

func TestOrchestrateCompletionEditor_RealTerminalBuffer(t *testing.T) {
	cmd, cc, newEditor := setupOrchCompletionEditor(t)
	t.Run("root /orchestrate: proposes single-colon template entries without placeholder", func(t *testing.T) {
		checkRootTemplateCompletionPopup(t, cc, newEditor)
	})
	t.Run("template scope proposes only existing templates and Tab inserts clean value", func(t *testing.T) {
		checkTemplateScopeTabInsertsCleanValue(t, cc, newEditor)
	})
	t.Run("legacy /orchestrate::template: proposes clean single-colon values that replace whole token", func(t *testing.T) {
		checkLegacyDoubleColonCompletionValues(t, cc, newEditor)
	})
	t.Run("empty user catalog proposes only built-in template:default", func(t *testing.T) {
		emptyCtx := core.Context{Config: &config.Config{}}
		got := cmd.CompleteArgs(emptyCtx, "template")
		if len(got) != 1 || got[0].Value != "template:default" {
			t.Errorf("empty catalog template completions = %v, want [template:default]", got)
		}
	})
}

func checkRootTemplateCompletionPopup(t *testing.T, cc *tui.CommandCompleter, newEditor func(string) *tui.Editor) {
	t.Helper()
	ed := newEditor("/orchestrate:")
	if !ed.AutoCompActive() {
		t.Fatal("completion popup must be active after /orchestrate:")
	}
	screen := renderOrchEditorPopup(ed)
	if strings.Contains(screen, "::") {
		t.Errorf("rendered popup contains '::':\n%s", screen)
	}
	if strings.Contains(screen, "select an orchestration template") || strings.Contains(screen, "select a template for") {
		t.Errorf("rendered popup contains placeholder row:\n%s", screen)
	}
	// Cycle directly to /orchestrate:template:normal so it is visible in the window.
	pressDownToCompletion(t, ed, cc, "/orchestrate:", "/orchestrate:template:normal")
	screen = renderOrchEditorPopup(ed)
	if !strings.Contains(screen, "/orchestrate:template:normal") {
		t.Errorf("rendered popup missing /orchestrate:template:normal:\n%s", screen)
	}
	if strings.Contains(screen, "::") {
		t.Errorf("rendered popup after cycling contains '::':\n%s", screen)
	}
}

func checkTemplateScopeTabInsertsCleanValue(t *testing.T, cc *tui.CommandCompleter, newEditor func(string) *tui.Editor) {
	t.Helper()
	ed := newEditor("/orchestrate:template")
	if !ed.AutoCompActive() {
		t.Fatal("completion popup must be active after /orchestrate:template")
	}
	screen := renderOrchEditorPopup(ed)
	if strings.Contains(screen, "::") || strings.Contains(screen, "select an orchestration template") {
		t.Errorf("template popup dirty:\n%s", screen)
	}
	// Navigate to /orchestrate:template:normal and press Tab.
	pressDownToCompletion(t, ed, cc, "/orchestrate:template", "/orchestrate:template:normal")
	ed.HandleInput(tui.KeyTab)
	if got := ed.Text(); got != "/orchestrate:template:normal" {
		t.Fatalf("after Tab editor text = %q, want /orchestrate:template:normal", got)
	}
	// Submit through real router and parser.
	reg := core.NewCommandRegistry()
	_ = reg.Register(&OrchestrateCommand{})
	router := core.NewCommandRouter(reg, nil)
	res := router.Parse(ed.Text())
	if res == nil || res.Command == nil {
		t.Fatalf("router failed to resolve %q", ed.Text())
	}
	in, err := parseOrchestrateInput(res.Args)
	if err != nil || in.Subcommand != "new" || in.Template != "normal" {
		t.Fatalf("parsed input = %+v err=%v, want Subcommand=new Template=normal", in, err)
	}
}

func checkLegacyDoubleColonCompletionValues(t *testing.T, cc *tui.CommandCompleter, newEditor func(string) *tui.Editor) {
	t.Helper()
	comps := cc.Complete("/orchestrate::template:")
	if len(comps) != 3 {
		t.Fatalf("expected 3 completions for legacy ::template: (incl. built-in default), got %v", comps)
	}
	for _, c := range comps {
		if strings.Contains(c.Value, "::") || !strings.HasPrefix(c.Value, "/orchestrate:template:") {
			t.Errorf("unclean completion for legacy prefix: %q", c.Value)
		}
	}
	ed := newEditor("/orchestrate::template:")
	if !ed.AutoCompActive() {
		t.Fatal("completion popup must be active after /orchestrate::template:")
	}
	pressDownToCompletion(t, ed, cc, "/orchestrate::template:", "/orchestrate:template:normal")
	ed.HandleInput(tui.KeyTab)
	if got := ed.Text(); got != "/orchestrate:template:normal" {
		t.Fatalf("after Tab on legacy :: input editor text = %q, want /orchestrate:template:normal", got)
	}
}
