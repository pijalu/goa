package chat

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func toolsCatalogSample() []ToolOption {
	return []ToolOption{
		{Name: "agent", Label: "Agent", Description: "Spawn a sub-agent for a task", Enabled: true, Available: true},
		{Name: "generate_image", Label: "Generate Image", Description: "Create or edit images", Enabled: true, Available: false, GateReason: "no image-capable provider configured"},
		{Name: "verify", Label: "Verify", Description: "Run the test suite, report pass/fail", Enabled: true, Available: false, RestartRequired: true},
	}
}

func TestProjectorToolsInitialSnapshotNonNil(t *testing.T) {
	p := NewProjector(newFakeClock())
	snap := p.Snapshot()
	if snap.Tools == nil {
		t.Fatal("initial snapshot Tools must be non-nil")
	}
	if len(snap.Tools) != 0 {
		t.Fatalf("initial snapshot Tools = %+v, want empty", snap.Tools)
	}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if !strings.Contains(string(raw), `"tools":[]`) {
		t.Fatalf("snapshot JSON must carry an empty tools array, got %s", raw)
	}
}

func TestProjectorToolsChangedReplacesCompleteList(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.Emit([]Op{
		opPayload(t, OpModelChanged, map[string]any{"model": ModelView{Provider: "p", Model: "m1"}}),
		opPayload(t, OpModeChanged, map[string]any{"mode": "plan", "autonomy": "manual"}),
	})
	p.Emit([]Op{opPayload(t, OpToolsChanged, map[string]any{"tools": toolsCatalogSample()})})

	got := p.DeepCopyViewModel()
	if !reflect.DeepEqual(got.Tools, toolsCatalogSample()) {
		t.Fatalf("tools.changed applied %+v", got.Tools)
	}
	if got.Model.Model != "m1" || got.Mode != "plan" {
		t.Fatal("tools.changed must not disturb unrelated snapshot state")
	}

	// A second op is a complete replacement, never an append.
	next := []ToolOption{{Name: "mcp", Label: "MCP", Description: "Drive MCP servers", Enabled: true, Available: true}}
	p.Emit([]Op{opPayload(t, OpToolsChanged, map[string]any{"tools": next})})
	if got := p.DeepCopyViewModel().Tools; !reflect.DeepEqual(got, next) {
		t.Fatalf("second tools.changed = %+v, want %+v", got, next)
	}

	// A missing or null list clears the catalog but keeps it non-nil (complete
	// list semantics, same as sessions.changed).
	for _, raw := range []json.RawMessage{
		json.RawMessage(`{}`),
		json.RawMessage(`{"tools":null}`),
		json.RawMessage(`{"tools":[]}`),
	} {
		p.Emit([]Op{{Op: OpToolsChanged, Data: raw}})
		got := p.DeepCopyViewModel().Tools
		if got == nil || len(got) != 0 {
			t.Fatalf("tools.changed %s = %#v, want non-nil empty", raw, got)
		}
	}

	// Malformed JSON is ignored and never clears an existing catalog.
	p.Emit([]Op{opPayload(t, OpToolsChanged, map[string]any{"tools": next})})
	p.Emit([]Op{{Op: OpToolsChanged, Data: json.RawMessage(`{"tools":`)}})
	if got := p.DeepCopyViewModel().Tools; !reflect.DeepEqual(got, next) {
		t.Fatalf("malformed tools.changed mutated state: %+v", got)
	}
}

func TestProjectorToolsChangedBoundsAndNormalization(t *testing.T) {
	p := NewProjector(newFakeClock())
	assertToolsCatalogNormalization(t, p)
	assertToolsCatalogCapped(t, p)
}

// assertToolsCatalogNormalization checks empty-name rows are dropped, text is
// normalized, oversized fields are truncated and boolean flags pass through.
func assertToolsCatalogNormalization(t *testing.T, p *Projector) {
	t.Helper()
	longName := strings.Repeat("n", toolNameMaxRunes+20)
	longLabel := strings.Repeat("l", toolLabelMaxRunes+20)
	longDesc := strings.Repeat("d", toolDescMaxRunes+20)
	longGate := strings.Repeat("g", toolGateReasonMaxRunes+20)
	in := []ToolOption{
		{Name: "  agent ", Label: "\x1b[31mAgent\x1b[0m", Description: longDesc, Enabled: true, Available: true},
		{Name: "", Label: "Nameless", Description: "dropped"},
		{Name: longName, Label: longLabel, Description: "d", Enabled: true, GateReason: longGate},
	}
	p.Emit([]Op{opPayload(t, OpToolsChanged, map[string]any{"tools": in})})
	got := p.DeepCopyViewModel().Tools
	if len(got) != 2 {
		t.Fatalf("expected empty-name row dropped, got %d rows: %+v", len(got), got)
	}
	if got[0].Name != "agent" || got[0].Label != "Agent" {
		t.Fatalf("text normalization wrong: %+v", got[0])
	}
	if utf8.RuneCountInString(got[0].Description) != toolDescMaxRunes {
		t.Fatalf("description runes = %d, want %d", utf8.RuneCountInString(got[0].Description), toolDescMaxRunes)
	}
	if utf8.RuneCountInString(got[1].Name) != toolNameMaxRunes {
		t.Fatalf("name runes = %d, want %d", utf8.RuneCountInString(got[1].Name), toolNameMaxRunes)
	}
	if utf8.RuneCountInString(got[1].Label) != toolLabelMaxRunes {
		t.Fatalf("label runes = %d, want %d", utf8.RuneCountInString(got[1].Label), toolLabelMaxRunes)
	}
	if utf8.RuneCountInString(got[1].GateReason) != toolGateReasonMaxRunes {
		t.Fatalf("gate reason runes = %d, want %d", utf8.RuneCountInString(got[1].GateReason), toolGateReasonMaxRunes)
	}
	if !got[0].Enabled || !got[0].Available || got[1].RestartRequired {
		t.Fatalf("boolean flags must pass through normalization: %+v", got)
	}
}

// assertToolsCatalogCapped checks oversized catalog lists are capped at the
// catalog bound.
func assertToolsCatalogCapped(t *testing.T, p *Projector) {
	t.Helper()
	over := make([]ToolOption, 0, toolsCatalogMaxEntries+50)
	for i := 0; i < toolsCatalogMaxEntries+50; i++ {
		over = append(over, ToolOption{Name: "t" + strings.Repeat("x", i%3), Label: "T"})
	}
	p.Emit([]Op{opPayload(t, OpToolsChanged, map[string]any{"tools": over})})
	if n := len(p.DeepCopyViewModel().Tools); n != toolsCatalogMaxEntries {
		t.Fatalf("catalog capped at %d rows, got %d", toolsCatalogMaxEntries, n)
	}
}

func TestSnapshotToolsDeepCopy(t *testing.T) {
	src := Snapshot{Tools: toolsCatalogSample()}
	cp := src.DeepCopy()
	if !reflect.DeepEqual(src.Tools, cp.Tools) {
		t.Fatalf("DeepCopy changed Tools: %+v vs %+v", src.Tools, cp.Tools)
	}
	cp.Tools[0].Name = "mutated"
	cp.Tools[0].GateReason = "mutated"
	if src.Tools[0].Name != "agent" || src.Tools[2].GateReason != "" {
		t.Fatalf("DeepCopy aliased the Tools slice: %+v", src.Tools)
	}
	if empty := (Snapshot{}).DeepCopy(); empty.Tools == nil || len(empty.Tools) != 0 {
		t.Fatalf("DeepCopy of nil Tools must yield a non-nil empty slice, got %#v", empty.Tools)
	}
}

func TestRotationSeedCarriesToolsCatalog(t *testing.T) {
	env := newChatTestEnv(t, nil)
	s := env.s
	env.setSessionID("sess-2")
	overlong := strings.Repeat("d", toolDescMaxRunes+40)
	s.SetChatTapHooks(func() RotationSeed {
		return RotationSeed{
			Items: []ChatItem{},
			Tools: []ToolOption{
				{Name: "agent", Label: "Agent", Description: overlong, Enabled: true, Available: true},
				{Name: "verify", Label: "Verify", Description: "Run the test suite", Enabled: false},
			},
			PluginSegments: []PluginSegmentView{{ID: "quota", Text: "[5h:42%]", Priority: 10}},
		}
	})
	s.NotifySessionGenerationChanged("new")
	got := s.proj.Snapshot().Tools
	if len(got) != 2 || got[0].Name != "agent" || got[1].Name != "verify" {
		t.Fatalf("rotation seed tools = %+v", got)
	}
	if got := s.proj.Snapshot().PluginSegments; len(got) != 1 || got[0].ID != "quota" || got[0].Text != "[5h:42%]" {
		t.Fatalf("rotation seed plugin segments = %+v", got)
	}
	if utf8.RuneCountInString(got[0].Description) != toolDescMaxRunes {
		t.Fatalf("rotation seed tools must be normalized: %d runes", utf8.RuneCountInString(got[0].Description))
	}
	if !got[0].Enabled || !got[0].Available || got[1].Enabled || got[1].RestartRequired {
		t.Fatalf("rotation seed tool flags wrong: %+v", got)
	}
}

func TestRotationFallbackCopiesToolsFromProjectorState(t *testing.T) {
	env := newChatTestEnv(t, nil)
	s := env.s
	s.proj.Emit([]Op{opPayload(t, OpToolsChanged, map[string]any{"tools": []ToolOption{
		{Name: "mcp", Label: "MCP", Description: "Drive MCP servers", Enabled: true, Available: true},
	}})})
	env.setSessionID("sess-3")
	s.NotifySessionGenerationChanged("new")
	got := s.proj.Snapshot().Tools
	if len(got) != 1 || got[0].Name != "mcp" || !got[0].Enabled || !got[0].Available {
		t.Fatalf("rotation fallback tools = %+v, want the pre-rotation catalog", got)
	}
}
