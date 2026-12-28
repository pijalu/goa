package chat

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestProjectorPluginSegmentsChanged(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{opPayload(t, OpPluginSegmentsChanged, map[string]any{"segments": []PluginSegmentView{
		{ID: "quota", Text: "[5h:42%]", Priority: 10},
	}})})
	got := p.Snapshot().PluginSegments
	if len(got) != 1 || got[0].ID != "quota" || got[0].Text != "[5h:42%]" {
		t.Fatalf("plugin segments snapshot = %+v", got)
	}
	p.Emit([]Op{opPayload(t, OpPluginSegmentsChanged, map[string]any{"segments": []PluginSegmentView{}})})
	if got := p.Snapshot().PluginSegments; got == nil || len(got) != 0 {
		t.Fatalf("empty plugin segments = %#v, want non-nil empty", got)
	}
}

func TestProjectorMessageUpsertAndAppendOps(t *testing.T) {
	t.Run("upsert-order-hints", checkMessageUpsertOrdering)
	t.Run("append-utf16", checkMessageAppendUTF16)
	t.Run("remove-side-maps", checkMessageRemoveSideMaps)
}

func checkMessageUpsertOrdering(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{
		msgUpsertOp(t, ChatItem{ID: "10", Kind: "assistant"}, nil),
		msgUpsertOp(t, ChatItem{ID: "2", Kind: "assistant"}, nil),
		msgUpsertOp(t, ChatItem{ID: "1", Kind: "assistant"}, nil),
	})
	if got := itemIDs(p); !reflect.DeepEqual(got, []string{"1", "2", "10"}) {
		t.Fatalf("numeric ordering got %v", got)
	}
	hint0, hintBig, negHint := 0, 99, -1
	p.Emit([]Op{
		msgUpsertOp(t, ChatItem{ID: "50", Kind: "user"}, &hint0),
		msgUpsertOp(t, ChatItem{ID: "abc", Kind: "user"}, &hintBig),
		msgUpsertOp(t, ChatItem{ID: "3", Kind: "user"}, &negHint),
		msgUpsertOp(t, ChatItem{ID: "2", Kind: "assistant", Markdown: "replaced"}, &hint0),
		msgUpsertOp(t, ChatItem{ID: "", Kind: "user"}, nil),
		{Op: OpMessageUpsert, Data: json.RawMessage(`{bad`)},
	})
	want := []string{"3", "50", "1", "2", "10", "abc"}
	if got := itemIDs(p); !reflect.DeepEqual(got, want) {
		t.Fatalf("index hint order got %v, want %v", got, want)
	}
	if insertPositionForNewItem([]ChatItem{{ID: "5"}}, "bad-non-num", nil) != 1 {
		t.Fatal("non-numeric new ID must fall back to append position")
	}
}

func itemIDs(p *Projector) []string {
	items := p.DeepCopyViewModel().Items
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}

func checkMessageAppendUTF16(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{msgUpsertOp(t, ChatItem{ID: "1", Kind: "assistant", Markdown: "hi🙂", Thinking: "th"}, nil)})
	p.Emit([]Op{
		opPayload(t, OpMessageAppend, map[string]any{"item_id": "1", "from": 4, "text": "!"}),
		opPayload(t, OpMessageAppend, map[string]any{"item_id": "1", "field": "thinking", "from": 2, "text": "!"}),
		opPayload(t, OpMessageAppend, map[string]any{"item_id": "1", "field": "markdown", "from": 3, "text": "WRONG"}),
		opPayload(t, OpMessageAppend, map[string]any{"item_id": "missing", "from": 0, "text": "x"}),
		opPayload(t, OpMessageAppend, map[string]any{"item_id": "1", "from": -1, "text": "x"}),
		{Op: OpMessageAppend, Data: json.RawMessage(`{"item_id":`)},
	})
	it1 := p.DeepCopyViewModel().Items[0]
	if it1.Markdown != "hi🙂!" || it1.Thinking != "th!" {
		t.Fatalf("message.append result Markdown=%q Thinking=%q", it1.Markdown, it1.Thinking)
	}
}

func checkMessageRemoveSideMaps(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{toolUpsertOp(t, "6", ToolItem{ToolCallID: "tc6", Name: "sh", Output: "full-6"})})
	p.Emit([]Op{
		opPayload(t, OpMessageRemove, map[string]any{"item_ids": []string{"6"}}),
		opPayload(t, OpMessageRemove, map[string]any{"item_ids": []string{}}),
		{Op: OpMessageRemove, Data: json.RawMessage(`bad`)},
	})
	if _, ok := p.FullToolOutput("6"); ok || len(p.DeepCopyViewModel().Items) != 0 {
		t.Fatal("message.remove did not drop tool item and side maps")
	}
	p.Emit([]Op{opPayload(t, OpHistoryReset, map[string]any{
		"items": []ChatItem{{ID: "77", Kind: "user"}}, "oldest_cursor": "cur",
	})})
	p.Emit([]Op{{Op: OpHistoryReset, Data: json.RawMessage(`{bad`)}})
	if p.DeepCopyViewModel().Items[0].ID != "77" {
		t.Fatal("Emit history.reset unit path failed")
	}
}

func TestProjectorToolUpsertAndAppendOps(t *testing.T) {
	fc := newFakeClock()
	p := NewProjector(fc)
	p.Emit([]Op{msgUpsertOp(t, ChatItem{ID: "5", Kind: "system", Markdown: "convert me"}, nil)})
	fc.Advance(time.Second)
	p.Emit([]Op{
		toolUpsertOp(t, "5", ToolItem{ToolCallID: "call-1", Name: "sh", Args: "{\"a\":", Output: "ab", Status: "running"}),
		toolUpsertOp(t, "6", ToolItem{ToolCallID: "call-2", Name: "sh2", Output: "x"}),
	})
	items := p.DeepCopyViewModel().Items
	if items[0].Kind != "tool" || items[0].Tool == nil || items[0].Markdown != "convert me" {
		t.Fatalf("tool.upsert on existing item failed: %+v", items[0])
	}
	if items[1].CreatedAtMS != fc.Now().UnixMilli() {
		t.Fatalf("new tool CreatedAtMS = %d, want %d", items[1].CreatedAtMS, fc.Now().UnixMilli())
	}

	p.Emit([]Op{
		toolAppendOp(t, "call-1", "args", 5, "1}"),
		toolAppendOp(t, "call-1", "output", 2, "cd"),
		toolAppendOp(t, "call-1", "output", 99, "MISMATCH"),
		toolAppendOp(t, "call-1", "other", 0, "ignored"),
		toolAppendOp(t, "unknown-call", "output", 0, "ignored"),
		toolAppendOp(t, "call-1", "output", -1, "ignored"),
	})
	t5 := p.DeepCopyViewModel().Items[0].Tool
	if t5.Args != `{"a":1}` || t5.Output != "abcd" {
		t.Fatalf("tool.append mirror mismatch: Args=%q Output=%q", t5.Args, t5.Output)
	}
	if full, ok := p.FullToolOutput("5"); !ok || full != "abcd" {
		t.Fatalf("toolFullOutput after tool.append = %q ok=%v", full, ok)
	}

	t.Run("call-id-reindex-and-latch", func(t *testing.T) { checkToolReindexAndLatch(t, p) })
}

func checkToolReindexAndLatch(t *testing.T, p *Projector) {
	t.Helper()
	p.Emit([]Op{toolUpsertOp(t, "5", ToolItem{ToolCallID: "call-1b", Name: "sh", Output: "abcd"})})
	p.Emit([]Op{toolAppendOp(t, "call-1", "output", 4, "STALE")})
	if got := p.DeepCopyViewModel().Items[0].Tool.Output; got != "abcd" {
		t.Fatalf("stale tool_call_id mapping still active: %q", got)
	}
	p.Emit([]Op{toolUpsertOp(t, "7", ToolItem{ToolCallID: "tc7", Name: "sh", Output: "short", OutputTruncated: true})})
	p.Emit([]Op{toolAppendOp(t, "tc7", "output", 5, "MORE")})
	for _, it := range p.DeepCopyViewModel().Items {
		if it.ID == "7" && it.Tool.Output != "short" {
			t.Fatalf("latched tool inline output changed on tool.append: %q", it.Tool.Output)
		}
	}
	p.EmitWithToolOutputs([]Op{toolAppendOp(t, "tc7", "output", 5, "MORE")}, map[string]string{"7": "shortMORE"})
	if got, _ := p.FullToolOutput("7"); got != "shortMORE" {
		t.Fatalf("latched FullToolOutput from fullOutputs = %q, want shortMORE", got)
	}
	p.Emit([]Op{toolUpsertOp(t, "", ToolItem{})})
	p.Emit([]Op{opPayload(t, OpToolUpsert, map[string]any{"item_id": "5", "tool": nil})})
}

func TestProjectorTurnLifecycleOps(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{
		opPayload(t, OpTurnStarted, map[string]any{"turn_id": "T1"}),
		msgUpsertOp(t, ChatItem{ID: "1", Kind: "assistant", TurnID: "T1", Streaming: true}, nil),
		msgUpsertOp(t, ChatItem{ID: "2", Kind: "tool", TurnID: "T1", Streaming: true, Tool: &ToolItem{ToolCallID: "tc", Status: "running", Output: "o"}}, nil),
		msgUpsertOp(t, ChatItem{ID: "3", Kind: "assistant", TurnID: "T0", Streaming: true}, nil),
	})
	if !p.Snapshot().Status.Busy || p.Snapshot().Status.Stopping {
		t.Fatal("turn.started mirror failed")
	}
	p.Emit([]Op{opPayload(t, OpTurnFinished, map[string]any{"turn_id": "T1", "status": "cancelled"})})
	items := p.Snapshot().Items
	if p.Snapshot().Status.Busy || items[0].Streaming || items[1].Streaming || items[1].Tool.Status != "cancelled" {
		t.Fatalf("turn.finished cancelled mirror wrong: busy=%v items=%+v", p.Snapshot().Status.Busy, items)
	}
	if !items[2].Streaming {
		t.Fatal("non-matching turn item streaming should remain untouched")
	}
	p.Emit([]Op{opPayload(t, OpTurnFinished, map[string]any{"turn_id": "", "status": "error", "error_text": "boom"})})
	if st := p.Snapshot(); st.Items[2].Streaming || st.Status.Notice != "boom" {
		t.Fatalf("turn_id='' / error turn.finished wrong: streaming=%v notice=%q", st.Items[2].Streaming, st.Status.Notice)
	}
	p.Emit([]Op{opPayload(t, OpTurnFinished, map[string]any{"turn_id": "T-other", "status": "error"})})
}

func TestProjectorGoalAndOrchestrationOps(t *testing.T) {
	t.Run("goals", checkGoalUpsertMirror)
	t.Run("orchestration", checkOrchestrationUpsertMirror)
	t.Run("steer targets", checkSteerTargetsChangedMirror)
}

func checkGoalUpsertMirror(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{
		goalUpsertOp(t, GoalCard{GoalID: "g-b", Status: "active", UpdatedAtMS: 100, Todos: []GoalTodoItem{{Title: "b"}}}),
		goalUpsertOp(t, GoalCard{GoalID: "g-a", Status: "paused", UpdatedAtMS: 100}),
		goalUpsertOp(t, GoalCard{GoalID: "", Status: "active"}),
		opPayload(t, OpGoalUpsert, map[string]any{"goal": nil}),
	})
	if ag := p.Snapshot().ActiveGoal; ag == nil || ag.GoalID != "g-b" {
		t.Fatalf("tie-break active goal expected g-b, got %+v", ag)
	}
	p.Emit([]Op{
		goalUpsertOp(t, GoalCard{GoalID: "g-b", Status: "complete", UpdatedAtMS: 200}),
		goalUpsertOp(t, GoalCard{GoalID: "g-a", Status: "paused", UpdatedAtMS: 150}),
	})
	if ag := p.Snapshot().ActiveGoal; ag == nil || ag.GoalID != "g-a" {
		t.Fatalf("expected paused g-a to become activeGoal, got %+v", ag)
	}
	p.Emit([]Op{
		msgUpsertOp(t, ChatItem{ID: "goal-item", Kind: "goal", Goal: &GoalCard{GoalID: "g-a", Title: "old"}}, nil),
		goalUpsertOp(t, GoalCard{GoalID: "g-a", Status: "active", Title: "new-title", UpdatedAtMS: 300}),
	})
	for _, it := range p.Snapshot().Items {
		if it.Kind == "goal" && it.Goal != nil && it.Goal.Title != "new-title" {
			t.Fatal("inline goal card not updated")
		}
	}
	p.Emit([]Op{goalUpsertOp(t, GoalCard{GoalID: "g-a", Status: "cancelled", UpdatedAtMS: 400})})
	if p.Snapshot().ActiveGoal != nil {
		t.Fatal("ActiveGoal must be nil when no active/paused goals remain")
	}
}

func checkOrchestrationUpsertMirror(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{
		orchUpsertOp(t, OrchestrationCard{RunID: "r2", Status: "running", Agents: []OrchestrationAgentRow{
			{Name: "zeta", Role: "r", Status: "running"}, {Name: "idle1", Status: "idle"}, {Name: "", Status: "running"},
		}}),
		orchUpsertOp(t, OrchestrationCard{RunID: "r1", Status: "running", Agents: []OrchestrationAgentRow{
			{Name: "alpha", Role: "lead", Status: "running"}, {Name: "zeta", Status: "running"},
		}}),
		orchUpsertOp(t, OrchestrationCard{RunID: "r3", Status: "ok", Agents: []OrchestrationAgentRow{{Name: "done-agent", Status: "running"}}}),
		msgUpsertOp(t, ChatItem{ID: "orch-item", Kind: "orchestration", Orchestration: &OrchestrationCard{RunID: "r1"}}, nil),
		orchUpsertOp(t, OrchestrationCard{RunID: "r1", Status: "running", Agents: []OrchestrationAgentRow{{Name: "alpha", Status: "running"}}}),
		opPayload(t, OpOrchestrationUpsert, map[string]any{"card": nil}),
	})
	st := p.Snapshot()
	got := make([]string, len(st.SteerTargets))
	for i, tg := range st.SteerTargets {
		got[i] = tg.Name
	}
	if !reflect.DeepEqual(got, []string{"main", "alpha", "zeta"}) {
		t.Fatalf("SteerTargets = %v, want [main alpha zeta]", got)
	}
	for _, it := range st.Items {
		if it.Kind == "orchestration" && it.Orchestration != nil && len(it.Orchestration.Agents) != 1 {
			t.Fatal("inline orchestration card mirror not updated")
		}
	}
}

func checkSteerTargetsChangedMirror(t *testing.T) {
	p := NewProjector(newFakeClock())
	if got := p.Snapshot().SteerTargets; len(got) != 1 || got[0].Name != "main" {
		t.Fatalf("default SteerTargets = %+v, want [main]", got)
	}
	p.Emit([]Op{opPayload(t, OpSteerTargetsChanged, map[string]any{"targets": []AgentInfo{
		{Name: "main", Role: "main", Status: "main"},
		{Name: "coder-1", Role: "coder", Status: "running"},
	}})})
	got := p.Snapshot().SteerTargets
	if len(got) != 2 || got[1].Name != "coder-1" || got[1].Role != "coder" {
		t.Fatalf("SteerTargets after op = %+v, want main+coder-1", got)
	}
	// Complete replacement: a shorter list drops the vanished target.
	p.Emit([]Op{opPayload(t, OpSteerTargetsChanged, map[string]any{"targets": DefaultSteerTargets()})})
	if got := p.Snapshot().SteerTargets; len(got) != 1 || got[0].Name != "main" {
		t.Fatalf("SteerTargets after replace = %+v, want [main]", got)
	}
	// Absent or undecodable payload must never blank the list.
	p.Emit([]Op{
		opPayload(t, OpSteerTargetsChanged, map[string]any{}),
		{Op: OpSteerTargetsChanged, Data: json.RawMessage(`bad`)},
	})
	if got := p.Snapshot().SteerTargets; len(got) != 1 || got[0].Name != "main" {
		t.Fatalf("empty/bad steer_targets.changed cleared targets: %+v", got)
	}
}

func TestProjectorSteeringModelModeStatusOps(t *testing.T) {
	p := NewProjector(newFakeClock())
	var roStores []bool
	p.attachStatusReadOnlyHook(func(ro bool) { roStores = append(roStores, ro) })

	p.Emit([]Op{
		opPayload(t, OpSteeringChanged, map[string]any{"items": []SteeringItem{{Index: 0, Text: "s"}}, "followups": []SteeringItem{{Index: 0, Text: "f"}}}),
		opPayload(t, OpFollowupsChanged, map[string]any{"items": nil}),
		opPayload(t, OpModelChanged, map[string]any{"model": ModelView{Provider: "p", Model: "m1"}, "thinking_levels": []string{"off", "high"}}),
		opPayload(t, OpModelChanged, map[string]any{"model": ModelView{Provider: "p", Model: "m2"}}),
		opPayload(t, OpModeChanged, map[string]any{"mode": "plan", "autonomy": "supervised"}),
		opPayload(t, OpModeChanged, map[string]any{"mode": "auto"}),
		opPayload(t, OpStatusChanged, map[string]any{"busy": true, "notice": "working"}),
		opPayload(t, OpStatusChanged, map[string]any{"read_only": true, "read_only_reason": "locked"}),
		opPayload(t, OpStatusChanged, map[string]any{"read_only": false}),
	})
	s := p.Snapshot()
	wantThinking := []string{"off", "high"}
	wantRO := []bool{true, false}
	if len(s.Steering) != 1 || s.Followups == nil || len(s.Followups) != 0 || s.Model.Model != "m2" || !reflect.DeepEqual(s.ThinkingLevels, wantThinking) {
		t.Fatalf("steering/model mirror wrong: model=%+v thinking=%v", s.Model, s.ThinkingLevels)
	}
	if s.Mode != "auto" || s.Autonomy != "supervised" || !s.Status.Busy || s.Status.Notice != "working" || s.Status.ReadOnly {
		t.Fatalf("mode/status mirror wrong: mode=%s autonomy=%s status=%+v", s.Mode, s.Autonomy, s.Status)
	}
	if !reflect.DeepEqual(roStores, wantRO) {
		t.Fatalf("readOnly hook calls = %v, want %v", roStores, wantRO)
	}
}

func TestProjectorModelChangedAvailableModels(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{opPayload(t, OpModelChanged, map[string]any{
		"model":           ModelView{Provider: "p", Model: "m1"},
		"thinking_levels": []string{"off", "high"},
		"available_models": []ModelOption{
			{Provider: "p", Model: "m1", Label: "Model One"},
			{Provider: "p", Model: "m2", Label: "Model Two"},
		},
	})})
	s := p.Snapshot()
	if len(s.AvailableModels) != 2 || s.AvailableModels[0].Model != "m1" || s.AvailableModels[1].Label != "Model Two" {
		t.Fatalf("available_models not applied: %+v", s.AvailableModels)
	}

	// A model.changed without available_models (older payload) keeps the list.
	p.Emit([]Op{opPayload(t, OpModelChanged, map[string]any{
		"model":           ModelView{Provider: "p", Model: "m2"},
		"thinking_levels": []string{"high"},
	})})
	s = p.Snapshot()
	if s.Model.Model != "m2" || len(s.AvailableModels) != 2 {
		t.Fatalf("absent available_models must preserve list: model=%s avail=%+v", s.Model.Model, s.AvailableModels)
	}

	// An explicit empty catalogue replaces the list (config with no models).
	p.Emit([]Op{opPayload(t, OpModelChanged, map[string]any{
		"model":            ModelView{Provider: "p", Model: "m2"},
		"available_models": []ModelOption{},
	})})
	if got := p.Snapshot().AvailableModels; len(got) != 0 {
		t.Fatalf("explicit empty available_models must clear list, got %+v", got)
	}
}

func TestProjectorThemeOps(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{opPayload(t, OpThemeChanged, map[string]any{"theme": ThemePayload{
		Mode: "dark", ThemeName: "t", Vars: map[string]string{"--gchat-bg": "#112233"},
	}})})
	p.Emit([]Op{opPayload(t, OpThemeChanged, map[string]any{"theme": ThemePayload{
		Mode: "light", ThemeName: "t", Vars: map[string]string{"--gchat-bad": "nothex"},
	}})})
	if p.Snapshot().Theme.Vars["--gchat-bg"] != "#112233" {
		t.Fatal("all-invalid theme vars must keep prior valid vars")
	}
	p.Emit([]Op{opPayload(t, OpThemeChanged, map[string]any{"theme": ThemePayload{
		Mode: "light", ThemeName: "t", Vars: map[string]string{},
	}})})
	if len(p.Snapshot().Theme.Vars) != 0 {
		t.Fatal("empty theme vars map must clear vars")
	}
}

func TestProjectorInteractionMirrorOps(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{
		ivOp(t, OpInteractionRequested, InteractionView{RequestID: "ir1", Version: 0, Kind: "prompt"}),
		ivOp(t, OpInteractionRequested, InteractionView{RequestID: "ir1", Version: 1, Title: "dup"}),
		ivOp(t, OpInteractionRequested, InteractionView{RequestID: "ir1", Version: 3, Title: "v3"}),
		ivOp(t, OpInteractionRequested, InteractionView{RequestID: "", Kind: "prompt"}),
		ivOp(t, OpInteractionUpdated, InteractionView{RequestID: "ir1", Version: 2, Title: "old"}),
		ivOp(t, OpInteractionUpdated, InteractionView{RequestID: "ir1", Version: 4, Title: "v4"}),
		ivOp(t, OpInteractionUpdated, InteractionView{RequestID: "ir2", Version: 1}),
	})
	if pend := p.Snapshot().PendingInteractions; len(pend) != 2 || pend[0].Version != 4 || pend[0].Title != "v4" {
		t.Fatalf("pending interactions version rules wrong: %+v", pend)
	}
	p.Emit([]Op{
		opPayload(t, OpInteractionResolved, map[string]any{"request_id": "ir1"}),
		opPayload(t, OpInteractionResolved, map[string]any{"request_id": ""}),
	})
	if pend := p.Snapshot().PendingInteractions; len(pend) != 1 || pend[0].RequestID != "ir2" {
		t.Fatal("interaction.resolved mirror removal wrong")
	}
}

func TestProjectorModalAndSessionsMirrorOps(t *testing.T) {
	p := NewProjector(newFakeClock())
	for i := 1; i <= 7; i++ {
		p.Emit([]Op{opPayload(t, OpUIModal, UIModalData{ModalID: fmt.Sprintf("m%016d", i), Kind: "info", Title: fmt.Sprint(i)})})
	}
	if mods := p.Snapshot().RecentModals; len(mods) != 5 || mods[0].Title != "3" || mods[4].Title != "7" {
		t.Fatalf("ui.modal RecentModals cap-5 wrong: %+v", mods)
	}
	p.Emit([]Op{
		opPayload(t, OpSessionsChanged, map[string]any{"sessions": []SessionEntryMeta{{Name: "s1"}}}),
		opPayload(t, OpSessionsChanged, map[string]any{"sessions": nil}),
	})
	if p.Snapshot().Sessions == nil {
		t.Fatal("sessions.changed must set non-nil Sessions")
	}
}

func TestProjectorSnapshotOnlyAndEphemeralOps(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.attachMetrics(newMetrics(nil))
	p.IncFallbackItems()
	p.IncFallbackItems(4)
	p.IncFallbackItems(0)
	p.IncFallbackItems(-3)
	p.mu.Lock()
	pm := p.metrics
	p.mu.Unlock()
	if pm == nil || pm.projectorFallback.Load() != 5 {
		t.Fatalf("IncFallbackItems total mismatch: %+v", pm)
	}
	NewProjector(nil).IncFallbackItems(3) // nil metrics safe

	cutBefore := p.CutSeq()
	p.SetBranches([]BranchNode{{ID: "b1", Label: "br"}})
	if p.Snapshot().Branches[0].ID != "b1" {
		t.Fatal("SetBranches non-empty did not set branches")
	}
	p.SetBranches(nil)
	p.SetPluginHotkeys([]string{"ctrl+shift+q"})
	p.SetPluginHotkeys(nil)
	snapOnly := p.Snapshot()
	if p.CutSeq() != cutBefore || snapOnly.Branches == nil || len(snapOnly.Branches) != 0 || snapOnly.PluginHotkeys == nil || len(snapOnly.PluginHotkeys) != 0 {
		t.Fatal("SetBranches/SetPluginHotkeys must be zero-seq non-nil slice mirror updates")
	}

	p.Emit([]Op{
		{Op: OpThemeChanged, Data: json.RawMessage(`bad`)},
		{Op: OpStatusChanged, Data: json.RawMessage(`{bad`)},
		{Op: OpModeChanged, Data: json.RawMessage(`"not-an-object"`)},
		{Op: "test.unknown", Data: nil},
		{Op: OpSteeringChanged, Data: json.RawMessage(`bad`)},
		{Op: OpFollowupsChanged, Data: json.RawMessage(`bad`)},
		{Op: OpModelChanged, Data: json.RawMessage(`bad`)},
		{Op: OpSessionsChanged, Data: json.RawMessage(`bad`)},
		{Op: OpUIModal, Data: json.RawMessage(`bad`)},
		{Op: OpComposerPrefill, Data: json.RawMessage(`{"text":"x"}`)},
		{Op: OpComposerRestoreSteer, Data: json.RawMessage(`{"text":"x"}`)},
		{Op: OpCompletionInvalidate, Data: json.RawMessage(`{"reason":"x"}`)},
		noticeOp(t, "n"),
	})
	if len(p.DeepCopyViewModel().Items) != 0 {
		t.Fatal("ephemeral ops must not create items")
	}
	p.mu.Lock()
	p.state.SessionID = "sess-live-9"
	p.mu.Unlock()
	if p.LiveSessionID() != "sess-live-9" {
		t.Fatal("LiveSessionID mismatch")
	}
}
