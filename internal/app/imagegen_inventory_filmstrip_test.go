// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"github.com/pijalu/goa/internal/testenv"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tools/imagegen"
	"github.com/pijalu/goa/tui"
)

// Filmstrip e2e for generate_image as a first-class, VISIBLE tool.
//
// The three promises under test are the ones a user can check from the screen:
//
//	1. visibility  — the tool appears in /tools, /config root and /config → Tools,
//	                 and its own page shows every knob with defaults resolved;
//	2. live apply  — the page's switch unregisters/registers the tool in the live
//	                 registry and persists tools.image_generation.* into the PROJECT
//	                 config file (one section, one file);
//	3. honesty     — with no image-capable provider the tool is ABSENT from the
//	                 inventories and every surface that could imply otherwise names
//	                 the gate reason instead of reporting a bare success.
//
// The scenario runs the real command objects on the scenario engine and asserts on
// the rendered frame (not on menu intent). Selector delivery is pumped
// deterministically — the production delivery goroutine would race the test
// goroutine under -race (same harness note as the compression filmstrip).

// imageGenScenario wires the subsystems the image gate reads (provider manager for
// the credential, tool registry for the live set, project dir + loader for
// persistence) onto a fresh uiScenario, then returns the command context plus the
// selector pump. HOME/GOA_HOME are redirected so no config write can reach the real
// user home.
func imageGenScenario(t *testing.T, cfg *config.Config) (*uiScenario, core.Context, func(), func(string), func()) {
	t.Helper()
	home := t.TempDir()
	testenv.Home(t, home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GOA_HOME", home)
	sc := newUIScenario(t, 120, 60)
	subs := sc.app.subs
	projectDir := t.TempDir()
	subs.cfg = cfg
	subs.projectDir = projectDir
	subs.providerMgr = provider.NewProviderManager(cfg)
	subs.toolRegistry = tools.NewToolRegistry()
	subs.loader = config.NewCascadeLoader(projectDir, "", nil)

	ctx := coreContextForCommand(subs, sc.app)

	type selReq struct {
		ch <-chan string
		cb func(string, bool)
	}
	var queue []selReq
	ctx.SelectOptionFunc = func(title string, opts []tui.SelectorItem, current string, cb func(string, bool)) {
		queue = append(queue, selReq{ch: sc.engine.ShowSelector(title, opts, current), cb: cb})
	}
	ctx.SelectOptionStickyFunc = func(title string, opts []tui.SelectorItem, current string, cb func(string, bool)) {
		queue = append(queue, selReq{ch: sc.engine.ShowSelectorSticky(title, opts, current), cb: cb})
	}
	drain := func() {
		for len(queue) > 0 {
			select {
			case v, ok := <-queue[0].ch:
				req := queue[0]
				queue = queue[1:]
				req.cb(v, ok && v != "")
			default:
				return
			}
		}
	}
	pick := func(filter string) {
		for _, ch := range filter {
			sc.engine.SendKey(string(ch))
		}
		sc.engine.SendKey(tui.KeyEnter)
		drain()
	}
	esc := func() {
		sc.engine.SendKey(tui.KeyEscape)
		drain()
	}
	return sc, ctx, drain, pick, esc
}

// imageGenGateOpenConfig is a workspace whose gate is OPEN: one image-capable
// provider with an inline credential, and the tool switched on (the shipped
// default).
func imageGenGateOpenConfig() *config.Config {
	enabled := true
	return &config.Config{
		// A VALID agentic API (the config validator rejects an unknown one) that
		// also identifies the OpenAI host, so the image route detector sees
		// api.openai.com and the gate opens on the credential below.
		Providers: []config.ProviderConfig{{
			ID:      "openai",
			API:     "openai-completions",
			BaseURL: "https://api.openai.com/v1",
			APIKey:  "sk-test",
		}},
		Tools: config.ToolsConfig{ImageGeneration: config.ImageGenConfig{Enabled: &enabled}},
	}
}

// imageGenGateClosedConfig is a workspace with no image-capable provider at all.
func imageGenGateClosedConfig() *config.Config {
	enabled := true
	return &config.Config{
		Tools: config.ToolsConfig{ImageGeneration: config.ImageGenConfig{Enabled: &enabled}},
	}
}

// runTextCommand drives a text command the way the production router does: it gives
// the command an output buffer, runs it, then echoes the buffer into the chat
// viewport (submithandler.echoCommandResult does exactly this with the router's
// buffer). The rendered screen is therefore the real user-facing surface, and an
// assertion on the frame is an assertion on what the user reads.
func runTextCommand(sc *uiScenario, ctx core.Context, cmd core.Command, input string) {
	var buf strings.Builder
	cmdCtx := ctx
	cmdCtx.OutputBuffer = &buf
	sc.engine.ApplySync(func() { _ = cmd.Run(cmdCtx, nil) })
	output := buf.String()
	sc.engine.ApplySync(func() {
		sc.app.subs.chat.AddSystemMessage(fmt.Sprintf("> %s", input))
		sc.app.subs.chat.AddSystemMessage(output)
	})
	sc.engine.RenderNow()
}

// openConfigMenu opens the interactive /config overlay. /config is an internal
// command (not echoed into the chat), so it is invoked directly, the way the
// compression filmstrip drives it.
func openConfigMenu(sc *uiScenario, ctx core.Context) {
	sc.engine.ApplySync(func() { _ = (&commands.ConfigCommand{}).Run(ctx, nil) })
	sc.engine.RenderNow()
}

// TestImageGen_InventoryFilmstrip is the visibility contract: /tools lists the tool,
// /config root carries an Image generation row, /config → Tools lists it, and its own
// page shows the knobs with the live model set.
func TestImageGen_InventoryFilmstrip(t *testing.T) {
	sc, ctx, drain, pick, esc := imageGenScenario(t, imageGenGateOpenConfig())
	if !sc.app.subs.refreshImageGenTool() {
		t.Fatal("gate should be open for a configured image-capable provider")
	}
	film := sc.filmstrip()

	// 1. /tools lists it — the live registry is the inventory.
	runTextCommand(sc, ctx, &commands.ToolsDocCommand{}, "/tools")
	waitForFrame(t, sc, "generate_image")
	film.Capture("/tools lists generate_image", sc.engine.AgentFrame(), "")
	mustContainAll(t, sc, "/tools", "generate_image")

	// 2. /config root has the Image generation row, reading "on".
	openConfigMenu(sc, ctx)
	drain()
	waitForFrame(t, sc, "Settings:")
	film.Capture("/config root", sc.engine.AgentFrame(), "")
	mustContainAll(t, sc, "/config root", "Image generation", "Tools")

	// 3. /config → Tools lists it too (the second inventory surface).
	pick("Tools")
	waitForFrame(t, sc, "Tools settings:")
	pick("Enabled/disabled tools")
	waitForFrame(t, sc, "Toggle optional tools:")
	film.Capture("/config → Tools lists generate_image", sc.engine.AgentFrame(), "")
	mustContainAll(t, sc, "/config → Tools", "generate_image")
	esc()
	esc()
	esc()
	sc.engine.RenderNow()

	// 4. The page itself: switch, live model set (the configured image-capable
	// provider), and the knobs — an unset knob names its default, never a zero.
	openConfigMenu(sc, ctx)
	drain()
	waitForFrame(t, sc, "Settings:")
	pick("Image generation")
	waitForFrame(t, sc, "Image generation:")
	film.Capture("/config → Image generation", sc.engine.AgentFrame(), "")
	mustContainAll(t, sc, "image page", "Enabled", "Auto-detect models", "Default aspect ratio")
	t.Log("\nfilmstrip:\n" + film.Render())
}

// TestImageGen_ToggleFilmstripPersistsToProject is the live-apply contract: the
// page's switch unregisters the tool and writes tools.image_generation.enabled to the
// PROJECT config file, switching it back on registers it again, and a value row
// persists into the same file and survives a reload.
func TestImageGen_ToggleFilmstripPersistsToProject(t *testing.T) {
	sc, ctx, drain, pick, _ := imageGenScenario(t, imageGenGateOpenConfig())
	subs := sc.app.subs
	if !subs.refreshImageGenTool() {
		t.Fatal("gate should be open for a configured image-capable provider")
	}
	if _, ok := subs.toolRegistry.Get(imagegen.ToolImageGen); !ok {
		t.Fatal("precondition: generate_image should be registered")
	}
	projectConfig := filepath.Join(subs.projectDir, ".goa", "config.yaml")

	openConfigMenu(sc, ctx)
	drain()
	waitForFrame(t, sc, "Settings:")
	film := sc.filmstrip()
	pick("Image generation")
	waitForFrame(t, sc, "Image generation:")
	film.Capture("/config → Image generation", sc.engine.AgentFrame(), "")
	mustContainAll(t, sc, "image page", "Enabled", "Auto-detect models", "Default aspect ratio")

	// OFF: the registry loses the tool and the project file pins enabled: false.
	pick("Enabled")
	waitForFrame(t, sc, "Image generation:")
	if _, ok := subs.toolRegistry.Get(imagegen.ToolImageGen); ok {
		t.Fatal("toggle off did not unregister generate_image")
	}
	if text := readFile(t, projectConfig); !strings.Contains(text, "enabled: false") {
		t.Fatalf("project config missing tools.image_generation.enabled: false\n%s", text)
	}
	film.Capture("image page after toggle off", sc.engine.AgentFrame(), "")

	// ON: the factory builds it again and the registry holds it.
	pick("Enabled")
	waitForFrame(t, sc, "Image generation:")
	if _, ok := subs.toolRegistry.Get(imagegen.ToolImageGen); !ok {
		t.Fatal("toggle on did not register generate_image")
	}
	if text := readFile(t, projectConfig); !strings.Contains(text, "enabled: true") {
		t.Fatalf("project config missing tools.image_generation.enabled: true\n%s", text)
	}
	film.Capture("image page after toggle on", sc.engine.AgentFrame(), "")

	// A value row persists into the same file: one section, one layer.
	pick("Save root")
	waitForFrame(t, sc, "Save root:")
	pick("session")
	waitForFrame(t, sc, "Image generation:")
	if subs.cfg.Tools.ImageGeneration.SaveRoot != "session" {
		t.Fatalf("save_root = %q, want session", subs.cfg.Tools.ImageGeneration.SaveRoot)
	}
	if text := readFile(t, projectConfig); !strings.Contains(text, "save_root: session") {
		t.Fatalf("project config missing save_root: session\n%s", text)
	}
	film.Capture("image page after save_root", sc.engine.AgentFrame(), "")

	// It survives a full cascade reload through the same loader.
	reloaded, err := subs.loader.Load()
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if reloaded.Tools.ImageGeneration.SaveRoot != "session" {
		t.Fatalf("save_root did not survive reload: %q", reloaded.Tools.ImageGeneration.SaveRoot)
	}
	if !reloaded.Tools.ImageGeneration.ImageGenEnabled() {
		t.Fatal("enabled: true did not survive reload")
	}
	t.Log("\nfilmstrip:\n" + film.Render())
}

// TestImageGen_GateClosedFilmstrip is the honesty contract: with no image-capable
// provider the tool is ABSENT from /tools, and every surface that could imply
// otherwise says why — including the toggle itself.
func TestImageGen_GateClosedFilmstrip(t *testing.T) {
	sc, ctx, drain, pick, esc := imageGenScenario(t, imageGenGateClosedConfig())
	subs := sc.app.subs
	if subs.refreshImageGenTool() {
		t.Fatal("gate should be closed without an image-capable provider")
	}
	if _, ok := subs.toolRegistry.Get(imagegen.ToolImageGen); ok {
		t.Fatal("generate_image must not be registered while the gate is closed")
	}
	// A canary tool keeps the inventory non-degenerate: the absence must be specific
	// to generate_image, not "the registry happened to be empty".
	subs.toolRegistry.Register(tools.NewBGExecTool())
	film := sc.filmstrip()

	// /tools must not advertise a tool the model cannot see.
	runTextCommand(sc, ctx, &commands.ToolsDocCommand{}, "/tools")
	waitForFrame(t, sc, "bg_exec")
	if frameContains(sc.engine.AgentFrame(), "generate_image") {
		t.Fatalf("/tools lists generate_image although the gate is closed\n%s", sc.engine.AgentFrame().Dump())
	}
	film.Capture("/tools without an image provider", sc.engine.AgentFrame(), "")

	// /config root says the switch is on but blocked.
	openConfigMenu(sc, ctx)
	drain()
	waitForFrame(t, sc, "Settings:")
	film.Capture("/config root, gate closed", sc.engine.AgentFrame(), "")
	mustContainAll(t, sc, "gate-closed root row", "Image generation", "blocked")

	// /config → Tools carries the same state on the tool's own row.
	pick("Tools")
	waitForFrame(t, sc, "Tools settings:")
	pick("Enabled/disabled tools")
	waitForFrame(t, sc, "Toggle optional tools:")
	film.Capture("/config → Tools, gate closed", sc.engine.AgentFrame(), "")
	mustContainAll(t, sc, "gate-closed tools row", "generate_image", "blocked")

	// The toggle names the gate instead of reporting a bare success. Driven on the
	// Image generation page, whose switch is the tool's own row: the flag starts on,
	// so the first pick drives it off and the second drives it back on — the
	// direction that must explain the closed gate rather than claim success.
	esc()
	esc()
	esc()
	sc.engine.RenderNow()
	openConfigMenu(sc, ctx)
	drain()
	waitForFrame(t, sc, "Settings:")
	pick("Image generation")
	waitForFrame(t, sc, "Image generation:")
	pick("Enabled")
	waitForFrame(t, sc, "Image generation:")
	pick("Enabled")
	// Close the page AND the root page before reading the chat: an open picker paints
	// over the chat's tail, which is exactly where the outcome message lands.
	esc()
	esc()
	sc.engine.RenderNow()
	waitForText(t, sc, "cannot be offered")
	film.Capture("toggle on while blocked", sc.engine.AgentFrame(), "")
	if !frameHasText(sc.engine.AgentFrame(), "no configured provider can serve images") {
		t.Fatalf("toggle while blocked did not name the gate\n%s", sc.engine.AgentFrame().Dump())
	}
	t.Log("\nfilmstrip:\n" + film.Render())
}

// frameHasText reports whether the rendered frame carries phrase once wrapping is
// ignored. A chat box wraps a long line and repeats its border on each row, so a
// phrase that straddles the wrap is not one contiguous substring of any single row;
// dropping whitespace and the box-drawing runes makes the comparison wrap-agnostic
// without weakening it (the letters still have to appear in order, adjacent).
func frameHasText(frame tui.AgentFrame, phrase string) bool {
	return strings.Contains(scrubFrameText(strings.Join(frame.Visible, "")), scrubFrameText(phrase))
}

// scrubFrameText removes whitespace and box-drawing runes from s.
func scrubFrameText(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			return -1
		case r >= 0x2500 && r <= 0x257F: // box drawing
			return -1
		}
		return r
	}, s)
}

// waitForText waits for a phrase that may be wrapped across rows (see frameHasText).
func waitForText(t *testing.T, sc *uiScenario, phrase string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		pumpEvents(sc)
		sc.engine.ApplySync(func() {})
		sc.engine.RenderNow()
		if frameHasText(sc.engine.AgentFrame(), phrase) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q\n--- visible ---\n%s\n--- dump ---\n%s", phrase,
		sc.engine.VisibleText(), sc.engine.AgentFrame().Dump())
}

// readFile returns a file's content, failing the test when it cannot be read.
func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}
