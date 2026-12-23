// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/plugins"
	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

type orchFooterFilmstripQuotaState struct {
	byProv map[string]string
}

func newOrchFooterFilmstripScenario(t *testing.T, width int) (*uiScenario, *orchFooterFilmstripQuotaState) {
	t.Helper()
	sc := newUIScenario(t, width, 36)
	subs := sc.app.subs
	subs.footer.SetData(tui.FooterData{Workdir: "/srv/goa", Mode: "yolo", Profile: "coding"})
	subs.footer.SetGitInfo(tui.GitInfo{Branch: "feat/orchestration"})

	qs := &orchFooterFilmstripQuotaState{byProv: map[string]string{
		"kimi-code":   "[42%|18%]",
		"opencode-go": "[15%]",
	}}
	ui := plugins.NewUIBridge()
	ui.RegisterProviderStatus("quota", func(pid string) (string, bool) {
		return qs.byProv[pid], true
	})
	subs.setPluginRT(&pluginRuntime{ui: ui})

	v := orchpanel.NewMultiAgentView("orchestration")
	seedOrchViewRoles(v)
	subs.agentView = v
	return sc, qs
}

func bottomScreenFooterLines(frame tui.AgentFrame, n int) []string {
	if len(frame.Visible) < n {
		return frame.Visible
	}
	return frame.Visible[len(frame.Visible)-n:]
}

func assertFilmstripLine1(t *testing.T, line string, wantMode string) {
	t.Helper()
	s := ansi.Strip(line)
	for _, want := range []string{"/srv/goa", "feat/orchestration", wantMode} {
		if !strings.Contains(s, want) {
			t.Errorf("footer line 1 missing %q: %q", want, s)
		}
	}
}

func assertFilmstripBusyOrchRow(t *testing.T, line, glyph, wantRight string) {
	t.Helper()
	s := ansi.Strip(line)
	if !strings.HasPrefix(s, glyph+" Orchestrator:") {
		t.Errorf("busy orchestrator row must start with spinner immediately left of label: %q", s)
	}
	if !strings.Contains(s, "118.2K") {
		t.Errorf("busy orchestrator row missing token stats: %q", s)
	}
	assertOrchFilmstripCommon(t, s, glyph, wantRight)
}

func assertOrchFilmstripCommon(t *testing.T, s, glyph, wantRight string) {
	t.Helper()
	if strings.Contains(s, " - ") {
		t.Errorf("role row has forbidden ' - ' separator: %q", s)
	}
	if strings.Contains(s, glyph+" k3-1-pro") {
		t.Errorf("spinner next to model instead of role label: %q", s)
	}
	trimmed := strings.TrimRight(s, " ")
	if !strings.HasSuffix(trimmed, wantRight) {
		t.Errorf("role row right side = %q, want suffix %q", trimmed, wantRight)
	}
}

func assertFilmstripIdleExecRow(t *testing.T, line, glyph, wantRight string) {
	t.Helper()
	s := ansi.Strip(line)
	if strings.Contains(s, glyph) {
		t.Errorf("idle executor row must not show work spinner: %q", s)
	}
	if !strings.HasPrefix(s, "  Executor:") {
		t.Errorf("idle executor row must have aligned 2-space label indent: %q", s)
	}
	if strings.Contains(s, " - ") {
		t.Errorf("idle executor row has forbidden ' - ': %q", s)
	}
	if !strings.HasSuffix(strings.TrimRight(s, " "), wantRight) {
		t.Errorf("idle executor right side mismatch: %q, want suffix %q", strings.TrimRight(s, " "), wantRight)
	}
}

func assertFooterFullWidths(t *testing.T, f *tui.Footer, width, wantLines int) {
	t.Helper()
	lines := f.Render(width)
	if len(lines) != wantLines {
		t.Fatalf("footer.Render(%d) produced %d lines, want %d: %q", width, len(lines), wantLines, lines)
	}
	for i, l := range lines {
		if ansi.Width(l) != width {
			t.Errorf("footer line %d width = %d, want %d: %q", i, ansi.Width(l), width, ansi.Strip(l))
		}
	}
}

func TestOrchestratorFooter_FilmstripLayoutBranchQuotaSpinner(t *testing.T) {
	for _, width := range []int{80, 153} {
		t.Run(fmt.Sprintf("width=%d", width), func(t *testing.T) {
			sc, qs := newOrchFooterFilmstripScenario(t, width)
			film := sc.filmstrip()
			glyph := orchRowTestGlyph()

			// Stage 1: active run with busy orchestrator + idle executor.
			sc.engine.ApplySync(func() { sc.app.updateOrchFooterStats() })
			f1 := captureStage(film, sc, "orch-rows-active")
			lf1 := bottomScreenFooterLines(f1, 3)
			t.Logf("width=%d stage 1 footer screen lines (top-to-bottom):\n%s", width, strings.Join(lf1, "\n"))
			assertFilmstripLine1(t, lf1[0], "YOLO")
			assertFilmstripBusyOrchRow(t, lf1[1], glyph, "(kimi-code) k3-1-pro • xhigh [42%|18%]")
			assertFilmstripIdleExecRow(t, lf1[2], glyph, "(opencode-go) deepseek-v4-1-flash • xhigh [15%]")
			assertLabelsColumnAligned(t, ansi.Strip(lf1[1]), ansi.Strip(lf1[2]))
			assertFooterFullWidths(t, sc.app.subs.footer, width, 3)

			// Stage 2: quota values change + partial SetData mode update survives.
			qs.byProv["kimi-code"] = "[55%|20%]"
			qs.byProv["opencode-go"] = "[25%]"
			sc.engine.ApplySync(func() {
				sc.app.subs.footer.SetData(tui.FooterData{Mode: "plan"})
				sc.app.pushPluginSegments(sc.engine)
			})
			f2 := captureStage(film, sc, "orch-rows-quota-refresh")
			lf2 := bottomScreenFooterLines(f2, 3)
			t.Logf("width=%d stage 2 footer screen lines (top-to-bottom):\n%s", width, strings.Join(lf2, "\n"))
			assertFilmstripLine1(t, lf2[0], "PLAN")
			assertFilmstripBusyOrchRow(t, lf2[1], glyph, "(kimi-code) k3-1-pro • xhigh [55%|20%]")
			assertFilmstripIdleExecRow(t, lf2[2], glyph, "(opencode-go) deepseek-v4-1-flash • xhigh [25%]")
			assertFooterFullWidths(t, sc.app.subs.footer, width, 3)

			// Stage 3: run ends -> structured rows clear, chrome footer restored.
			sc.engine.ApplySync(func() {
				sc.app.subs.agentView = orchpanel.NewMultiAgentView("orchestration")
				sc.app.updateOrchFooterStats()
			})
			f3 := captureStage(film, sc, "orch-rows-cleared")
			lf3 := bottomScreenFooterLines(f3, 3)
			t.Logf("width=%d stage 3 footer screen lines (top-to-bottom):\n%s", width, strings.Join(lf3, "\n"))
			if frameContains(f3, "Orchestrator:") || frameContains(f3, "Executor:") {
				t.Errorf("cleared footer still renders role labels:\n%s", strings.Join(f3.Visible, "\n"))
			}
			assertFooterFullWidths(t, sc.app.subs.footer, width, 2)
			t.Logf("filmstrip width=%d:\n%s", width, film.Render())
		})
	}
}

func assertLabelsColumnAligned(t *testing.T, busy, idle string) {
	t.Helper()
	ib := strings.Index(busy, "Orchestrator:")
	ie := strings.Index(idle, "Executor:")
	if ib < 0 || ie < 0 {
		t.Errorf("labels missing for alignment check:\n%q\n%q", busy, idle)
		return
	}
	wb, we := ansi.Width(busy[:ib]), ansi.Width(idle[:ie])
	if wb != we {
		t.Errorf("busy (%d cols) and idle (%d cols) labels not aligned:\n%q\n%q", wb, we, busy, idle)
	}
}
