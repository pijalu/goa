// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/tui"
)

type modalSnap struct {
	pending         bool
	editorText      string
	editorTitle     string
	overlayTotal    int
	overlayCap      int
	activeSel       *tui.Selector
	focusedIsEditor bool
	frameText       string
}

type prodInputScenario struct {
	t          *testing.T
	sc         *uiScenario
	ctx        core.Context
	loader     *config.CascadeLoader
	projectDir string
	cfg        *config.Config
	stopReqs   atomic.Int32
	hardStops  atomic.Int32
}

func newProductionInputScenario(t *testing.T) *prodInputScenario {
	t.Helper()
	homeDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("GOA_HOME", homeDir)
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)

	sc := newUIScenario(t, 120, 36)
	cfg := teamScenarioConfig()
	cfg.Models = append(cfg.Models,
		config.ModelConfig{ID: "initial-model", ProviderID: "p1", Model: "initial-model"},
		config.ModelConfig{ID: "qwen-local", ProviderID: "p1", Model: "qwen-local"},
	)
	qa := cfg.Teams.Definitions["qa-pair"]
	qa.Main.Model = "initial-model"
	cfg.Teams.Definitions["qa-pair"] = qa

	loader := config.NewCascadeLoader(projectDir, "", nil)
	loader.SetDiagnosticSink(func(config.Diagnostic) {})
	if err := loader.SaveHomeFieldValue([]string{"teams"}, cfg.Teams); err != nil {
		t.Fatalf("seed teams: %v", err)
	}
	sc.app.subs.cfg = cfg
	sc.app.subs.loader = loader
	sc.app.subs.projectDir = projectDir

	// Production input wiring (mirrors createTUIComponents + attachInputHandlers).
	sc.app.subs.inputEditor = sc.editor
	sc.editor.SetMaxLines(3)
	sc.editor.SetTUI(sc.engine)
	sc.app.attachInputHandlers(sc.editor, sc.engine)
	sc.editor.SetOnSubmit(sc.app.makeSubmitHandler(sc.engine, sc.chat))
	sc.engine.SetFocus(sc.editor)

	p := &prodInputScenario{
		t:          t,
		sc:         sc,
		loader:     loader,
		projectDir: projectDir,
		cfg:        cfg,
	}
	p.ctx = coreContextForCommand(sc.app.subs, sc.app)
	p.ctx.ConfigSaver = loader

	// Set OnStopRequest AFTER attachInputHandlers so Ctrl+C stop is observable.
	sc.engine.OnStopRequest = func() { p.stopReqs.Add(1) }
	sc.app.commandCancel = func() { p.hardStops.Add(1) }
	sc.engine.RunLoops()

	t.Cleanup(func() {
		sc.engine.ApplySync(func() {
			if sc.app.pendingInput != nil {
				sc.app.cancelPendingMainInput()
			}
		})
	})
	return p
}

func (p *prodInputScenario) snapshot() modalSnap {
	p.sc.engine.RenderNow()
	var s modalSnap
	p.sc.engine.ApplySync(func() {
		a := p.sc.app
		s.pending = a.pendingInput != nil
		s.editorText = p.sc.editor.Text()
		s.editorTitle = p.sc.editor.Title()
		f := p.sc.engine
		v := reflect.ValueOf(f).Elem().FieldByName("overlayStack")
		s.overlayTotal = v.Len()
		for i := 0; i < v.Len(); i++ {
			entry := v.Index(i).Elem()
			if entry.FieldByName("opts").FieldByName("CaptureInput").Bool() {
				s.overlayCap++
			}
		}
		s.activeSel = f.ActiveSelector()
		s.focusedIsEditor = f.Focused() == p.sc.editor && p.sc.editor.Focused()
		s.frameText = strings.Join(f.AgentFrame().Visible, "\n")
	})
	return s
}

func (p *prodInputScenario) assertInvariants(step string) modalSnap {
	t := p.t
	t.Helper()
	s := p.snapshot()
	if s.overlayTotal > 1 {
		t.Fatalf("%s: overlayStack depth = %d (want <= 1); editorTitle=%q editorText=%q\n%s",
			step, s.overlayTotal, s.editorTitle, s.editorText, s.frameText)
	}
	if s.pending && s.overlayCap > 0 {
		t.Fatalf("%s: pendingInput prompt shares screen with %d capturing overlays (total=%d)\n%s",
			step, s.overlayCap, s.overlayTotal, s.frameText)
	}
	return s
}

func (p *prodInputScenario) waitFor(what string, cond func(modalSnap) bool) modalSnap {
	t := p.t
	t.Helper()
	guard := time.After(3 * time.Second)
	for {
		s := p.assertInvariants(what)
		if cond(s) {
			return s
		}
		select {
		case <-guard:
			t.Fatalf("timed out waiting for %s: pending=%v editorTitle=%q editorText=%q depth=%d\n%s",
				what, s.pending, s.editorTitle, s.editorText, s.overlayTotal, s.frameText)
			return s
		default:
			runtime.Gosched()
		}
	}
}

func (p *prodInputScenario) key(k string) {
	p.t.Helper()
	p.sc.engine.ApplySync(func() { p.sc.engine.SendKey(k) })
	p.assertInvariants("key " + k)
}

func (p *prodInputScenario) typeText(s string) {
	for _, r := range s {
		p.key(string(r))
	}
}

func (p *prodInputScenario) selectHighlightedValue(wantValue string) {
	p.t.Helper()
	p.sc.engine.ApplySync(func() {
		sel := p.sc.engine.ActiveSelector()
		for i := 0; sel != nil && i <= len(sel.Items()); i++ {
			if sel.SelectedValue() == wantValue {
				return
			}
			p.sc.engine.SendKey(tui.KeyDown)
		}
	})
	sel := p.sc.engine.ActiveSelector()
	if sel == nil || sel.SelectedValue() != wantValue {
		got := ""
		if sel != nil {
			got = sel.SelectedValue()
		}
		p.t.Fatalf("selector does not highlight value %q (highlighted %q)", wantValue, got)
	}
}

func (p *prodInputScenario) pickFilter(wantValue, filter string) {
	p.t.Helper()
	prev := p.sc.engine.ActiveSelector()
	if filter != "" {
		p.typeText(filter)
	}
	p.selectHighlightedValue(wantValue)
	p.key(tui.KeyEnter)
	p.waitFor("page after picking "+wantValue, func(s modalSnap) bool {
		return !s.pending && s.activeSel != nil && s.activeSel != prev
	})
}

func (p *prodInputScenario) openDescriptionPrompt() modalSnap {
	p.t.Helper()
	prev := p.sc.engine.ActiveSelector()
	p.typeText("desc")
	p.selectHighlightedValue("description")
	p.key(tui.KeyEnter)
	return p.waitFor("Team description prompt active", func(s modalSnap) bool {
		return s.pending && s.activeSel != prev
	})
}

func assertPromptOpenState(t *testing.T, s modalSnap, wantEditorText string) {
	t.Helper()
	if !s.pending {
		t.Fatalf("expected pendingInput prompt active; editorTitle=%q\n%s", s.editorTitle, s.frameText)
	}
	if s.overlayCap != 0 || s.overlayTotal != 0 {
		t.Fatalf("prompt shares screen with overlays: cap=%d total=%d\n%s", s.overlayCap, s.overlayTotal, s.frameText)
	}
	if s.editorText != wantEditorText {
		t.Fatalf("editor text = %q, want %q", s.editorText, wantEditorText)
	}
	if !strings.Contains(s.editorTitle, "Team description") {
		t.Fatalf("editor title = %q, want Team description prompt title", s.editorTitle)
	}
	if !s.focusedIsEditor {
		t.Errorf("editor is not the focused component while prompt active (title=%q)", s.editorTitle)
	}
	if strings.Contains(s.frameText, "search>") || strings.Contains(s.frameText, "Edit team qa-pair:") {
		t.Errorf("selector overlay visible alongside Team description prompt:\n%s", s.frameText)
	}
}

func (p *prodInputScenario) walkToTeamDetail() {
	p.t.Helper()
	startConfigCommandOnLoop(p.t, p.sc, p.ctx)
	p.waitFor("Settings root", func(s modalSnap) bool {
		return s.activeSel != nil && strings.Contains(s.frameText, "Settings:")
	})
	p.pickFilter("teams", "teams")
	p.waitFor("Teams page", func(s modalSnap) bool { return strings.Contains(s.frameText, "Teams:") })
	p.pickFilter("qa-pair", "qa")
	p.waitFor("team detail", func(s modalSnap) bool { return strings.Contains(s.frameText, "Edit team qa-pair:") })
}

func (p *prodInputScenario) walkToMemberDetail() {
	p.t.Helper()
	p.walkToTeamDetail()
	p.pickFilter("members", "mem")
	p.waitFor("members page", func(s modalSnap) bool { return strings.Contains(s.frameText, "Members of qa-pair:") })
	p.pickFilter("main", "main")
	p.waitFor("member detail", func(s modalSnap) bool { return strings.Contains(s.frameText, "Edit qa-pair.main:") })
}

func TestTeamDescriptionPromptNeverSharesScreenWithSelector(t *testing.T) {
	p := newProductionInputScenario(t)
	p.seedPromptTraceState()
	p.assertModelPickAndUnwindSteps(t)
	p.assertPromptEscCancelSteps(t)
	p.assertPromptCtrlCCancelAndBackChainSteps(t)
}

func (p *prodInputScenario) seedPromptTraceState() {
	// Seed non-empty description so editor prefill and cancel draft are distinct.
	def := p.cfg.Teams.Definitions["qa-pair"]
	def.Description = "seed description"
	p.cfg.Teams.Definitions["qa-pair"] = def
	// Pre-existing chat draft before opening /config.
	p.sc.engine.ApplySync(func() { p.sc.editor.SetText("chat draft") })
}

func (p *prodInputScenario) assertModelPickAndUnwindSteps(t *testing.T) {
	p.walkToMemberDetail() // steps 1-4

	// Step 5: open Member model picker.
	p.pickFilter("model", "model")
	p.waitFor("member model picker", func(s modalSnap) bool {
		return strings.Contains(s.frameText, "Member model:")
	})

	// Step 6: Enter picks qwen-local (or selectHighlightedValue then Enter).
	p.selectHighlightedValue("qwen-local")
	p.key(tui.KeyEnter)
	p.waitFor("member detail after model pick", func(s modalSnap) bool {
		return !s.pending && s.activeSel != nil && strings.Contains(s.frameText, "Edit qa-pair.main:") &&
			strings.Contains(s.frameText, "qwen-local")
	})
	s := p.assertInvariants("step 6 after model pick")
	if s.overlayTotal != 1 || s.activeSel == nil {
		t.Fatalf("step 6: expected exactly one selector after model pick, got depth %d", s.overlayTotal)
	}
	if got := p.cfg.Teams.Definitions["qa-pair"].Main.Model; got != "qwen-local" {
		t.Fatalf("step 6: saved member model = %q, want qwen-local", got)
	}

	// Steps 7-8: unwind cleanly to team detail (each Esc steps exactly one page).
	p.key(tui.KeyEscape)
	p.waitFor("step 7 back to members", func(s modalSnap) bool {
		return strings.Contains(s.frameText, "Members of qa-pair:")
	})
	p.key(tui.KeyEscape)
	p.waitFor("step 8 back to team detail", func(s modalSnap) bool {
		return strings.Contains(s.frameText, "Edit team qa-pair:")
	})
}

func (p *prodInputScenario) assertPromptEscCancelSteps(t *testing.T) {
	// Step 9: open Team description prompt — must not share screen with selector.
	s := p.openDescriptionPrompt()
	assertPromptOpenState(t, s, "seed description")

	// Step 10: typing hello writes into the prompt editor (after clearing prefill).
	p.sc.engine.ApplySync(func() { p.sc.editor.Clear() })
	p.typeText("hello")
	s = p.assertInvariants("step 10 after typing hello")
	assertPromptOpenState(t, s, "hello")

	// Step 11: Esc #1 cancels ONLY the prompt, restores draft & title, never hard-stops.
	p.key(tui.KeyEscape)
	p.waitFor("step 11 prompt cancelled", func(s modalSnap) bool { return !s.pending })
	s = p.assertInvariants("step 11 after Esc on prompt")
	assertPromptCancelRestoredDraftAndTitle(t, p, s, "step 11")
	if !strings.Contains(s.frameText, "Edit team qa-pair:") {
		t.Errorf("step 11: expected team detail page after cancelling description prompt:\n%s", s.frameText)
	}

	// Steps 12-13: reopen prompt, type xyz (user screenshot scenario), verify no selector steals keys, Esc cancels.
	s = p.openDescriptionPrompt()
	p.typeText("xyz")
	s = p.assertInvariants("step 13 xyz in prompt")
	assertPromptOpenState(t, s, "seed descriptionxyz")
	p.key(tui.KeyEscape)
	p.waitFor("step 13 prompt cancelled again", func(s modalSnap) bool { return !s.pending })
}

func (p *prodInputScenario) assertPromptCtrlCCancelAndBackChainSteps(t *testing.T) {
	// Step 14: Ctrl+C on prompt cancels cleanly without stopping TUI or agent.
	_ = p.openDescriptionPrompt()
	p.typeText("more")
	p.key(tui.KeyCtrlC)
	p.waitFor("step 14 prompt cancelled by ctrl+c", func(s modalSnap) bool { return !s.pending })
	s := p.assertInvariants("step 14 after Ctrl+C")
	assertPromptCancelRestoredDraftAndTitle(t, p, s, "step 14")
	select {
	case <-p.sc.engine.Stopped():
		t.Fatal("TUI engine was stopped by prompt cancellation")
	default:
	}

	// Step 15: back chain closes menu cleanly one page per Esc.
	for _, title := range []string{"Teams:", "Settings:"} {
		p.key(tui.KeyEscape)
		p.waitFor("back to "+title, func(s modalSnap) bool { return strings.Contains(s.frameText, title) })
	}
	p.key(tui.KeyEscape)
	s = p.waitFor("menu closed after final Esc", func(s modalSnap) bool { return s.overlayTotal == 0 && s.activeSel == nil })
	if s.pending {
		t.Fatalf("pendingInput still active after menu closed")
	}
}

func assertPromptCancelRestoredDraftAndTitle(t *testing.T, p *prodInputScenario, s modalSnap, step string) {
	t.Helper()
	if strings.Contains(s.editorTitle, "Team description") {
		t.Fatalf("%s: prompt title not restored after cancel: %q", step, s.editorTitle)
	}
	if s.editorText != "chat draft" {
		t.Errorf("%s: editor draft after cancel = %q, want pre-prompt draft %q", step, s.editorText, "chat draft")
	}
	if p.hardStops.Load() != 0 || p.stopReqs.Load() != 0 {
		t.Errorf("%s: prompt cancel triggered hard stop (commandCancel=%d stopReqs=%d)", step, p.hardStops.Load(), p.stopReqs.Load())
	}
}

func TestConfigMenuModelPickKeepsSingleOverlayAndConsistentHistory(t *testing.T) {
	p := newProductionInputScenario(t)
	p.walkToMemberDetail()
	p.pickFilter("model", "model")
	p.waitFor("Member model:", func(s modalSnap) bool { return strings.Contains(s.frameText, "Member model:") })
	p.selectHighlightedValue("qwen-local")
	p.key(tui.KeyEnter)
	p.waitFor("back on member detail", func(s modalSnap) bool {
		return strings.Contains(s.frameText, "Edit qa-pair.main:")
	})

	chain := []string{"Members of qa-pair:", "Edit team qa-pair:", "Teams:", "Settings:"}
	for _, title := range chain {
		p.key(tui.KeyEscape)
		p.waitFor("back chain "+title, func(s modalSnap) bool {
			return !s.pending && s.activeSel != nil && strings.Contains(s.frameText, title)
		})
	}
	p.key(tui.KeyEscape)
	s := p.waitFor("menu closed with depth 0", func(s modalSnap) bool { return s.overlayTotal == 0 && s.activeSel == nil })
	if s.pending || s.overlayCap != 0 {
		t.Fatalf("menu close left pending=%v captureOverlays=%d", s.pending, s.overlayCap)
	}
}

func TestEscapeOnTeamDescriptionPromptRestoresScreenWithoutHardStop(t *testing.T) {
	p := newProductionInputScenario(t)
	p.sc.engine.ApplySync(func() {
		p.sc.editor.SetText("existing draft")
		p.sc.editor.SetTitle("prior label")
	})
	p.walkToTeamDetail()
	p.openDescriptionPrompt()
	p.typeText("typed")

	p.key(tui.KeyEscape)
	s := p.waitFor("prompt cancelled by Esc", func(s modalSnap) bool { return !s.pending })
	if s.editorText != "existing draft" {
		t.Errorf("draft after Esc = %q, want %q", s.editorText, "existing draft")
	}
	if s.editorTitle != "prior label" {
		t.Errorf("title after Esc = %q, want %q", s.editorTitle, "prior label")
	}
	if p.hardStops.Load() != 0 || p.stopReqs.Load() != 0 {
		t.Errorf("Esc on prompt ran hard stop: commandCancel=%d stopReqs=%d", p.hardStops.Load(), p.stopReqs.Load())
	}
}

func TestEscapeAndCtrlCOnMainInputPromptDoNotStopAgentOrTUI(t *testing.T) {
	t.Run("escape", testMainInputPromptEscCancelNoHardStop)
	t.Run("ctrl+c", testMainInputPromptCtrlCCancelNoStop)
}

func runMainInputPromptCancelCase(t *testing.T, cancelKey string) {
	p := newProductionInputScenario(t)
	p.sc.engine.ApplySync(func() {
		p.sc.editor.SetText("draft text")
		p.sc.editor.SetTitle("prior title")
	})

	type result struct {
		value string
		ok    bool
	}
	var mu sync.Mutex
	var results []result
	p.sc.engine.ApplySync(func() {
		p.ctx.ShowInput("Team description:", "prefill", func(value string, ok bool) {
			mu.Lock()
			results = append(results, result{value, ok})
			mu.Unlock()
		})
	})
	s := p.waitFor("prompt active", func(s modalSnap) bool { return s.pending })
	if s.editorText != "prefill" {
		t.Fatalf("prompt initial editor text = %q, want prefill", s.editorText)
	}
	p.typeText("zz")

	p.key(cancelKey)
	s = p.waitFor("prompt cancelled", func(s modalSnap) bool { return !s.pending })

	mu.Lock()
	gotResults := append([]result(nil), results...)
	mu.Unlock()
	if len(gotResults) != 1 || gotResults[0].ok || gotResults[0].value != "" {
		t.Errorf("prompt cancel callback results = %+v, want exactly [{\"\" false}]", gotResults)
	}
	if s.editorText != "draft text" {
		t.Errorf("editor draft after cancel = %q, want restored %q", s.editorText, "draft text")
	}
	if s.editorTitle != "prior title" {
		t.Errorf("editor title after cancel = %q, want restored %q", s.editorTitle, "prior title")
	}
	if p.hardStops.Load() != 0 {
		t.Errorf("prompt cancel invoked commandCancel %d times (hard stop)", p.hardStops.Load())
	}
	if p.stopReqs.Load() != 0 {
		t.Errorf("prompt cancel invoked TUI OnStopRequest %d times", p.stopReqs.Load())
	}
	select {
	case <-p.sc.engine.Stopped():
		t.Fatal("TUI engine stopped on prompt cancel")
	default:
	}
	// Follow-up ApplySync barrier must succeed immediately (TUI loop alive).
	p.sc.engine.ApplySync(func() {})
}

func testMainInputPromptEscCancelNoHardStop(t *testing.T) {
	runMainInputPromptCancelCase(t, tui.KeyEscape)
}

func testMainInputPromptCtrlCCancelNoStop(t *testing.T) {
	runMainInputPromptCancelCase(t, tui.KeyCtrlC)
}

func TestTeamDescriptionClearAndSaveRoundTrip(t *testing.T) {
	p := newProductionInputScenario(t)
	def := p.cfg.Teams.Definitions["qa-pair"]
	def.Description = "initial description"
	p.cfg.Teams.Definitions["qa-pair"] = def
	if err := p.loader.SaveHomeFieldValue([]string{"teams"}, p.cfg.Teams); err != nil {
		t.Fatalf("seed description: %v", err)
	}

	p.walkToTeamDetail()
	s := p.openDescriptionPrompt()
	assertPromptOpenState(t, s, "initial description")

	// Clear with real backspace key events.
	for range "initial description" {
		p.key(tui.KeyBackspace)
	}
	s = p.assertInvariants("after clearing text with backspaces")
	if s.editorText != "" {
		t.Fatalf("editor text after backspaces = %q, want empty", s.editorText)
	}
	p.key(tui.KeyEnter)
	p.waitFor("prompt submitted on empty Enter", func(s modalSnap) bool { return !s.pending })

	if got := p.cfg.Teams.Definitions["qa-pair"].Description; got != "" {
		t.Fatalf("in-memory team Description = %q, want cleared \"\"", got)
	}
	reloadLoader := config.NewCascadeLoader(p.projectDir, "", nil)
	reloadLoader.SetDiagnosticSink(func(config.Diagnostic) {})
	reloaded, err := reloadLoader.Load()
	if err != nil {
		t.Fatalf("reload saved config: %v", err)
	}
	if got := reloaded.Teams.Definitions["qa-pair"].Description; got != "" {
		t.Fatalf("persisted team Description = %q, want cleared \"\"", got)
	}
	s = p.assertInvariants("after empty Enter save")
	if strings.Contains(s.editorTitle, "Team description") {
		t.Errorf("prompt title still set after submit: %q", s.editorTitle)
	}
	for _, h := range p.sc.editor.GetHistory() {
		if strings.TrimSpace(h) == "" {
			t.Errorf("input history contains empty entry after prompt submit: %q", h)
		}
	}

	// Subsequent empty Enter on normal chat must do nothing (prompt mode reset).
	p.key(tui.KeyEnter)
	p.assertInvariants("after normal chat empty Enter")
}

func TestOpeningMainInputPromptCancelsPriorPendingInputOnce(t *testing.T) {
	sc := newUIScenario(t, 100, 30)
	sc.app.subs.inputEditor = sc.editor
	sc.engine.SetFocus(sc.editor)
	sc.engine.OnStopRequest = func() {}
	sc.engine.RunLoops()

	cancelsA := 0
	cancelsB := 0
	sc.engine.ApplySync(func() {
		sc.app.requestMainInputWithCancel("Prompt A:", func(string) {}, func() { cancelsA++ })
	})
	sc.engine.ApplySync(func() {
		sc.app.requestMainInputWithCancel("Prompt B:", func(string) {}, func() { cancelsB++ })
	})
	sc.engine.ApplySync(func() {
		sc.app.cancelPendingMainInput()
	})
	sc.engine.ApplySync(func() {})

	if cancelsA != 1 {
		t.Errorf("superseded prompt A onCancel calls = %d, want exactly 1", cancelsA)
	}
	if cancelsB != 1 {
		t.Errorf("prompt B onCancel calls = %d, want 1", cancelsB)
	}
}

func TestBurstKeysAfterSelectorEnterNotSwallowedByClosingSearch(t *testing.T) {
	p := newProductionInputScenario(t)
	startConfigCommandOnLoop(t, p.sc, p.ctx)
	p.waitFor("Settings root", func(s modalSnap) bool { return strings.Contains(s.frameText, "Settings:") })

	// Filter to Teams row so Enter deterministically opens Teams:.
	p.typeText("teams")
	p.selectHighlightedValue("teams")
	oldSel := p.sc.engine.ActiveSelector()
	if oldSel == nil || oldSel.SelectedValue() != "teams" {
		t.Fatalf("setup: expected Teams highlighted on Settings:, got %v", oldSel)
	}
	beforeSearch := selectorSearchText(oldSel)

	// Park commandLoop on a gate so all burst keys queue behind Enter in t.cmds.
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	p.sc.engine.Apply(func() { close(entered); <-release })
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("loop gate task did not start")
	}

	for _, k := range []string{tui.KeyEnter, "x", "y"} {
		k := k
		p.sc.engine.Apply(func() { p.sc.engine.SendKey(k) })
	}
	releaseOnce.Do(func() { close(release) })
	// Drain barrier: waits for all previously queued cmds to finish.
	p.sc.engine.ApplySync(func() {})

	afterSearch := selectorSearchText(oldSel)
	if afterSearch != beforeSearch {
		t.Errorf("closing selector search text mutated from %q to %q by post-Enter burst keys", beforeSearch, afterSearch)
	}
	s := p.assertInvariants("after burst")
	if s.overlayTotal != 1 {
		t.Fatalf("burst left overlay depth %d, want 1\n%s", s.overlayTotal, s.frameText)
	}
}

func selectorSearchText(sel *tui.Selector) string {
	v := reflect.ValueOf(sel).Elem().FieldByName("searchText")
	return v.String()
}
