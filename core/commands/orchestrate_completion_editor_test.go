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

// TestOrchestrateCompletionEditor_RealTerminalBuffer wires the real
// OrchestrateCommand.CompleteArgs into tui.CommandCompleter and a real tui.Editor
// (the exact production path) and checks popup output and accepted buffer text.
func TestOrchestrateCompletionEditor_RealTerminalBuffer(t *testing.T) {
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

	renderedText := func(ed *tui.Editor) string {
		lines := append(append([]string{}, ed.Render(120)...), ed.PopupLines(120)...)
		parts := make([]string, 0, len(lines))
		for _, l := range lines {
			l = strings.ReplaceAll(l, tui.CURSOR_MARKER, "")
			parts = append(parts, ansi.Strip(l))
		}
		return strings.Join(parts, "\n")
	}

	t.Run("root /orchestrate: proposes single-colon template entries without placeholder", func(t *testing.T) {
		ed := newEditor("/orchestrate:")
		if !ed.AutoCompActive() {
			t.Fatal("completion popup must be active after /orchestrate:")
		}
		screen := renderedText(ed)
		if strings.Contains(screen, "::") {
			t.Errorf("rendered popup contains '::':\n%s", screen)
		}
		if strings.Contains(screen, "select an orchestration template") || strings.Contains(screen, "select a template for") {
			t.Errorf("rendered popup contains placeholder row:\n%s", screen)
		}
		// Popup window shows top rows first; cycle down to last row to verify
		// template rows render cleanly on screen too.
		for i := 0; i < 8; i++ {
			ed.HandleInput(tui.KeyDown)
		}
		screen = renderedText(ed)
		if !strings.Contains(screen, "/orchestrate:template:normal") {
			t.Errorf("rendered popup missing /orchestrate:template:normal:\n%s", screen)
		}
		if strings.Contains(screen, "::") {
			t.Errorf("rendered popup after cycling contains '::':\n%s", screen)
		}
	})

	t.Run("template scope proposes only existing templates and Tab inserts clean value", func(t *testing.T) {
		ed := newEditor("/orchestrate:template")
		if !ed.AutoCompActive() {
			t.Fatal("completion popup must be active after /orchestrate:template")
		}
		screen := renderedText(ed)
		if strings.Contains(screen, "::") || strings.Contains(screen, "select an orchestration template") {
			t.Errorf("template popup dirty:\n%s", screen)
		}
		// Navigate to /orchestrate:template:normal (sorted after build/normal) and press Tab.
		ed.HandleInput(tui.KeyDown)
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
	})

	t.Run("legacy /orchestrate::template: proposes clean single-colon values that replace whole token", func(t *testing.T) {
		comps := cc.Complete("/orchestrate::template:")
		if len(comps) != 2 {
			t.Fatalf("expected 2 completions for legacy ::template:, got %v", comps)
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
		ed.HandleInput(tui.KeyDown) // second sorted value: /orchestrate:template:normal
		ed.HandleInput(tui.KeyTab)
		if got := ed.Text(); got != "/orchestrate:template:normal" {
			t.Fatalf("after Tab on legacy :: input editor text = %q, want /orchestrate:template:normal", got)
		}
	})

	t.Run("empty catalog proposes zero template entries", func(t *testing.T) {
		emptyCtx := core.Context{Config: &config.Config{}}
		if got := cmd.CompleteArgs(emptyCtx, "template"); len(got) != 0 {
			t.Errorf("empty catalog template completions = %v, want empty", got)
		}
	})
}
