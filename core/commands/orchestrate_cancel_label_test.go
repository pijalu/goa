// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/event"
)

// TestEmitOrchestrationCancelled_LabelsWithoutCrashReason verifies user-stop
// lifecycle lines read `cancelled` cleanly (no error/context-canceled suffix
// and no `finished with errors` banner).
func TestEmitOrchestrationCancelled_LabelsWithoutCrashReason(t *testing.T) {
	bus := event.MakeBus(8, 8, 64, 8)
	ctx := core.Context{EventBus: bus}

	emitAgentFinished(ctx, orchestrator.Event{
		Type:    orchestrator.EventAgentFinished,
		Role:    "executor",
		Payload: map[string]any{"outcome": "cancelled", "reason": "stopped by user", "error": "context canceled"},
	})
	got := drainInterAgent(bus)
	if len(got) != 1 {
		t.Fatalf("expected 1 cancelled marker, got %d", len(got))
	}
	if got[0].Content != "■ executor cancelled" {
		t.Fatalf("cancelled marker = %q, want %q", got[0].Content, "■ executor cancelled")
	}
	if strings.Contains(got[0].Content, "crashed") {
		t.Fatal("cancelled marker must not say crashed")
	}
}
