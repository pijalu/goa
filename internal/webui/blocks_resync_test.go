// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/tui"
)

func applyBlockOpsToModel(model map[int]string, ops []BlockOp) {
	for _, op := range ops {
		switch op.Op {
		case "reset":
			for id := range model {
				delete(model, id)
			}
		case "del":
			delete(model, op.ID)
		case "set":
			if op.From > 0 && op.From <= len(model[op.ID]) {
				model[op.ID] = model[op.ID][:op.From] + op.Text
			} else {
				model[op.ID] = op.Text
			}
		}
	}
}

func assertModelBlockTexts(t *testing.T, model, want map[int]string) {
	t.Helper()
	if len(model) != len(want) {
		t.Fatalf("model has %d blocks (%v), want %d (%v)", len(model), model, len(want), want)
	}
	for id, text := range want {
		if model[id] != text {
			t.Errorf("block %d = %q, want %q", id, model[id], text)
		}
	}
}

func observeBlocksScene(vt *VirtualTerminal, chrome int, blocks []tui.SceneBlock) {
	vt.ObserveScene(&tui.Scene{
		TerminalW:    20,
		TerminalH:    10,
		ChromeHeight: chrome,
		Blocks:       blocks,
	})
}

// publishTranscriptTick dirties only a transcript row and returns the caret to
// the same band cell, triggering one publish whose blocks patches filter empty.
func publishTranscriptTick(vt *VirtualTerminal, tick int) {
	vt.WriteString(fmt.Sprintf("\x1b[1;1Htick %d\x1b[9;3H", tick))
}

func assertOpsSinceIDs(t *testing.T, log *blocksOpLog, since, cur uint64, wantIDs ...int) {
	t.Helper()
	ops, ok := log.opsSince(since, cur)
	if !ok {
		t.Fatalf("opsSince(%d, %d) = ok=false, want ids %v", since, cur, wantIDs)
	}
	if len(ops) != len(wantIDs) {
		t.Fatalf("opsSince(%d, %d) returned %d ops, want %d (%v)", since, cur, len(ops), len(wantIDs), wantIDs)
	}
	for i, id := range wantIDs {
		if ops[i].ID != id {
			t.Errorf("opsSince(%d, %d)[%d].ID = %d, want %d", since, cur, i, ops[i].ID, id)
		}
	}
}

func TestBlocksOpLogReplaysOnlyMissedFrames(t *testing.T) {
	var log blocksOpLog
	for seq := uint64(2); seq <= 6; seq++ {
		log.add(seq, []BlockOp{{Op: "set", ID: int(seq), Text: fmt.Sprint(seq)}})
	}
	assertOpsSinceIDs(t, &log, 3, 6, 4, 5, 6)
	assertOpsSinceIDs(t, &log, 1, 6, 2, 3, 4, 5, 6)
	for _, span := range [][2]uint64{{0, 6}, {6, 6}, {7, 6}} {
		if _, ok := log.opsSince(span[0], span[1]); ok {
			t.Errorf("opsSince(%d, %d) reported ok for out-of-range request", span[0], span[1])
		}
	}
}

func TestBlocksOpLogStartsFreshRunAfterSequenceGap(t *testing.T) {
	var log blocksOpLog
	for seq := uint64(2); seq <= 6; seq++ {
		log.add(seq, []BlockOp{{Op: "set", ID: int(seq)}})
	}
	// A sequence discontinuity starts a fresh run so missed middle frames are
	// never silently skipped.
	log.add(10, []BlockOp{{Op: "set", ID: 10, Text: "10"}})
	if _, ok := log.opsSince(6, 10); ok {
		t.Error("opsSince across a sequence gap must not report ok")
	}
	assertOpsSinceIDs(t, &log, 9, 10, 10)
}

func TestBlocksOpLogBoundsMemoryAndSkipsOversizedEntries(t *testing.T) {
	var log blocksOpLog
	extra := 10
	total := uint64(blocksLogMaxFrames + extra)
	for seq := uint64(1); seq <= total; seq++ {
		log.add(seq, nil) // band-only frames still occupy sequence positions
	}
	if _, ok := log.opsSince(total-blocksLogMaxFrames, total); !ok {
		t.Errorf("oldest retained frame boundary since=%d should be replayable", total-blocksLogMaxFrames)
	}
	if _, ok := log.opsSince(total-blocksLogMaxFrames-1, total); ok {
		t.Error("sequence older than retained window must fall back to journal")
	}

	// Total-op budget evicts oldest entries while staying contiguous.
	var budgetLog blocksOpLog
	chunk := make([]BlockOp, blocksLogMaxEntryOps-1)
	for seq := uint64(1); seq <= 20; seq++ {
		budgetLog.add(seq, chunk)
	}
	budgetLog.mu.Lock()
	totalOps, count := budgetLog.totalOps, budgetLog.count
	budgetLog.mu.Unlock()
	if totalOps > blocksLogMaxOps || count == 0 {
		t.Errorf("retained ops = %d in %d frames, want >0 frames and <= %d ops", totalOps, count, blocksLogMaxOps)
	}

	// One oversized frame clears the log so a later catch-up never pretends to
	// cover it; subsequent small frames form a fresh contiguous run.
	var oversize blocksOpLog
	oversize.add(1, []BlockOp{{Op: "set", ID: 1}})
	oversize.add(2, make([]BlockOp, blocksLogMaxEntryOps+1))
	if _, ok := oversize.opsSince(1, 2); ok {
		t.Error("oversized entry must not be replayed from the delta log")
	}
	oversize.add(3, []BlockOp{{Op: "set", ID: 3}})
	if ops, ok := oversize.opsSince(2, 3); !ok || len(ops) != 1 || ops[0].ID != 3 {
		t.Errorf("opsSince after oversized reset = %+v ok=%v, want seq 3 op", ops, ok)
	}
}

func TestVirtualTerminalBlocksSuppressesNoOpFrames(t *testing.T) {
	vt := NewVirtualTerminal(20, 10)
	vt.SetPlane(PlaneBlocks)
	rec := &frameRecorder{}
	vt.SetSink(rec)
	blocks := []tui.SceneBlock{sceneBlock(1, tui.BlockUser, "hi")}
	observeBlocksScene(vt, 2, blocks)

	vt.WriteString("\x1b[9;1H$ ")
	if len(rec.frames) == 0 {
		t.Fatal("initial band publish shipped no blocks frame")
	}
	before := len(rec.frames)
	lastSeq := rec.frames[before-1].Seq

	// Transcript-only churn with the cursor parked back at the exact same band
	// cell changes nothing a blocks client renders.
	for i := 1; i <= 20; i++ {
		publishTranscriptTick(vt, i)
	}
	if len(rec.frames) != before {
		t.Fatalf("transcript-only churn shipped %d extra blocks frames, want 0", len(rec.frames)-before)
	}

	// A real block delta afterwards ships with the very next contiguous seq.
	observeBlocksScene(vt, 2, []tui.SceneBlock{sceneBlock(1, tui.BlockUser, "hi"), sceneBlock(2, tui.BlockAssistant, "new block")})
	publishTranscriptTick(vt, 21)
	if len(rec.frames) != before+1 {
		t.Fatalf("block delta shipped %d new frames, want 1", len(rec.frames)-before)
	}
	if got := rec.frames[before].Seq; got != lastSeq+1 {
		t.Errorf("next blocks frame seq = %d, want %d (no gap after suppressed no-ops)", got, lastSeq+1)
	}

	// A title change alone is state a client needs and must not be suppressed.
	vt.SetTitle("build done")
	afterTitle := rec.frames[len(rec.frames)-1]
	if len(rec.frames) != before+2 || afterTitle.Title != "build done" || afterTitle.Seq != lastSeq+2 {
		t.Errorf("title-only frame = %+v (count %d), want title shipped at seq %d", afterTitle, len(rec.frames), lastSeq+2)
	}
	vt.WriteString("\x1b[9;3H")
	publishTranscriptTick(vt, 22)
	if len(rec.frames) != before+2 {
		t.Errorf("transcript-only publish after title shipped an extra frame (count %d)", len(rec.frames))
	}
}

func TestVirtualTerminalBlocksResyncCatchUpConvergesWithoutJournal(t *testing.T) {
	vt := NewVirtualTerminal(20, 10)
	vt.SetPlane(PlaneBlocks)
	rec := &frameRecorder{}
	vt.SetSink(rec)
	observeBlocksScene(vt, 2, []tui.SceneBlock{
		sceneBlock(1, tui.BlockUser, "u1"),
		sceneBlock(2, tui.BlockAssistant, "hello"),
	})
	vt.WriteString("\x1b[9;1H$ ")

	attach := vt.AttachFrame(PlaneBlocks)
	model := map[int]string{}
	applyBlockOpsToModel(model, attach.Blocks)
	clientSeq := attach.Seq

	before := len(rec.frames)
	growth := []string{"hello w", "hello wo", "hello world"}
	for i, text := range growth {
		observeBlocksScene(vt, 2, []tui.SceneBlock{
			sceneBlock(1, tui.BlockUser, "u1"),
			sceneBlock(2, tui.BlockAssistant, text),
		})
		publishTranscriptTick(vt, i+1)
	}
	if len(rec.frames) != before+3 {
		t.Fatalf("growth shipped %d frames, want 3", len(rec.frames)-before)
	}
	lastShipped := rec.frames[len(rec.frames)-1].Seq
	assertSeqContiguousFrom(t, rec.frames[before:], clientSeq+1)

	// Client missed all three growth frames and asks from its last painted seq.
	resync, due := vt.Resync(PlaneBlocks, clientSeq)
	if !due || resync == nil || !resync.Full {
		t.Fatalf("stale blocks resync due=%v frame=%+v, want full catch-up frame", due, resync)
	}
	if resync.Seq != lastShipped {
		t.Errorf("catch-up seq = %d, want current blocks seq %d", resync.Seq, lastShipped)
	}
	if rebuildsAllBlocks(resync) {
		t.Error("recent-lag resync shipped a reset journal instead of missed deltas")
	}
	if len(resync.Patches) == 0 {
		t.Error("catch-up frame omitted chrome band patches")
	}
	applyBlockOpsToModel(model, resync.Blocks)
	assertModelBlockTexts(t, model, map[int]string{1: "u1", 2: "hello world"})

	// Live deltas after the catch-up arrive at Seq+1, with no second resync.
	observeBlocksScene(vt, 2, []tui.SceneBlock{
		sceneBlock(1, tui.BlockUser, "u1"),
		sceneBlock(2, tui.BlockAssistant, "hello world!"),
	})
	publishTranscriptTick(vt, 99)
	nextLive := rec.frames[len(rec.frames)-1]
	if nextLive.Seq != resync.Seq+1 {
		t.Fatalf("live frame after catch-up seq = %d, want %d", nextLive.Seq, resync.Seq+1)
	}
	applyBlockOpsToModel(model, nextLive.Blocks)
	assertModelBlockTexts(t, model, map[int]string{1: "u1", 2: "hello world!"})

	if f, due := vt.Resync(PlaneBlocks, nextLive.Seq); due || f != nil {
		t.Errorf("in-sync blocks resync returned frame=%v due=%v, want silence", f, due)
	}
}

func assertSeqContiguousFrom(t *testing.T, frames []*Frame, first uint64) {
	t.Helper()
	for i, f := range frames {
		want := first + uint64(i)
		if f.Seq != want {
			t.Fatalf("frame %d seq = %d, want contiguous %d", i, f.Seq, want)
		}
	}
}

func TestVirtualTerminalBlocksResyncBeyondLogUsesJournal(t *testing.T) {
	vt := NewVirtualTerminal(20, 10)
	vt.SetPlane(PlaneBlocks)
	rec := &frameRecorder{}
	vt.SetSink(rec)
	observeBlocksScene(vt, 2, []tui.SceneBlock{sceneBlock(2, tui.BlockAssistant, "v0")})
	vt.WriteString("\x1b[9;1H$ ")
	attach := vt.AttachFrame(PlaneBlocks)

	steps := blocksLogMaxFrames + 20
	for i := 1; i <= steps; i++ {
		observeBlocksScene(vt, 2, []tui.SceneBlock{
			sceneBlock(2, tui.BlockAssistant, fmt.Sprintf("step %d", i)),
		})
		publishTranscriptTick(vt, i+1)
	}
	lastSeq := rec.frames[len(rec.frames)-1].Seq
	resync, due := vt.Resync(PlaneBlocks, attach.Seq)
	if !due || resync == nil || !resync.Full || !rebuildsAllBlocks(resync) {
		t.Fatalf("lag beyond log did not return full journal: due=%v full=%v", due, resync != nil && resync.Full)
	}
	if resync.Seq != lastSeq {
		t.Errorf("journal resync seq = %d, want %d", resync.Seq, lastSeq)
	}
	model := map[int]string{}
	applyBlockOpsToModel(model, resync.Blocks)
	assertModelBlockTexts(t, model, map[int]string{2: fmt.Sprintf("step %d", steps)})
}

func TestVirtualTerminalBlocksAttachDoesNotStealLiveBaseline(t *testing.T) {
	vt := NewVirtualTerminal(20, 10)
	vt.SetPlane(PlaneBlocks)
	rec := &frameRecorder{}
	vt.SetSink(rec)
	observeBlocksScene(vt, 2, []tui.SceneBlock{sceneBlock(2, tui.BlockAssistant, "old")})
	vt.WriteString("\x1b[9;1H$ ")
	firstAttach := vt.AttachFrame(PlaneBlocks)
	seqAtAttach := firstAttach.Seq

	existingModel := map[int]string{}
	applyBlockOpsToModel(existingModel, firstAttach.Blocks)

	// Scene moves ahead before any publish ships those ops to existing viewers.
	observeBlocksScene(vt, 2, []tui.SceneBlock{sceneBlock(2, tui.BlockAssistant, "old and newer")})
	secondAttach := vt.AttachFrame(PlaneBlocks)
	newModel := map[int]string{}
	applyBlockOpsToModel(newModel, secondAttach.Blocks)
	if secondAttach.Seq != seqAtAttach {
		t.Errorf("second attach seq = %d, want unchanged blocksSeq %d", secondAttach.Seq, seqAtAttach)
	}
	assertModelBlockTexts(t, newModel, map[int]string{2: "old"})

	// Next live frame must carry old -> newest for the existing client too.
	observeBlocksScene(vt, 2, []tui.SceneBlock{sceneBlock(2, tui.BlockAssistant, "newest")})
	publishTranscriptTick(vt, 2)
	live := rec.frames[len(rec.frames)-1]
	if live.Seq != seqAtAttach+1 {
		t.Errorf("first live frame after attach seq = %d, want %d", live.Seq, seqAtAttach+1)
	}
	applyBlockOpsToModel(existingModel, live.Blocks)
	applyBlockOpsToModel(newModel, live.Blocks)
	assertModelBlockTexts(t, existingModel, map[int]string{2: "newest"})
	assertModelBlockTexts(t, newModel, map[int]string{2: "newest"})
}

func TestHelloThrottleCoalescesRedundantResyncRequests(t *testing.T) {
	base := time.Unix(1000, 0)
	h := &helloThrottle{attachAt: base, attachSeq: 50}

	if h.allow(0, base.Add(10*time.Millisecond)) {
		t.Error("pre-attach seq inside attach grace must be left to the attach snapshot")
	}
	if !h.allow(50, base.Add(10*time.Millisecond)) {
		t.Error("hello for the exact attach seq must still be checked against current seq")
	}
	h.record(false, 70, base.Add(20*time.Millisecond))
	if h.allow(65, base.Add(20*time.Millisecond+helloReplyInterval/2)) {
		t.Error("hello inside reply interval must be coalesced")
	}
	if !h.allow(65, base.Add(20*time.Millisecond+helloReplyInterval)) {
		t.Error("hello after reply interval must be answered")
	}

	var journalThrottle helloThrottle
	journalThrottle.record(true, 100, base)
	if journalThrottle.allow(90, base.Add(fullJournalInterval/2)) {
		t.Error("stale hello inside journal cooldown must not trigger a second full journal")
	}
	if !journalThrottle.allow(100, base.Add(fullJournalInterval/2)) {
		t.Error("client holding the journal seq is behind live deltas, not the journal: check after reply interval")
	}
	if !journalThrottle.allow(90, base.Add(fullJournalInterval)) {
		t.Error("full journal cooldown expiry must allow a re-send if client is still stuck")
	}
}

func TestServerResyncerBlocksCoalescesHelloBursts(t *testing.T) {
	srv, vt, _ := newEngineServerOpts(t, 40, 10, ServerOptions{Plane: PlaneBlocks})
	observeBlocksScene(vt, 2, []tui.SceneBlock{sceneBlock(2, tui.BlockAssistant, "answer")})
	vt.WriteString("\x1b[9;1H$ ")
	attach := vt.AttachFrame(PlaneBlocks)

	onOpenClient := &fakeClient{}
	srv.resyncer(onOpenClient, PlaneBlocks, attach.Seq)(0)
	if len(onOpenClient.frames) != 0 {
		t.Errorf("onopen hello with pre-attach seq 0 produced %d extra frames, want 0 (attach snapshot in flight)", len(onOpenClient.frames))
	}

	burstClient := &fakeClient{}
	hello := srv.resyncer(burstClient, PlaneBlocks, 0)
	for i := 0; i < 20; i++ {
		hello(0)
	}
	if len(burstClient.frames) != 1 {
		t.Fatalf("20 rapid hellos produced %d replies, want 1 coalesced reply", len(burstClient.frames))
	}
	if f := burstClient.lastFrame(); f == nil || !rebuildsAllBlocks(f) {
		t.Errorf("resync from since=0 frame = %+v, want full journal", burstClient.lastFrame())
	}
}

func TestServerResyncerCellsCoalescesBurstsAndHealsGaps(t *testing.T) {
	srv, vt, _ := newEngineServer(t, 40, 10)
	hubClient := &fakeClient{}
	detach, _ := srv.hub.Attach(hubClient, PlaneCells)
	defer detach()

	joined := vt.AttachFrame(PlaneCells)
	c := &fakeClient{}
	hello := srv.resyncer(c, PlaneCells, joined.Seq)

	// Connect-time hello with pre-attach since=0 inside grace: attach snapshot
	// already covers it, so no duplicate full frame is sent.
	hello(0)
	if len(c.frames) != 0 {
		t.Fatalf("connect grace hello{since:0} produced %d extra frames, want 0", len(c.frames))
	}

	// First genuine request for a newer revision is answered once; a burst
	// repeating it inside helloReplyInterval is coalesced to that single reply.
	vt.WriteString("\x1b[1;1Hfirst")
	hello(joined.Seq)
	vt.WriteString("\x1b[1;1Hsecond")
	hello(joined.Seq)
	if len(c.frames) != 1 {
		t.Fatalf("burst of cells hellos inside reply interval produced %d replies, want 1", len(c.frames))
	}

	// After helloReplyInterval a genuine gap since an older seq IS answered
	// with an authoritative full snapshot that carries the missed content.
	time.Sleep(helloReplyInterval + 20*time.Millisecond)
	vt.WriteString("\x1b[1;1Hthird")
	hello(joined.Seq)
	if len(c.frames) != 2 {
		t.Fatalf("post-throttle cells gap hello produced %d total replies, want 2", len(c.frames))
	}
	last := c.lastFrame()
	if last == nil || !last.Full || !strings.Contains(patchText(last), "third") {
		t.Errorf("gap-heal resync frame not an authoritative full snapshot: %+v", last)
	}
}

func TestCellGridBandPatchesKeepsCellsBaselineConsistent(t *testing.T) {
	g := NewCellGrid(20, 10)
	for r := 0; r < 10; r++ {
		g.Process(fmt.Sprintf("\x1b[%d;1Hrow-%d", r+1, r))
	}
	bandOnly := g.BandPatches(8, false)
	for _, p := range bandOnly {
		if p.Row < 8 {
			t.Fatalf("BandPatches returned row %d above top 8", p.Row)
		}
	}
	if len(bandOnly) == 0 {
		t.Fatal("BandPatches returned no band rows despite all rows dirty")
	}
	if full := g.BandPatches(8, true); len(full) != 2 {
		t.Errorf("full BandPatches count = %d, want 2 band rows", len(full))
	}
	// A cells-plane client attaching afterwards gets FullFrame (re-baselines all
	// rows); subsequent single-row updates ship only that row, never stale rows.
	fullAll := g.FullPatches()
	if len(fullAll) != 10 {
		t.Fatalf("FullPatches after BandPatches = %d rows, want 10", len(fullAll))
	}
	g.Process("\x1b[2;1Hupdated-row-1")
	patches := g.Patches()
	if len(patches) != 1 || patches[0].Row != 1 {
		t.Errorf("incremental Patches after BandPatches = rows %v, want only row 1", patchRows(patches))
	}
	if edge := g.BandPatches(-3, false); len(edge) > 0 {
		if edge[0].Row < 0 {
			t.Errorf("negative top produced negative row %d", edge[0].Row)
		}
	}
	if over := g.BandPatches(99, true); len(over) != 0 {
		t.Errorf("BandPatches top beyond grid rows = %+v, want empty", over)
	}
}

func TestVirtualTerminalBlocksWithoutCellsSendsOnlyBandRows(t *testing.T) {
	vt := NewVirtualTerminal(20, 10)
	vt.SetPlane(PlaneBlocks)
	rec := &frameRecorder{}
	vt.SetSink(rec)
	observeBlocksScene(vt, 2, []tui.SceneBlock{sceneBlock(1, tui.BlockUser, "block")})
	vt.WriteString("\x1b[1;1Htranscript-top")
	for _, f := range rec.frames {
		if !f.Overlay {
			for _, p := range f.Patches {
				if p.Row < 8 {
					t.Fatalf("blocks frame %d carried transcript row patch %d (chrome=2, rows=10)", f.Seq, p.Row)
				}
			}
		}
	}
}
