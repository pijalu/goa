package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

func numberedItems(n int) []ChatItem {
	out := make([]ChatItem, n)
	for i := 0; i < n; i++ {
		out[i] = ChatItem{ID: strconv.Itoa(i + 1), Kind: "user", Markdown: fmt.Sprintf("msg-%d", i+1)}
	}
	return out
}

func TestProjectorSequencerAtomicityAndTargetedOps(t *testing.T) {
	t.Run("targeted-and-atomic", scenarioTargetedAndSequencerAtomicity)
	t.Run("concurrent-emitters", scenarioConcurrentSequencer)
}

func scenarioTargetedAndSequencerAtomicity(t *testing.T) {
	p := NewProjector(newFakeClock())
	cidA := testClientID(1)
	if p.CutSeq() != 0 || p.CurrentSeq() != 0 || p.CurrentEpoch() == "" || p.LiveSessionID() != "" {
		t.Fatal("new projector initial getters wrong")
	}
	p.Emit(nil)
	p.Emit([]Op{})
	if p.CutSeq() != 0 || p.eventLog.len() != 0 {
		t.Fatal("empty Emit must not allocate seq")
	}
	var records [][]byte
	var slowSeen []any
	p.attachFanout(func(seq uint64, raw []byte) []any {
		checkLockHeldInFanout(t, p, seq)
		records = append(records, append([]byte(nil), raw...))
		if seq == 1 {
			return []any{"slow-conn-1", 42}
		}
		return nil
	}, func(v any) {
		checkLockReleasedInSlow(t, p)
		slowSeen = append(slowSeen, v)
	})
	emitMixedTargetedBatch(t, p, cidA)
	assertFirstFanoutAndSnapshot(t, p, cidA, records, slowSeen)
	p.ResetHistory([]ChatItem{{ID: "20", Kind: "user", Markdown: "after reset"}}, "restore")
	if p.CutSeq() != 2 || len(records) != 2 {
		t.Fatalf("ResetHistory did not advance seq gap-free: cut=%d records=%d", p.CutSeq(), len(records))
	}
}

func checkLockHeldInFanout(t *testing.T, p *Projector, seq uint64) {
	t.Helper()
	if p.mu.TryLock() {
		p.mu.Unlock()
		t.Errorf("fanout seq %d ran WITHOUT holding projector.mu", seq)
	}
	if p.state.Seq != seq || len(p.eventLog.entries) == 0 || p.eventLog.entries[len(p.eventLog.entries)-1].seq != seq {
		t.Errorf("fanout seq %d ran before state/log commit", seq)
	}
}

func checkLockReleasedInSlow(t *testing.T, p *Projector) {
	t.Helper()
	if !p.mu.TryLock() {
		t.Error("onSlowClient ran while projector.mu still held")
		return
	}
	p.mu.Unlock()
}

func emitMixedTargetedBatch(t *testing.T, p *Projector, cidA string) {
	t.Helper()
	targetedUpsert := msgUpsertOp(t, ChatItem{ID: "999", Kind: "assistant", Markdown: "secret targeted"}, nil)
	targetedUpsert.TargetClientID = cidA
	p.Emit([]Op{
		msgUpsertOp(t, ChatItem{ID: "10", Kind: "assistant", Markdown: "hello", Streaming: true}, nil),
		{Op: OpComposerPrefill, TargetClientID: cidA, Data: json.RawMessage(`{"text":"draft"}`)},
		targetedUpsert,
		{Op: "future.unknown.op", Data: json.RawMessage(`{"x":1}`)},
		noticeOp(t, "n1"),
	})
}

func assertFirstFanoutAndSnapshot(t *testing.T, p *Projector, cidA string, records [][]byte, slowSeen []any) {
	t.Helper()
	if !reflect.DeepEqual(slowSeen, []any{"slow-conn-1", 42}) || len(records) != 1 || p.CutSeq() != 1 {
		t.Fatalf("slowSeen=%v records=%d cut=%d", slowSeen, len(records), p.CutSeq())
	}
	assertFanoutEnvelopeAndLogParity(t, p, cidA, records[0])
}

func assertFanoutEnvelopeAndLogParity(t *testing.T, p *Projector, cidA string, raw0 []byte) {
	t.Helper()
	env1 := decodeData[Envelope](t, raw0)
	wantHeader := Envelope{V: ProtocolVersion, T: TypeChatEvents, Epoch: p.CurrentEpoch()}
	if env1.Seq == nil || *env1.Seq != 1 || len(env1.Ops) != 5 || env1.Ops[1].TargetClientID != cidA || env1.T != wantHeader.T {
		t.Fatalf("fanout envelope missing targeted op or wrong seq: %+v", env1)
	}
	vm := p.Snapshot()
	if len(vm.Items) != 1 || vm.Items[0].ID != "10" || vm.Seq != 1 || vm.Epoch != p.CurrentEpoch() {
		t.Fatalf("targeted ops must be excluded from p.state; snapshot items=%+v", vm.Items)
	}
	checkEventLogParity(t, p, raw0)
}

func checkEventLogParity(t *testing.T, p *Projector, raw0 []byte) {
	t.Helper()
	p.mu.Lock()
	stored := p.eventLog.entriesSince(0, 1)
	canServe := p.eventLog.canServeSince(0, 1)
	p.mu.Unlock()
	if len(stored) != 1 || string(stored[0].raw) != string(raw0) || !canServe {
		t.Fatal("EventLog stored raw differs from fanout raw or cannot serve")
	}
}

func scenarioConcurrentSequencer(t *testing.T) {
	p := NewProjector(newFakeClock())
	var fanMu sync.Mutex
	var fanSeqs []uint64
	p.attachFanout(func(seq uint64, raw []byte) []any {
		fanMu.Lock()
		fanSeqs = append(fanSeqs, seq)
		fanMu.Unlock()
		return []any{"slow"}
	}, func(v any) {
		_ = p.Snapshot().Seq // must run after p.mu release without deadlock
	})

	const workers, perWorker = 10, 20
	runConcurrentEmitWorkers(p, workers, perWorker)

	wantTotal := uint64(workers * perWorker)
	assertConcurrentSeqResults(t, p, fanSeqs, wantTotal)
}

func runConcurrentEmitWorkers(p *Projector, workers, perWorker int) {
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				id := strconv.Itoa(1000 + w*100 + i)
				p.Emit([]Op{
					msgUpsertOpNoTest(id), // built via JSON below
					{Op: OpComposerPrefill, TargetClientID: testClientID(1), Data: json.RawMessage(`{"text":"x"}`)},
				})
			}
		}(w)
	}
	wg.Wait()
}

func msgUpsertOpNoTest(id string) Op {
	return Op{Op: OpMessageUpsert, Data: json.RawMessage(`{"item":{"id":"` + id + `","kind":"user","markdown":"m"}}`)}
}

func assertConcurrentSeqResults(t *testing.T, p *Projector, fanSeqs []uint64, wantTotal uint64) {
	t.Helper()
	if p.CutSeq() != wantTotal || len(fanSeqs) != int(wantTotal) {
		t.Fatalf("concurrent cutSeq=%d fanCount=%d, want %d", p.CutSeq(), len(fanSeqs), wantTotal)
	}
	seen := map[uint64]bool{}
	for _, s := range fanSeqs {
		if s == 0 || s > wantTotal || seen[s] {
			t.Fatalf("duplicate/out-of-range fanout seq %d", s)
		}
		seen[s] = true
	}
	if !p.eventLog.canServeSince(0, wantTotal) || p.eventLog.len() != int(wantTotal) {
		t.Fatal("EventLog missing contiguous range after concurrent emits")
	}
	if len(p.DeepCopyViewModel().Items) != int(wantTotal) || len(p.Snapshot().Items) != 100 {
		t.Fatalf("retained/snapshot items mismatch: full=%d snap=%d", len(p.DeepCopyViewModel().Items), len(p.Snapshot().Items))
	}
}

func richProjector(t *testing.T) *Projector {
	t.Helper()
	p := NewProjector(newFakeClock())
	p.EmitWithToolOutputs([]Op{
		msgUpsertOp(t, ChatItem{
			ID: "1", Kind: "tool", Markdown: "md", Thinking: "th",
			Tool: &ToolItem{
				ToolCallID: "tc1", Name: "bash", Status: "ok", Output: "out",
				Diff:      []DiffLine{{Kind: "add", Text: "diff-line"}},
				Citations: []Citation{{Index: 1, Title: "cite", URL: "https://example.com"}},
			},
			Goal:          &GoalCard{GoalID: "g0", Title: "inline goal", Todos: []GoalTodoItem{{Title: "t0"}}},
			Orchestration: &OrchestrationCard{RunID: "r0", Agents: []OrchestrationAgentRow{{Name: "a0"}}},
			Agent:         &AgentInfo{Name: "ag", Role: "r"},
			Attachments:   []AttachmentRef{{AttachmentID: "att1", Name: "a.png"}},
			Citations:     []Citation{{Title: "c1", URL: "https://c1"}},
			Links:         []string{"https://l1"},
			Meta:          map[string]string{"flag": "1"},
			Usage:         &UsageStats{InputTokens: 10},
		}, nil),
		goalUpsertOp(t, GoalCard{GoalID: "g1", Status: "active", Title: "goal 1", Todos: []GoalTodoItem{{Title: "todo 1"}}}),
		opPayload(t, OpThemeChanged, map[string]any{"theme": ThemePayload{
			Mode: "dark", ThemeName: "goa-dark", Vars: map[string]string{"--gchat-bg": "#123456"},
		}}),
	}, nil)
	p.SyncInteractions([]InteractionView{{
		RequestID: "req-1", Kind: "selector",
		Options: []OptionItem{{Value: "o1", Label: "opt1"}},
		Toggles: []OptionItem{{Value: "t1", Label: "tog1"}},
		Actions: []OptionItem{{Value: "a1", Label: "act1"}},
	}})
	return p
}

func mutateSnapshotDeeply(s *Snapshot) {
	it := &s.Items[0]
	it.Markdown = "mutated"
	it.Tool.Output = "mutated out"
	it.Tool.Diff[0].Text = "mutated diff"
	it.Tool.Citations[0].Title = "mutated tc"
	it.Goal.Todos[0].Title = "mutated goal"
	it.Orchestration.Agents[0].Name = "mutated ag"
	it.Agent.Name = "mutated agent"
	it.Attachments[0].Name = "mutated att"
	it.Citations[0].URL = "mutated url"
	it.Links[0] = "mutated link"
	it.Meta["flag"] = "mutated"
	it.Usage.InputTokens = 999
	s.ActiveGoal.Todos[0].Title = "mutated active todo"
	s.Theme.Vars["--gchat-bg"] = "#000000"
	s.PendingInteractions[0].Options[0].Label = "mutated opt"
	s.PendingInteractions[0].Toggles[0].Value = "mutated tog"
	s.PendingInteractions[0].Actions[0].Value = "mutated act"
}

func TestProjectorDeepCopyIsolation(t *testing.T) {
	p := richProjector(t)
	want := p.Snapshot()

	s := p.Snapshot()
	mutateSnapshotDeeply(&s)
	if !reflect.DeepEqual(p.Snapshot(), want) {
		t.Fatal("mutating Snapshot leaked into projector state")
	}

	vm := p.ViewModel()
	mutateSnapshotDeeply(&vm)
	full := p.DeepCopyViewModel()
	mutateSnapshotDeeply(&full)
	if !reflect.DeepEqual(p.Snapshot(), want) || len(p.DeepCopyViewModel().Items) != 1 {
		t.Fatal("mutating ViewModel/DeepCopyViewModel leaked into projector state")
	}

	page, err := p.PageHistory(context.Background(), HistoryPageRequest{Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	page.Items[0].Links[0] = "page-mutated"
	page.Items[0].Tool.Diff[0].Text = "page-diff-mutated"
	if !reflect.DeepEqual(p.Snapshot(), want) {
		t.Fatal("mutating PageHistory result leaked into projector state")
	}

	// DeepCopy on standalone Snapshot value as well.
	cp := want.DeepCopy()
	mutateSnapshotDeeply(&cp)
	if !reflect.DeepEqual(want.DeepCopy(), p.Snapshot()) {
		t.Fatal("Snapshot.DeepCopy aliased nested fields")
	}

	t.Run("inputs-deep-copied", func(t *testing.T) { checkProjectorInputCopies(t, p) })
	t.Run("clone-helpers", func(t *testing.T) {
		if cloneSlice[int](nil) != nil || cloneMap[string, string](nil) != nil {
			t.Fatal("cloneSlice/cloneMap nil must stay nil")
		}
		if nonNilSlice[int](nil) == nil {
			t.Fatal("nonNilSlice(nil) must return non-nil slice")
		}
		var nilPtrs = ChatItem{}
		if nilPtrs.DeepCopy().Tool != nil {
			t.Fatal("nil Tool pointer must stay nil")
		}
	})
}

func checkProjectorInputCopies(t *testing.T, p *Projector) {
	t.Helper()
	inItems := []ChatItem{{
		ID: "50", Kind: "tool", Tool: &ToolItem{ToolCallID: "tc50", Output: "o", Diff: []DiffLine{{Text: "d"}}},
		Meta: map[string]string{"k": "v"},
	}}
	p.ResetHistory(inItems, "clear")
	inItems[0].Tool.Diff[0].Text = "in-mutated"
	inItems[0].Meta["k"] = "in-mutated"
	if got := p.DeepCopyViewModel().Items[0]; got.Tool.Diff[0].Text != "d" || got.Meta["k"] != "v" {
		t.Fatal("ResetHistory aliased caller's input items")
	}
	inIV := []InteractionView{{RequestID: "r2", Options: []OptionItem{{Value: "x"}}}}
	p.SyncInteractions(inIV)
	inIV[0].Options[0].Value = "mutated"
	if p.Snapshot().PendingInteractions[0].Options[0].Value != "x" {
		t.Fatal("SyncInteractions aliased caller slice")
	}
}

func TestResetHistoryRetainsFullItemsForPaging(t *testing.T) {
	p := NewProjector(newFakeClock())
	bigOld := strings.Repeat("x", 40_000)
	p.EmitWithToolOutputs([]Op{
		toolUpsertOp(t, "t-old", ToolItem{ToolCallID: "tc-old", Name: "bash", Output: bigOld}),
		toolUpsertOp(t, "t-gone", ToolItem{ToolCallID: "tc-gone", Name: "bash", Output: "small"}),
	}, map[string]string{"t-old": bigOld})

	fullItems := numberedItems(250)
	fullItems[155] = ChatItem{ID: "toolA", Kind: "tool", Tool: &ToolItem{ToolCallID: "tcA", Name: "bash", Output: "inline"}}
	fullItems[10] = ChatItem{ID: "t-old", Kind: "tool", Tool: &ToolItem{ToolCallID: "tc-old", Name: "bash", Output: bigOld, OutputTruncated: true}}
	fullItems[11] = ChatItem{ID: "toolB", Kind: "tool", Tool: &ToolItem{ToolCallID: "tcB", Name: "bash", Output: "seed"}}

	fullB := strings.Repeat("B", 45_000)
	overlay := map[string]string{"toolA": strings.Repeat("Aé🙂", 12_000), "toolB": fullB}
	var wireOps []Op
	p.attachFanout(func(seq uint64, raw []byte) []any {
		wireOps = append(wireOps, decodeData[Envelope](t, raw).Ops...)
		return nil
	})

	p.ResetHistoryWithOutputs(fullItems, "compact", overlay)
	assertFullRetentionAndTail(t, p)
	assertResetWireOpAndSideMaps(t, wireOps, p, bigOld, fullB)
	assertResetReasons(t, p, fullItems, &wireOps)
}

func assertFullRetentionAndTail(t *testing.T, p *Projector) {
	t.Helper()
	fullView := p.DeepCopyViewModel()
	if len(fullView.Items) != 250 || fullView.Items[0].ID != "1" || fullView.Items[249].ID != "250" {
		t.Fatalf("p.state.Items full retention failed: len=%d", len(fullView.Items))
	}
	snap := p.Snapshot()
	if len(snap.Items) != 100 || snap.Items[0].ID != "151" || snap.Items[99].ID != "250" {
		t.Fatalf("Snapshot tail wrong: len=%d first=%s last=%s", len(snap.Items), snap.Items[0].ID, snap.Items[99].ID)
	}
	if snap.OldestCursor != encodeHistoryCursor("151") {
		t.Fatalf("Snapshot OldestCursor = %q", snap.OldestCursor)
	}
}

func assertResetWireOpAndSideMaps(t *testing.T, wireOps []Op, p *Projector, bigOld, fullB string) {
	t.Helper()
	if len(wireOps) != 1 || wireOps[0].Op != OpHistoryReset || wireOps[0].TargetClientID != "" {
		t.Fatalf("wire ops wrong: %+v", wireOps)
	}
	wireReset := decodeData[struct {
		Reason       string     `json:"reason"`
		Items        []ChatItem `json:"items"`
		OldestCursor string     `json:"oldest_cursor,omitempty"`
	}](t, wireOps[0].Data)
	if wireReset.Reason != "compact" || len(wireReset.Items) != 100 || wireReset.OldestCursor != encodeHistoryCursor("151") {
		t.Fatalf("wire history.reset payload wrong: reason=%s items=%d", wireReset.Reason, len(wireReset.Items))
	}
	assertWireToolAInlineCap(t, wireReset.Items)
	assertResetSideMaps(t, p, bigOld, fullB)
}

func assertWireToolAInlineCap(t *testing.T, items []ChatItem) {
	t.Helper()
	for _, it := range items {
		if it.ID == "toolA" && it.Tool != nil {
			l := len(it.Tool.Output)
			if !it.Tool.OutputTruncated || !utf8.ValidString(it.Tool.Output) || l > 32768 || l < 32764 {
				t.Fatalf("wire toolA inline output not capped cleanly: len=%d", l)
			}
			return
		}
	}
	t.Fatal("toolA not found in wire tail items")
}

func assertResetSideMaps(t *testing.T, p *Projector, bigOld, fullB string) {
	t.Helper()
	if _, ok := p.FullToolOutput("t-gone"); ok {
		t.Fatal("toolFullOutput retained dropped tool t-gone")
	}
	wantOutputs := map[string]string{"t-old": bigOld, "toolB": fullB}
	for id, want := range wantOutputs {
		if got, ok := p.FullToolOutput(id); !ok || got != want {
			t.Fatalf("full output for %s mismatch: ok=%v len=%d", id, ok, len(got))
		}
	}
	if p.itemPos["1"] != 0 {
		t.Fatalf("itemPos for item '1' = %d, want 0", p.itemPos["1"])
	}
}

func assertResetReasons(t *testing.T, p *Projector, items []ChatItem, wireOps *[]Op) {
	t.Helper()
	lastOp := func() Op { return (*wireOps)[len(*wireOps)-1] }
	p.attachFanout(func(seq uint64, raw []byte) []any {
		*wireOps = append(*wireOps, decodeData[Envelope](t, raw).Ops...)
		return nil
	})
	p.ResetHistory(items, "bogus-reason")
	if decodeData[map[string]any](t, lastOp().Data)["reason"] != "truncate" {
		t.Fatal("invalid history.reset reason must normalize to truncate")
	}
	for _, reason := range []string{"compact", "clear", "restore", "new_session", "truncate"} {
		p.ResetHistory(items, reason)
		if got := decodeData[map[string]any](t, lastOp().Data)["reason"]; got != reason {
			t.Fatalf("valid reason %q became %v", reason, got)
		}
	}
	p.ResetHistory(nil, "clear")
	if got := p.DeepCopyViewModel().Items; got == nil || len(got) != 0 {
		t.Fatal("ResetHistory(nil) must store non-nil empty slice")
	}
	if s := p.Snapshot(); s.Items == nil || len(s.Items) != 0 || s.OldestCursor != "" {
		t.Fatalf("empty ResetHistory Snapshot wrong: %+v", s.Items)
	}
}

func TestPageHistoryCursorAndLimits(t *testing.T) {
	t.Run("chain-and-limits", checkPageHistoryChain)
	t.Run("cursors-and-errors", checkPageHistoryErrors)
}

func checkPageHistoryChain(t *testing.T) {
	p := NewProjector(newFakeClock())
	wantAll := numberedItems(350)
	p.ResetHistory(wantAll, "restore")

	page, err := p.PageHistory(context.Background(), HistoryPageRequest{})
	wantFirst := HistoryPageResult{
		Items: wantAll[250:], OldestCursor: encodeHistoryCursor("251"), HasMore: true, Epoch: p.CurrentEpoch(),
	}
	if err != nil || !reflect.DeepEqual(page, wantFirst) {
		t.Fatalf("default page wrong: err=%v page=%+v", err, page)
	}
	var pages [][]ChatItem
	cursor := ""
	for i := 0; i < 10; i++ {
		res, err := p.PageHistory(context.Background(), HistoryPageRequest{BeforeCursor: cursor})
		if err != nil {
			t.Fatalf("page %d error: %v", i, err)
		}
		pages = append(pages, res.Items)
		if !res.HasMore {
			if res.OldestCursor != "" {
				t.Fatal("final page must have empty OldestCursor")
			}
			break
		}
		cursor = res.OldestCursor
	}
	var combined []ChatItem
	for i := len(pages) - 1; i >= 0; i-- {
		combined = append(combined, pages[i]...)
	}
	if len(pages) != 4 || !reflect.DeepEqual(combined, wantAll) {
		t.Fatalf("backward page chain mismatch: pages=%d combined=%d", len(pages), len(combined))
	}
	bigPage, err := p.PageHistory(context.Background(), HistoryPageRequest{Limit: 999})
	if err != nil || !reflect.DeepEqual(bigPage.Items, wantAll[150:]) {
		t.Fatalf("limit>200 clamp failed: len=%d err=%v", len(bigPage.Items), err)
	}
}

func checkPageHistoryErrors(t *testing.T) {
	p := NewProjector(newFakeClock())
	p.ResetHistory(numberedItems(350), "restore")
	assertExclusiveAndEmptyPages(t, p)
	_, err := p.PageHistory(context.Background(), HistoryPageRequest{Limit: -1})
	assertActionCode(t, err, "validation_error")
	for _, bad := range []string{"%%bad%%", encodeHistoryCursor(""), encodeHistoryCursor("9999")} {
		_, err := p.PageHistory(context.Background(), HistoryPageRequest{BeforeCursor: bad})
		assertActionCode(t, err, "invalid_cursor")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.PageHistory(ctx, HistoryPageRequest{}); err != context.Canceled {
		t.Fatalf("cancelled ctx PageHistory error = %v", err)
	}
	checkEmptyProjectorPage(t)
}

func assertExclusiveAndEmptyPages(t *testing.T, p *Projector) {
	t.Helper()
	excl, err := p.PageHistory(context.Background(), HistoryPageRequest{BeforeCursor: encodeHistoryCursor("10"), Limit: 3})
	wantExcl := HistoryPageResult{
		Items:        []ChatItem{{ID: "7", Kind: "user", Markdown: "msg-7"}, {ID: "8", Kind: "user", Markdown: "msg-8"}, {ID: "9", Kind: "user", Markdown: "msg-9"}},
		OldestCursor: encodeHistoryCursor("7"), HasMore: true, Epoch: p.CurrentEpoch(),
	}
	if err != nil || !reflect.DeepEqual(excl, wantExcl) {
		t.Fatalf("exclusive cursor page wrong: %+v err=%v", excl, err)
	}
	firstPage, err := p.PageHistory(context.Background(), HistoryPageRequest{BeforeCursor: encodeHistoryCursor("1")})
	wantEmpty := HistoryPageResult{Items: []ChatItem{}, Epoch: p.CurrentEpoch()}
	if err != nil || !reflect.DeepEqual(firstPage, wantEmpty) {
		t.Fatalf("cursor at index 0 wrong: %+v err=%v", firstPage, err)
	}
}

func checkEmptyProjectorPage(t *testing.T) {
	t.Helper()
	p := NewProjector(nil)
	emptyRes, err := p.PageHistory(context.Background(), HistoryPageRequest{})
	want := HistoryPageResult{Items: []ChatItem{}, Epoch: p.CurrentEpoch()}
	if err != nil || !reflect.DeepEqual(emptyRes, want) {
		t.Fatalf("empty projector PageHistory = %+v err=%v", emptyRes, err)
	}
}

func TestToolOutputChunkConcatenation(t *testing.T) {
	p := NewProjector(newFakeClock())
	full := strings.Repeat("abé世🙂Z", 8000) // 96,000 bytes mixed UTF-8 runes
	p.EmitWithToolOutputs([]Op{
		toolUpsertOp(t, "tool1", ToolItem{ToolCallID: "tc1", Name: "bash", Status: "running", Output: full}),
	}, map[string]string{"tool1": full})

	inlineIt := p.DeepCopyViewModel().Items[0]
	if inlineIt.Tool == nil || !inlineIt.Tool.OutputTruncated || inlineIt.Tool.OutputTotalBytes != len(full) {
		t.Fatalf("tool inline truncation fields wrong: %+v", inlineIt.Tool)
	}
	inlineLen := len(inlineIt.Tool.Output)
	if inlineLen < 32764 || inlineLen > toolInlineOutputBytes || !utf8.ValidString(inlineIt.Tool.Output) {
		t.Fatalf("inline Output length out of rune-safe range: %d", inlineLen)
	}
	if !strings.HasPrefix(full, inlineIt.Tool.Output) {
		t.Fatal("inline Output must be exact prefix of full")
	}
	if got, ok := p.FullToolOutput("tool1"); !ok || got != full {
		t.Fatal("FullToolOutput did not return complete full output")
	}
	if _, ok := p.FullToolOutput("nope"); ok {
		t.Fatal("FullToolOutput for unknown id must return false")
	}

	for _, limit := range []int{1, 2, 3, 7, 64, 65536} {
		assertChunkConcatenation(t, p, "tool1", full, limit)
	}
}

func assertChunkConcatenation(t *testing.T, p *Projector, itemID, full string, limit int) {
	t.Helper()
	var sb strings.Builder
	offset, pages := 0, 0
	for {
		ch, err := p.ToolOutputChunk(itemID, offset, limit)
		if err != nil {
			t.Fatalf("limit=%d offset=%d error: %v", limit, offset, err)
		}
		if ch.Offset != offset || ch.TotalBytes != len(full) || !utf8.ValidString(ch.Text) || ch.ItemID != itemID {
			t.Fatalf("chunk invariants violated: %+v", ch)
		}
		sb.WriteString(ch.Text)
		pages++
		if ch.EOF {
			break
		}
		if ch.NextOffset <= offset || pages > 200_000 {
			t.Fatalf("non-EOF chunk failed to advance: %+v", ch)
		}
		offset = ch.NextOffset
	}
	if sb.String() != full {
		t.Fatalf("concatenated pages (limit=%d) mismatch: got %d bytes, want %d", limit, sb.Len(), len(full))
	}
}

func TestServedToolOutputChunkSlicing(t *testing.T) {
	small := "é世🙂abc"
	for _, tc := range [][2]int{{0, 0}, {1, 0}, {2, 2}, {3, 2}, {4, 2}, {5, 5}, {8, 5}, {9, 9}, {99, len(small)}} {
		ch := servedToolOutputChunk("x", "ep", small, tc[0], 3)
		if ch.Offset != tc[1] || !strings.HasPrefix(small[ch.Offset:], ch.Text) {
			t.Fatalf("servedToolOutputChunk(off=%d) = %+v", tc[0], ch)
		}
	}
	wantRune := ToolOutputChunk{ItemID: "x", Epoch: "ep", Offset: 0, TotalBytes: 5, Text: "🙂", NextOffset: 4, EOF: false}
	if got := servedToolOutputChunk("x", "ep", "🙂a", 0, 1); got != wantRune {
		t.Fatalf("single-rune guard chunk = %+v, want %+v", got, wantRune)
	}
	wantPast := ToolOutputChunk{ItemID: "x", Epoch: "ep", Offset: 3, TotalBytes: 3, Text: "", NextOffset: 3, EOF: true}
	if got := servedToolOutputChunk("x", "ep", "abc", 50, 10); got != wantPast {
		t.Fatalf("past-end chunk = %+v, want %+v", got, wantPast)
	}
	wantNeg := ToolOutputChunk{ItemID: "x", Epoch: "ep", Offset: 0, TotalBytes: 3, Text: "ab", NextOffset: 2, EOF: false}
	if got := servedToolOutputChunk("x", "ep", "abc", -5, 2); got != wantNeg {
		t.Fatalf("helper negative start clamp = %+v, want %+v", got, wantNeg)
	}
}

func TestToolOutputChunkMethodLimitsAndErrors(t *testing.T) {
	p := NewProjector(newFakeClock())
	bigFull := strings.Repeat("q", 300_000)
	p.EmitWithToolOutputs([]Op{toolUpsertOp(t, "big", ToolItem{ToolCallID: "tcbig", Name: "bash", Output: bigFull})}, map[string]string{"big": bigFull})
	p.Emit([]Op{
		msgUpsertOp(t, ChatItem{ID: "u1", Kind: "user", Markdown: "not a tool"}, nil),
		msgUpsertOp(t, ChatItem{ID: "tnil", Kind: "tool", Tool: nil}, nil),
	})
	chDefault, err := p.ToolOutputChunk("big", 0, 0)
	if err != nil || len(chDefault.Text) != 65536 || chDefault.EOF {
		t.Fatalf("default limit chunk wrong: len=%d err=%v", len(chDefault.Text), err)
	}
	chMax, err := p.ToolOutputChunk("big", 0, 999_999)
	if err != nil || len(chMax.Text) != maxToolOutputChunkBytes {
		t.Fatalf("max limit clamp wrong: len=%d err=%v", len(chMax.Text), err)
	}
	for _, bad := range []struct {
		id       string
		off, lim int
		code     string
	}{
		{"big", -1, 10, "invalid_cursor"}, {"big", 0, -5, "invalid_cursor"},
		{"missing", 0, 10, "not_found"}, {"u1", 0, 10, "not_found"}, {"tnil", 0, 10, "not_found"},
	} {
		_, err := p.ToolOutputChunk(bad.id, bad.off, bad.lim)
		assertActionCode(t, err, bad.code)
	}
	p.mu.Lock()
	delete(p.toolFullOutput, "big")
	p.mu.Unlock()
	chFallback, err := p.ToolOutputChunk("big", 0, 10)
	if err != nil || chFallback.Text != "qqqqqqqqqq" {
		t.Fatalf("fallback to Tool.Output failed: %q err=%v", chFallback.Text, err)
	}
}
