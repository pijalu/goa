// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/tui"
)

// repairTestApp builds the full clarify harness (engine + chat + editor) plus
// a loader whose home config carries the given YAML, wires the loader report
// into the subsystems, and returns the app with a goroutine-ready surface.
func repairTestApp(t *testing.T, homeYAML string) (*App, *tui.TUI, *clarifyKeyTerminal, string, *config.LoadReport) {
	t.Helper()
	homeDir := t.TempDir()
	projectDir := t.TempDir()
	internal.SetGoaHome(homeDir)
	t.Cleanup(func() { internal.SetGoaHome("") })

	homeCfg := filepath.Join(homeDir, ".goa", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(homeCfg), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(homeCfg, []byte(homeYAML), 0o644); err != nil {
		t.Fatalf("write home config: %v", err)
	}

	loader := config.NewCascadeLoader(projectDir, "", nil)
	loader.SetDiagnosticSink(func(config.Diagnostic) {})
	cfg, rep, err := loader.LoadWithReport()
	if err != nil || cfg == nil {
		t.Fatalf("LoadWithReport: cfg=%v err=%v", cfg, err)
	}

	term := &clarifyKeyTerminal{}
	term.w, term.h = 100, 30
	engine := tui.NewTUI(term)
	if err := engine.Start(); err != nil {
		t.Fatalf("engine Start: %v", err)
	}
	t.Cleanup(engine.Stop)
	engine.RunLoops()

	chat := tui.NewChatViewport()
	inp := tui.NewEditor()
	engine.AddChild(chat)
	engine.AddChild(inp)
	inp.SetTUI(engine)
	engine.SetFocus(inp)

	subs := testSubsystems()
	subs.tuiEngine = engine
	subs.chat = chat
	subs.inputEditor = inp
	subs.cfg = cfg
	subs.loader = loader
	subs.cfgReport = rep
	return New(subs), engine, term, homeCfg, rep
}

func TestLoadConfigDiagnosticConsoleRouting(t *testing.T) {
	for _, tc := range []diagnosticRouteCase{
		{name: "TUI mode captures diagnostics", capture: true},
		{name: "non-TUI mode prints diagnostics", wantOutput: true},
	} {
		t.Run(tc.name, tc.run)
	}
}

// diagnosticRouteCase is one diagnostic sink mode: TUI capture vs plain console.
type diagnosticRouteCase struct {
	name       string
	capture    bool
	wantOutput bool
}

// newDiagnosticRouteLoader prepares a home config with a bad value and returns
// the cascade loader, optionally capturing diagnostics.
func newDiagnosticRouteLoader(t *testing.T, capture bool) *config.CascadeLoader {
	t.Helper()
	home := t.TempDir()
	internal.SetGoaHome(home)
	t.Cleanup(func() { internal.SetGoaHome("") })
	if err := os.MkdirAll(filepath.Join(home, ".goa"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".goa", "config.yaml"), []byte("execution:\n  activity_timeout: soon\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	loader := config.NewCascadeLoader(t.TempDir(), "", nil)
	if capture {
		loader.SetDiagnosticSink(func(config.Diagnostic) {})
	}
	return loader
}

// loadConfigCapturingStderr loads the config while capturing os.Stderr.
func loadConfigCapturingStderr(t *testing.T, loader *config.CascadeLoader) (*config.LoadReport, []byte) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = w
	_, report := LoadConfig(loader, t.TempDir())
	os.Stderr = stderr
	_ = w.Close()
	output, _ := io.ReadAll(r)
	_ = r.Close()
	return report, output
}

func (c diagnosticRouteCase) run(t *testing.T) {
	loader := newDiagnosticRouteLoader(t, c.capture)
	report, output := loadConfigCapturingStderr(t, loader)
	if !report.UsedDefaults || len(report.Diagnostics) == 0 {
		t.Fatalf("expected fallback diagnostic, got %+v", report)
	}
	if got := len(output) > 0; got != c.wantOutput {
		t.Fatalf("console output present = %v, want %v: %q", got, c.wantOutput, output)
	}
	if c.wantOutput && !strings.Contains(string(output), "Warning: ") {
		t.Fatalf("non-TUI output missing warning: %q", output)
	}
	if c.capture && report.Diagnostics[len(report.Diagnostics)-1].Severity != config.DiagnosticWarning {
		t.Fatalf("TUI report missing fallback warning: %+v", report.Diagnostics)
	}
}

func TestStaleCompressionWarningVisibleAndPersistentInFilmstrip(t *testing.T) {
	yamlText := "models:\n  - id: live\n    provider: p\n    model: live\ncontext_compression:\n  per_model:\n    ghost:\n      strategy: summarize\n"
	app, engine, _, _, rep := repairTestApp(t, yamlText)
	if len(rep.Diagnostics) != 1 || !strings.Contains(rep.Diagnostics[0].Message, `per_model "ghost"`) {
		t.Fatalf("startup diagnostics = %q, want stale ghost warning", rep.Diagnostics)
	}
	showStartupDiagnostics(rep, app.subs.chat)
	engine.RenderNow()
	frame := engine.AgentFrame().Dump()
	if !strings.Contains(frame, "ghost") || !strings.Contains(frame, "╭") || !strings.Contains(frame, "Warning") {
		t.Fatalf("stale override diagnostic missing or unboxed:\n%s", frame)
	}
	app.subs.chat.AddUserMessage("later message")
	engine.RenderNow()
	if !strings.Contains(engine.AgentFrame().Dump(), "ghost") {
		t.Fatal("stale override warning did not persist after later message")
	}
}

func TestStartupDiagnosticGroupingAndMultilineWrapping(t *testing.T) {
	app, engine, _, _, _ := repairTestApp(t, "execution:\n  activity_timeout: 2m\n")
	report := &config.LoadReport{Diagnostics: []config.Diagnostic{
		{Severity: config.DiagnosticWarning, Message: "first warning with enough text to wrap across multiple lines in a narrow terminal window because diagnostic messages must remain readable instead of overflowing the screen width"},
		{Severity: config.DiagnosticWarning, Message: "second warning"},
		{Severity: config.DiagnosticWarning, Message: "Warning: retained original body text"},
		{Severity: config.DiagnosticError, Message: "failed startup check"},
		{Severity: config.DiagnosticInfo, Message: "Informational detail"},
	}}
	showStartupDiagnostics(report, app.subs.chat)
	engine.RenderNow()
	frame := engine.AgentFrame().Dump()
	for _, want := range []string{"Info", "Warning", "Error", "• Informational detail", "• first warning", "• second warning", "• Warning: retained original body text", "• failed startup check", "╭", "╰"} {
		if !strings.Contains(frame, want) {
			t.Errorf("grouped diagnostic frame missing %q:\n%s", want, frame)
		}
	}
	if count := strings.Count(frame, "╭"); count != 3 {
		t.Errorf("boxed diagnostic groups = %d, want 3:\n%s", count, frame)
	}
}

func TestConfigDiagnosticVisibleInFilmstrip(t *testing.T) {
	app, engine, _, _, rep := repairTestApp(t, "{[}\n")
	if len(rep.Diagnostics) == 0 {
		t.Fatal("precondition: loader must capture config warning before TUI initialization")
	}
	showStartupDiagnostics(rep, app.subs.chat)
	engine.RenderNow()
	film := tui.NewFilmstrip()
	frame := engine.AgentFrame()
	film.Capture("startup_config_diagnostic", frame, "")
	t.Logf("startup filmstrip:\n%s", film.Render())
	if !strings.Contains(film.Render(), "ignoring invalid config") {
		t.Fatalf("startup diagnostic absent from filmstrip:\n%s", frame.Dump())
	}

	// Info bubbles remain in the chat model after another message is appended.
	app.subs.chat.AddUserMessage("later message")
	engine.RenderNow()
	film.Capture("startup_diagnostic_after_later_message", engine.AgentFrame(), "")
	if !strings.Contains(film.Render(), "ignoring invalid config") {
		t.Fatalf("startup diagnostic did not persist:\n%s", film.Render())
	}
}

// TestOfferConfigRepair_YesRewritesBrokenConfig drives the startup repair
// offer end to end: a garbage stall value forces the defaults fallback, the
// app announces it and offers the confirmed repair, and confirming rewrites
// the file (original backed up) so a restart loads the user's own config.
func TestOfferConfigRepair_YesRewritesBrokenConfig(t *testing.T) {
	app, engine, term, homeCfg, rep := repairTestApp(t, "execution:\n  activity_timeout: soon\n")
	if !rep.UsedDefaults {
		t.Fatalf("precondition: garbage stall value must force the defaults fallback, got %+v", rep)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		app.announceConfigIssues()
		app.offerConfigRepair()
	}()

	// The fallback announcement and the repair question both surface in the UI.
	waitForVisibleText(t, engine, "starting with the default configuration")
	waitForVisibleText(t, engine, repairOptionNo)
	term.sendKey("\r") // "Yes — write corrected values (backup kept)" is preselected

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("repair offer did not return after confirmation")
	}

	repaired, err := os.ReadFile(homeCfg)
	if err != nil {
		t.Fatalf("read repaired config: %v", err)
	}
	if strings.Contains(string(repaired), "soon") {
		t.Errorf("unparseable stall value must be removed, file now:\n%s", repaired)
	}
	backups, _ := filepath.Glob(homeCfg + ".bak-*")
	if len(backups) != 1 {
		t.Fatalf("backups = %v, want exactly one", backups)
	}
	orig, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if !strings.Contains(string(orig), "soon") {
		t.Errorf("backup must hold the original bytes, got:\n%s", orig)
	}
	// The repaired file must load cleanly.
	if _, err := config.NewCascadeLoader(filepath.Dir(filepath.Dir(homeCfg)), "", nil).Load(); err != nil {
		t.Errorf("repaired config must load: %v", err)
	}
	waitForVisibleText(t, engine, "the corrections are on disk now")
}

// TestOfferConfigRepair_NoLeavesFilesUntouched pins the consent requirement:
// declining (Esc) leaves every config file byte-identical and points the user
// at manual repair instead.
func TestOfferConfigRepair_NoLeavesFilesUntouched(t *testing.T) {
	app, engine, term, homeCfg, _ := repairTestApp(t, "execution:\n  activity_timeout: soon\n")

	done := make(chan struct{})
	go func() {
		defer close(done)
		app.announceConfigIssues()
		app.offerConfigRepair()
	}()

	waitForVisibleText(t, engine, repairOptionNo)
	term.sendKey("\x1b") // Esc cancels the selector

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("repair offer did not return after cancellation")
	}

	got, err := os.ReadFile(homeCfg)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(got), "soon") {
		t.Errorf("declined repair must not touch the file, got:\n%s", got)
	}
	backups, _ := filepath.Glob(homeCfg + ".bak-*")
	if len(backups) != 0 {
		t.Errorf("no backup must be created for a declined repair, got %v", backups)
	}
	waitForVisibleText(t, engine, "keeps applying the corrections in memory")
}

// TestOfferConfigRepair_HealOnlyReportOffersToPersist covers the
// never-converging heal: a home config whose warn lead sits exactly on the event
// stall (45s warn / 60s window) is corrected IN MEMORY only, so without an offer
// to write it back the very same "config healed" flash reappears on every start.
// The announcement must name the error and the correction, and accepting must
// persist it so the next load is clean.
func TestOfferConfigRepair_HealOnlyReportOffersToPersist(t *testing.T) {
	app, engine, term, homeCfg, rep := repairTestApp(t, "execution:\n  activity_timeout: 60s\n  activity_warn_after: 45s\n")
	if rep.UsedDefaults || len(rep.Dropped) != 0 {
		t.Fatalf("precondition: the contradictory pair must heal without a fallback, got %+v", rep)
	}
	if len(rep.Healed) != 1 {
		t.Fatalf("precondition: exactly one healed key expected, got %+v", rep.Healed)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		app.announceConfigIssues()
		app.offerConfigRepair()
	}()

	// The announcement names the offending value and the correction.
	waitForVisibleText(t, engine, "45s")
	waitForVisibleText(t, engine, "override dropped")
	waitForVisibleText(t, engine, repairOptionNo)
	term.sendKey("\r")

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("repair offer did not return after confirmation")
	}

	repaired, err := os.ReadFile(homeCfg)
	if err != nil {
		t.Fatalf("read repaired config: %v", err)
	}
	if strings.Contains(string(repaired), "activity_warn_after") {
		t.Errorf("the contradictory override must be dropped from the file, got:\n%s", repaired)
	}
	// Convergence: the next load must be silent, or the flash repeats forever.
	fresh := config.NewCascadeLoader(filepath.Dir(filepath.Dir(homeCfg)), "", nil)
	if _, rep2, err := fresh.LoadWithReport(); err != nil {
		t.Fatalf("repaired config must load: %v", err)
	} else if !rep2.Empty() {
		t.Errorf("accepted heal must converge to a clean report, got %+v", rep2)
	}
}

// TestAnnounceConfigIssues_CleanReportIsSilent verifies a clean load produces
// no announcements and no repair offer (the common path must stay quiet).
func TestAnnounceConfigIssues_CleanReportIsSilent(t *testing.T) {
	app, engine, _, homeCfg, rep := repairTestApp(t, "execution:\n  activity_timeout: 2m\n")
	if !rep.Empty() {
		t.Fatalf("precondition: clean config must yield an empty report, got %+v", rep)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		app.announceConfigIssues()
		app.offerConfigRepair()
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("clean report must not block on any offer")
	}

	engine.RenderNow()
	for _, l := range engine.AgentFrame().Visible {
		if strings.Contains(l, "Repair configuration files?") || strings.Contains(l, "default configuration") {
			t.Errorf("clean load must stay silent, but frame shows: %s", l)
		}
	}
	if _, err := os.Stat(homeCfg + ".bak-00000000-000000"); !os.IsNotExist(err) {
		t.Errorf("no backup must exist, stat err: %v", err)
	}
}
