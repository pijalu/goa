package chat

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"unicode/utf8"
)

// Projector is the pure stateful reducer and sequencer. All fields are guarded
// by mu (projector.mu). Server shares mu for s.conns/s.tokens registration so
// snapshot cuts, event log appends, and fanout enqueue are one atomic critical
// section (Sequencer Atomicity Invariant, §9.2).
type Projector struct {
	mu    sync.Mutex
	clock Clock

	epoch string
	seq   uint64
	state Snapshot // Items holds the FULL retained item list

	itemPos            map[string]int
	toolByCallID       map[string]string
	toolFullOutput     map[string]string
	toolTruncated      map[string]bool
	goalCards          map[string]GoalCard
	orchestrationCards map[string]OrchestrationCard
	rotatedGen         uint64 // sessionGen dedup for Server rotation

	eventLog *EventLog

	// fanout is called with mu HELD; it must only touch leaf c.qmu locks and
	// return slow connection tokens to detach after mu is released.
	fanout           func(seq uint64, raw []byte) (slow []any)
	onSlowClient     func(v any)
	onStatusReadOnly func(readOnly bool)
	metrics          *Metrics
}

var (
	_ OpPublisher  = (*Projector)(nil)
	_ HistoryPager = (*Projector)(nil)
)

// NewProjector constructs an empty projector with its own initial epoch and a
// default-sized EventLog.
func NewProjector(clock Clock) *Projector {
	c := clockOrReal(clock)
	return &Projector{
		clock: c,
		epoch: newEpoch(),
		state: Snapshot{
			Epoch:               "",
			Mode:                "normal",
			Autonomy:            "manual",
			Major:               "coder",
			AutonomyLevel:       "confirm",
			Majors:              []MajorOption{},
			Items:               []ChatItem{},
			AvailableModels:     []ModelOption{},
			Tools:               []ToolOption{},
			ThinkingLevels:      []string{},
			Steering:            []SteeringItem{},
			Followups:           []SteeringItem{},
			SteerTargets:        DefaultSteerTargets(),
			PendingInteractions: []InteractionView{},
			Sessions:            []SessionEntryMeta{},
			Branches:            []BranchNode{},
			Theme:               ThemePayload{Mode: "dark", ThemeName: "goa-dark", Vars: map[string]string{}},
			PluginHotkeys:       []string{},
			PluginSegments:      []PluginSegmentView{},
		},
		itemPos:            make(map[string]int),
		toolByCallID:       make(map[string]string),
		toolFullOutput:     make(map[string]string),
		toolTruncated:      make(map[string]bool),
		goalCards:          make(map[string]GoalCard),
		orchestrationCards: make(map[string]OrchestrationCard),
		eventLog:           newEventLog(),
	}
}

func (p *Projector) setEventLogLimits(maxEntries, maxBytes int) {
	p.mu.Lock()
	p.eventLog.setLimits(maxEntries, maxBytes)
	p.mu.Unlock()
}

// attachFanout registers the sequencer fanout hook (called under p.mu) and an
// optional slow-consumer detach callback (called after p.mu is released).
func (p *Projector) attachFanout(fn func(seq uint64, raw []byte) (slow []any), onSlow ...func(any)) {
	p.mu.Lock()
	p.fanout = fn
	if len(onSlow) > 0 {
		p.onSlowClient = onSlow[0]
	}
	p.mu.Unlock()
}

func (p *Projector) attachStatusReadOnlyHook(fn func(bool)) {
	p.mu.Lock()
	p.onStatusReadOnly = fn
	p.mu.Unlock()
}

func (p *Projector) attachMetrics(m *Metrics) {
	p.mu.Lock()
	p.metrics = m
	p.mu.Unlock()
}

// Emit applies untargeted ops to state and fans out all ops (targeted included)
// in one sequenced chat.events envelope. Empty ops do not consume seq.
func (p *Projector) Emit(ops []Op) {
	p.EmitWithToolOutputs(ops, nil)
}

// EmitWithToolOutputs performs one Emit critical section plus full tool output
// side-map updates and inline output capping.
func (p *Projector) EmitWithToolOutputs(ops []Op, fullOutputs map[string]string) {
	if len(ops) == 0 {
		return
	}
	p.mu.Lock()
	localOps := cloneOps(ops)
	for _, op := range localOps {
		if op.TargetClientID == "" {
			p.applyOpLocked(op)
		}
	}
	p.applyFullOutputsLocked(localOps, fullOutputs)
	p.emitBatchLocked(localOps)
}

// UpdateFullToolOutputs quietly refreshes full tool output side-maps (and
// re-caps inline mirror prefixes) for existing tool items without emitting any
// wire op or bumping seq. Used when a truncated tool's non-terminal output grows
// byte-only between structural upserts.
func (p *Projector) UpdateFullToolOutputs(fullOutputs map[string]string) {
	if len(fullOutputs) == 0 {
		return
	}
	p.mu.Lock()
	p.applyFullOutputMapLocked(fullOutputs)
	p.mu.Unlock()
}

// ResetHistory emits history.reset carrying the newest historyTailLimit (100)
// items on the wire while retaining the full item list in server state.
func (p *Projector) ResetHistory(fullItems []ChatItem, reason string) {
	p.ResetHistoryWithOutputs(fullItems, reason, nil)
}

// ResetHistoryWithOutputs is the full-retention history reset path (§10.5).
func (p *Projector) ResetHistoryWithOutputs(fullItems []ChatItem, reason string, fullOutputs map[string]string) {
	if !validHistoryResetReason(reason) {
		reason = "truncate"
	}
	p.mu.Lock()
	p.state.Items = cloneChatItems(fullItems)
	p.rebuildItemIndexLocked()
	p.resetToolSideMapsLocked(fullOutputs)
	tail, oldest := p.snapshotTailWindowLocked()
	p.state.OldestCursor = oldest
	payload := struct {
		Reason       string     `json:"reason"`
		Items        []ChatItem `json:"items"`
		OldestCursor string     `json:"oldest_cursor,omitempty"`
	}{Reason: reason, Items: tail, OldestCursor: oldest}
	ops := []Op{{Op: OpHistoryReset, Data: mustMarshalJSON(payload)}}
	p.emitBatchLocked(ops)
}

func validHistoryResetReason(reason string) bool {
	switch reason {
	case "compact", "clear", "restore", "new_session", "truncate":
		return true
	}
	return false
}

// emitBatchLocked is called with p.mu held and ALWAYS unlocks p.mu before
// returning (running slow-client detaches after unlock).
func (p *Projector) emitBatchLocked(ops []Op) {
	if len(ops) == 0 {
		p.mu.Unlock()
		return
	}
	p.seq++
	seqVal := p.seq
	p.state.Seq = seqVal
	p.state.Epoch = p.epoch
	env := NewEventsEnvelope(p.epoch, seqVal, ops)
	raw, err := MarshalEnvelopeClock(env, p.clock)
	if err != nil {
		p.mu.Unlock()
		return
	}
	p.eventLog.append(seqVal, raw)
	var slow []any
	if p.fanout != nil {
		slow = p.fanout(seqVal, raw)
	}
	onSlow := p.onSlowClient
	p.mu.Unlock()
	if onSlow != nil {
		for _, s := range slow {
			onSlow(s)
		}
	}
}

// Snapshot returns a deep-copied snapshot with tail-100 items at the current cut.
func (p *Projector) Snapshot() Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cloneSnapshotLocked()
}

func (p *Projector) cloneSnapshotLocked() Snapshot {
	s := p.state.cloneSnapshot()
	s.Epoch = p.epoch
	s.Seq = p.seq
	s.SessionID = p.state.SessionID
	return s
}

// ViewModel returns a deep copy of the current snapshot (tail-100 wire view).
func (p *Projector) ViewModel() Snapshot { return p.Snapshot() }

func (p *Projector) snapshotTailWindowLocked() ([]ChatItem, string) {
	return snapshotTailWindow(p.state.Items)
}

func snapshotTailWindow(items []ChatItem) ([]ChatItem, string) {
	start := len(items) - historyTailLimit
	if start < 0 {
		start = 0
	}
	tail := cloneChatItems(items[start:])
	if len(tail) == 0 {
		tail = []ChatItem{}
	}
	oldest := ""
	if len(items) > len(tail) && len(tail) > 0 {
		oldest = encodeHistoryCursor(tail[0].ID)
	}
	return tail, oldest
}

func (p *Projector) CurrentEpoch() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.epoch
}

// CutSeq returns the highest committed chat.events seq (0 before any events).
func (p *Projector) CutSeq() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.seq
}

// CurrentSeq is an alias of CutSeq.
func (p *Projector) CurrentSeq() uint64 { return p.CutSeq() }

// SetSessionID updates the snapshot session-id mirror only (zero seq, no ops),
// used to adopt the initial session ID when sessionStore starts after
// chat.Server construction.
func (p *Projector) SetSessionID(sid string) {
	p.mu.Lock()
	p.state.SessionID = sid
	p.mu.Unlock()
}

// LiveSessionID returns the current snapshot session ID.
func (p *Projector) LiveSessionID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state.SessionID
}

// SetBranches updates the snapshot branches mirror only (zero seq, no ops).
func (p *Projector) SetBranches(branches []BranchNode) {
	p.mu.Lock()
	p.state.Branches = nonNilSlice(branches)
	p.mu.Unlock()
}

// SetPluginHotkeys updates the snapshot hotkeys mirror only (zero seq, no ops).
func (p *Projector) SetPluginHotkeys(names []string) {
	p.mu.Lock()
	p.state.PluginHotkeys = nonNilSlice(names)
	p.mu.Unlock()
}

// SetMajors updates the snapshot persona-catalogue mirror only (zero seq, no
// ops — the registry is static for the process lifetime; status.changed and
// mode.changed carry the live major/level).
func (p *Projector) SetMajors(majors []MajorOption) {
	p.mu.Lock()
	p.state.Majors = nonNilSlice(majors)
	p.mu.Unlock()
}

// SyncInteractions updates the snapshot pending-interactions mirror directly
// (pure mirror sync, no sequenced op — normally interaction.* ops maintain it).
func (p *Projector) SyncInteractions(pending []InteractionView) {
	p.mu.Lock()
	p.state.PendingInteractions = cloneInteractionViews(pending)
	p.mu.Unlock()
}

// IncFallbackItems increments the projector fallback item counter.
func (p *Projector) IncFallbackItems(n ...int) {
	delta := 1
	if len(n) > 0 {
		delta = n[0]
	}
	if delta <= 0 {
		return
	}
	p.mu.Lock()
	m := p.metrics
	p.mu.Unlock()
	if m != nil {
		m.addProjectorFallback(delta)
	}
}

// FullToolOutput returns the retained full output for a tool item.
func (p *Projector) FullToolOutput(itemID string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.toolFullOutput[itemID]
	return s, ok
}

// ToolOutputChunk serves one UTF-8-safe page of a retained tool item's output.
func (p *Projector) ToolOutputChunk(itemID string, offset, limit int) (ToolOutputChunk, error) {
	if offset < 0 {
		return ToolOutputChunk{}, NewActionError("invalid_cursor", "offset must be non-negative")
	}
	if limit < 0 {
		return ToolOutputChunk{}, NewActionError("invalid_cursor", "limit must be positive")
	}
	if limit == 0 {
		limit = toolOutputChunkBytes
	}
	if limit > maxToolOutputChunkBytes {
		limit = maxToolOutputChunkBytes
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	pos, ok := p.itemPos[itemID]
	if !ok || pos < 0 || pos >= len(p.state.Items) {
		return ToolOutputChunk{}, NewActionError("not_found", "item not found")
	}
	it := p.state.Items[pos]
	if it.Kind != "tool" || it.Tool == nil {
		return ToolOutputChunk{}, NewActionError("not_found", "item not found")
	}
	served, ok := p.toolFullOutput[itemID]
	if !ok {
		served = it.Tool.Output
	}
	return servedToolOutputChunk(itemID, p.epoch, served, offset, limit), nil
}

// servedToolOutputChunk implements the exact §10.4 rune-aligned slicing rule.
func servedToolOutputChunk(itemID, epoch, s string, offset, limit int) ToolOutputChunk {
	n := len(s)
	start := offset
	if start < 0 {
		start = 0
	}
	if start > n {
		start = n
	}
	for start > 0 && start < n && !utf8.RuneStart(s[start]) {
		start--
	}
	end := start + limit
	if end > n {
		end = n
	}
	for end > start && end < n && !utf8.RuneStart(s[end]) {
		end--
	}
	if end == start && start < n {
		_, w := utf8.DecodeRuneInString(s[start:])
		end = start + w
	}
	return ToolOutputChunk{
		ItemID:     itemID,
		Epoch:      epoch,
		Offset:     start,
		TotalBytes: n,
		Text:       s[start:end],
		NextOffset: end,
		EOF:        end >= n,
	}
}

func normalizeHistoryPageLimit(limit int) (int, error) {
	if limit < 0 {
		return 0, NewActionError("validation_error", "limit must be non-negative")
	}
	if limit == 0 {
		return historyPageDefaultLimit, nil
	}
	if limit > historyPageMaxLimit {
		return historyPageMaxLimit, nil
	}
	return limit, nil
}

func (p *Projector) pageEndLocked(beforeCursor string) (int, error) {
	if beforeCursor == "" {
		return len(p.state.Items), nil
	}
	itemID, err := decodeHistoryCursor(beforeCursor)
	if err != nil {
		return 0, NewActionError("invalid_cursor", "invalid history cursor")
	}
	pos, ok := p.itemPos[itemID]
	if !ok || pos < 0 || pos > len(p.state.Items) {
		return 0, NewActionError("invalid_cursor", "invalid history cursor")
	}
	return pos, nil
}

// PageHistory pages backward through full retained items (exclusive cursor).
func (p *Projector) PageHistory(ctx context.Context, req HistoryPageRequest) (HistoryPageResult, error) {
	if err := ctx.Err(); err != nil {
		return HistoryPageResult{}, err
	}
	limit, err := normalizeHistoryPageLimit(req.Limit)
	if err != nil {
		return HistoryPageResult{}, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	end, err := p.pageEndLocked(req.BeforeCursor)
	if err != nil {
		return HistoryPageResult{}, err
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	out := cloneChatItems(p.state.Items[start:end])
	hasMore := start > 0
	oldest := ""
	if hasMore && len(out) > 0 {
		oldest = encodeHistoryCursor(out[0].ID)
	}
	return HistoryPageResult{Items: out, OldestCursor: oldest, HasMore: hasMore, Epoch: p.epoch}, nil
}

func (p *Projector) rebuildItemIndexLocked() {
	p.itemPos = make(map[string]int, len(p.state.Items))
	p.toolByCallID = make(map[string]string)
	for i, it := range p.state.Items {
		p.itemPos[it.ID] = i
		if it.Tool != nil && it.Tool.ToolCallID != "" {
			p.toolByCallID[it.Tool.ToolCallID] = it.ID
		}
	}
}

func (p *Projector) resetToolSideMapsLocked(fullOutputs map[string]string) {
	full, trunc := p.buildResetToolMapsLocked()
	for id, s := range fullOutputs {
		if pos, ok := p.itemPos[id]; ok && pos >= 0 && pos < len(p.state.Items) && p.state.Items[pos].Tool != nil {
			full[id] = s
		}
	}
	p.toolFullOutput = full
	p.toolTruncated = trunc
	for i := range p.state.Items {
		p.capItemInlineOutputLocked(i)
	}
}

func (p *Projector) buildResetToolMapsLocked() (map[string]string, map[string]bool) {
	full := make(map[string]string)
	trunc := make(map[string]bool)
	for i := range p.state.Items {
		it := &p.state.Items[i]
		if it.Tool == nil {
			continue
		}
		id := it.ID
		if prev, ok := p.toolFullOutput[id]; ok {
			full[id] = prev
		} else {
			full[id] = it.Tool.Output
		}
		if it.Tool.OutputTruncated || p.toolTruncated[id] {
			trunc[id] = true
		}
	}
	return full, trunc
}

func (p *Projector) capItemInlineOutputLocked(i int) {
	it := &p.state.Items[i]
	if it.Tool == nil {
		return
	}
	full, ok := p.toolFullOutput[it.ID]
	if !ok {
		full = it.Tool.Output
	}
	latched := p.toolTruncated[it.ID] || it.Tool.OutputTruncated || len(full) > toolInlineOutputBytes
	capped, nowLatched := projectInlineToolOutput(*it.Tool, full, latched)
	if nowLatched {
		p.toolTruncated[it.ID] = true
		p.toolFullOutput[it.ID] = full
	}
	it.Tool.Output = capped.Output
	it.Tool.OutputTruncated = capped.OutputTruncated
	it.Tool.OutputTotalBytes = capped.OutputTotalBytes
}

func projectInlineToolOutput(t ToolItem, full string, latched bool) (ToolItem, bool) {
	out := t.DeepCopy()
	if !latched && len(full) <= toolInlineOutputBytes {
		out.Output = full
		out.OutputTruncated = false
		out.OutputTotalBytes = 0
		return out, false
	}
	cut := toolInlineOutputBytes
	if cut > len(full) {
		cut = len(full)
	}
	for cut > 0 && cut < len(full) && !utf8.RuneStart(full[cut]) {
		cut--
	}
	out.Output = full[:cut]
	out.OutputTruncated = true
	out.OutputTotalBytes = len(full)
	return out, true
}

func (p *Projector) applyFullOutputsLocked(localOps []Op, fullOutputs map[string]string) {
	p.applyFullOutputMapLocked(fullOutputs)
	p.syncToolUpsertOpsInlineLocked(localOps, len(fullOutputs) > 0)
	p.accumulateToolAppendsFullLocked(localOps, fullOutputs)
}

func (p *Projector) applyFullOutputMapLocked(fullOutputs map[string]string) {
	for id, fullStr := range fullOutputs {
		pos, ok := p.itemPos[id]
		if !ok || pos < 0 || pos >= len(p.state.Items) || p.state.Items[pos].Tool == nil {
			continue
		}
		p.toolFullOutput[id] = fullStr
		p.capItemInlineOutputLocked(pos)
	}
}

func (p *Projector) syncToolUpsertOpsInlineLocked(localOps []Op, active bool) {
	if !active {
		return
	}
	for i := range localOps {
		op := &localOps[i]
		if op.TargetClientID != "" || op.Op != OpToolUpsert {
			continue
		}
		var d struct {
			ItemID string   `json:"item_id"`
			Tool   ToolItem `json:"tool"`
		}
		if json.Unmarshal(op.Data, &d) != nil {
			continue
		}
		if pos, ok := p.itemPos[d.ItemID]; ok && pos >= 0 && pos < len(p.state.Items) && p.state.Items[pos].Tool != nil {
			cp := *p.state.Items[pos].Tool
			d.Tool.Output = cp.Output
			d.Tool.OutputTruncated = cp.OutputTruncated
			d.Tool.OutputTotalBytes = cp.OutputTotalBytes
			op.Data = mustMarshalJSON(d)
		}
	}
}

func (p *Projector) accumulateToolAppendsFullLocked(localOps []Op, fullOutputs map[string]string) {
	for _, op := range localOps {
		if op.TargetClientID != "" || op.Op != OpToolAppend {
			continue
		}
		var d struct {
			ToolCallID string `json:"tool_call_id"`
			Field      string `json:"field"`
			From       int    `json:"from"`
			Text       string `json:"text"`
		}
		if json.Unmarshal(op.Data, &d) != nil || d.Field != "output" || d.From < 0 {
			continue
		}
		id, ok := p.toolByCallID[d.ToolCallID]
		if !ok {
			continue
		}
		p.accumulateOneToolAppendFull(id, d.From, d.Text, fullOutputs)
	}
}

func (p *Projector) accumulateOneToolAppendFull(id string, from int, text string, fullOutputs map[string]string) {
	if p.toolTruncated[id] {
		return
	}
	if _, supplied := fullOutputs[id]; supplied {
		return
	}
	pos, ok := p.itemPos[id]
	if !ok || pos < 0 || pos >= len(p.state.Items) || p.state.Items[pos].Tool == nil {
		return
	}
	inline := p.state.Items[pos].Tool.Output
	// Only accumulate text into full output if applyOpToolAppend actually appended
	// it to the inline mirror (keeps toolFullOutput and Tool.Output identical while
	// untruncated and prevents diverging from clients that skipped a bad 'from').
	if utf16LenString(inline) != from+utf16LenString(text) {
		return
	}
	if _, exists := p.toolFullOutput[id]; !exists {
		p.toolFullOutput[id] = inline
	} else {
		p.toolFullOutput[id] += text
	}
}

func (p *Projector) recomputeActiveGoalLocked() {
	if cur := p.state.ActiveGoal; cur != nil {
		if g, ok := p.goalCards[cur.GoalID]; ok && (g.Status == "active" || g.Status == "paused") {
			cp := g.DeepCopy()
			p.state.ActiveGoal = &cp
			return
		}
	}
	best := p.bestActiveGoalIDLocked()
	if best == "" {
		p.state.ActiveGoal = nil
		return
	}
	cp := p.goalCards[best].DeepCopy()
	p.state.ActiveGoal = &cp
}

func (p *Projector) bestActiveGoalIDLocked() string {
	best := ""
	bestTime := int64(-1 << 62)
	for id, g := range p.goalCards {
		if g.Status != "active" && g.Status != "paused" {
			continue
		}
		if g.UpdatedAtMS > bestTime || (g.UpdatedAtMS == bestTime && (best == "" || id < best)) {
			best = id
			bestTime = g.UpdatedAtMS
		}
	}
	return best
}

func (p *Projector) recomputeSteerTargetsLocked() {
	targets := DefaultSteerTargets()
	seen := map[string]bool{"main": true}
	runIDs := make([]string, 0, len(p.orchestrationCards))
	for id := range p.orchestrationCards {
		runIDs = append(runIDs, id)
	}
	sort.Strings(runIDs)
	for _, id := range runIDs {
		card := p.orchestrationCards[id]
		if card.Status != "running" {
			continue
		}
		for _, row := range card.Agents {
			if row.Name == "" || row.Status != "running" || seen[row.Name] {
				continue
			}
			seen[row.Name] = true
			targets = append(targets, AgentInfo{Name: row.Name, Role: row.Role, Status: row.Status})
		}
	}
	sort.Slice(targets[1:], func(i, j int) bool { return targets[i+1].Name < targets[j+1].Name })
	p.state.SteerTargets = targets
}
