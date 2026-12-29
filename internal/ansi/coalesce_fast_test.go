// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

func TestSGRParameterWalkAvoidsHeapAllocs(t *testing.T) {
	const run = "\x1b[0m\x1b[1;2;3;4;5;7;8;9m\x1b[22;23;24;25;27;28;29m"
	var st AnsiState
	allocs := testing.AllocsPerRun(500, func() {
		st = AnsiState{}
		walkSGRRun(run, &st)
	})
	if allocs != 0 {
		t.Fatalf("walkSGRRun allocated %.1f times per run, want 0", allocs)
	}
	if !st.isDefaultSGR() {
		t.Fatalf("expected default state after reset+set+clear run, got %+v", st)
	}
}

func TestSGRParameterWalkMatchesReferenceModel(t *testing.T) {
	seqs := []string{
		"\x1b[0m", "\x1b[m", "\x1b[1;2;3m", "\x1b[38;5;196m", "\x1b[48;2;10;20;30m",
		"\x1b[58;5;42m", "\x1b[1;38;5;100;48;2;1;2;3m", "\x1b[39m", "\x1b[49m", "\x1b[59m",
		"\x1b[38;5m", "\x1b[38;2;1;2m", "\x1b[30m", "\x1b[90m", "\x1b[999m", "\x1b[;1m",
		"\x1b[>4m", "\x1b[4m\x1b[24m", "\x1b[21m",
	}
	for _, start := range seqs {
		var ref, got AnsiState
		ref.Process(start)
		if isSGRSequence([]byte(start)) {
			walkSGRRun(start, &got)
		}
		if !ref.EqualSGR(&got) {
			t.Errorf("state mismatch for %q: ref=%+v got=%+v", start, ref, got)
		}
	}

	// Long (>32 token) sequence must not drop trailing tokens.
	toks := make([]string, 150)
	for i := range toks {
		if i%3 == 0 {
			toks[i] = "1"
		} else {
			toks[i] = "22"
		}
	}
	longSeq := "\x1b[" + strings.Join(toks, ";") + "m"
	var refLong, gotLong AnsiState
	refLong.Process(longSeq)
	walkSGRRun(longSeq, &gotLong)
	if !refLong.EqualSGR(&gotLong) {
		t.Fatalf("long token list mismatch: ref=%+v got=%+v", refLong, gotLong)
	}
}

func TestSGRCoalescerFilterAllocBudget(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 150; i++ {
		fmt.Fprintf(&sb, "\x1b[%d;1H\x1b[2K", (i%40)+1)
		sb.WriteString("\x1b[0m\x1b[2mthinking label \x1b[0m\x1b[38;5;245m: detail \x1b[0m\x1b[1;38;5;39mbold blue\x1b[0m plain")
	}
	raw := sb.String()
	sc := NewSGRCoalescer()
	sc.Filter(raw) // warm up reusable buffers
	allocs := testing.AllocsPerRun(200, func() {
		sc.Filter(raw)
	})
	t.Logf("Filter allocs per frame: %.1f (frame bytes=%d, filtered=%d)", allocs, len(raw), len(sc.Filter(raw)))
	if allocs > 400 {
		t.Fatalf("Filter allocated %.1f times per frame, want <= 400", allocs)
	}
}

func TestSGRCoalescerMatchesSimulationOnRandomStreams(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	tokens := []string{
		"\x1b[0m", "\x1b[1m", "\x1b[2m", "\x1b[3m", "\x1b[4m", "\x1b[22m", "\x1b[23m", "\x1b[24m",
		"\x1b[38;5;10m", "\x1b[38;5;245m", "\x1b[48;2;10;20;30m", "\x1b[39m", "\x1b[49m", "\x1b[58;5;7m", "\x1b[59m",
		"\x1b[0;38;5;15m", "\x1b[1;2;3m", "\x1b[30m", "\x1b[91m", "\x1b[38;5m", "\x1b[m", "\x1b[;4m",
		"\x1b[10;5H", "\x1b[2K", "\x1b]8;;https://example.com\x07", "\x1b]8;;\x07", "\x1b[?25l", "\x1b[1;30r",
	}
	for trial := 0; trial < 40; trial++ {
		raw, got := runRandomCoalesceTrial(rng, tokens)
		rawStates := literalStates(raw)
		gotStates := literalStates(got)
		if Strip(raw) != Strip(got) {
			t.Fatalf("trial %d visible text changed", trial)
		}
		if len(rawStates) != len(gotStates) {
			t.Fatalf("trial %d literal count mismatch raw=%d got=%d", trial, len(rawStates), len(gotStates))
		}
		for i := range rawStates {
			if !rawStates[i].EqualSGR(&gotStates[i]) {
				t.Fatalf("trial %d SGR state divergence at literal %d\nraw state: %+v\ngot state: %+v", trial, i, rawStates[i], gotStates[i])
			}
		}
	}
}

func TestCanonicalReachesMatchesSimulation(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	colors := []string{"", "38;5;1", "38;5;245", "38;2;10;20;30"}
	bgColors := []string{"", "48;5;22", "48;2;1;2;3"}
	ulColors := []string{"", "58;5;3"}
	randState := func() AnsiState {
		return AnsiState{
			bold: rng.Intn(2) == 0, dim: rng.Intn(2) == 0, italic: rng.Intn(2) == 0,
			underline: rng.Intn(2) == 0, blink: rng.Intn(2) == 0, inverse: rng.Intn(2) == 0,
			hidden: rng.Intn(2) == 0, strikethrough: rng.Intn(2) == 0,
			fgColor: colors[rng.Intn(len(colors))], bgColor: bgColors[rng.Intn(len(bgColors))],
			ulColor: ulColors[rng.Intn(len(ulColors))], hyperlinkURL: "https://ignored.example",
		}
	}
	for i := 0; i < 20000; i++ {
		cur, tgt := randState(), randState()
		sim := cur
		canon := tgt.sgrSequence()
		walkSGRRun(canon, &sim)
		want := sim.EqualSGR(&tgt)
		if got := canonicalReaches(&cur, &tgt); got != want {
			t.Fatalf("canonicalReaches mismatch at %d: got %v want %v\ncur=%+v\ntgt=%+v\ncanon=%q sim=%+v", i, got, want, cur, tgt, canon, sim)
		}
		// Also verify shortestEquivalentRun always produces a run that reaches target,
		// for real groups whose target state is walkSGRRun(group) from current.
		groups := []string{
			"\x1b[0m\x1b[1;2;38;5;245m", tgt.sgrSequence(), Reset + tgt.sgrSequence(),
			"\x1b[22m", "\x1b[39;49m", "\x1b[1;3m\x1b[0m\x1b[4m", "\x1b[38;5;99m\x1b[58;5;3m",
		}
		for _, group := range groups {
			target2 := cur
			walkSGRRun(group, &target2)
			out := shortestEquivalentRun(group, &cur, &target2)
			simOut := cur
			walkSGRRun(out, &simOut)
			if !simOut.EqualSGR(&target2) {
				t.Fatalf("shortestEquivalentRun %q does not reach target %q from current\ncur=%+v\ntgt=%+v\nsimOut=%+v", group, out, cur, target2, simOut)
			}
		}
	}
}

func runRandomCoalesceTrial(rng *rand.Rand, tokens []string) (string, string) {
	sc := NewSGRCoalescer()
	var rawSB, gotSB strings.Builder
	var chunk strings.Builder
	flush := func() {
		if chunk.Len() > 0 {
			gotSB.WriteString(sc.Filter(chunk.String()))
			chunk.Reset()
		}
	}
	for i := 0; i < 600; i++ {
		piece := ""
		if rng.Intn(5) < 2 {
			piece = tokens[rng.Intn(len(tokens))]
		} else {
			piece = fmt.Sprintf("txt%d ", rng.Intn(100))
		}
		chunk.WriteString(piece)
		rawSB.WriteString(piece)
		if rng.Intn(4) == 0 {
			flush()
		}
	}
	flush()
	return rawSB.String(), gotSB.String()
}
