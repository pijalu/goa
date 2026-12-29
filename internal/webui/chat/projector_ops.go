package chat

import (
	"encoding/json"
	"strconv"
)

// projectorOpHandlers is the closed 29-op dispatch table for p.state mirror
// updates. Targeted ops are filtered out before dispatch by EmitWithToolOutputs.
var projectorOpHandlers = map[string]func(*Projector, json.RawMessage){
	OpMessageUpsert:         applyOpMessageUpsert,
	OpMessageAppend:         applyOpMessageAppend,
	OpMessageRemove:         applyOpMessageRemove,
	OpHistoryReset:          applyOpHistoryReset,
	OpToolUpsert:            applyOpToolUpsert,
	OpToolAppend:            applyOpToolAppend,
	OpTurnStarted:           applyOpTurnStarted,
	OpTurnFinished:          applyOpTurnFinished,
	OpGoalUpsert:            applyOpGoalUpsert,
	OpOrchestrationUpsert:   applyOpOrchestrationUpsert,
	OpSteeringChanged:       applyOpSteeringChanged,
	OpSteerTargetsChanged:   applyOpSteerTargetsChanged,
	OpFollowupsChanged:      applyOpFollowupsChanged,
	OpModelChanged:          applyOpModelChanged,
	OpModeChanged:           applyOpModeChanged,
	OpStatusChanged:         applyOpStatusChanged,
	OpThemeChanged:          applyOpThemeChanged,
	OpSpinnerChanged:        applyOpSpinnerChanged,
	OpInteractionRequested:  applyOpInteractionRequested,
	OpInteractionUpdated:    applyOpInteractionUpdated,
	OpInteractionResolved:   applyOpInteractionResolved,
	OpComposerPrefill:       applyOpNoStateMirror,
	OpComposerRestoreSteer:  applyOpNoStateMirror,
	OpCompletionInvalidate:  applyOpNoStateMirror,
	OpSessionsChanged:       applyOpSessionsChanged,
	OpToolsChanged:          applyOpToolsChanged,
	OpUIModal:               applyOpUIModal,
	OpPluginSegmentsChanged: applyOpPluginSegmentsChanged,
	OpNotice:                applyOpNoStateMirror,
}

func (p *Projector) applyOpLocked(op Op) {
	fn, ok := projectorOpHandlers[op.Op]
	if !ok || fn == nil {
		return
	}
	fn(p, op.Data)
}

// Ephemeral client-side ops (composer.prefill, composer.restore_steering,
// completion.invalidate, notice) carry no Snapshot field and never mutate p.state.
func applyOpNoStateMirror(_ *Projector, _ json.RawMessage) {}

func applyOpMessageUpsert(p *Projector, raw json.RawMessage) {
	var d struct {
		Item      ChatItem `json:"item"`
		IndexHint *int     `json:"index_hint,omitempty"`
	}
	if json.Unmarshal(raw, &d) != nil || d.Item.ID == "" {
		return
	}
	it := d.Item.DeepCopy()
	if pos, ok := p.itemPos[it.ID]; ok && pos >= 0 && pos < len(p.state.Items) {
		p.state.Items[pos] = it
	} else {
		ins := insertPositionForNewItem(p.state.Items, it.ID, d.IndexHint)
		p.insertItemAtLocked(ins, it)
	}
	p.rebuildItemIndexLocked()
	p.seedToolSideMapForItemLocked(it)
}

func (p *Projector) insertItemAtLocked(ins int, it ChatItem) {
	if ins < 0 {
		ins = 0
	}
	if ins > len(p.state.Items) {
		ins = len(p.state.Items)
	}
	items := make([]ChatItem, 0, len(p.state.Items)+1)
	items = append(items, p.state.Items[:ins]...)
	items = append(items, it)
	items = append(items, p.state.Items[ins:]...)
	p.state.Items = items
}

func (p *Projector) seedToolSideMapForItemLocked(it ChatItem) {
	if it.Tool == nil {
		return
	}
	if it.Tool.OutputTruncated {
		p.toolTruncated[it.ID] = true
	} else if _, ok := p.toolFullOutput[it.ID]; !ok {
		p.toolFullOutput[it.ID] = it.Tool.Output
	}
}

func insertPositionForNewItem(items []ChatItem, id string, hint *int) int {
	if hint != nil && *hint >= 0 {
		h := *hint
		if h > len(items) {
			return len(items)
		}
		return h
	}
	newID, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return len(items)
	}
	for i, it := range items {
		v, err := strconv.ParseInt(it.ID, 10, 64)
		if err == nil && v > newID {
			return i
		}
	}
	return len(items)
}

func applyOpMessageAppend(p *Projector, raw json.RawMessage) {
	var d struct {
		ItemID string `json:"item_id"`
		Field  string `json:"field"`
		From   int    `json:"from"`
		Text   string `json:"text"`
	}
	if json.Unmarshal(raw, &d) != nil || d.From < 0 {
		return
	}
	pos, ok := p.itemPos[d.ItemID]
	if !ok || pos < 0 || pos >= len(p.state.Items) {
		return
	}
	it := &p.state.Items[pos]
	if d.Field == "thinking" {
		if utf16LenString(it.Thinking) == d.From {
			it.Thinking += d.Text
		}
		return
	}
	if utf16LenString(it.Markdown) == d.From {
		it.Markdown += d.Text
	}
}

func applyOpMessageRemove(p *Projector, raw json.RawMessage) {
	var d struct {
		ItemIDs []string `json:"item_ids"`
	}
	if json.Unmarshal(raw, &d) != nil || len(d.ItemIDs) == 0 {
		return
	}
	drop := make(map[string]bool, len(d.ItemIDs))
	for _, id := range d.ItemIDs {
		drop[id] = true
	}
	kept := make([]ChatItem, 0, len(p.state.Items))
	for _, it := range p.state.Items {
		if drop[it.ID] {
			delete(p.toolFullOutput, it.ID)
			delete(p.toolTruncated, it.ID)
			continue
		}
		kept = append(kept, it)
	}
	p.state.Items = kept
	p.rebuildItemIndexLocked()
}

func applyOpHistoryReset(p *Projector, raw json.RawMessage) {
	// Unit-test/direct Emit path only: production uses ResetHistoryWithOutputs.
	var d struct {
		Items        []ChatItem `json:"items"`
		OldestCursor string     `json:"oldest_cursor"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return
	}
	p.state.Items = cloneChatItems(d.Items)
	p.rebuildItemIndexLocked()
	p.resetToolSideMapsLocked(nil)
	p.state.OldestCursor = d.OldestCursor
}

func applyOpToolUpsert(p *Projector, raw json.RawMessage) {
	var d struct {
		ItemID string    `json:"item_id"`
		Tool   *ToolItem `json:"tool"`
	}
	if json.Unmarshal(raw, &d) != nil || d.ItemID == "" || d.Tool == nil {
		return
	}
	tool := d.Tool.DeepCopy()
	if pos, ok := p.itemPos[d.ItemID]; ok && pos >= 0 && pos < len(p.state.Items) {
		p.state.Items[pos].Kind = "tool"
		p.state.Items[pos].Tool = &tool
	} else {
		it := ChatItem{ID: d.ItemID, Kind: "tool", Tool: &tool, CreatedAtMS: p.clock.Now().UnixMilli()}
		p.insertItemAtLocked(insertPositionForNewItem(p.state.Items, d.ItemID, nil), it)
	}
	p.rebuildItemIndexLocked()
	p.seedToolSideMapForItemLocked(p.state.Items[p.itemPos[d.ItemID]])
}

func applyOpToolAppend(p *Projector, raw json.RawMessage) {
	var d struct {
		ToolCallID string `json:"tool_call_id"`
		Field      string `json:"field"`
		From       int    `json:"from"`
		Text       string `json:"text"`
	}
	if json.Unmarshal(raw, &d) != nil || d.From < 0 {
		return
	}
	itemID, ok := p.toolByCallID[d.ToolCallID]
	if !ok {
		return
	}
	pos, ok := p.itemPos[itemID]
	if !ok || pos < 0 || pos >= len(p.state.Items) || p.state.Items[pos].Tool == nil {
		return
	}
	t := p.state.Items[pos].Tool
	if d.Field == "args" {
		appendFieldIfMatch(&t.Args, d.From, d.Text)
	}
	if d.Field == "output" && !p.toolTruncated[itemID] && !t.OutputTruncated {
		appendFieldIfMatch(&t.Output, d.From, d.Text)
	}
}

func appendFieldIfMatch(dst *string, from int, text string) {
	if utf16LenString(*dst) == from {
		*dst += text
	}
}

func applyOpTurnStarted(p *Projector, _ json.RawMessage) {
	p.state.Status.Busy = true
	p.state.Status.Stopping = false
}

func applyOpTurnFinished(p *Projector, raw json.RawMessage) {
	var d struct {
		TurnID    string `json:"turn_id"`
		Status    string `json:"status"`
		ErrorText string `json:"error_text"`
	}
	_ = json.Unmarshal(raw, &d)
	p.state.Status.Busy = false
	p.state.Status.Stopping = false
	for i := range p.state.Items {
		finishItemTurn(&p.state.Items[i], d.TurnID, d.Status == "cancelled")
	}
	if d.Status == "error" && d.ErrorText != "" {
		p.state.Status.Notice = d.ErrorText
	}
}

func finishItemTurn(it *ChatItem, turnID string, cancelled bool) {
	if turnID != "" && it.TurnID != turnID {
		return
	}
	it.Streaming = false
	if cancelled && it.Tool != nil && (it.Tool.Status == "running" || it.Tool.Status == "pending") {
		it.Tool.Status = "cancelled"
	}
}

func applyOpGoalUpsert(p *Projector, raw json.RawMessage) {
	var d struct {
		Goal *GoalCard `json:"goal"`
	}
	if json.Unmarshal(raw, &d) != nil || d.Goal == nil || d.Goal.GoalID == "" {
		return
	}
	g := d.Goal.DeepCopy()
	p.goalCards[g.GoalID] = g
	for i := range p.state.Items {
		it := &p.state.Items[i]
		if it.Kind == "goal" && it.Goal != nil && it.Goal.GoalID == g.GoalID {
			cp := g.DeepCopy()
			it.Goal = &cp
		}
	}
	p.recomputeActiveGoalLocked()
}

func applyOpOrchestrationUpsert(p *Projector, raw json.RawMessage) {
	var d struct {
		Card *OrchestrationCard `json:"card"`
	}
	if json.Unmarshal(raw, &d) != nil || d.Card == nil || d.Card.RunID == "" {
		return
	}
	card := d.Card.DeepCopy()
	p.orchestrationCards[card.RunID] = card
	for i := range p.state.Items {
		it := &p.state.Items[i]
		if it.Kind == "orchestration" && it.Orchestration != nil && it.Orchestration.RunID == card.RunID {
			cp := card.DeepCopy()
			it.Orchestration = &cp
		}
	}
	p.recomputeSteerTargetsLocked()
}

func applyOpSteerTargetsChanged(p *Projector, raw json.RawMessage) {
	var d struct {
		Targets []AgentInfo `json:"targets"`
	}
	if json.Unmarshal(raw, &d) != nil || len(d.Targets) == 0 {
		return
	}
	p.state.SteerTargets = nonNilSlice(d.Targets)
}

func applyOpSteeringChanged(p *Projector, raw json.RawMessage) {
	var d struct {
		Items     []SteeringItem `json:"items"`
		Followups []SteeringItem `json:"followups"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return
	}
	p.state.Steering = nonNilSlice(d.Items)
	p.state.Followups = nonNilSlice(d.Followups)
}

func applyOpFollowupsChanged(p *Projector, raw json.RawMessage) {
	var d struct {
		Items []SteeringItem `json:"items"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return
	}
	p.state.Followups = nonNilSlice(d.Items)
}

func applyOpModelChanged(p *Projector, raw json.RawMessage) {
	var d struct {
		Model           ModelView     `json:"model"`
		ThinkingLevels  []string      `json:"thinking_levels"`
		AvailableModels []ModelOption `json:"available_models"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return
	}
	p.state.Model = d.Model
	if d.ThinkingLevels != nil {
		p.state.ThinkingLevels = nonNilSlice(d.ThinkingLevels)
	}
	if d.AvailableModels != nil {
		p.state.AvailableModels = nonNilSlice(d.AvailableModels)
	}
}

func applyOpModeChanged(p *Projector, raw json.RawMessage) {
	var d struct {
		Mode          string `json:"mode"`
		Autonomy      string `json:"autonomy"`
		Major         string `json:"major"`
		AutonomyLevel string `json:"autonomy_level"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return
	}
	p.state.Mode = d.Mode
	if d.Autonomy != "" {
		p.state.Autonomy = d.Autonomy
	}
	if d.Major != "" {
		p.state.Major = d.Major
	}
	if d.AutonomyLevel != "" {
		p.state.AutonomyLevel = d.AutonomyLevel
	}
}

func applyOpStatusChanged(p *Projector, raw json.RawMessage) {
	var patch StatusPatch
	if json.Unmarshal(raw, &patch) != nil {
		return
	}
	MergeStatusPatch(&p.state.Status, patch)
	if patch.ReadOnly != nil && p.onStatusReadOnly != nil {
		p.onStatusReadOnly(*patch.ReadOnly)
	}
}

func applyOpThemeChanged(p *Projector, raw json.RawMessage) {
	var d struct {
		Theme ThemePayload `json:"theme"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return
	}
	vars := FilterThemeVars(d.Theme.Vars)
	if len(vars) == 0 && len(d.Theme.Vars) > 0 {
		// All supplied vars were unsafe/invalid: keep prior theme vars unchanged.
		vars = FilterThemeVars(p.state.Theme.Vars)
	}
	d.Theme.Vars = vars
	p.state.Theme = d.Theme
}

func applyOpSpinnerChanged(p *Projector, raw json.RawMessage) {
	var d SpinnerView
	if json.Unmarshal(raw, &d) != nil {
		return
	}
	p.state.Spinner = d.Normalize()
}

func applyOpPluginSegmentsChanged(p *Projector, raw json.RawMessage) {
	var d struct {
		Segments []PluginSegmentView `json:"segments"`
	}
	if json.Unmarshal(raw, &d) != nil || d.Segments == nil {
		return
	}
	segments := make([]PluginSegmentView, 0, len(d.Segments))
	for _, segment := range d.Segments {
		if segment.ID == "" {
			continue
		}
		segments = append(segments, segment)
	}
	p.state.PluginSegments = segments
}

func applyOpInteractionRequested(p *Projector, raw json.RawMessage) {
	var d struct {
		Interaction *InteractionView `json:"interaction"`
	}
	if json.Unmarshal(raw, &d) != nil || d.Interaction == nil || d.Interaction.RequestID == "" {
		return
	}
	iv := d.Interaction.DeepCopy()
	if iv.Version < 1 {
		iv.Version = 1
	}
	for i, ex := range p.state.PendingInteractions {
		if ex.RequestID == iv.RequestID {
			if ex.Version < iv.Version {
				p.state.PendingInteractions[i] = iv
			}
			return
		}
	}
	p.state.PendingInteractions = append(p.state.PendingInteractions, iv)
}

func applyOpInteractionUpdated(p *Projector, raw json.RawMessage) {
	var d struct {
		Interaction *InteractionView `json:"interaction"`
	}
	if json.Unmarshal(raw, &d) != nil || d.Interaction == nil || d.Interaction.RequestID == "" {
		return
	}
	iv := d.Interaction.DeepCopy()
	for i, ex := range p.state.PendingInteractions {
		if ex.RequestID == iv.RequestID {
			if iv.Version > ex.Version {
				p.state.PendingInteractions[i] = iv
			}
			return
		}
	}
	p.state.PendingInteractions = append(p.state.PendingInteractions, iv)
}

func applyOpInteractionResolved(p *Projector, raw json.RawMessage) {
	var d struct {
		RequestID string `json:"request_id"`
	}
	if json.Unmarshal(raw, &d) != nil || d.RequestID == "" {
		return
	}
	out := make([]InteractionView, 0, len(p.state.PendingInteractions))
	for _, iv := range p.state.PendingInteractions {
		if iv.RequestID != d.RequestID {
			out = append(out, iv)
		}
	}
	p.state.PendingInteractions = out
}

func applyOpSessionsChanged(p *Projector, raw json.RawMessage) {
	var d struct {
		Sessions []SessionEntryMeta `json:"sessions"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return
	}
	p.state.Sessions = nonNilSlice(d.Sessions)
}

// applyOpToolsChanged mirrors the authoritative configurable-tool catalogue.
// The op always carries the COMPLETE list (never a delta), so a client that
// missed an earlier tools.changed converges from the next one; a missing or
// null list therefore means "no tools", not "unchanged". Malformed JSON leaves
// the previous catalogue untouched. Text bounds are enforced here as well as at
// the adapter, so a wire op can never widen the snapshot.
func applyOpToolsChanged(p *Projector, raw json.RawMessage) {
	var d struct {
		Tools []ToolOption `json:"tools"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return
	}
	p.state.Tools = NormalizeToolOptions(d.Tools)
}

func applyOpUIModal(p *Projector, raw json.RawMessage) {
	var m UIModalData
	if json.Unmarshal(raw, &m) != nil {
		return
	}
	rm := append(cloneSlice(p.state.RecentModals), m)
	if len(rm) > 5 {
		rm = cloneSlice(rm[len(rm)-5:])
	}
	p.state.RecentModals = rm
}
