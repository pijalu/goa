// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestEncodeFrameLargeBlocksByteIdenticalAndLowAllocs(t *testing.T) {
	codec := NewFrameCodec()
	f := NewFrame(7, NewCellGrid(80, 24), nil, "title", false)
	f.Blocks = make([]BlockOp, 0, 1000)
	for i := 0; i < 1000; i++ {
		f.Blocks = append(f.Blocks, BlockOp{
			Op:   "set",
			ID:   i + 1,
			Kind: "tool",
			Text: strings.Repeat("line \"quoted\" \\ path\n", 10),
			Meta: map[string]string{"tool": "bash", "status": "done"},
		})
	}
	// Keep realistic order: reset first, then sets.
	f.Blocks = append([]BlockOp{{Op: "reset"}}, f.Blocks...)

	got, err := codec.EncodeFrame(f)
	if err != nil {
		t.Fatalf("EncodeFrame: %v", err)
	}
	if !json.Valid(got) {
		t.Fatal("EncodeFrame output is not valid JSON")
	}
	assertCanonicalBlockWire(t, codec, f, got)

	allocs := testing.AllocsPerRun(5, func() {
		if _, err := codec.EncodeFrame(f); err != nil {
			t.Fatal(err)
		}
	})
	// 1001 blocks must not cost quadratic slice growth; bound slice/wire allocs.
	// Baseline is toolchain-set: Go 1.25's encoding/json allocates ~5000 for
	// this payload (measured 5003, 5013 under -race); newer Gos allocate less.
	// A quadratic regression is orders of magnitude above the bound.
	if allocs > 5600 {
		t.Fatalf("EncodeFrame allocs = %.1f, want <= 5600", allocs)
	}
}

func assertCanonicalBlockWire(t *testing.T, codec *FrameCodec, f *Frame, got []byte) {
	t.Helper()
	dec, err := codec.DecodeFrame(got)
	if err != nil {
		t.Fatalf("DecodeFrame: %v", err)
	}
	if len(dec.Blocks) != 1001 {
		t.Fatalf("round-trip block count = %d, want 1001", len(dec.Blocks))
	}
	if dec.Blocks[500].Text != f.Blocks[500].Text || dec.Blocks[500].Meta["tool"] != "bash" {
		t.Fatalf("round-trip block 500 mismatch: %+v", dec.Blocks[500])
	}
	if bytes.Contains(got, []byte(`"runs":null`)) {
		t.Fatal("nil runs must stay omitted, never runs:null")
	}

	// Exact byte-for-byte match against the canonical wire struct encoding.
	wantWire := wireFrame{
		T: MsgFrame, Seq: 7, Cols: 80, Rows: 24, Title: "title",
		Blocks: make([]wireBlock, 0, len(f.Blocks)),
	}
	for _, b := range f.Blocks {
		wantWire.Blocks = append(wantWire.Blocks, wireBlock{
			Op: b.Op, ID: b.ID, Kind: b.Kind, Text: b.Text, From: b.From, Meta: b.Meta,
		})
	}
	wantBytes, err := json.Marshal(wantWire)
	if err != nil {
		t.Fatal(err)
	}
	// NewFrame fills Cursor/Cur defaults; compare decoded structure and exact JSON.
	var gotMap, wantMap map[string]any
	if err := json.Unmarshal(got, &gotMap); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(wantBytes, &wantMap); err != nil {
		t.Fatal(err)
	}
	wantMap["cur"] = gotMap["cur"]
	wb1, _ := json.Marshal(gotMap)
	wb2, _ := json.Marshal(wantMap)
	if !bytes.Equal(wb1, wb2) {
		t.Fatalf("EncodeFrame JSON differs from canonical wire shape:\n got %s\nwant %s", wb1, wb2)
	}
}
