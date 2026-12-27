// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"encoding/json"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/stretchr/testify/require"
)

// newTapModelRig builds an app + seeded chatTap whose live config carries the
// given models, so availableModelsForApp returns a real non-empty catalogue.
func newTapModelRig(t *testing.T) (*App, *chatTap, *chat.Projector, func(models []config.ModelConfig)) {
	t.Helper()
	dir := t.TempDir()
	subs := testSubsystems()
	subs.projectDir = dir
	am, store, _ := newChatTestAgentManager(t, dir)
	subs.agentMgr = am
	subs.sessionStore = store
	store.StartSessionWithID("model-mirror-s1")
	subs.registry = core.NewCommandRegistry()

	app := &App{subs: subs}
	setModels := func(models []config.ModelConfig) {
		cfg := subs.liveConfig().DeepCopy()
		cfg.Providers = []config.ProviderConfig{{ID: "p1", Name: "Provider One"}}
		cfg.Models = models
		cfg.ActiveProvider = "p1"
		cfg.ActiveModel = models[0].ID
		subs.cfg = cfg
		subs.cfgStore.Store(cfg)
	}
	setModels([]config.ModelConfig{
		{ID: "m1", Model: "m1", Name: "Model One", ProviderID: "p1"},
		{ID: "m2", Model: "m2", Name: "Model Two", ProviderID: "p1"},
	})

	proj := chat.NewProjector(newChatFixedClock())
	tap := newChatTap(app, chatSyncRunner{}, proj, newChatFixedClock())
	t.Cleanup(tap.close)
	app.chatTap = tap
	seedNoTicker(t, tap)
	return app, tap, proj, setModels
}

// TestChatTapSeedModelChangedCarriesAvailableModels proves the seed model.changed
// op carries the full configured model list: the projector fills AvailableModels
// from that op alone (nothing else seeds it before a rotation).
func TestChatTapSeedModelChangedCarriesAvailableModels(t *testing.T) {
	_, tap, proj, _ := newTapModelRig(t)
	require.NotEmpty(t, tap.lastAvailableModels, "tap records the seeded catalogue")

	snap := proj.Snapshot()
	require.Len(t, snap.AvailableModels, 2)
	var got []string
	for _, m := range snap.AvailableModels {
		got = append(got, m.Model)
	}
	require.Equal(t, []string{"m1", "m2"}, got)
}

// TestChatTapDiffEmitsModelChangedWhenCatalogueChanges proves the incremental
// diff emits model.changed with available_models when only the catalogue moves.
func TestChatTapDiffEmitsModelChangedWhenCatalogueChanges(t *testing.T) {
	app, tap, proj, setModels := newTapModelRig(t)
	require.Len(t, proj.Snapshot().AvailableModels, 2)

	// Same active model, longer catalogue: the diff must still emit.
	setModels([]config.ModelConfig{
		{ID: "m1", Model: "m1", Name: "Model One", ProviderID: "p1"},
		{ID: "m2", Model: "m2", Name: "Model Two", ProviderID: "p1"},
		{ID: "m3", Model: "m3", Name: "Model Three", ProviderID: "p1"},
	})
	seqBefore := proj.CutSeq()
	tap.flushOnLoop()
	require.Greater(t, proj.CutSeq(), seqBefore, "catalogue change must emit ops")

	snap := proj.Snapshot()
	require.Equal(t, "m1", snap.Model.Model, "active model unchanged")
	require.Len(t, snap.AvailableModels, 3)
	require.Equal(t, []string{"m1", "m2", "m3"}, []string{
		snap.AvailableModels[0].Model, snap.AvailableModels[1].Model, snap.AvailableModels[2].Model,
	})
	require.Equal(t, "Model Three", snap.AvailableModels[2].Label)
	require.Equal(t, "p1", snap.AvailableModels[2].Provider)

	// A second flush with the same catalogue emits no model.changed op.
	st := buildStatusView(app)
	mv := modelViewForApp(app.subs)
	modeW, autoW := modeAndAutonomyForApp(app.subs)
	ops := tap.buildMirrorOps(st, mv, availableModelsForApp(app.subs), modeW, autoW, toolOptionsForApp(app.subs))
	for _, op := range ops {
		require.NotEqual(t, chat.OpModelChanged, op.Op, "unchanged catalogue must not re-emit model.changed")
	}
}

// TestModelChangedOpDataCarriesCatalogue pins the op payload shape.
func TestModelChangedOpDataCarriesCatalogue(t *testing.T) {
	avail := []chat.ModelOption{
		{Provider: "p1", Model: "m1", Label: "Model One"},
		{Provider: "p1", Model: "m2", Label: "Model Two"},
	}
	raw, err := json.Marshal(modelChangedOpData(chat.ModelView{Provider: "p1", Model: "m1"}, avail))
	require.NoError(t, err)
	var dec struct {
		Model           chat.ModelView     `json:"model"`
		ThinkingLevels  []string           `json:"thinking_levels"`
		AvailableModels []chat.ModelOption `json:"available_models"`
	}
	require.NoError(t, json.Unmarshal(raw, &dec))
	require.Equal(t, "m1", dec.Model.Model)
	require.Equal(t, []string{"m1", "m2"}, []string{dec.AvailableModels[0].Model, dec.AvailableModels[1].Model})
}
