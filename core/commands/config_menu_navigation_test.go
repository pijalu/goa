// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tui"
)

func setupNavMenu(t *testing.T) (*configMenu, *selectRecorder, *inputRecorder, *[]string) {
	t.Helper()
	cfg := teamCmdConfig()
	cfg.Models = []config.ModelConfig{
		{ID: "m1", ProviderID: "p1", Model: "m1"},
		{ID: "m2", ProviderID: "p1", Model: "m2"},
	}
	ctx, sr, ir, _ := newMenuTestContext(t, cfg)
	rendered := []string{}
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		rendered = append(rendered, title)
		sr.title = title
		sr.options = options
		sr.current = current
		sr.onSel = onSelected
	}
	return newConfigMenu(*ctx), sr, ir, &rendered
}

// walkNavToMemberDetail drives root -> Teams -> alpha -> Members -> main.
func walkNavToMemberDetail(t *testing.T, menu *configMenu, sr *selectRecorder) {
	t.Helper()
	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	sr.onSel("teams", true)
	sr.onSel("alpha", true)
	sr.onSel("members", true)
	sr.onSel("main", true)
}

func TestConfigMenuTransitionsNeverRenderParentBeforeChildCallback(t *testing.T) {
	menu, sr, _, rendered := setupNavMenu(t)
	walkNavToMemberDetail(t, menu, sr)
	if sr.title != "Edit alpha.main:" {
		t.Fatalf("walk did not reach member detail: title = %q", sr.title)
	}

	sr.onSel("model", true) // open Member model: picker
	if sr.title != "Member model:" {
		t.Fatalf("model picker title = %q, want Member model:", sr.title)
	}
	beforePick := len(*rendered)
	sr.onSel("m2", true) // pick m2 in Member model: picker

	pickRenders := (*rendered)[beforePick:]
	if len(pickRenders) != 1 || pickRenders[0] != "Edit alpha.main:" {
		t.Fatalf("member model pick selector renders = %v, want exactly [Edit alpha.main:] (no parent-before-child double render)", pickRenders)
	}
	if got := len(menu.history); got != 4 {
		t.Errorf("member detail history len after model pick = %d, want 4 ([showRoot, openTeams, openTeamDetail, openTeamMembers])", got)
	}
}

func TestConfigMenuStaleSelectorCallbackIsIgnored(t *testing.T) {
	menu, sr, _, rendered := setupNavMenu(t)
	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	staleRootCb := sr.onSel
	staleRootCb("teams", true) // opens Teams: and supersedes root selector
	if sr.title != "Teams:" {
		t.Fatalf("setup title = %q, want Teams:", sr.title)
	}

	histBefore := len(menu.history)
	titleBefore := sr.title
	callsBefore := len(*rendered)

	// Late callbacks from the superseded root selector (stale Esc or stale pick).
	staleRootCb("", false)
	staleRootCb("profile", true)

	if got := len(menu.history); got != histBefore {
		t.Errorf("stale selector callback changed history len from %d to %d", histBefore, got)
	}
	if sr.title != titleBefore {
		t.Errorf("stale selector callback rendered %q, want unchanged %q", sr.title, titleBefore)
	}
	if got := len(*rendered); got != callsBefore {
		t.Errorf("stale selector callback triggered %d extra SelectOption renders, want 0", got-callsBefore)
	}
}

func TestConfigMenuTeamsRootPreservesWizardFirstOrder(t *testing.T) {
	menu, sr, _, _ := setupNavMenu(t)
	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	sr.onSel("teams", true)
	if sr.title != "Teams:" {
		t.Fatalf("title = %q, want Teams:", sr.title)
	}
	for i, it := range sr.options {
		if !it.PreserveOrder {
			t.Errorf("item[%d] %q lacks PreserveOrder — alphabetical sorting would push add-team row to the bottom", i, it.Label)
		}
	}
	sel := tui.NewSelector("Teams:", sr.options, "", nil)
	ordered := sel.Items()
	if len(ordered) == 0 || ordered[0].Value != "__add__" {
		t.Fatalf("rendered first team option = %+v, want __add__ first", ordered)
	}
	if ordered[len(ordered)-1].Value != "active" {
		t.Errorf("rendered last team option = %+v, want Active team row last", ordered[len(ordered)-1])
	}
}

func TestConfigTeamsNavigationHistoryRoundTrip(t *testing.T) {
	t.Run("member subpages cancel and pick return once", testMemberSubpagesHistoryRoundTrip)
	t.Run("esc walks exact parent chain and closes once", testTeamEscChainClosesMenu)
	t.Run("active team picker returns to teams once", testActiveTeamPickerRoundTrip)
	t.Run("remove member confirm returns to member detail", testRemoveMemberConfirmRoundTrip)
	t.Run("description clear cancel and submit keep detail history", testDescriptionPromptRoundTrip)
}

func testMemberSubpagesHistoryRoundTrip(t *testing.T) {
	t.Run("mode picker", testMemberModePickerRoundTrip)
	t.Run("thinking picker", testMemberThinkingPickerRoundTrip)
	t.Run("role picker", testMemberRolePickerRoundTrip)
}

func testMemberModePickerRoundTrip(t *testing.T) {
	assertMemberSubpageRoundTrip(t, "mode", "Member mode:", inheritClearValue)
}

func testMemberThinkingPickerRoundTrip(t *testing.T) {
	assertMemberSubpageRoundTrip(t, "thinking", "Member thinking level:", "low")
}

func testMemberRolePickerRoundTrip(t *testing.T) {
	assertMemberSubpageRoundTrip(t, "role", "Member role:", "worker")
}

func assertMemberSubpageRoundTrip(t *testing.T, value, title, pick string) {
	t.Helper()
	menu, sr, _, rendered := setupNavMenu(t)
	walkNavToMemberDetail(t, menu, sr)
	baseHist := len(menu.history)

	sr.onSel(value, true)
	if sr.title != title {
		t.Fatalf("picker title = %q, want %q", sr.title, title)
	}
	if len(menu.history) != baseHist+1 {
		t.Fatalf("opening %s picker history len = %d, want %d (member detail pushed)", value, len(menu.history), baseHist+1)
	}

	// Cancel path returns one level to member detail in one render.
	beforeCancel := len(*rendered)
	sr.onSel("", false)
	if sr.title != "Edit alpha.main:" || len(menu.history) != baseHist {
		t.Fatalf("after %s cancel: title=%q hist=%d, want Edit alpha.main: hist=%d", value, sr.title, len(menu.history), baseHist)
	}
	if got := len(*rendered) - beforeCancel; got != 1 {
		t.Fatalf("cancel transition rendered %d selectors, want 1", got)
	}

	// Value path saves and returns to member detail once.
	sr.onSel(value, true)
	beforePick := len(*rendered)
	sr.onSel(pick, true)
	if sr.title != "Edit alpha.main:" || len(menu.history) != baseHist {
		t.Fatalf("after %s pick: title=%q hist=%d, want Edit alpha.main: hist=%d", value, sr.title, len(menu.history), baseHist)
	}
	if got := len(*rendered) - beforePick; got != 1 {
		t.Fatalf("pick transition rendered %d selectors %v, want exactly 1", got, (*rendered)[beforePick:])
	}
}

func testTeamEscChainClosesMenu(t *testing.T) {
	menu, sr, _, rendered := setupNavMenu(t)
	walkNavToMemberDetail(t, menu, sr)
	steps := []struct {
		wantTitle string
		wantHist  int
	}{
		{"Members of alpha:", 3},
		{"Edit team alpha:", 2},
		{"Teams:", 1},
		{"Settings:", 0},
	}
	for i, st := range steps {
		sr.onSel("", false)
		if sr.title != st.wantTitle || len(menu.history) != st.wantHist {
			t.Fatalf("Esc step %d: title=%q hist=%d, want %q hist=%d", i+1, sr.title, len(menu.history), st.wantTitle, st.wantHist)
		}
	}
	callsBefore := len(*rendered)
	sr.onSel("", false)
	if menu.current != nil {
		t.Fatalf("Esc on Settings root left menu current non-nil")
	}
	if len(*rendered) != callsBefore {
		t.Errorf("closing menu rendered extra selectors: %v", (*rendered)[callsBefore:])
	}
}

func testActiveTeamPickerRoundTrip(t *testing.T) {
	menu, sr, _, _ := setupNavMenu(t)
	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	sr.onSel("teams", true)
	sr.onSel("active", true)
	if sr.title != "Active team:" {
		t.Fatalf("title = %q, want Active team:", sr.title)
	}
	// Escape returns to Teams once.
	sr.onSel("", false)
	if sr.title != "Teams:" || len(menu.history) != 1 {
		t.Fatalf("after Active team Esc: title=%q hist=%d, want Teams: hist=1", sr.title, len(menu.history))
	}
	// Select active team returns to Teams with no duplicate Teams on history.
	sr.onSel("active", true)
	sr.onSel("alpha", true)
	if sr.title != "Teams:" || len(menu.history) != 1 {
		t.Fatalf("after Active team select: title=%q hist=%d, want Teams: hist=1", sr.title, len(menu.history))
	}
	sr.onSel("", false)
	if sr.title != "Settings:" || len(menu.history) != 0 {
		t.Fatalf("Esc after Active team select should land on Settings: title=%q hist=%d", sr.title, len(menu.history))
	}
}

func testRemoveMemberConfirmRoundTrip(t *testing.T) {
	menu, sr, _, rendered := setupNavMenu(t)
	walkNavToMemberDetail(t, menu, sr)
	baseHist := len(menu.history)

	sr.onSel("remove", true)
	if sr.title != "Remove member main?" {
		t.Fatalf("remove title = %q, want Remove member main?", sr.title)
	}
	if len(menu.history) != baseHist+1 {
		t.Fatalf("remove confirm history len = %d, want %d", len(menu.history), baseHist+1)
	}
	beforeCancel := len(*rendered)
	sr.onSel("no", true)
	if sr.title != "Edit alpha.main:" || len(menu.history) != baseHist {
		t.Fatalf("after remove cancel: title=%q hist=%d, want Edit alpha.main: hist=%d", sr.title, len(menu.history), baseHist)
	}
	if got := len(*rendered) - beforeCancel; got != 1 {
		t.Fatalf("remove cancel rendered %d selectors, want 1", got)
	}
}

func testDescriptionPromptRoundTrip(t *testing.T) {
	menu, sr, ir, _ := setupNavMenu(t)
	cfg := menu.ctx.Config
	def := cfg.Teams.Definitions["alpha"]
	def.Description = "old desc"
	cfg.Teams.Definitions["alpha"] = def

	if err := menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	sr.onSel("teams", true)
	sr.onSel("alpha", true)
	baseHist := len(menu.history)

	sr.onSel("description", true)
	if ir.prompt != "Team description:" || ir.current != "old desc" {
		t.Fatalf("description prompt = (%q, %q), want (Team description:, old desc)", ir.prompt, ir.current)
	}
	// Empty submit clears description and returns once to team detail.
	ir.onSub("", true)
	if got := cfg.Teams.Definitions["alpha"].Description; got != "" {
		t.Fatalf("empty description submit left Description = %q, want cleared", got)
	}
	if sr.title != "Edit team alpha:" || len(menu.history) != baseHist {
		t.Fatalf("after description clear: title=%q hist=%d, want Edit team alpha: hist=%d", sr.title, len(menu.history), baseHist)
	}

	// Cancel leaves description untouched.
	sr.onSel("description", true)
	ir.onSub("typed but cancelled", false)
	if got := cfg.Teams.Definitions["alpha"].Description; got != "" {
		t.Fatalf("cancelled description changed Description to %q, want unchanged empty", got)
	}
	if sr.title != "Edit team alpha:" || len(menu.history) != baseHist {
		t.Fatalf("after description cancel: title=%q hist=%d, want Edit team alpha: hist=%d", sr.title, len(menu.history), baseHist)
	}
}
