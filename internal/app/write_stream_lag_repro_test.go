// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic"
)

// TestWriteStreamingLagRepro replays the captured production write tool call
// (pid 55211, 2026-07-16: a 30 KB write to specs/plan-mode.md at ~36 tok/s)
// through the full app event pipeline the way a provider streams it: N
// deltas, each carrying the *accumulated* ToolInput JSON prefix, then the
// final call + result.
//
// It demonstrates the O(n^2) blowup that wedged that session at 100% CPU for
// 20+ minutes after the stream finished. Every delta does O(content) work —
// json.Unmarshal attempt + partialStringFieldRe.FindAllStringSubmatch +
// strconv.Unquote per matched field (updatePartialArgs), then re-render —
// while the UI side re-measures grapheme widths (ansi.Width/uniseg) and
// re-strips ANSI for the whole viewport on every frame. Cost per delta grows
// linearly with content size and ~250 KB of garbage is allocated per 4-byte
// delta (~2 GB for a 30 KB write), so the engine command loop saturates and
// the UI falls ever further behind the stream.
//
// The assertion is a total-work budget: engine-loop CPU per *content byte*
// must stay low enough that a 30 KB write streamed at 36 tok/s (~830 s of
// stream) never backs up. Measured baseline before the fix was ~430 us per
// content byte (13.3 s of engine CPU for 30 KB); the budget below is ~5x
// tighter and still generous.
//
// Run with the real captured payload:
//
//	GOA_WRITE_LAG_ARGS=$(cat /tmp/write_args.json) \
//	  go test ./internal/app/ -run TestWriteStreamingLagRepro -v -timeout 300s
func TestWriteStreamingLagRepro(t *testing.T) {
	argsJSON := os.Getenv("GOA_WRITE_LAG_ARGS")
	if argsJSON == "" {
		argsJSON = synthWriteArgs(t, 30_000)
	}
	var args struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		t.Fatalf("fixture is not valid write args: %v", err)
	}
	raw := argsJSON

	// Providers emit one SSE chunk per streamed token; kimi k3 averages ~4 B
	// of (escaped) JSON per token. Batched gateways emit bigger chunks. The
	// flood is worst at fine granularity, so assert at the token-realistic 4 B
	// and log the coarser one for comparison.
	for _, step := range []int{4, 64} {
		step := step
		t.Run(fmt.Sprintf("delta=%dB", step), func(t *testing.T) {
			replayWriteStream(t, raw, args.Path, args.Content, step)
		})
	}
}

func TestExceedsPerDeltaGrowth(t *testing.T) {
	gcSpikeTail := append(constDurations(40*time.Microsecond, 110), 12_600*time.Microsecond)
	noisyHead := constDurations(40*time.Microsecond, 128)
	noisyHead[0] = 50 * time.Millisecond
	rampedTail := make([]time.Duration, 111)
	for i := range rampedTail {
		rampedTail[i] = time.Duration(200+i) * time.Microsecond // 200..310 µs, median 255 µs
	}

	cases := []struct {
		name             string
		head, tail       []time.Duration
		wantExceeded     bool
		wantOldMeanFails bool // fixture also trips the old mean-based rule
	}{
		{
			name: "isolated_12.6ms_gc_pause_in_tail_ignored",
			// Exact CI failure shape on a flat O(1) path: head mean ~33 µs,
			// tail 110 deltas at ~40 µs plus ONE 12.6 ms GC/scheduler pause
			// (old mean rule saw 153.15 µs tail mean = 4.65x head > 4x).
			head: constDurations(33*time.Microsecond, 128), tail: gcSpikeTail,
			wantExceeded: false, wantOldMeanFails: true,
		},
		{
			name: "true_tail_blowup_caught_even_with_head_gc_pause",
			head: noisyHead, tail: rampedTail, // tail median 255 µs vs head median 40 µs
			wantExceeded: true,
		},
		{
			name: "growth_within_4x_budget_passes",
			head: constDurations(40*time.Microsecond, 128), tail: constDurations(70*time.Microsecond, 111),
			wantExceeded: false,
		},
		{
			name: "empty_head_never_exceeds",
			head: nil, tail: constDurations(time.Millisecond, 4),
			wantExceeded: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			medHead, medTail, got := exceedsPerDeltaGrowth(tc.head, tc.tail, maxPerDeltaGrowth)
			if got != tc.wantExceeded {
				t.Errorf("exceedsPerDeltaGrowth(headMed=%v, tailMed=%v) = %v, want %v", medHead, medTail, got, tc.wantExceeded)
			}
			oldMeanFails := meanDuration(tc.head) > 0 && float64(meanDuration(tc.tail)) > maxPerDeltaGrowth*float64(meanDuration(tc.head))
			if oldMeanFails != tc.wantOldMeanFails {
				t.Errorf("old mean-rule comparison = %v (tail mean %v vs head mean %v), want %v", oldMeanFails, meanDuration(tc.tail), meanDuration(tc.head), tc.wantOldMeanFails)
			}
		})
	}
}

// maxPerDeltaGrowth bounds the algorithmic blowup: tail median per-delta cost must
// not exceed this multiple of head median per-delta cost. The O(n^2) bug grew ~10x
// across the buckets (1.3→2.3 ms head-to-tail was only the visible window; the
// full regex path grew without bound with args size). A flat O(1)-per-delta path
// stays near 1x; allow 4x for allocator noise.
//
// The ratio is measured on bucket MEDIANS, not means: wall-clock means of
// microsecond-scale buckets are corrupted by a single multi-millisecond GC pause
// or OS CPU steal (one 12.6 ms pause in a 111-sample tail bucket of 40 µs deltas
// lifts its mean to 153 µs — 4.6x head — while leaving the median at 40 µs).
// An O(n^2) regression slows EVERY delta in the tail bucket, so its median
// still grows with args size and is caught here. Uniformly-slow regressions are
// caught by the absolute per-content-byte backstop below.
//
// minGrowthTailMedian is an absolute floor the tail median must clear before the
// growth ratio is consulted. On the flat path the head bucket median sits at
// 0.3–0.8 µs, where scheduler noise alone swings the head/tail ratio past 4x
// (observed: head 292 ns vs tail 1.25 µs = 4.3x on an unchanged O(1) path).
// A genuine O(n^2) regression puts the tail median in the millisecond range
// (2.3 ms measured on the original bug), three orders of magnitude above this
// floor, so the gate keeps full detection power while ignoring sub-µs noise.
const maxPerDeltaGrowth = 4.0

const minGrowthTailMedian = 5 * time.Microsecond

// maxEngineNsPerContentByte is an absolute backstop on total engine-loop work
// per content byte, sized to fail on the original bug even under -race (which
// inflates all timings ~10x). The bug measured ~440,000 ns/B; the fixed
// incremental scanner measures ~26,000 ns/B (and ~210,000 under -race). The
// growth-ratio assertion above is the primary gate; this only catches a
// uniformly-slow regression.
const maxEngineNsPerContentByte = 300_000

func constDurations(d time.Duration, n int) []time.Duration {
	out := make([]time.Duration, n)
	for i := range out {
		out[i] = d
	}
	return out
}

func meanDuration(samples []time.Duration) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	var sum time.Duration
	for _, d := range samples {
		sum += d
	}
	return sum / time.Duration(len(samples))
}

// medianDuration returns the median of samples (middle element after sorting a
// copy), or 0 for an empty slice. Never mutates the caller's slice.
func medianDuration(samples []time.Duration) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), samples...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2]
}

// exceedsPerDeltaGrowth reports whether tail median per-delta latency exceeds
// maxGrowth times head median per-delta latency AND clears minGrowthTailMedian
// (head median 0 never exceeds; a sub-floor tail median is scheduler noise on
// the flat path, not algorithmic growth).
func exceedsPerDeltaGrowth(head, tail []time.Duration, maxGrowth float64) (medHead, medTail time.Duration, exceeded bool) {
	medHead, medTail = medianDuration(head), medianDuration(tail)
	exceeded = medHead > 0 && medTail >= minGrowthTailMedian && float64(medTail) > maxGrowth*float64(medHead)
	return medHead, medTail, exceeded
}

// replayWriteStream drives one full streaming write through the app pipeline
// at the given delta granularity and asserts the engine keeps real time.
func replayWriteStream(t *testing.T, raw, path, content string, step int) {
	t.Helper()
	sc := newUIScenario(t, 100, 40)
	sc.apply(&agentic.OutputEvent{Type: agentic.EventStateChange, State: agentic.StateThinking})

	const bucketSize = 8192
	type bucket struct {
		lo, hi  int
		elapsed time.Duration
		samples []time.Duration
	}
	var buckets []bucket

	start := time.Now()
	total := 0
	for i := 0; i < len(raw); i += step {
		end := i + step
		if end > len(raw) {
			end = len(raw)
		}
		ev := &agentic.OutputEvent{
			Type: agentic.EventToolCall, State: agentic.StateToolCall,
			ToolName: "write", ToolCallID: "call_lag", IsDelta: true,
			ToolInput: raw[:end],
		}
		t0 := time.Now()
		// Production-faithful: the commandLoop applies the event; rendering is
		// coalesced by the renderLoop (≤60fps), not forced per delta. Observing
		// the UI per delta (RenderNow+AgentFrame) would measure test-harness
		// overhead, not the production engine cost.
		sc.engine.ApplySync(func() { sc.app.handleAgentOutputEvent(ev) })
		d := time.Since(t0)
		total++
		bin := (end - 1) / bucketSize
		for len(buckets) <= bin {
			buckets = append(buckets, bucket{lo: len(buckets) * bucketSize})
		}
		b := &buckets[bin]
		b.hi = end
		b.elapsed += d
		b.samples = append(b.samples, d)
	}
	streamElapsed := time.Since(start)

	// Final call + result, as production delivers them.
	sc.apply(&agentic.OutputEvent{
		Type: agentic.EventToolCall, State: agentic.StateToolCall,
		ToolName: "write", ToolCallID: "call_lag", ToolInput: raw,
	})
	sc.apply(&agentic.OutputEvent{
		Type: agentic.EventToolResult, State: agentic.StateToolResult,
		ToolName: "write", ToolCallID: "call_lag",
		Text: fmt.Sprintf("[write: %s]\n✓ Written\n```\n%s\n```\n", path, content),
	})

	first, last := buckets[0], buckets[len(buckets)-1]
	perByte := streamElapsed.Nanoseconds() / int64(len(content))
	t.Logf("rawArgs=%d B  deltas=%d  wall=%v (%.3f ms/delta avg)  %d ns/content-byte",
		len(raw), total, streamElapsed,
		float64(streamElapsed.Microseconds())/1000/float64(total), perByte)
	for _, b := range buckets {
		t.Logf("  args %6d-%6d B: %4d deltas  mean %8.2f µs/delta  median %8.2f µs/delta",
			b.lo, b.hi, len(b.samples),
			float64(b.elapsed.Nanoseconds())/1000/float64(len(b.samples)),
			float64(medianDuration(b.samples).Nanoseconds())/1000)
	}

	// The bug was O(n^2): per-delta cost grew ~linearly with accumulated args
	// size. Assert the algorithmic shape on bucket medians so isolated GC or
	// scheduler pauses in one bucket cannot masquerade as O(n^2) growth.
	medHead, medTail, exceeded := exceedsPerDeltaGrowth(first.samples, last.samples, maxPerDeltaGrowth)
	if exceeded {
		t.Errorf("per-delta median cost grew from %v (head) to %v (tail), >%.0fx growth → "+
			"O(n^2) streaming render regression (per-delta full-args regex/scan)",
			medHead, medTail, maxPerDeltaGrowth)
	}
	// Absolute backstop, generous enough for -race: the whole stream's engine
	// work must stay a small fraction of the real-time stream duration.
	if perByte > maxEngineNsPerContentByte {
		t.Errorf("engine-loop work = %d ns per content byte, exceeds backstop %d → "+
			"a 30 KB write streamed at 36 tok/s backs the command loop up "+
			"(per-delta cost too high even if not growing)", perByte, maxEngineNsPerContentByte)
	}
}

// BenchmarkWriteStreamingFlood measures allocations per streamed delta at a
// fixed (large) args size — the allocator churn behind the GC/madvise CPU.
//
//	go test ./internal/app/ -bench WriteStreamingFlood -benchmem
func BenchmarkWriteStreamingFlood(b *testing.B) {
	argsJSON := synthWriteArgs(b, 30_000)
	raw := argsJSON
	const step = 4096 // one benchmark iteration = one delta near full size
	sc := newUIScenario(b, 100, 40)
	sc.apply(&agentic.OutputEvent{Type: agentic.EventStateChange, State: agentic.StateThinking})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		end := (i%((len(raw)-1)/step+1) + 1) * step
		if end > len(raw) {
			end = len(raw)
		}
		sc.apply(&agentic.OutputEvent{
			Type: agentic.EventToolCall, State: agentic.StateToolCall,
			ToolName: "write", ToolCallID: "call_lag", IsDelta: true,
			ToolInput: raw[:end],
		})
	}
}

// synthWriteArgs builds a write-args JSON document with n bytes of
// markdown-ish content, for runs without the captured fixture.
func synthWriteArgs(t testing.TB, n int) string {
	t.Helper()
	body := ""
	for len(body) < n {
		body += "## Section\n\nSome prose line with **bold** and `code` spans to fill space.\n\n"
	}
	b, err := json.Marshal(map[string]string{
		"path":    "/Users/muaddib/dev/goa/specs/plan-mode.md",
		"content": body[:n],
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
