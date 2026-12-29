// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
)

func submitConfigStrictLine(r *toolSyncFilmRig, line, label string) string {
	r.t.Helper()
	r.submitLine(line)
	pumpEvents(r.sc)
	r.sc.engine.RenderNow()
	frame := r.sc.engine.AgentFrame()
	r.film.Capture(label, frame, r.sc.status.Text())

	r.sc.engine.ApplySync(func() {
		if r.sc.app.pendingInput != nil {
			r.t.Errorf("%s: command left pendingInput prompt open", label)
		}
		if sel := r.sc.engine.ActiveSelector(); sel != nil {
			r.t.Errorf("%s: command opened an interactive selector (%s)", label, label)
		}
	})
	return strings.Join(strings.Fields(strings.Join(frame.Visible, " ")), " ")
}

func assertConfigFrameContains(t *testing.T, frameText, label string, want ...string) {
	t.Helper()
	for _, w := range want {
		nw := strings.Join(strings.Fields(w), " ")
		if !strings.Contains(frameText, nw) {
			t.Errorf("%s: AgentFrame() missing %q:\n%s", label, w, frameText)
		}
	}
}

func assertConfigFrameLacks(t *testing.T, frameText string, bad ...string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(frameText, b) {
			t.Errorf("AgentFrame() unexpectedly contains %q:\n%s", b, frameText)
		}
	}
}

func reloadStrictHomeFieldModel(t *testing.T, r *toolSyncFilmRig) string {
	t.Helper()
	cfg, err := config.NewCascadeLoader(r.projectDir, "", nil).Load()
	if err != nil {
		t.Fatalf("load cascade: %v", err)
	}
	return cfg.Tools.Agent.Model
}

func TestConfigGetSetReloadVisibility_Filmstrip(t *testing.T) {
	r := bootToolSyncFilmRig(t)

	t.Run("set success then get shows value and layer", func(t *testing.T) {
		frameText := submitConfigStrictLine(r, "/config:set tools.agent.model model-alpha-alt", "config-strict/set-success")
		assertConfigFrameContains(t, frameText, "set success", "Set tools.agent.model = model-alpha-alt")
		if got := reloadStrictHomeFieldModel(t, r); got != "model-alpha-alt" {
			t.Errorf("home cascade tools.agent.model = %q, want model-alpha-alt", got)
		}

		frameText = submitConfigStrictLine(r, "/config:get tools.agent.model", "config-strict/get-value")
		assertConfigFrameContains(t, frameText, "get value", "model-alpha-alt", "layer: home")
	})

	t.Run("set and get errors visible in AgentFrame", func(t *testing.T) {
		beforeModel := reloadStrictHomeFieldModel(t, r)
		frameText := submitConfigStrictLine(r, "/config:set teams.active ghost-team-xyz", "config-strict/set-error")
		assertConfigFrameContains(t, frameText, "set error", "ghost-team-xyz")
		assertConfigFrameLacks(t, frameText, "Set teams.active = ghost-team-xyz")

		frameText = submitConfigStrictLine(r, "/config:get nonexistent.ghost.key", "config-strict/get-error")
		assertConfigFrameContains(t, frameText, "get unknown error", "unknown", "nonexistent.ghost.key")

		frameText = submitConfigStrictLine(r, "/config:get tools.agent.model", "config-strict/get-after-error")
		assertConfigFrameContains(t, frameText, "live unchanged after error", "model-alpha-alt")
		if got := reloadStrictHomeFieldModel(t, r); got != beforeModel {
			t.Errorf("failed set modified disk tools.agent.model: %q -> %q", beforeModel, got)
		}
	})

	t.Run("reload applies external change and reports errors", func(t *testing.T) {
		frameText := submitConfigStrictLine(r, "/config:reload", "config-strict/reload-ok")
		assertConfigFrameContains(t, frameText, "reload ok", "Config reloaded from all cascade layers.")

		if err := r.subs.loader.SaveHomeField([]string{"tools", "agent", "model"}, "model-beta"); err != nil {
			t.Fatalf("external home edit: %v", err)
		}
		submitConfigStrictLine(r, "/config:get tools.agent.model", "config-strict/get-before-reload")
		submitConfigStrictLine(r, "/config:reload", "config-strict/reload-external")
		frameText = submitConfigStrictLine(r, "/config:get tools.agent.model", "config-strict/get-after-reload")
		assertConfigFrameContains(t, frameText, "get after external reload", "model-beta")

		// Corrupt project layer YAML so reload fails cleanly and reports an error.
		projCfgPath := filepath.Join(r.projectDir, ".goa", "config.yaml")
		if err := os.MkdirAll(filepath.Dir(projCfgPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(projCfgPath, []byte("tools:\n  broken: [\n    ::: [\n"), 0644); err != nil {
			t.Fatal(err)
		}
		r.sc.engine.RenderNow()
		beforeErrText := strings.Join(r.sc.engine.AgentFrame().Visible, " ")
		beforeSuccessCount := strings.Count(beforeErrText, "Config reloaded from all cascade layers.")
		frameText = submitConfigStrictLine(r, "/config:reload", "config-strict/reload-error")
		assertConfigFrameContains(t, frameText, "reload error", "config reload failed")
		afterSuccessCount := strings.Count(frameText, "Config reloaded from all cascade layers.")
		if afterSuccessCount != beforeSuccessCount {
			t.Errorf("failed reload emitted new success message (count %d -> %d)", beforeSuccessCount, afterSuccessCount)
		}

		// Live value survived failed reload and prompt still works.
		frameText = submitConfigStrictLine(r, "/config:get tools.agent.model", "config-strict/get-after-failed-reload")
		assertConfigFrameContains(t, frameText, "live survived failed reload", "model-beta")
	})
}
