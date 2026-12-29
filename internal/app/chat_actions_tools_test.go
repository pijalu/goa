// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tools"
	"github.com/stretchr/testify/require"
)

func toolBool(b bool) *bool { return &b }

// toolOptByName returns the catalogue row for name or fails the test.
func toolOptByName(t *testing.T, opts []chat.ToolOption, name string) chat.ToolOption {
	t.Helper()
	for _, o := range opts {
		if o.Name == name {
			return o
		}
	}
	t.Fatalf("tool %q missing from projected catalogue: %v", name, toolNames(opts))
	return chat.ToolOption{}
}

func toolNames(opts []chat.ToolOption) []string {
	out := make([]string, 0, len(opts))
	for _, o := range opts {
		out = append(out, o.Name)
	}
	return out
}

// toolsChangedPayloads decodes every tools.changed op in ops.
func toolsChangedPayloads(t *testing.T, ops []chat.Op) [][]chat.ToolOption {
	t.Helper()
	var out [][]chat.ToolOption
	for _, op := range ops {
		if op.Op != chat.OpToolsChanged {
			continue
		}
		var d struct {
			Tools []chat.ToolOption `json:"tools"`
		}
		require.NoError(t, json.Unmarshal(op.Data, &d), "tools.changed payload must decode")
		out = append(out, d.Tools)
	}
	return out
}

// drainToolStream emits a barrier notice and consumes every op a client stream
// received up to it, returning those ops.
func drainToolStream(t *testing.T, proj *chat.Projector, marker string, streams ...*chatSSEStream) [][]chat.Op {
	t.Helper()
	emitSSEBarrier(t, proj, marker)
	out := make([][]chat.Op, 0, len(streams))
	for _, st := range streams {
		out = append(out, sseOpsUntilNotice(t, st, marker))
	}
	return out
}

// TestToolOptionsForAppCatalogProjection pins the read-side projection onto the
// shared catalog: canonical order, catalog descriptions, humanized labels, and
// the three-state semantics (configured enabled / live available / reasons).
func TestToolOptionsForAppCatalogProjection(t *testing.T) {
	subs := testSubsystems()
	subs.projectDir = t.TempDir()
	subs.toolRegistry = tools.NewToolRegistry()
	subs.toolRegistry.Register(&mockTool{name: "goal"})
	subs.toolRegistry.Register(&mockTool{name: "mcp"})
	subs.cfg.Tools.Enabled.Agent = true // enabled but absent from the registry
	subs.cfg.Tools.Enabled.Todo = true  // enabled but absent from the registry
	subs.cfg.Tools.Enabled.Goal = true  // enabled and registered

	opts := toolOptionsForApp(subs)
	catalog := tools.ConfigurableTools()
	require.Len(t, opts, len(catalog), "one row per configurable tool")
	require.Equal(t, len(catalog), 22, "catalog size pin")

	for i, ct := range catalog {
		require.Equal(t, ct.Name, opts[i].Name, "catalog order preserved at %d", i)
		require.Equal(t, ct.Description, opts[i].Description, "description comes from the catalog for %s", ct.Name)
		require.NotEmpty(t, opts[i].Label, "label derived for %s", ct.Name)
	}

	// Config-driven enabled state (zero config: only the opt-out default and the
	// *bool default are on).
	ask := toolOptByName(t, opts, "ask_user_question")
	require.True(t, ask.Enabled, "ask_user_question defaults on")
	require.False(t, ask.Available, "unregistered tool is not available")
	require.True(t, ask.RestartRequired, "enabled+absent+no gate means restart required")
	require.Empty(t, ask.GateReason)

	gen := toolOptByName(t, opts, "generate_image")
	require.True(t, gen.Enabled, "generate_image defaults on via *bool nil default")
	require.False(t, gen.Available, "no image provider registered")
	require.NotEmpty(t, gen.GateReason, "enabled gated tool must carry its gate reason")
	require.False(t, gen.RestartRequired, "a gated tool is never restart-required")

	goal := toolOptByName(t, opts, "goal")
	require.True(t, goal.Enabled)
	require.True(t, goal.Available, "registered family is available")
	require.False(t, goal.RestartRequired)

	agent := toolOptByName(t, opts, "agent")
	require.True(t, agent.Enabled, "explicit config flag")
	require.False(t, agent.Available)
	require.True(t, agent.RestartRequired)
	require.Empty(t, agent.GateReason)

	verify := toolOptByName(t, opts, "verify")
	require.False(t, verify.Enabled)
	require.False(t, verify.RestartRequired, "a disabled tool is never restart-required")

	// Registered-but-disabled is available (registry truth), not enabled.
	subs.cfg.Tools.Enabled.Agent = false
	opts = toolOptionsForApp(subs)
	agent = toolOptByName(t, opts, "agent")
	require.False(t, agent.Enabled)
	require.False(t, agent.Available)

	// A tool registered while disabled still reports available.
	subs.toolRegistry.Register(&mockTool{name: "verify"})
	opts = toolOptionsForApp(subs)
	verify = toolOptByName(t, opts, "verify")
	require.False(t, verify.Enabled)
	require.True(t, verify.Available, "registry availability is independent of the switch")
}

// TestToolLabelHumanizesCatalogNames pins the presentation labels.
func TestToolLabelHumanizesCatalogNames(t *testing.T) {
	table := []struct{ name, want string }{
		{"agent", "Agent"},
		{"agent_swarm", "Agent Swarm"},
		{"ask_user_question", "Ask User Question"},
		{"bg_exec", "BG Exec"},
		{"generate_image", "Generate Image"},
		{"goa", "Goa"},
		{"lsp", "LSP"},
		{"mcp", "MCP"},
		{"run_code", "Run Code"},
		{"smartsearch", "Smartsearch"},
		{"ssh_bash", "SSH Bash"},
		{"todo_list", "Todo List"},
		{"webfetch", "Webfetch"},
	}
	for _, tc := range table {
		require.Equal(t, tc.want, toolLabel(tc.name), "toolLabel(%q)", tc.name)
	}
}

// TestModelViewDoesNotGuessToolCapability pins that the model view no longer
// carries an invented `tools: true` capability: the authoritative inventory is
// the catalogue snapshot, and an unknown capability must stay unknown.
func TestModelViewDoesNotGuessToolCapability(t *testing.T) {
	subs := testSubsystems()
	subs.projectDir = t.TempDir()
	subs.toolRegistry = tools.NewToolRegistry()

	mv := modelViewForApp(subs)
	b, err := json.Marshal(mv)
	require.NoError(t, err)
	require.NotContains(t, string(b), `"tools"`, "model view must not guess tool support: %s", string(b))

	for i, opt := range availableModelsForApp(subs) {
		ob, err := json.Marshal(opt)
		require.NoError(t, err)
		require.NotContains(t, string(ob), `"tools"`, "model option %d must not guess tool support: %s", i, string(ob))
	}
}

// TestChatActionsSetToolValidation covers the rejection paths: they must fail
// before anything reaches commandLoop, leaving config and ops untouched.
func TestChatActionsSetToolValidation(t *testing.T) {
	table := []struct {
		name    string
		req     chat.ToolSetRequest
		wantMsg string
	}{
		{"unknown name", chat.ToolSetRequest{Name: "not_a_tool", Enabled: toolBool(true)}, "unknown tool"},
		{"registry-only name", chat.ToolSetRequest{Name: "bash", Enabled: toolBool(true)}, "unknown tool"},
		{"empty name", chat.ToolSetRequest{Name: "", Enabled: toolBool(true)}, "unknown tool"},
		{"missing enabled", chat.ToolSetRequest{Name: "verify"}, "enabled is required"},
	}
	for _, tc := range table {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			app, rt := newConfigActionsRig(t)
			seqBefore := rt.proj.CutSeq()
			flagBefore := app.subs.cfg.Tools.Enabled.Verify

			err := rt.actions.SetTool(ctxWithResultSink(), tc.req)
			assertActionErr(t, err, "validation_error", 400)
			require.Equal(t, tc.wantMsg, chat.MapError(err).Message)

			require.Equal(t, seqBefore, rt.proj.CutSeq(), "invalid tool.set must emit nothing")
			require.Equal(t, flagBefore, app.subs.cfg.Tools.Enabled.Verify, "invalid tool.set must not touch config")
			require.Equal(t, []string{}, toolNames(rt.proj.Snapshot().Tools), "invalid tool.set must not touch the catalogue")
		})
	}
}

// TestChatActionsSetToolOutcomes drives every wire outcome through the real
// commandLoop and asserts the ack payload plus the single authoritative
// tools.changed op per accepted request.
func TestChatActionsSetToolOutcomes(t *testing.T) {

	t.Run("unchanged", func(t *testing.T) {
		app, rt := newConfigActionsRig(t)
		ts := newChatSSEServer(t, rt.chatServer())
		st := openChatSSEStream(t, ts, validChatTestCID(301))
		drainToolStream(t, rt.proj, "tools-unchanged-baseline", st)
		seqBefore := rt.proj.CutSeq()

		ctx := ctxWithResultSink()
		require.NoError(t, rt.actions.SetTool(ctx, chat.ToolSetRequest{Name: "todo_list", Enabled: toolBool(false)}))
		res := actionResultMap(t, ctx)
		require.Equal(t, "todo_list", res["name"])
		require.Equal(t, false, res["enabled"])
		require.Equal(t, false, res["available"])
		require.Equal(t, "unchanged", res["outcome"])
		require.Equal(t, commands.ToolToggleMessage("todo_list", false, commands.ToolToggleUnchanged), res["message"])
		_, hasGate := res["gate_reason"]
		require.False(t, hasGate, "non-gated tool must not carry a gate reason")

		// Exactly one tools.changed with the complete authoritative catalogue.
		require.Greater(t, rt.proj.CutSeq(), seqBefore, "accepted toggle publishes the catalogue")
		ops := drainToolStream(t, rt.proj, "tools-unchanged-after", st)[0]
		payloads := toolsChangedPayloads(t, ops)
		require.Len(t, payloads, 1, "exactly one tools.changed per accepted tool.set")
		want := toolOptionsForApp(app.subs)
		require.Equal(t, want, payloads[0], "tools.changed must carry the complete catalogue")
		require.Equal(t, want, rt.proj.Snapshot().Tools, "projector state mirrors the emitted catalogue")
	})

	t.Run("applied builds exactly one live instance", func(t *testing.T) {
		app, rt := newConfigActionsRig(t)
		app.subs.toolRegistry = tools.NewToolRegistry()
		ts := newChatSSEServer(t, rt.chatServer())
		st := openChatSSEStream(t, ts, validChatTestCID(302))
		drainToolStream(t, rt.proj, "tools-applied-baseline", st)

		ctx := ctxWithResultSink()
		require.NoError(t, rt.actions.SetTool(ctx, chat.ToolSetRequest{Name: "verify", Enabled: toolBool(true)}))
		res := actionResultMap(t, ctx)
		require.Equal(t, "verify", res["name"])
		require.Equal(t, true, res["enabled"])
		require.Equal(t, true, res["available"], "the live registry now holds the tool")
		require.Equal(t, "applied", res["outcome"])
		require.Equal(t, commands.ToolToggleMessage("verify", true, commands.ToolToggleApplied), res["message"])

		require.True(t, app.subs.cfg.Tools.Enabled.Verify, "config flag flipped")
		live, ok := app.subs.toolRegistry.Get("verify")
		require.True(t, ok, "tool registered at runtime")

		ops := drainToolStream(t, rt.proj, "tools-applied-after", st)[0]
		require.Len(t, toolsChangedPayloads(t, ops), 1, "exactly one tools.changed per accepted tool.set")
		opt := toolOptByName(t, rt.proj.Snapshot().Tools, "verify")
		require.True(t, opt.Enabled)
		require.True(t, opt.Available)
		require.False(t, opt.RestartRequired)

		// Re-enabling an already-live tool reconciles but never builds a second
		// instance (exactly one live application).
		ctx2 := ctxWithResultSink()
		require.NoError(t, rt.actions.SetTool(ctx2, chat.ToolSetRequest{Name: "verify", Enabled: toolBool(true)}))
		again, ok := app.subs.toolRegistry.Get("verify")
		require.True(t, ok)
		require.Same(t, live, again, "re-enable must reuse the live instance instead of constructing a second one")
		require.Equal(t, "applied", actionResultMap(t, ctx2)["outcome"], "reconcile reports applied, not unchanged")
	})

	t.Run("restart_required", func(t *testing.T) {
		app, rt := newConfigActionsRig(t)
		app.subs.toolRegistry = tools.NewToolRegistry()
		app.subs.goaTool = nil // runtime factory cannot construct it
		ts := newChatSSEServer(t, rt.chatServer())
		st := openChatSSEStream(t, ts, validChatTestCID(303))
		drainToolStream(t, rt.proj, "tools-restart-baseline", st)

		ctx := ctxWithResultSink()
		require.NoError(t, rt.actions.SetTool(ctx, chat.ToolSetRequest{Name: "goa", Enabled: toolBool(true)}))
		res := actionResultMap(t, ctx)
		require.Equal(t, "goa", res["name"])
		require.Equal(t, true, res["enabled"], "the flag is on even when only a restart can register it")
		require.Equal(t, false, res["available"])
		require.Equal(t, "restart_required", res["outcome"])
		require.Equal(t, commands.ToolRestartMessage("goa"), res["message"])
		require.True(t, app.subs.cfg.Tools.Enabled.Goa)
		_, ok := app.subs.toolRegistry.Get("goa")
		require.False(t, ok, "restart-required tool must not be faked into the registry")

		ops := drainToolStream(t, rt.proj, "tools-restart-after", st)[0]
		payloads := toolsChangedPayloads(t, ops)
		require.Len(t, payloads, 1)
		opt := toolOptByName(t, payloads[0], "goa")
		require.True(t, opt.Enabled)
		require.False(t, opt.Available)
		require.True(t, opt.RestartRequired)
		require.Empty(t, opt.GateReason)
	})

	t.Run("enabled but gated reports the gate reason", func(t *testing.T) {
		app, rt := newConfigActionsRig(t)
		app.subs.toolRegistry = tools.NewToolRegistry()
		reason := makeToolGateReason(app.subs)("generate_image")
		require.NotEmpty(t, reason, "test rig must have a closed image generation gate")

		ts := newChatSSEServer(t, rt.chatServer())
		st := openChatSSEStream(t, ts, validChatTestCID(304))
		drainToolStream(t, rt.proj, "tools-gated-baseline", st)

		ctx := ctxWithResultSink()
		require.NoError(t, rt.actions.SetTool(ctx, chat.ToolSetRequest{Name: "generate_image", Enabled: toolBool(true)}))
		res := actionResultMap(t, ctx)
		require.Equal(t, "generate_image", res["name"])
		require.Equal(t, true, res["enabled"])
		require.Equal(t, false, res["available"])
		require.Equal(t, "applied", res["outcome"], "a gated switch is applied, never restart_required")
		require.Equal(t, reason, res["gate_reason"])
		require.Equal(t,
			fmt.Sprintf("Tool generate_image is switched on but cannot be offered: %s", reason),
			res["message"], "gate wording comes from the shared primitive")

		ops := drainToolStream(t, rt.proj, "tools-gated-after", st)[0]
		payloads := toolsChangedPayloads(t, ops)
		require.Len(t, payloads, 1)
		opt := toolOptByName(t, payloads[0], "generate_image")
		require.True(t, opt.Enabled)
		require.False(t, opt.Available)
		require.Equal(t, reason, opt.GateReason)
		require.False(t, opt.RestartRequired, "gated tool is never restart-required")
	})
}

// TestChatActionsSetToolPersistenceFailure proves a failed save surfaces the
// long-standing config wording and leaves no catalogue/op behind.
func TestChatActionsSetToolPersistenceFailure(t *testing.T) {
	app, rt := newConfigActionsRig(t)

	// A regular file where the project config directory must be makes
	// SaveProjectField fail deterministically.
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".goa"), []byte("not a directory"), 0o600))
	app.subs.projectDir = dir
	app.subs.loader = config.NewCascadeLoader(dir, "", nil)
	app.subs.toolRegistry = tools.NewToolRegistry()

	ts := newChatSSEServer(t, rt.chatServer())
	st := openChatSSEStream(t, ts, validChatTestCID(305))
	drainToolStream(t, rt.proj, "tools-savefail-baseline", st)
	seqBefore := rt.proj.CutSeq()

	err := rt.actions.SetTool(ctxWithResultSink(), chat.ToolSetRequest{Name: "verify", Enabled: toolBool(true)})
	assertActionErr(t, err, "internal_error", 500)
	require.Contains(t, chat.MapError(err).Message, "Failed to save config:", "save failure keeps the config-surface wording")

	require.Equal(t, seqBefore, rt.proj.CutSeq(), "failed save must not publish a catalogue change")
	_, ok := app.subs.toolRegistry.Get("verify")
	require.False(t, ok, "failed save must not register the tool")

	ops := drainToolStream(t, rt.proj, "tools-savefail-after", st)[0]
	require.Empty(t, toolsChangedPayloads(t, ops), "failed save must emit no tools.changed")
}

// TestChatActionsSetToolConvergesAcrossClients covers the multi-tab contract:
// one accepted tool.set publishes exactly one authoritative catalogue that both
// connected clients (and any later snapshot reader) converge on.
func TestChatActionsSetToolConvergesAcrossClients(t *testing.T) {
	app, rt := newConfigActionsRig(t)
	app.subs.toolRegistry = tools.NewToolRegistry()
	ts := newChatSSEServer(t, rt.chatServer())
	cidA := validChatTestCID(306)
	cidB := validChatTestCID(307)
	stA := openChatSSEStream(t, ts, cidA)
	stB := openChatSSEStream(t, ts, cidB)
	drainToolStream(t, rt.proj, "tools-converge-baseline", stA, stB)

	ctx := chat.WithActionResultSink(chat.WithBrokerCaller(t.Context(),
		chat.BrokerCaller{ClientID: cidA, IsDriver: true}))
	require.NoError(t, rt.actions.SetTool(ctx, chat.ToolSetRequest{Name: "verify", Enabled: toolBool(true)}))
	require.Equal(t, "applied", actionResultMap(t, ctx)["outcome"])

	got := drainToolStream(t, rt.proj, "tools-converge-after", stA, stB)
	want := toolOptionsForApp(app.subs)
	for i, ops := range got {
		payloads := toolsChangedPayloads(t, ops)
		require.Len(t, payloads, 1, "client %d must receive exactly one tools.changed", i)
		require.Equal(t, want, payloads[0], "client %d must receive the complete authoritative catalogue", i)
	}

	// A tab joining afterwards reads the same catalogue from its snapshot.
	require.Equal(t, want, rt.proj.Snapshot().Tools, "snapshot carries the converged catalogue")
	opt := toolOptByName(t, rt.proj.Snapshot().Tools, "verify")
	require.True(t, opt.Enabled)
	require.True(t, opt.Available)
}

// TestChatTapSeedsAndDiffsToolsCatalog proves out-of-band tool changes (TUI
// /tools, /config → Tools, config reload) reach chat clients once through the
// tap mirror diff, and that an unchanged config emits nothing.
func TestChatTapSeedsAndDiffsToolsCatalog(t *testing.T) {
	app, rt := newConfigActionsRig(t)
	app.subs.toolRegistry = tools.NewToolRegistry()
	wantSeed := toolOptionsForApp(app.subs)

	rt.runner.ApplySync(func() {
		require.NoError(t, rt.tap.seedFullOnLoop())
	})
	require.True(t, rt.tap.active, "seedFullOnLoop activates the tap")
	require.Equal(t, wantSeed, rt.proj.Snapshot().Tools, "seed publishes the catalogue")
	require.Equal(t, wantSeed, rt.tap.lastTools, "seed records the mirrored baseline")

	ts := newChatSSEServer(t, rt.chatServer())
	st := openChatSSEStream(t, ts, validChatTestCID(308))
	drainToolStream(t, rt.proj, "tools-mirror-baseline", st)

	// Out-of-band TUI toggle (no chat action involved), then the command boundary
	// flush scans the catalogue and publishes the difference exactly once.
	rt.runner.ApplySync(func() {
		cmdCtx := coreContextForCommand(app.subs, app)
		_, err := commands.ApplyToolToggle(cmdCtx, "verify", true)
		require.NoError(t, err)
		rt.tap.afterCommandBoundary()
	})
	ops := drainToolStream(t, rt.proj, "tools-mirror-after-apply", st)[0]
	payloads := toolsChangedPayloads(t, ops)
	require.Len(t, payloads, 1, "out-of-band toggle must publish tools.changed exactly once")
	want := toolOptionsForApp(app.subs)
	require.Equal(t, want, payloads[0])
	require.True(t, toolOptByName(t, want, "verify").Enabled)

	// Nothing changed in between: the next boundary flush stays silent.
	rt.runner.ApplySync(func() { rt.tap.afterCommandBoundary() })
	ops = drainToolStream(t, rt.proj, "tools-mirror-after-idle", st)[0]
	require.Empty(t, toolsChangedPayloads(t, ops), "an unchanged catalogue must not re-emit tools.changed")
}

// TestChatTapRotationSeedCarriesToolsCatalog proves a session rotation seeds
// the catalogue into the new epoch's snapshot state.
func TestChatTapRotationSeedCarriesToolsCatalog(t *testing.T) {
	app, rt := newConfigActionsRig(t)
	app.subs.toolRegistry = tools.NewToolRegistry()
	app.subs.toolRegistry.Register(&mockTool{name: "verify"})
	app.subs.cfg.Tools.Enabled.Verify = true

	var seed chat.RotationSeed
	rt.runner.ApplySync(func() {
		require.NoError(t, rt.tap.seedFullOnLoop())
		seed = rt.tap.rotationSeedOnLoop()
	})
	require.Equal(t, toolOptionsForApp(app.subs), seed.Tools, "rotation seed must carry the catalogue")
	opt := toolOptByName(t, seed.Tools, "verify")
	require.True(t, opt.Enabled)
	require.True(t, opt.Available)
}
