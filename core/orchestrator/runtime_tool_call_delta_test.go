// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

// TestRecordAgentToolCall_DeltasAreLiveOnly is the F6 regression test: the
// durable event log must contain ONE agent_tool_call record per tool call
// (the complete, non-delta call), never one record per streamed input chunk —
// a real hub run wrote 54 delta records for a single delegate call. Deltas
// still reach live subscribers so the TUI streams the input as it arrives.
func TestRecordAgentToolCall_DeltasAreLiveOnly(t *testing.T) {
	oCfg := config.OrchestratorConfig{
		Roles:    map[string]config.OrchestratorRole{"orchestrator": {Model: "m"}, "coder": {Model: "m"}},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	dir := t.TempDir()
	store := NewFileEventStore(dir, "run-1")
	rt, err := NewRuntime(oCfg, NewBoundedAgentPool(oCfg, nopFactory()), store, dir)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.runID = "run-1"

	live := rt.Subscribe()
	h := NewAgentHandle("coder-1", "coder", "m")
	for _, chunk := range []string{`{"role":"co`, `der","task":"`, `write"}`} {
		rt.RecordAgentToolCall(h, "delegate", chunk, "call-1", true)
	}
	rt.RecordAgentToolCall(h, "delegate", `{"role":"coder","task":"write"}`, "call-1", false)
	rt.Stop() // drains the durable sink

	assertDurableToolCalls(t, store)
	assertLiveToolCalls(t, live)
	_ = os.Remove(store.Path())
}

// assertDurableToolCalls: the event log holds exactly ONE agent_tool_call for
// the call — the complete, non-delta record with the full input.
func assertDurableToolCalls(t *testing.T, store *FileEventStore) {
	t.Helper()
	events, err := store.Replay()
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	var durable []Event
	for _, ev := range events {
		if ev.Type == EventAgentToolCall {
			durable = append(durable, ev)
		}
	}
	if len(durable) != 1 {
		t.Fatalf("durable agent_tool_call records = %d, want 1 (the complete call only):\n%+v", len(durable), durable)
	}
	if durable[0].Payload["is_delta"] != false {
		t.Errorf("durable record is_delta = %v, want false", durable[0].Payload["is_delta"])
	}
	if !strings.Contains(durable[0].Payload["input"].(string), `"task":"write"`) {
		t.Errorf("durable record should carry the complete input; got %v", durable[0].Payload["input"])
	}
}

// assertLiveToolCalls: live subscribers received the three deltas AND the
// final call, in order, so the TUI streams the input as it arrives.
func assertLiveToolCalls(t *testing.T, live <-chan Event) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	var got []Event
	for len(got) < 4 {
		select {
		case ev := <-live:
			if ev.Type == EventAgentToolCall {
				got = append(got, ev)
			}
		case <-deadline:
			t.Fatalf("live subscriber received %d tool-call events, want 4 (3 deltas + final)", len(got))
		}
	}
	for i := 0; i < 3; i++ {
		if got[i].Payload["is_delta"] != true {
			t.Errorf("live event %d should be a delta: %+v", i, got[i])
		}
	}
}
