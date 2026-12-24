// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/core/team"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/tui"
)

func newTeamCommandFilmstripRig(t *testing.T) (*prodInputScenario, *filmstripSession, *team.Manager) {
	t.Helper()
	p := newProductionInputScenario(t)

	qa := p.cfg.Teams.Definitions["qa-pair"]
	qa.Main.Model = "qwen-local"
	qa.Workflow = []config.TeamWorkflowStage{
		{Member: "main", Prompt: "prompts://offline-missing-stage"},
		{Member: "companion", Prompt: "prompts://offline-missing-stage"},
	}
	p.cfg.Teams.Definitions["qa-pair"] = qa
	p.cfg.Teams.Definitions["solo"] = config.TeamDefinition{
		Main:   &config.TeamMember{Model: "qwen-local"},
		Review: config.TeamReviewOff,
	}

	sess := &filmstripSession{pid: "p1", mid: "initial-model"}
	pool := &filmstripPool{configs: map[string]multiagent.AgentConfig{}}
	mgr := team.NewManager(p.cfg, sess, pool, nil, nil, nil)
	p.sc.app.subs.teamManager = mgr

	reg := core.NewCommandRegistry()
	if err := commands.RegisterAll(reg); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	p.sc.app.subs.cmdRouter = core.NewCommandRouter(reg, core.NewDocEngine(reg))

	mdl := agenticprovider.Model{
		ID: "offline-main", Name: "offline-main", Api: agenticprovider.ApiOpenAICompletions,
		Provider: agenticprovider.ProviderCustom, InputTypes: []string{"text"},
		BaseURL: "http://127.0.0.1:1/v1",
	}
	p.sc.app.subs.foregroundOrch = multiagent.NewForegroundOrchestrator(
		multiagent.NewAgentPool(mdl, agenticprovider.StreamOptions{}, nil),
	)
	return p, sess, mgr
}

func waitTeamFilmCond(t *testing.T, p *prodInputScenario, what string, cond func(modalSnap) bool) modalSnap {
	t.Helper()
	timer := time.NewTimer(4 * time.Second)
	defer timer.Stop()
	for {
		pumpEvents(p.sc)
		s := p.assertInvariants(what)
		if n := strings.Count(s.frameText, "search>"); n > 1 {
			t.Fatalf("%s: %d stacked selector prompts on screen\n%s", what, n, s.frameText)
		}
		if strings.Contains(s.editorTitle, "┨") {
			t.Fatalf("%s: stuck prompt marker in editor title %q\n%s", what, s.editorTitle, s.frameText)
		}
		if cond(s) {
			return s
		}
		select {
		case <-timer.C:
			t.Fatalf("timed out waiting for %s: pending=%v title=%q depth=%d\n%s", what, s.pending, s.editorTitle, s.overlayTotal, s.frameText)
			return s
		default:
			runtime.Gosched()
		}
	}
}

func submitEditorLine(p *prodInputScenario, text string) {
	p.sc.engine.ApplySync(func() { p.sc.editor.SetText(text) })
	p.key(tui.KeyEnter)
	p.sc.engine.ApplySync(func() {})
}

func captureTeamFilm(p *prodInputScenario, label string) tui.Snapshot {
	p.sc.engine.RenderNow()
	return p.sc.film.Capture(label, p.sc.engine.AgentFrame(), "")
}

func TestTeamCommandPickerActionsStatusAndRunPromptFilmstrip(t *testing.T) {
	p, sess, mgr := newTeamCommandFilmstripRig(t)
	filmStepPickerToActionMenu(t, p, mgr)
	filmStepActivateAndStatus(t, p, sess, mgr)
	filmStepActionMenuRunPromptEsc(t, p, mgr)
	filmStepColonRunEmptyTaskFlash(t, p, mgr)
	filmStepSessionOnlyRunPersistsNothing(t, p, mgr)
	filmStepTeamOffRestoresSession(t, p, sess, mgr)
}

func filmStepPickerToActionMenu(t *testing.T, p *prodInputScenario, mgr *team.Manager) {
	t.Helper()
	// 1. Bare /team through real editor submit + commandLoop opens level-1 picker.
	submitEditorLine(p, "/team")
	waitTeamFilmCond(t, p, "/team picker open", func(s modalSnap) bool {
		return s.activeSel != nil && strings.Contains(s.frameText, "Select team:")
	})
	if mgr.Active() != "" {
		t.Fatalf("bare /team activated team %q without an action choice", mgr.Active())
	}
	assertFrameContains(t, captureTeamFilm(p, "team/picker"), "Select team:")

	// 2. Pick team → level-2 explicit action menu (level-1 closed, depth <= 1).
	p.selectHighlightedValue("qa-pair")
	p.key(tui.KeyEnter)
	s := waitTeamFilmCond(t, p, "team action menu open", func(s modalSnap) bool {
		return strings.Contains(s.frameText, "Team qa-pair:") && strings.Contains(s.frameText, "Activate team")
	})
	if strings.Contains(s.frameText, "Select team:") {
		t.Fatalf("level-1 Select team: selector still visible beneath action menu:\n%s", s.frameText)
	}
	if s.overlayTotal != 1 {
		t.Fatalf("action menu overlayTotal = %d, want 1", s.overlayTotal)
	}
	if mgr.Active() != "" {
		t.Fatalf("opening action menu silently activated %q", mgr.Active())
	}
	assertFrameContains(t, captureTeamFilm(p, "team/action-menu"), "Activate & run workflow")
}

func filmStepActivateAndStatus(t *testing.T, p *prodInputScenario, sess *filmstripSession, mgr *team.Manager) {
	t.Helper()
	// 3. Choose "Activate team" → session activates, guidance renders, prompt clean.
	p.selectHighlightedValue("activate")
	p.key(tui.KeyEnter)
	waitTeamFilmCond(t, p, "activation guidance shown", func(s modalSnap) bool {
		return mgr.Active() == "qa-pair" && s.overlayTotal == 0 && !s.pending &&
			strings.Contains(s.frameText, "How to use this team")
	})
	if sess.mid != "qwen-local" {
		t.Fatalf("session model after activating qa-pair = %q, want qwen-local", sess.mid)
	}
	s := p.assertInvariants("after activation")
	if !s.focusedIsEditor || strings.Contains(s.editorTitle, "Task for") {
		t.Fatalf("editor not clean/focused after activation: focused=%v title=%q", s.focusedIsEditor, s.editorTitle)
	}
	assertFrameContains(t, captureTeamFilm(p, "team/activated-guidance"), "How to use this team")

	// 4. /team:status renders member bindings and configured vs session active.
	submitEditorLine(p, "/team:status")
	waitTeamFilmCond(t, p, "/team:status output shown", func(s modalSnap) bool {
		return strings.Contains(s.frameText, "Session active team") && strings.Contains(s.frameText, "gemma-local")
	})
	assertFrameContains(t, captureTeamFilm(p, "team/status"), "gemma-local")
}

func filmStepActionMenuRunPromptEsc(t *testing.T, p *prodInputScenario, mgr *team.Manager) {
	t.Helper()
	// 5. Action menu "Activate & run workflow…" opens task prompt with zero overlays;
	// Esc cancels prompt cleanly and leaves no stuck title/overlay.
	submitEditorLine(p, "/team")
	waitTeamFilmCond(t, p, "/team picker reopen", func(s modalSnap) bool {
		return s.activeSel != nil && strings.Contains(s.frameText, "Select team:")
	})
	p.selectHighlightedValue("qa-pair")
	p.key(tui.KeyEnter)
	waitTeamFilmCond(t, p, "action menu reopen", func(s modalSnap) bool {
		return strings.Contains(s.frameText, "Team qa-pair:")
	})
	p.selectHighlightedValue("run")
	p.key(tui.KeyEnter)
	s := waitTeamFilmCond(t, p, "task prompt open", func(s modalSnap) bool {
		return s.pending && strings.Contains(s.editorTitle, "Task for team qa-pair")
	})
	if s.overlayTotal != 0 || s.overlayCap != 0 || !s.focusedIsEditor {
		t.Fatalf("task prompt shares screen with overlays or unfocused editor: total=%d cap=%d focused=%v\n%s", s.overlayTotal, s.overlayCap, s.focusedIsEditor, s.frameText)
	}
	assertFrameContains(t, captureTeamFilm(p, "team/task-prompt"), "Esc")

	p.key(tui.KeyEscape)
	waitTeamFilmCond(t, p, "task prompt Esc cancelled", func(s modalSnap) bool {
		return !s.pending && s.overlayTotal == 0 && !strings.Contains(s.editorTitle, "Task for team") &&
			strings.Contains(s.frameText, "task input cancelled")
	})
	if _, running := mgr.ActiveWorkflowRun(); running {
		t.Fatal("Esc on task prompt started a workflow run")
	}
	captureTeamFilm(p, "team/task-prompt-after-esc")
}

func filmStepColonRunEmptyTaskFlash(t *testing.T, p *prodInputScenario, mgr *team.Manager) {
	t.Helper()
	// 6. Reopen task prompt via colon form /team:run:qa-pair and submit empty Enter → flash, no run.
	submitEditorLine(p, "/team:run:qa-pair")
	s := waitTeamFilmCond(t, p, "task prompt via colon form", func(s modalSnap) bool {
		return s.pending && strings.Contains(s.editorTitle, "Task for team qa-pair")
	})
	if s.editorText != "" {
		t.Fatalf("task prompt initial editor text = %q, want empty", s.editorText)
	}
	p.key(tui.KeyEnter)
	waitTeamFilmCond(t, p, "empty task flashes and closes prompt", func(s modalSnap) bool {
		return !s.pending && s.overlayTotal == 0 && strings.Contains(s.frameText, "Task is required")
	})
	if _, running := mgr.ActiveWorkflowRun(); running {
		t.Fatal("empty task started a workflow run")
	}
	captureTeamFilm(p, "team/empty-task-flash")
}

func filmStepSessionOnlyRunPersistsNothing(t *testing.T, p *prodInputScenario, mgr *team.Manager) {
	t.Helper()
	// 7. Explicit /team:solo persists local teams.active=solo; subsequent /team:run qa-pair <task>
	// activates qa-pair for session ONLY (local teams.active stays solo) and reports outcome.
	submitEditorLine(p, "/team:solo")
	waitTeamFilmCond(t, p, "/team:solo active", func(s modalSnap) bool { return mgr.Active() == "solo" })

	submitEditorLine(p, "/team run qa-pair fix a:b http://x/y")
	waitTeamFilmCond(t, p, "workflow run finishes offline and posts outcome", func(s modalSnap) bool {
		return strings.Contains(s.frameText, "Team workflow qa-pair") && strings.Contains(s.frameText, "failed")
	})
	if _, running := mgr.ActiveWorkflowRun(); running {
		t.Fatal("ActiveWorkflowRun still true after pipeline failed")
	}
	if mgr.Active() != "qa-pair" {
		t.Fatalf("session active team after /team:run = %q, want qa-pair", mgr.Active())
	}
	localYAML, err := os.ReadFile(filepath.Join(p.projectDir, ".goa", "config.local.yaml"))
	if err != nil {
		t.Fatalf("read local config: %v", err)
	}
	if !strings.Contains(string(localYAML), "solo") {
		t.Errorf("/team:run modified local teams.active (local yaml = %s)", string(localYAML))
	}
	captureTeamFilm(p, "team/run-outcome")
}

func filmStepTeamOffRestoresSession(t *testing.T, p *prodInputScenario, sess *filmstripSession, mgr *team.Manager) {
	t.Helper()
	// 8. /team off restores pre-team session model and clears prompt cleanly.
	submitEditorLine(p, "/team off")
	waitTeamFilmCond(t, p, "/team off restores session", func(s modalSnap) bool {
		return mgr.Active() == "" && sess.mid == "initial-model" && s.overlayTotal == 0 && !s.pending
	})
	captureTeamFilm(p, "team/deactivated")
}

func TestTeamWorkflowEditorConfigMenuFilmstrip(t *testing.T) {
	p := newProductionInputScenario(t)
	p.cfg.Models = append(p.cfg.Models, config.ModelConfig{ID: "gemma-local", ProviderID: "p1", Model: "gemma-local"})
	p.walkToTeamDetail()
	filmWfEditorOpenListAndAddStage(t, p)
	filmWfEditorPromptEscCancel(t, p)
	filmWfEditorPromptSave(t, p)
}

func filmWfEditorOpenListAndAddStage(t *testing.T, p *prodInputScenario) {
	t.Helper()
	// Team detail → Workflow row → workflow list (one selector at a time).
	p.pickFilter("workflow", "workflow")
	waitTeamFilmCond(t, p, "workflow editor list open", func(s modalSnap) bool {
		return s.activeSel != nil && strings.Contains(s.frameText, "Workflow for qa-pair") &&
			strings.Contains(s.frameText, "Add stage")
	})
	assertFrameContains(t, captureTeamFilm(p, "workflow/editor-list"), "Add stage")

	// Add stage → choose member "companion" → stage editor opens.
	p.pickFilter("__add_stage__", "add")
	waitTeamFilmCond(t, p, "stage member selector open", func(s modalSnap) bool {
		return s.activeSel != nil && strings.Contains(s.frameText, "companion")
	})
	p.selectHighlightedValue("companion")
	p.key(tui.KeyEnter)
	waitTeamFilmCond(t, p, "stage editor open", func(s modalSnap) bool {
		return s.activeSel != nil && strings.Contains(s.frameText, "Stage 1 — companion:") &&
			strings.Contains(s.frameText, "Loop back to")
	})
	assertFrameContains(t, captureTeamFilm(p, "workflow/stage-editor"), "Stage 1")
}

func filmWfEditorPromptEscCancel(t *testing.T, p *prodInputScenario) {
	t.Helper()
	// Open Prompt ShowInput: zero overlays, editor focused, prompt title clean.
	p.selectHighlightedValue("prompt")
	p.key(tui.KeyEnter)
	s := waitTeamFilmCond(t, p, "stage prompt input open", func(s modalSnap) bool {
		return s.pending
	})
	if s.overlayTotal != 0 || s.overlayCap != 0 || !s.focusedIsEditor || !strings.Contains(s.editorTitle, "Stage prompt") {
		t.Fatalf("stage prompt not clean/modal: overlay=%d/%d focused=%v title=%q\n%s",
			s.overlayTotal, s.overlayCap, s.focusedIsEditor, s.editorTitle, s.frameText)
	}
	assertFrameContains(t, captureTeamFilm(p, "workflow/stage-prompt"), "Stage prompt")

	// Esc cancels prompt without saving and returns to stage editor selector with clean title.
	p.key(tui.KeyEscape)
	s = waitTeamFilmCond(t, p, "stage prompt Esc returns to stage editor", func(s modalSnap) bool {
		return !s.pending && s.activeSel != nil && strings.Contains(s.frameText, "Stage 1 — companion:")
	})
	if strings.Contains(s.editorTitle, "Stage prompt") || strings.Contains(s.editorTitle, "┨") {
		t.Fatalf("editor title stuck after Esc on stage prompt: %q", s.editorTitle)
	}
	if p.cfg.Teams.Definitions["qa-pair"].HasWorkflow() {
		// Adding the stage persisted stage {Member: companion, Prompt: ""}; prompt must still be empty.
		def := p.cfg.Teams.Definitions["qa-pair"]
		if def.Workflow[0].Prompt != "" {
			t.Fatalf("cancelled prompt persisted text: %q", def.Workflow[0].Prompt)
		}
	}
}

func filmWfEditorPromptSave(t *testing.T, p *prodInputScenario) {
	t.Helper()
	// Reopen prompt, type a prompt, submit with Enter → saved, title restored, back on stage editor.
	p.selectHighlightedValue("prompt")
	p.key(tui.KeyEnter)
	waitTeamFilmCond(t, p, "stage prompt reopened", func(s modalSnap) bool { return s.pending })
	p.typeText("Review {{.UserInput}}")
	p.key(tui.KeyEnter)
	s := waitTeamFilmCond(t, p, "prompt saved and back on stage editor", func(s modalSnap) bool {
		return !s.pending && s.activeSel != nil && strings.Contains(s.frameText, "Review {{.UserInput}}")
	})
	if strings.Contains(s.editorTitle, "Stage prompt") || strings.Contains(s.editorTitle, "┨") {
		t.Errorf("editor title not restored after prompt submit: %q", s.editorTitle)
	}
	assertFrameContains(t, captureTeamFilm(p, "workflow/prompt-saved"), "Review")
	def := p.cfg.Teams.Definitions["qa-pair"]
	if len(def.Workflow) != 1 || def.Workflow[0].Member != "companion" || def.Workflow[0].Prompt != "Review {{.UserInput}}" {
		t.Fatalf("saved workflow = %+v, want 1 companion stage", def.Workflow)
	}
}
